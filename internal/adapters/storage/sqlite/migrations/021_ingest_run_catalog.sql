-- 021_ingest_run_catalog.sql (issue #317 / ML-12): the competition catalog
-- an ingest run admitted entries with.
--
-- `huddlescope ingest status` reports which classifier decided a run, so a
-- coverage change can be traced to a ruleset or team-catalog change:
--
--   competition_ruleset  conf/competition_rules.yaml `version`
--   catalog_digest       digest of the compiled catalog (active
--                        competitions, vocabularies, team names)
--
-- Both are '' without a competition ruleset (legacy NFL-only gate) and in
-- every run recorded before this migration.
--
-- Forward-only, additive, Turso/libSQL-compatible (ALTER TABLE ADD COLUMN
-- with a constant default).

ALTER TABLE ingest_runs ADD COLUMN competition_ruleset TEXT NOT NULL DEFAULT '';
ALTER TABLE ingest_runs ADD COLUMN catalog_digest TEXT NOT NULL DEFAULT '';
