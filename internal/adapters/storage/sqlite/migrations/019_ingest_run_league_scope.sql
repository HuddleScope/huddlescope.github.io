-- 019_ingest_run_league_scope.sql (issue #310 / ML-05): league scope of an
-- ingest run.
--
-- `huddlescope ingest run --league X` polls only the sources of the selected
-- leagues. Such a selective run must never read as a refresh of every
-- league, so its scope is recorded and the freshness queries (last success,
-- backup should-run decisions, `ingest status`) only consider full runs:
--
--   league_scope  ''          a full run over every active league (and every
--                             run recorded before this migration)
--                 'nfl,cfl'   a selective run over these leagues
--
-- Forward-only, additive, Turso/libSQL-compatible (ALTER TABLE ADD COLUMN
-- with a constant default). Existing rows read as full runs, which is what
-- they were.

ALTER TABLE ingest_runs ADD COLUMN league_scope TEXT NOT NULL DEFAULT '';
