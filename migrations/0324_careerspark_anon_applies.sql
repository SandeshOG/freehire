-- CareerSpark's free-apply quota: one row per apply click through
-- GET /apply/:slug, day-keyed (UTC) so nothing ever needs expiring.
--
-- Expansive migration: apply before the deploy that reads it.
--
-- No foreign keys: an append-only log must neither slow nor be cascaded by a
-- job or account delete (see 0315 job_outbound_clicks). The read side joins
-- on job_id; user rows are keyed by id alone.
--
-- Privacy, same contract as job_outbound_clicks: no raw IP is stored.
-- fingerprint_hash is HMAC(salt, ip + user agent) (tracerlink.VisitorHash,
-- falling back to SHA-256 of the same inputs when no salt is configured)
-- and ip_hash is SHA-256 of the IP.
CREATE TABLE IF NOT EXISTS public.careerspark_anon_applies (
    id               bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    day              date        NOT NULL,
    user_id          bigint      NULL,
    fingerprint_hash text        NOT NULL DEFAULT '',
    ip_hash          text        NOT NULL DEFAULT '',
    job_id           bigint      NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now()
);

-- The quota check reads one day only.
CREATE INDEX IF NOT EXISTS careerspark_anon_applies_day_idx
    ON public.careerspark_anon_applies USING btree (day);
