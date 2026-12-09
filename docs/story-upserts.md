# Story upserts (issue #429 / DB-PERF-05)

`sqlite.Upsert` (sqlite file and Turso/libSQL) persists one story copy: the
feed entries ingest writes and the persisted groups grouping writes. Its
implementation is `internal/adapters/storage/sqlite/upsert.go`.

## Unit of work

One upsert is **one transaction over one identity unit**: the stories row(s)
the copy resolves to, the articles it carries, its `story_articles` links and
its league index rows (`story_competitions`, `article_competitions`). A
failure anywhere rolls the whole unit back. No partial row, article, link or
index entry survives, and a retry is idempotent. Ingest still runs under
the distributed lease (issue #160). Nothing here changes the lease or the
run-level fencing.

## Identity resolution

1. `SELECT … FROM stories WHERE story_key = ?` (unique index). A hit is the
   row.
2. On a miss, and only for a **non-blank** dedupe key:
   `SELECT … FROM stories WHERE dedupe_key = ? ORDER BY first_seen_at, story_id`
   (`idx_stories_dedupe_key`). Each statement reads all the columns the
   merge needs, so there is no separate existence probe.
3. No row: insert.

A query failure is returned as an error and never read as "not found", so a
failing lookup cannot fall through to an insert.

**Blank dedupe keys are not an identity.** Persisted groups store an empty
`dedupe_key`. The former `dedupe_key = ''` probe matched every stored group,
so a group with a new ID overwrote every group row instead of being inserted.
A blank or whitespace-only key now never matches, as in the memory
repository.

**Duplicate dedupe keys** are still allowed (no UNIQUE constraint was added;
see DB-PERF-02). When several rows share the incoming key, each one is merged
with the copy on its **own** stored state and updated by `story_id` only if
it changes. It keeps its own entities, byline, first-seen and identity
columns. The copy's articles and links go to the earliest-seen row (lowest
`story_id` on a tie), deterministically. Formerly the rows were overwritten
with the merge of whichever row the database returned first, and only that
row's league index was synchronised.

## Merge and no-op suppression

