-- 014_source_health_nfl_gate.sql (issue #178 / FEEDS-11): NFL relevance gate
-- counters in the per-source quality state.
--
-- The latest successful fetch of a gated (mixed-sport) source records how
-- many entries the NFL relevance gate classified, admitted, rejected and
-- withheld as ambiguous, and the ruleset version that decided
-- (domain.SourceHealthState.LastGate). The export step re-projects
-- feeds.json from this table, so filtered-out content stays distinguishable
-- from feed failures (HTTP, parse, stale data) on the public dashboard.
-- Ungated sources keep the zero defaults.
--
-- Forward-only, additive, Turso/libSQL-compatible (plain columns with
-- defaults, no CHECK). Existing rows read as "no gate counters".

ALTER TABLE source_health ADD COLUMN gate_ruleset_version TEXT NOT NULL DEFAULT '';
ALTER TABLE source_health ADD COLUMN gate_classified INTEGER NOT NULL DEFAULT 0;
ALTER TABLE source_health ADD COLUMN gate_accepted INTEGER NOT NULL DEFAULT 0;
ALTER TABLE source_health ADD COLUMN gate_rejected INTEGER NOT NULL DEFAULT 0;
ALTER TABLE source_health ADD COLUMN gate_ambiguous INTEGER NOT NULL DEFAULT 0;
