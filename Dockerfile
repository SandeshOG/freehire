# CareerSpark fork Dockerfile — multi-stage SOURCE build (D8).
#
# The old Dockerfile copied prebuilt x86-64 binaries from prebuilt/
# (gitignored, absent from clones) and downloaded a pinned x86_64 Typst
# tarball, so the image could not build in CI or run on the Oracle A1 ARM
# server at all. This file compiles every binary from Go source for the
# build platform's TARGETARCH and picks the matching Typst asset.
#
# Binaries (16, same set the old image shipped — see DEPLOY.md):
#   hire            <- ./cmd/server   (the HTTP API server, entrypoint)
#   migrate         <- ./cmd/migrate  (runs migrations/*.sql from /app)
#   ingest          <- ./cmd/ingest  (one-provider crawl; driven by ingest-scheduler)
#   ingest-scheduler<- ./cmd/ingest-scheduler (managed-mode live driver, 2h cadence)
#   enrich, reindex, tg-ingest, tg-extract, backfill-derive, liveness,
#   notify, import-collections, recount-companies, billing-sync,
#   seed-from-inventory, add-board  <- ./cmd/<same name>
#
# No SvelteKit-web steps: the V2 frontend is static HTML served by Caddy,
# and prebuilt-web/ is gitignored x86-only output that never exists in a
# clone. The API image must not require any web output.
#
# Typst (CV PDF rendering): both release assets were verified by download
# on 2026-12-04 — the SHA256 below is the real checksum of each tarball
# from https://github.com/typst/typst/releases/download/v0.15.0/ :
#   x86_64  typst-x86_64-unknown-linux-musl.tar.xz   59b207df01be2dab9f13e80f73d04d7ff8273ffd46b3dd1b9eef5c60f3eeabea
#   aarch64 typst-aarch64-unknown-linux-musl.tar.xz  cdf50ffc7b8ba759ed02200632eda3d78eb8b99aacb6611f4f75684990647620
# If a future Typst version has no aarch64 musl asset, the arm64 image
# must ship WITHOUT Typst (drop the COPY + TYPST_BIN) and the CV PDF
# endpoint returns 501 there — never guess a SHA or ship the wrong arch.

# --- build stage ---
FROM golang:1.27-alpine AS build
WORKDIR /src

# Low-memory build: keep one package at a time, one CPU, so the build does
# not OOM-thrash on small CI runners.
ENV GOFLAGS=-p=1
ENV GOMAXPROCS=1

ARG TARGETARCH

# Cache dependencies in a separate layer.
COPY go.mod go.sum* ./
RUN go mod download

COPY . .

# Compile every binary from source for the target arch. `hire` is the
# server (./cmd/server); every other binary is named after its ./cmd dir.
RUN mkdir -p /out \
 && CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build -trimpath -ldflags='-s -w' -o /out/hire ./cmd/server \
 && for bin in ingest enrich reindex tg-ingest tg-extract backfill-derive liveness notify import-collections recount-companies migrate ingest-scheduler billing-sync seed-from-inventory add-board; do \
      CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build -trimpath -ldflags='-s -w' -o /out/$bin ./cmd/$bin || exit 1; \
    done \
 && ls -la /out/ \
 && file /out/hire || true

# --- typst stage: fetch the pinned, statically-linked typst binary used to render CV
# PDFs (internal/cv). The musl build is fully static; Libertinus Serif is embedded
# in the binary, so no fonts are bundled separately. Asset + SHA selected by
# TARGETARCH (both verified by download — see header comment). ---
FROM alpine:3.24 AS typst
ARG TARGETARCH
ARG TYPST_VERSION=0.15.0
ARG TYPST_SHA256_X86_64=59b207df01be2dab9f13e80f73d04d7ff8273ffd46b3dd1b9eef5c60f3eeabea
ARG TYPST_SHA256_AARCH64=cdf50ffc7b8ba759ed02200632eda3d78eb8b99aacb6611f4f75684990647620
# hadolint ignore=DL3018
RUN apk add --no-cache curl xz \
 && case "${TARGETARCH}" in \
      arm64)  TYPST_ARCH=aarch64;  TYPST_SHA256="${TYPST_SHA256_AARCH64}" ;; \
      amd64)  TYPST_ARCH=x86_64;   TYPST_SHA256="${TYPST_SHA256_X86_64}" ;; \
      *) echo "unsupported TARGETARCH: ${TARGETARCH}" >&2; exit 1 ;; \
    esac \
 && curl -fsSL "https://github.com/typst/typst/releases/download/v${TYPST_VERSION}/typst-${TYPST_ARCH}-unknown-linux-musl.tar.xz" -o /tmp/typst.tar.xz \
 && printf '%s  /tmp/typst.tar.xz\n' "${TYPST_SHA256}" > /tmp/typst.sha256 \
 && sha256sum -c /tmp/typst.sha256 \
 && tar -xJf /tmp/typst.tar.xz -C /tmp \
 && install -m 0755 /tmp/typst-${TYPST_ARCH}-unknown-linux-musl/typst /usr/local/bin/typst \
 && /usr/local/bin/typst --version

# --- runtime stage ---
# debian-slim (not distroless/static) because résumé text extraction shells out to
# poppler's `pdftotext`, which has no static build to bundle the way typst does. The Go
# binaries stay CGO_ENABLED=0 static, so they run here unchanged. ca-certificates backs
# outbound TLS (LLM/S3/Meili/OAuth); a non-root user (uid 65532, matching the previous
# distroless nonroot) keeps volume ownership stable.
FROM debian:trixie-slim
WORKDIR /app
# Keep the Go runtime single-CPU here too: GOMAXPROCS set in the build stage
# does not carry into the runtime stage.
ENV GOMAXPROCS=1
# hadolint ignore=DL3008
RUN apt-get update \
 && apt-get install -y --no-install-recommends poppler-utils ca-certificates \
 && rm -rf /var/lib/apt/lists/* \
 && groupadd --system --gid 65532 nonroot \
 && useradd --system --uid 65532 --gid nonroot --home-dir /app nonroot \
 && pdftotext -v
COPY --from=build /out/hire /out/ingest /out/enrich /out/reindex /out/tg-ingest /out/tg-extract /out/backfill-derive /out/liveness /out/notify /out/import-collections /out/recount-companies /out/migrate /out/ingest-scheduler /out/billing-sync /out/seed-from-inventory /out/add-board /app/
# The migration runner reads its *.sql files from the image (WORKDIR /app, default
# -dir migrations), so /app/migrate works the same as `go run ./cmd/migrate` on the host.
COPY --from=build /src/migrations /app/migrations
# CV PDF rendering: the typst binary + the env that points the server at it. Absent this
# the CV builder still works and the PDF endpoint returns 501 (config resolves via LookPath).
COPY --from=typst /usr/local/bin/typst /app/typst
ENV TYPST_BIN=/app/typst
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/app/hire"]
