-- 018_league_memberships.sql (issue #307 / ML-02): league-aware news records.
--
-- EXPAND phase of expand / backfill / validate / cutover (docs/league-storage.md).
-- Purely additive: no row is deleted, rewritten or duplicated, so every
-- existing article, story and story_articles link survives unchanged.
--
-- Identity stays global. A competition membership is an attribute of the one
-- existing row, never a copy of the row per league:
--
--   url_key            the fully canonical URL of a feed entry (stories with
--                      a dedupe_key, and articles). Rows from two feeds that
--                      carry the same URL share it, so the URL has a single
--                      membership (the merge of its rows'). Empty for
--                      grouped stories and until the backfill computes it.
--   membership_status  ''        not yet backfilled (rows stored before this
--                                 migration, or written without a membership)
--                      assigned  written with a membership by the engine
--                      legacy    backfilled with the legacy league from
--                                 trusted provenance (an admitted gate record)
--                      review    ambiguous: left without a membership and
--                                 flagged for reclassification
--   articles.competitions  the article's membership (JSON); a story keeps its
--                      membership in story_data.competitions (issue #306).
--
-- story_competitions / article_competitions are the league-scoped index:
-- one row per (record, league) with the league's role (primary | related).
-- They are DERIVED from the membership stored on the row itself, so the
-- retention packages and backups, which carry the rows, carry the
-- memberships; the index is rebuilt from the rows after an import. A league
-- filter uses EXISTS over the index, so a story concerning two leagues is
-- returned once, never once per league.
--
-- Reference catalogs (conf/leagues.yaml) are never copied into the database:
-- the index holds league IDs only.
--
-- Forward-only, Turso/libSQL-compatible (ALTER TABLE ADD COLUMN with a
-- constant default, no CHECK constraints). Runs once (schema_migrations).

PRAGMA foreign_keys = ON;

ALTER TABLE stories ADD COLUMN url_key TEXT NOT NULL DEFAULT '';
ALTER TABLE stories ADD COLUMN membership_status TEXT NOT NULL DEFAULT '';

ALTER TABLE articles ADD COLUMN url_key TEXT NOT NULL DEFAULT '';
ALTER TABLE articles ADD COLUMN competitions TEXT NOT NULL DEFAULT '';
ALTER TABLE articles ADD COLUMN membership_status TEXT NOT NULL DEFAULT '';

-- Archive mirrors keep the same columns so archiving moves memberships too.
ALTER TABLE stories_archive ADD COLUMN url_key TEXT;
ALTER TABLE stories_archive ADD COLUMN membership_status TEXT;
ALTER TABLE articles_archive ADD COLUMN url_key TEXT;
ALTER TABLE articles_archive ADD COLUMN competitions TEXT;
ALTER TABLE articles_archive ADD COLUMN membership_status TEXT;

CREATE INDEX IF NOT EXISTS idx_stories_url_key ON stories(url_key);
CREATE INDEX IF NOT EXISTS idx_stories_membership_status ON stories(membership_status);
CREATE INDEX IF NOT EXISTS idx_articles_url_key ON articles(url_key);
CREATE INDEX IF NOT EXISTS idx_articles_membership_status ON articles(membership_status);

CREATE TABLE IF NOT EXISTS story_competitions (
    story_id       TEXT NOT NULL REFERENCES stories(story_id) ON DELETE CASCADE,
    competition_id TEXT NOT NULL,
    role           TEXT NOT NULL DEFAULT 'related',
    PRIMARY KEY (story_id, competition_id)
);
CREATE INDEX IF NOT EXISTS idx_story_competitions_competition
    ON story_competitions(competition_id, story_id);

CREATE TABLE IF NOT EXISTS article_competitions (
    article_id     TEXT NOT NULL REFERENCES articles(article_id) ON DELETE CASCADE,
    competition_id TEXT NOT NULL,
    role           TEXT NOT NULL DEFAULT 'related',
    PRIMARY KEY (article_id, competition_id)
);
CREATE INDEX IF NOT EXISTS idx_article_competitions_competition
    ON article_competitions(competition_id, article_id);

-- Correction rules can be scoped to one league ('' = every league).
ALTER TABLE correction_rules ADD COLUMN competition TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_correction_rules_competition ON correction_rules(competition);

-- Per-league outcomes of an ingest run (JSON, '' when not recorded). The
-- run-level status and the freshness queries are unchanged.
ALTER TABLE ingest_runs ADD COLUMN league_outcomes TEXT NOT NULL DEFAULT '';
