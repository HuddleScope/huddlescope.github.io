-- 017_story_rank_history.sql (issue #29 / HS-029): ranking history for the
-- rising/falling/stable trend indicators.
--
-- One row per (observation bucket, story) for the top-ranked stories of an
-- export only: rank and score, never titles, summaries or full pages.
-- observed_at is the bucket start (UTC, `YYYY-MM-DDTHH:MM:SSZ`); an export
-- rerun inside the same bucket replaces that bucket's rows (idempotent).
-- Bounded: every write prunes rows older than the trends retention window
-- (conf/scoring.yaml, default 7 days), so this table needs no archiving.
--
-- Forward-only, additive, Turso/libSQL-compatible (no CHECK constraints).

CREATE TABLE IF NOT EXISTS story_rank_history (
    observed_at TEXT NOT NULL,
    story_id    TEXT NOT NULL,
    rank        INTEGER NOT NULL,
    score       REAL NOT NULL,
    PRIMARY KEY (observed_at, story_id)
);
