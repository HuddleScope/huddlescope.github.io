-- 016_admission_quarantine.sql (issue #337 / GATE-04): admission quarantine.
--
-- A stored story that the current NFL admission gate no longer admits is
-- quarantined by `huddlescope relevance reclassify --apply`: one row here,
-- keyed by the story identity (stories.story_key) and carrying its canonical
-- URL, hides it from every public projection (repository List/Count, hence
-- clustering, ranking, team/person/tag pages, story pages and the export).
-- The story rows themselves are never deleted.
--
-- The quarantine lives in its own table on purpose: retention imports and
-- legacy replays only ever INSERT OR REPLACE into stories/articles/
-- story_articles, and ingest only upserts stories, so none of them can lift
-- a quarantine. The URL match also hides a re-ingested copy of the same
-- article under a new story_key. Only an explicit
-- `relevance reclassify rollback --backup FILE` removes rows (by run).
--
-- reasons/evidence are JSON arrays of the classifier's reason codes and
-- matched evidence under ruleset_version; no article body is stored.
--
-- Forward-only, additive, Turso/libSQL-compatible.

CREATE TABLE IF NOT EXISTS admission_quarantine (
    story_key       TEXT PRIMARY KEY,
    url             TEXT NOT NULL DEFAULT '',
    source_id       TEXT NOT NULL DEFAULT '',
    decision        TEXT NOT NULL,
    policy          TEXT NOT NULL,
    ruleset_version TEXT NOT NULL,
    reasons         TEXT NOT NULL DEFAULT '[]',
    evidence        TEXT NOT NULL DEFAULT '[]',
    run_id          TEXT NOT NULL,
    quarantined_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))
);

CREATE INDEX IF NOT EXISTS idx_admission_quarantine_url ON admission_quarantine(url);
CREATE INDEX IF NOT EXISTS idx_admission_quarantine_run ON admission_quarantine(run_id);
