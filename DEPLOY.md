# CareerSpark — deploy guide

India-only Freehire fork. Users pay **₹79/month via Razorpay** to view job
details; jobs come only from ingestion of Indian boards. No Meilisearch, no
LLM/embeddings, no email sending, no employer side, only Google login.

Two Oracle Always Free Micro servers (Mumbai, `careerspark-vcn` 10.0.0.0/16):

| Server | Public IP | Private IP | Runs |
|---|---|---|---|
| careerspark-db | 130.210.18.187 | 10.0.0.250 | Postgres 18 + pgvector, Redis |
| careerspark-app | 130.210.79.134 | 10.0.0.135 | Go API, SvelteKit web, nginx |

## 0. Before you start — still needs the user

- **Razorpay account + keys** (his own KYC): test keys first, live keys at
  launch. Dashboard → Settings → API Keys. Webhook secret: register
  `http://130.210.79.134/billing/razorpay/webhook` with events
  `subscription.activated/cancelled/halted/paused/resumed/completed`,
  `payment.captured/failed`. **Do not invent keys — without real ones,
  checkout 404s and the paywall never opens.**
- **Google OAuth client ID/secret**: Google Cloud Console → Credentials →
  OAuth client (Web). Authorised redirect URI derives from
  `FRONTEND_ORIGIN` (see `.env.careerspark.example`).
- **SSH into both servers** (sandbox port 22 is blocked; use OCI Cloud
  Shell or a local terminal). All steps below run on the servers, not here.

## 1. Both servers — install Docker, clone, env

```sh
sudo apt update && sudo apt install -y docker.io docker-compose-plugin
git clone https://github.com/strelov1/freehire careerspark   # or copy this repo
cd careerspark
cp .env.careerspark.example .env   # then fill in the real values (see §5)
```

## 2. Network — lock the database to the private subnet

In the OCI console, security list for `careerspark-subnet`: add ingress
`5432` and `6379` from **10.0.0.0/24 only** (never 0.0.0.0/0). On the db
server also run:

```sh
sudo ufw allow from 10.0.0.0/24 to any port 5432
sudo ufw allow from 10.0.0.0/24 to any port 6379
sudo ufw allow 22/tcp && sudo ufw allow 80/tcp && sudo ufw allow 443/tcp
sudo ufw enable
```

## 3. Db server (130.210.18.187) — Postgres + Redis

```sh
docker compose -f docker-compose.careerspark.yml --profile db up -d
docker compose -f docker-compose.careerspark.yml logs -f db   # wait for "ready to accept connections"
```

First boot applies every migration in `migrations/` (initdb), including
`0322` (Razorpay columns on `users`) and `0323` (FTS GIN index). For an
existing database instead: `go run ./cmd/migrate` — never edit migrations.

## 4. App server (130.210.79.134) — API + web + nginx

Start the db server first, then:

```sh
docker compose -f docker-compose.careerspark.yml --profile app up -d --build
curl -s http://127.0.0.1:8080/api/v1/jobs | head -c 200   # API answers
curl -s http://127.0.0.1:8090/ | head -c 200              # web answers
```

nginx (same-origin for the auth cookie) — `/etc/nginx/sites-available/careerspark`:

