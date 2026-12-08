-- 022_source_health_logo.sql (issue #407 / UX-06): current publisher logo
-- metadata in the per-source quality state.
--
-- One bounded reference per source (domain.SourceHealthState.Logo), taken
-- from the feed's own RSS <channel><image> or Atom <logo>/<icon> and only for
-- sources whose `logo:` policy is allowed:
--
--   logo_url          absolute https URL ('' = no logo)
--   logo_provenance   atom_logo | rss_channel_image | atom_icon
--   logo_width        declared width in pixels, 0 when unknown
--   logo_height       declared height in pixels, 0 when unknown
--   logo_observed_at  when a complete feed refresh last reported it
--
-- No history and no image bytes: a complete refresh replaces the row's
-- values, a 304/failure/skip keeps them, and revoked or retired sources are
-- cleared on the next save. The table stays one row per source.
--
-- Forward-only, additive, Turso/libSQL-compatible (ALTER TABLE ADD COLUMN
-- with constant defaults). Existing rows read as "no logo".

ALTER TABLE source_health ADD COLUMN logo_url TEXT NOT NULL DEFAULT '';
ALTER TABLE source_health ADD COLUMN logo_provenance TEXT NOT NULL DEFAULT '';
ALTER TABLE source_health ADD COLUMN logo_width INTEGER NOT NULL DEFAULT 0;
ALTER TABLE source_health ADD COLUMN logo_height INTEGER NOT NULL DEFAULT 0;
ALTER TABLE source_health ADD COLUMN logo_observed_at TEXT NOT NULL DEFAULT '';
