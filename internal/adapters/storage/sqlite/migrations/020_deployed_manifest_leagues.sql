-- 020_deployed_manifest_leagues.sql (issue #313 / ML-08)
--
-- Records the number of stories of every league section of the last
-- deployed snapshot, as a JSON object {"nfl": 42, "cfl": 3}. The publish gate
-- compares a candidate's sections with it, so an unexpected empty league
-- cannot wipe a previously populated section of the site.
--
-- Forward-only, additive, Turso/libSQL-compatible (plain TEXT column with a
-- '' default, same convention as 011/012). Existing rows read as "no league
-- counts recorded" (every league is then in its initial state).

PRAGMA foreign_keys = ON;

ALTER TABLE deployed_manifests ADD COLUMN leagues TEXT NOT NULL DEFAULT '';