```nginx
# X-Real-IP / X-Forwarded-For are load-bearing, not cosmetic: the Go API keys
# its per-IP limiters (search 10/min, apply quota) on X-Real-IP (Fiber
# ProxyHeader), and the in-container nginx overwrites it with $remote_addr —
# so this hop must set it from its own $remote_addr, or every client shares
# the 127.0.0.1 bucket.
# Jobs-list cache: GET /api/v1/jobs only (exact match — job detail
# /api/v1/jobs/:slug is never cached), anonymous only: a request carrying the
# hire_token auth cookie bypasses and is never stored, so an authed/Pro
# variant can never be served to an anonymous visitor. TTL 5 min with
# stale-while-revalidate (background update + serve stale on error/updating).
# This cache lives in HOST nginx (a deploy step) — not in web/nginx.conf: the
# in-container nginx does not serve the public /api path (host nginx proxies
# /api/ straight to :8080), so a cache there would be dead config.
proxy_cache_path /var/cache/nginx/careerspark-jobs levels=1:2 keys_zone=jobs:10m inactive=10m max_size=100m;
server {
    listen 80;
    server_name 130.210.79.134;   # replace with the domain when one exists
    location /api/ {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    }
    location = /api/v1/jobs {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_cache jobs;
        proxy_cache_valid 200 5m;
        proxy_cache_bypass $cookie_hire_token;
        proxy_no_cache $cookie_hire_token;
        proxy_cache_use_stale error timeout updating http_500 http_502 http_503 http_504;
        proxy_cache_background_update on;
        proxy_cache_lock on;
        add_header X-Cache-Status $upstream_cache_status;
    }
    location / {
        proxy_pass http://127.0.0.1:8090;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    }
}
```

```sh
sudo nginx -t && sudo systemctl reload nginx

> 2026-12-01 deploy lesson: on this host the block that actually serves
> /api/ is the Certbot-managed port-443 block, not the plain port-80
> template above — the jobs-list cache goes in the 443 block. Create
> /var/cache/nginx (owned www-data) before `nginx -t`, or the test fails
> on the missing directory.
```

### Workers — ingest scheduler (live driver) + script (fallback only)

The live feed is driven by `cmd/ingest-scheduler` in managed mode, at the
upstream 2h cadence — NOT by the cron script. The two drivers are mutually
exclusive: install ONE. The scheduler ticks once a minute, claims what is due
within Cap=2 / HeavyCap=1 (code defaults in
`internal/platform/config/ingest_scheduler.go` — the only place they are set;
the five single-shard India boards are all in the light pool, so effectively
one crawl at a time, the second slot staying reserved for a heavy provider),
and launches the prebuilt `ingest` binary via `systemd-run`. Each claim moves
that provider's next due time to now + 2h, so the first sweep — all five due at
once, serialized by the 1-slot light pool — staggers them by minutes, and they
stay staggered. No 5-minute ingest, ever.

Install (app server, once):

1. Put the scheduler binary on the host. It is NOT in the app image's copy
   list (the Dockerfile owner still needs to add it there); until then build
   and copy it by hand:

   ```sh
   # On any machine with Go 1.27, from this repo:
   go build -o /usr/local/bin/ingest-scheduler ./cmd/ingest-scheduler
   # then copy it to the app server at /usr/local/bin/ingest-scheduler.
   # The ingest binary itself already lives at /usr/local/bin/ingest.
   mkdir -p /home/ubuntu/careerspark/logs
   ```

2. Hand the five India providers to the scheduler (`managed=true`, 2h
   cadence). Run on the db server with `psql` — no binary needed:

   ```sql
   INSERT INTO ingest_schedule (provider, shards, cadence_sec, timeout_sec, enabled, managed, notes)
   VALUES
     ('shine',     1, 7200, 3000, true, true, 'CareerSpark B5: managed by ingest-scheduler, upstream 2h cadence'),
     ('naukri',    1, 7200, 3000, true, true, 'CareerSpark B5: managed by ingest-scheduler, upstream 2h cadence'),
     ('iimjobs',   1, 7200, 3000, true, true, 'CareerSpark B5: managed by ingest-scheduler, upstream 2h cadence'),
     ('instahyre', 1, 7200, 3000, true, true, 'CareerSpark B5: managed by ingest-scheduler, upstream 2h cadence'),
     ('hirist',    1, 7200, 3000, true, true, 'CareerSpark B5: managed by ingest-scheduler, upstream 2h cadence')
   ON CONFLICT (provider) DO UPDATE SET managed = true;
   ```

   Existing rows keep their curated cadence/timeout — only `managed` flips.
   Alternative: `go run ./cmd/schedule-board --provider=<name> --manage --apply`
   per provider. Keka/darwinbox/ATS get NO row: no company inventory exists
   yet, and the user supplies it later. Boards must exist first (see Seeding
   below) or the tick reports `eligible=0`.

