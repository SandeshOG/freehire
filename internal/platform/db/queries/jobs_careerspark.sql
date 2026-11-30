-- CareerSpark (India-only fork) reads. These mirror the global reads in
-- jobs.sql with one extra predicate: a posting counts as Indian when it
-- names India in its countries, or its source is one of the India providers
-- (see internal/ingest/sources.IndiaProviders). The ATS boards are crawled
-- India-filtered, so their postings are Indian even when the dictionary did
-- not resolve a country.

-- name: ListJobsIndia :many
-- Newest-added first, like ListJobs, but India only. Free callers see only
-- postings at least 15 days old (free_only); Pro callers see live jobs.
-- COALESCE follows the catalogue's posting-time rule: a posting with no
-- posted_at counts from when ingest first wrote it.
SELECT *
FROM jobs_read
WHERE closed_at IS NULL AND duplicate_of IS NULL AND NOT is_private
  AND (countries @> ARRAY['IN'] OR source = ANY(sqlc.arg(india_sources)::text[]))
  AND (NOT sqlc.arg(free_only)::boolean OR COALESCE(posted_at, created_at) <= now() - interval '15 days')
ORDER BY created_at DESC, id DESC
LIMIT $1 OFFSET $2;

-- name: CountOpenJobsIndia :one
-- The list's meta.total under the India predicate: the estimator snapshot in
-- ListJobs counts the whole catalogue, so it cannot serve this page.
-- Same free-age window as ListJobsIndia, so the total matches the page.
SELECT count(*)
FROM jobs_read
WHERE closed_at IS NULL AND duplicate_of IS NULL AND NOT is_private
  AND (countries @> ARRAY['IN'] OR source = ANY(sqlc.arg(india_sources)::text[]))
  AND (NOT sqlc.arg(free_only)::boolean OR COALESCE(posted_at, created_at) <= now() - interval '15 days');
