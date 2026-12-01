-- 013_source_health.sql (issue #27 / HS-027): feed quality scoring.
--
-- One row per source with its cross-run quality state (domain.SourceHealthState):
-- last attempt/success/new-items timestamps, consecutive failures and 304s,
-- the recent outcome window used for the failure rate (one char per attempt:
-- o = ok, n = not modified, f = failed), malformed entry counts, the last
-- HTTP status and sanitized error, and the configured backoff deadline.
--
-- last_run_id is the idempotency key: a run's outcome is folded in once.
-- Bounded size (one row per configured source), so no retention is needed.
-- Forward-only, additive, Turso/libSQL-compatible (no CHECK constraints).

CREATE TABLE IF NOT EXISTS source_health (
    source_id TEXT PRIMARY KEY,
    last_run_id TEXT NOT NULL DEFAULT '',
    last_attempt_at TEXT NOT NULL DEFAULT '',
    last_success_at TEXT NOT NULL DEFAULT '',
    last_new_items_at TEXT NOT NULL DEFAULT '',
    consecutive_failures INTEGER NOT NULL DEFAULT 0,
    consecutive_not_modified INTEGER NOT NULL DEFAULT 0,
    recent_outcomes TEXT NOT NULL DEFAULT '',
    malformed_last INTEGER NOT NULL DEFAULT 0,
    malformed_total INTEGER NOT NULL DEFAULT 0,
    last_http_status INTEGER NOT NULL DEFAULT 0,
    last_error TEXT NOT NULL DEFAULT '',
    backoff_until TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT ''
);