3. Root's crontab — the tick must run as root (`systemd-run --uid=ubuntu`
   needs privilege). It sources `.env` for the scheduler vars
   (`INGEST_SCHEDULER_APPLY=1` + the `/usr/local/bin/ingest`,
   `/home/ubuntu/careerspark`, `.env`, `ubuntu` launcher overrides — see
   `.env.careerspark.example`); `DATABASE_URL` is built from `POSTGRES_*`
   the same way the script builds it, with `pool_max_conns=5` for this
   worker process:

   ```sh
   sudo crontab -e
   #   * * * * * set -a; . /home/ubuntu/careerspark/.env; set +a; export DATABASE_URL="${DATABASE_URL:-postgres://${POSTGRES_USER:-hire}:${POSTGRES_PASSWORD}@10.0.0.250:5432/${POSTGRES_DB:-hire}?sslmode=disable&pool_max_conns=5}" REDIS_URL="${REDIS_URL:-redis://10.0.0.250:6379/0}"; /usr/local/bin/ingest-scheduler >> /home/ubuntu/careerspark/logs/ingest-scheduler.log 2>&1
   # Liveness check — each tick logs mode=apply ... launched=... heavy_cap=1 light_cap=1;
   # a tick that launches nothing while providers are due logs why (saturated/paused):
   tail -20 ~/careerspark/logs/ingest-scheduler.log
   ```

   WARNING: copy the tick line WITHOUT its leading `#` — the listing above
   shows it commented out because it is documentation, not a crontab entry.
   Installed with the `#` it does nothing. Verify with `sudo crontab -l`
   (the active line starts with `* * * * *`) and `tail` the log to confirm
   `mode=apply`. (2026-12-01 deploy: the first install kept the `#` and the
   scheduler stayed in shadow mode until it was caught.)

   Rollback: remove the tick line from root's crontab and install the fallback
   script lines below; optionally flip the rows back with
   `schedule-board --provider=<name> --unmanage --apply`.

Fallback / manual: `scripts/run-ingest-hourly.sh [provider]` runs one provider
(or all five in order) by hand under the same shared flock; its cron lines are
the 2h even-hour/odd-hour split in the script header — install them ONLY while
the scheduler is NOT driving. The hourly variant is CONDITIONAL on live
measurement: only if steady-state runs stay under ~10 min (per-provider wall
time + new jobs/run from `logs/ingest-hourly.log`) may the hourly slots be
used; until that measurement exists, stay at 2h.

```sh
# Repair lost Razorpay webhooks (re-derives pro_until_razorpay from Razorpay).
docker compose -f docker-compose.careerspark.yml run --rm app go run ./cmd/billing-sync
```

Do **NOT** schedule `cmd/search-drain`, `cmd/reindex`, `cmd/enrich`,
`cmd/embed` — there is no Meilisearch index and no LLM. Do not schedule
`cmd/mail-ingest` — email sending is off.

### Cloudflare in front (user-side step — NOT done, needs Sandesh)

Free plan, in the Cloudflare dashboard for the domain: proxy (orange-cloud)
the DNS records, cache static assets at the edge, and set an edge TTL of 60s
for anonymous HTML only — bypass cache when the `hire_token` auth cookie is
present (Cache Rule: cookie contains `hire_token` → Bypass cache). No code
change does this; it is a dashboard + DNS change only.

### Keep-alive (idle reclaim)

The scheduler itself is the keep-alive: five providers on a 2h cadence means
a real crawl lands roughly every ~24 minutes. Plus a daily 02:00 IST `pg_dump`
to Object Storage + `VACUUM ANALYZE` on the db server (operator step —
legitimate work only, no fake CPU burn).

### Seeding Indian boards

