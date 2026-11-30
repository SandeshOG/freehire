-- CareerSpark free-apply quota (GET /apply/:slug): spend one of today's 3
-- applies for this caller, atomically. The INSERT ... SELECT inserts only
-- while fewer than 3 rows exist today for any of the caller's keys (account,
-- device fingerprint, IP), so two simultaneous clicks cannot overspend the
-- allowance. No row inserted means the allowance is spent: the caller reads
-- pgx.ErrNoRows.

-- name: ConsumeAnonApplyQuota :one
INSERT INTO careerspark_anon_applies (day, user_id, fingerprint_hash, ip_hash, job_id)
SELECT sqlc.arg(day), sqlc.narg(user_id), sqlc.arg(fingerprint_hash), sqlc.arg(ip_hash), sqlc.arg(job_id)
WHERE (SELECT count(*)
       FROM careerspark_anon_applies
       WHERE day = sqlc.arg(day)
         AND ((sqlc.narg(user_id) IS NOT NULL AND user_id = sqlc.narg(user_id))
              OR fingerprint_hash = sqlc.arg(fingerprint_hash)
              OR ip_hash = sqlc.arg(ip_hash))) < 3
RETURNING id;

-- name: CountAnonAppliesToday :one
-- CareerSpark free-apply quota read (GET /api/v1/applies-left): how many of
-- today's 3 applies this caller has already spent. Same caller keys as
-- ConsumeAnonApplyQuota, so the read and the spend can never disagree about
-- who the caller is; a pure count, it spends nothing.
SELECT count(*)
FROM careerspark_anon_applies
WHERE day = sqlc.arg(day)
  AND ((sqlc.narg(user_id) IS NOT NULL AND user_id = sqlc.narg(user_id))
       OR fingerprint_hash = sqlc.arg(fingerprint_hash)
       OR ip_hash = sqlc.arg(ip_hash));
