-- 015_source_health_reason.sql (issue #329 / RSS-ACCESS-04): reason code of
-- the latest feed failure in the per-source quality state.
--
-- domain.SourceHealthState.LastReason keeps a quiet feed, a rate limit
-- (rate_limited), an invalid URL (invalid_url) and an explicit access denial
-- (forbidden, auth_required, payment_required, bot_challenge) apart in
-- `ingest sources` and feeds.json. A Retry-After cooldown reuses the existing
-- backoff_until column, so it persists across runs.
--
-- Forward-only, additive, Turso/libSQL-compatible. Existing rows read as
-- "no reason recorded".

ALTER TABLE source_health ADD COLUMN last_reason TEXT NOT NULL DEFAULT '';