Boards live in the `boards` table, not in code. On a fresh DB, add only
India boards (naukri, hirist, iimjobs, shine, instahyre, keka, darwinbox,
plus Greenhouse/Lever/Workday/Ashby boards with region `IN`) via
`cmd/add-board` / `cmd/seed-from-inventory`. Ingest (scheduler or script) runs
only the five deployed India providers; `cmd/ingest <provider>` refuses anything else
when `CAREERSPARK_INDIA_ONLY=1` (the script exports it; scheduler-launched
crawls read it from `.env`). Do not add
keka/darwinbox or ATS boards until a company inventory exists to seed them.

## 5. Env vars (`.env`, example values only — never real secrets)

| Var | Required? | Example |
|---|---|---|
| `POSTGRES_USER` / `POSTGRES_DB` | yes | `hire` |
| `POSTGRES_PASSWORD` | yes | random 32+ chars |
| `JWT_SECRET` | yes | `openssl rand -hex 32` |
| `FRONTEND_ORIGIN` / `WEB_ORIGIN` | yes | `http://130.210.79.134` |
| `RAZORPAY_KEY_ID` | for payments | `rzp_test_...` |
| `RAZORPAY_KEY_SECRET` | for payments | (from dashboard) |
| `RAZORPAY_WEBHOOK_SECRET` | for payments | (from dashboard) |
| `RAZORPAY_PLAN_ID` | no | created on first checkout, then pin it |
| `OAUTH_GOOGLE_CLIENT_ID` / `OAUTH_GOOGLE_CLIENT_SECRET` | for sign-in | (from Google Console) |
| `S3_ENDPOINT` / `S3_BUCKET` / `S3_ACCESS_KEY` / `S3_SECRET_KEY` | no | Oracle Object Storage; empty = uploads not persisted |
| `LLM_BASE_URL` / `LLM_API_KEY` / `LLM_MODEL` | for CV tailor + match (Pro) | primary provider, OpenAI-compatible endpoint; e.g. Gemini `https://generativelanguage.googleapis.com/v1beta/openai/` + `gemini-flash-latest` |
| `LLM_FALLBACK_BASE_URL` / `LLM_FALLBACK_API_KEY` / `LLM_FALLBACK_MODEL` | for CV tailor + match (Pro) | second provider, tried once when the primary answers 429/5xx; e.g. Groq `https://api.groq.com/openai/v1` + `llama-3.3-70b-versatile` |
| `CAREERSPARK_INDIA_ONLY` | yes | `1` |
| `INGEST_SCHEDULER_APPLY` / `INGEST_SCHEDULER_BINARY` / `INGEST_SCHEDULER_WORKDIR` / `INGEST_SCHEDULER_ENV_FILE` / `INGEST_SCHEDULER_RUN_AS` | yes (scheduler) | see `.env.careerspark.example` § Ingest scheduler; Cap=2 / HeavyCap=1 are code defaults, not env |

Deliberately **unset**: `MEILI_*`, `SES_*`/`SMTP_*`, `STRIPE_*`,
`OAUTH_GITHUB_*` / `OAUTH_LINKEDIN_*` / `OAUTH_APPLE_*`. (`LLM_*` is set now —
CV tailor + match are Pro features and need both providers; the keys go into the
server `.env` at deploy time, never into the repo.)

## 6. What changes for the user

- List (`GET /jobs`) and search (`GET /jobs/search`) are public and
  India-only. **Job detail (`GET /jobs/:slug`) needs sign-in + active Pro**:
  anonymous or free users get `402` with a subscribe prompt.
- Subscribe flow: `GET /billing/razorpay/checkout` (signed in) → hosted
  Razorpay page → `subscription.activated` webhook sets
  `pro_until_razorpay` → Pro until the period end. Cancel in Razorpay;
  access runs to the paid period end, then lapses.
- Status: `GET /billing/razorpay/subscription`.

## 7. A1 migration (later)

When an A1 Flex (2 OCPU / 12 GB) instance opens in Mumbai, the same
compose file runs on it (single host: `--profile db --profile app`), with
`DATABASE_URL`/`REDIS_URL` pointed at localhost. Meilisearch/embeddings can
return then — until that point they stay off by design (1 GB RAM).