The merge rules are unchanged: entities are a union, or a replacement for an
attributed copy (#263, #343); images follow `MergeStoredImages` (#321); a copy
without a membership keeps the stored one (#307); a copy without a byline
keeps it (#340). `first_seen_at` and the payload's `firstSeenAt` are never
moved. `story_id`, `story_key` and `dedupe_key` are never rewritten.

The merged row is compared with the stored one before any write:

- **Columns.** `title`, `summary`, `canonical_url`, `published_at`,
  `headline`, `guid`, `display_title`, `url_key`, `membership_status` are
  written from the merged payload, so they always agree with `story_data`.
  The former story-key path left the first five at their first-seen values.
- **Payload.** `story_data` is compared without the values a run stamps on
  every write (the payload `updatedAt` and join-decision `at`), and with
  empty lists read as absent. A replayed group with fresh run stamps is
  therefore unchanged.
- Only when something differs is the row updated, **once, by `story_id`**,
  and only then does `updated_at` move.
- **Articles** are read by primary key and written only when a column would
  change (last writer wins, HS-064). `UpsertArticle` no longer issues
  `INSERT OR REPLACE` for an existing row. That statement deleted and
  re-inserted it, cascading to its links and league index. A conflicting
  `(source_id, guid)` row under another ID is still replaced, as before.
- **Links and league index** are read for the story and synchronised by set
  difference: only missing rows are inserted and only stale ones deleted.
  They are never cleared and re-inserted. A missing derived row is repaired
  even when the story is unchanged.

New rows store their entities in the merged (sorted) form, so the first
replay is already a no-op. Rows stored before this change in feed order, or
with drifted columns, are rewritten once on their next upsert.

`UpsertStatus` reports real mutations: `created` for an insert, `updated` when
anything in the unit was written (row, article, link or index repair), and
`unchanged` when nothing was written.

## Measurements

`TestUpsertWorkloads_StatementBudget` (`upsert_workload_test.go`) wraps the
driver, counts every statement and checks each distinct statement's query
plan. Run it with `go test ./internal/adapters/storage/sqlite -run
TestUpsertWorkloads -v` to print the table. The fixture is a populated catalogue
of 600 feed entries (5 sources, 3 leagues, entities, images, admission
records) plus 60 persisted groups of 3 articles. Each workload upserts 100
entries (60 groups, 180 articles). Provider-side rows read (Turso's billing
metric) cannot be observed locally. The test fails if any statement of the
upsert path plans a full scan of `stories`, `articles`, `story_articles` or a
league index table.

Column meanings: `dedupe` counts statements filtering on `dedupe_key` (the
four expensive families of the production dashboard: existence probe, data
read and two updates). `changed` counts rows changed by writes. `rowsout`
counts rows returned to the client. `txs` counts transactions. Latency is
for the local SQLite file on a laptop, so compare the two runs with each other,
not with Turso.

Before (main at 6998a28):

| workload                   | unit | stmts  | select | insert | update | delete | dedupe | changed | rowsout | txs   | latency  |
|----------------------------|------|--------|--------|--------|--------|--------|--------|---------|---------|-------|----------|
| fresh feed entries         |  100 |    480 |    200 |    180 |      0 |    100 |    100 |     180 |       0 |     0 |    126ms |
| unchanged feed replay      |  100 |    480 |    200 |     80 |    100 |    100 |      0 |     260 |     200 |     0 |    148ms |
| unchanged catalogue replay |  100 |    480 |    200 |     80 |    100 |    100 |      0 |     260 |     200 |     0 |    148ms |
| changed summary            |  100 |    480 |    200 |     80 |    100 |    100 |      0 |     260 |     200 |     0 |    149ms |
| changed summary replay     |  100 |    480 |    200 |     80 |    100 |    100 |      0 |     260 |     200 |     0 |    143ms |
| dedupe hit (republished)   |  100 |    680 |    300 |     80 |    200 |    100 |    400 |     360 |     200 |     0 |    199ms |
| dedupe hit replay          |  100 |    680 |    300 |     80 |    200 |    100 |    400 |     360 |     200 |     0 |    175ms |
| grouped replay ¹           |   60 |   1462 |    419 |    444 |    299 |    300 |    236 |    1187 |     480 |    60 |    359ms |
| article replay (grouping)  |  180 |    684 |    180 |    324 |      0 |    180 |      0 |     324 |     180 |     0 |    245ms |

After:

| workload                   | unit | stmts  | select | insert | update | delete | dedupe | changed | rowsout | txs   | latency  |
|----------------------------|------|--------|--------|--------|--------|--------|--------|---------|---------|-------|----------|
| fresh feed entries         |  100 |    380 |    200 |    180 |      0 |      0 |    100 |     180 |       0 |   100 |     99ms |
| unchanged feed replay      |  100 |    200 |    200 |      0 |      0 |      0 |      0 |       0 |     180 |   100 |     10ms |
| unchanged catalogue replay |  100 |    200 |    200 |      0 |      0 |      0 |      0 |       0 |     180 |   100 |     10ms |
| changed summary            |  100 |    300 |    200 |      0 |    100 |      0 |      0 |     100 |     180 |   100 |     65ms |
| changed summary replay     |  100 |    200 |    200 |      0 |      0 |      0 |      0 |       0 |     180 |   100 |     10ms |
| dedupe hit (republished)   |  100 |    400 |    300 |      0 |    100 |      0 |    100 |     100 |     180 |   100 |     80ms |
| dedupe hit replay          |  100 |    300 |    300 |      0 |      0 |      0 |    100 |       0 |     180 |   100 |     15ms |
| grouped replay             |   60 |    540 |    540 |      0 |      0 |      0 |      0 |       0 |     684 |    60 |     27ms |
| article replay (grouping)  |  180 |    360 |    360 |      0 |      0 |      0 |      0 |       0 |     324 |   180 |     15ms |

¹ Not comparable. Before the change the seeding itself hit the blank-key bug:
59 of the 60 groups were never inserted, because each overwrote the stored
group rows. The replay then went through the `dedupe_key = ''` path for
every group.

Per entry, an identical feed replay goes from 4.8 statements, 2.6 changed rows
and 2.8 writes to 2 point reads (the story and its league index) and no
writes. A changed entry is one `UPDATE … WHERE story_id = ?` plus those two
reads. The dedupe identity path goes from 4 `dedupe_key` statements (probe,
read, two multi-row updates) to one lookup, plus one update by primary key
when the content changed.

The extra transactions are the atomic unit. On Turso each costs a
`BEGIN`/`COMMIT` round trip, but these carry no rows read or written.
