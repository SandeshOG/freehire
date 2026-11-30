#!/bin/sh
# CareerSpark ingest runner — MANUAL / FALLBACK crawl driver, NOT the live driver.
#
# The live driver is cmd/ingest-scheduler in managed mode (DEPLOY.md §4): it ticks
# every minute from root's crontab, claims due providers at the upstream 2h cadence
# (DefaultCadence = 2h), and launches at most Cap=2 (1 light + 1 heavy) crawls, so
# the five single-shard India boards crawl one at a time. DO NOT install the cron
# lines below while the scheduler drives — the two would crawl the same providers
# twice (this script's flock does not cover the scheduler's systemd-run units).
#
# This script stays for two jobs: running one provider (or a full cycle) by hand,
# and as the fallback install if the scheduler is ever down. Its cron lines below
# are the Freehire-exact 2h default: even-hour/odd-hour split, minutes staggered so
# runs never overlap (the shared flock still makes a late run skip, never stack).
#
# Fallback install (app server, once) — ONLY while the scheduler is NOT driving:
#   crontab -e
#   0 */2 * * *    /home/ubuntu/careerspark/scripts/run-ingest-hourly.sh shine
#   12 */2 * * *   /home/ubuntu/careerspark/scripts/run-ingest-hourly.sh naukri
#   24 */2 * * *   /home/ubuntu/careerspark/scripts/run-ingest-hourly.sh iimjobs
#   0 1-23/2 * * * /home/ubuntu/careerspark/scripts/run-ingest-hourly.sh instahyre
#   12 1-23/2 * * * /home/ubuntu/careerspark/scripts/run-ingest-hourly.sh hirist
#   (adjust the path to your checkout; the script finds .env and its log
#   relative to itself, so nothing else needs editing.)
# No argument runs all five in order — manual full cycle only, not cron.
# Liveness check: tail -20 ~/careerspark/logs/ingest-hourly.log
#
# HOURLY variant — CONDITIONAL, not installed: run each provider hourly (the old
# 0/12/24/36/48 slots) ONLY if live measurement shows steady-state runs stay under
# ~10 min. Measure per provider from this log (timestamped "$provider start" /
# "$provider ok" lines give wall time; the ingest binary's own lines in the same
# file give new jobs/run). Until that measurement exists, stay at 2h.
# Never run a full ingest every 5 minutes.

# The five deployed providers, in crawl order. Only these — keka/darwinbox and
# the ATS boards have no company inventory yet, so they are not run.
PROVIDERS="shine naukri iimjobs instahyre hirist"

REPO_DIR=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
LOG_DIR="$REPO_DIR/logs"
LOG_FILE="$LOG_DIR/ingest-hourly.log"
LOCK_FILE="$LOG_DIR/ingest-hourly.lock"
ENV_FILE="$REPO_DIR/.env"

# ingest binary, installed on the host by the deploy step (not the app image:
# the image has no Go toolchain, so `go run ./cmd/ingest` cannot work there).
INGEST_BIN="${INGEST_BIN:-/usr/local/bin/ingest}"

mkdir -p "$LOG_DIR" || exit 1
exec >>"$LOG_FILE" 2>&1

log() { printf '%s %s\n' "$(date '+%Y-%m-%d %H:%M:%S %Z')" "$*"; }

# Optional single provider: ./run-ingest-hourly.sh naukri runs only naukri;
# no argument runs all five. Unknown provider / extra args refused, never run.
if [ $# -gt 1 ]; then log "ingest-hourly: usage: $0 [shine|naukri|iimjobs|instahyre|hirist]"; exit 2; fi
if [ $# -eq 1 ]; then
	case " $PROVIDERS " in
		*" $1 "*) PROVIDERS="$1" ;;
		*) log "ingest-hourly: unknown provider: $1 (one of: $PROVIDERS)"; exit 2 ;;
	esac
fi

# One shared lock for all providers: slots are 12 min apart, so a stuck run
# must make the next slot skip instead of piling a second crawl onto the 1 GB Micro (a per-provider lock would allow that).
exec 9>"$LOCK_FILE"
if ! flock -n 9; then
	log "ingest-hourly: previous run still running, skipping this slot"
	exit 0
fi

[ -f "$ENV_FILE" ] || { log "ingest-hourly: no $ENV_FILE — refusing to guess DB credentials"; exit 1; }
set -a
# shellcheck source=/dev/null
. "$ENV_FILE"
set +a

# The binary reads its config from the environment only — it loads no .env
# file itself — so export what it needs, mirroring docker-compose.careerspark.yml.
if [ -z "${DATABASE_URL:-}" ] && [ -z "${POSTGRES_PASSWORD:-}" ]; then
	log "ingest-hourly: set POSTGRES_PASSWORD (or DATABASE_URL) in $ENV_FILE"
	exit 1
fi
export DATABASE_URL="${DATABASE_URL:-postgres://${POSTGRES_USER:-hire}:${POSTGRES_PASSWORD}@10.0.0.250:5432/${POSTGRES_DB:-hire}?sslmode=disable}"
# Worker DSN: cap this process's pool at 5 (database.go defaults to 10; the API
# keeps 10). Appended here, not in compose, so only workers get the smaller pool.
case "$DATABASE_URL" in
	*pool_max_conns=*) ;;
	*\?*) DATABASE_URL="$DATABASE_URL&pool_max_conns=5" ;;
	*) DATABASE_URL="$DATABASE_URL?pool_max_conns=5" ;;
esac
export DATABASE_URL
export REDIS_URL="${REDIS_URL:-redis://10.0.0.250:6379/0}"
export CAREERSPARK_INDIA_ONLY=1
# Scheduler's own DefaultRunTimeout (3000s): the crawl stops at timeout minus
# the 600s sweep reserve and still sweeps, so one stuck provider cannot hold
# the cycle — or the lock — forever.
export INGEST_RUN_TIMEOUT_SECONDS="${INGEST_RUN_TIMEOUT_SECONDS:-3000}"

[ -x "$INGEST_BIN" ] || { log "ingest-hourly: ingest binary not executable: $INGEST_BIN"; exit 1; }

log "ingest-hourly: cycle start ($PROVIDERS)"
failed=0
for provider in $PROVIDERS; do
	log "ingest-hourly: $provider start"
	"$INGEST_BIN" "$provider"
	rc=$?
	if [ "$rc" -eq 0 ]; then
		log "ingest-hourly: $provider ok"
	else
		log "ingest-hourly: $provider FAILED (exit $rc) — continuing with the next provider"
		failed=$((failed + 1))
	fi
done

if [ "$failed" -eq 0 ]; then
	log "ingest-hourly: cycle done, all providers ok"
	exit 0
fi
log "ingest-hourly: cycle done, $failed provider(s) failed"
exit 1
