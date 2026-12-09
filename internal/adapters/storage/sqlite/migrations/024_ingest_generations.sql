-- 024_ingest_generations.sql (issue #453 / SNAP-04): the atomic generation
-- commit. One generation's changed stories, its generation record and its
-- pending-snapshot marker commit in ONE transaction, fenced by the ingest
-- lease and checked against the committed revision.
--
-- Design notes:
--   * ingest_generations is append-only history: every committed generation
--     carries its base revision (the working-set state it was built from),
--     its fixed as-of, the writer identity (lease holder + fencing token)
--     and bounded, secret-free operational metadata. Status transitions
--     (superseded/delivered) update the row in place; the row is never
--     deleted.
--   * snapshot_outbox is the delivery marker: exactly the pending generation
--     is reconstructible from its exact revision; a superseded generation is
--     explicitly marked, never relabeled or delivered as newer data.
--   * The lease check inside the commit transaction reads ingest_lease
--     (migration 009): a deposed or expired holder cannot advance the
--     committed generation.

CREATE TABLE IF NOT EXISTS ingest_generations (
    generation_id TEXT PRIMARY KEY,
    base_revision TEXT NOT NULL,
    as_of TEXT NOT NULL,
    holder_id TEXT NOT NULL DEFAULT '',
    fencing_token INTEGER NOT NULL DEFAULT 0,
    status TEXT NOT NULL DEFAULT 'committed'
        CHECK (status IN ('committed', 'superseded', 'delivered')),
    stories_created INTEGER NOT NULL DEFAULT 0,
    stories_updated INTEGER NOT NULL DEFAULT 0,
    stories_skipped INTEGER NOT NULL DEFAULT 0,
    metadata TEXT NOT NULL DEFAULT '',
    committed_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_ingest_generations_committed
    ON ingest_generations (status, committed_at);

CREATE TABLE IF NOT EXISTS snapshot_outbox (
    generation_id TEXT PRIMARY KEY REFERENCES ingest_generations(generation_id),
    revision TEXT NOT NULL,
    as_of TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'delivered', 'superseded')),
    superseded_by TEXT NOT NULL DEFAULT '',
    attempts INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_snapshot_outbox_pending
    ON snapshot_outbox (status, updated_at);