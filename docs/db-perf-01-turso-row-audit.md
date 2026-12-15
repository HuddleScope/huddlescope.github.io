# DB-PERF-01 — Turso row-consumption audit and measured pre/post-index baseline (issue #425)

This audit establishes the measured baseline for Turso row consumption on the
`nfl-news` database. It verifies the two emergency indexes landed by DB-PERF-02
(migration [`023_story_dedupe_indexes.sql`](../internal/adapters/storage/sqlite/migrations/023_story_dedupe_indexes.sql)),
attributes the remaining top query families to their call sites with measured
query plans, quantifies the remaining quota, and delivers the prioritized
remediation list that migration 023 explicitly deferred here.

**This audit changes no schema and no query.** Every production statement was
read-only (`PRAGMA`, `sqlite_master`, bounded `COUNT(*)`, `EXPLAIN QUERY PLAN`,
`turso db inspect`); all query-plan experiments ran against a local fixture.
No destructive statement, credential or article payload appears in this
document. The only artifact committed is this report.

## Summary

- The 2026-12-08 quota incident was driven by the **dedupe statement family**,
  which read **127,252,269 rows** in the supplied snapshot. Migration 023 added
  `idx_stories_dedupe_key` and `idx_stories_published_story_id`; both are
  present in production today (`ORIGIN=c`, definitions matching the migration).
- Post-index, the dedupe existence lookup reads **~5K rows** in the current
  inspect interval instead of tens of millions. The dominant cost is gone.
- The current top consumer is the **content-window story-list query** reached
  through `publishableStories → LoadWorkingSetDB → loadStories →
  queryScopedStoryRows`. It is **index-backed** (`SEARCH …
  idx_stories_published_story_id`), not a scan; its cost is inherent to the
  window size and is paid once per export.
- The one remaining **full scan** among the top consumers is
  `IngestRunRepository.LastSuccess` (`SCAN ingest_runs` + temp B-tree). This is
  the exact candidate migration 023 deferred. A candidate index flips it to a
  `SEARCH` (measured on the fixture). It is the top remediation.
- The runner dispatch is **ingest-only vs export-only**: the ingest job
  (`RunIngestOnly`) never reads the story catalogue, and each export
  (`RunSnapshot`) makes **exactly one** content-window read. The dashboard's
  "110 list calls" are independent export invocations, not repeated calls
  inside one job, and not all six `publishableStories` entry points run per job.
- Quota: the supplied 2026-12-08 figure was **393.93M / 500M rows read
  (106.07M remaining)**, reset **January 1, 2027** (operator-reported). The
  current database inspect reports **401.82M rows read**, but the two are not
  established as the same scope or interval, so **no precise post-index delta
  is claimed** here. See [Quota](#quota-and-daily-budget).

## Supplied evidence (2026-12-08 incident snapshot)

Reproduced verbatim from issue #425. These are **organization** figures, not a
proven per-database breakdown, and the inspect interval was **not supplied**.

| Metric (org) | Value | Cap |
| --- | ---: | ---: |
| Rows read | 393.93M (78.786%) | 500M |
| Rows remaining | 106.07M | – |
| Rows written | 395.19K | 10M |
| Syncs | 35.66 MB | 3 GB |
| Storage | 52.89 MB | 5 GB |
| Reset | January 1, 2027 (operator-reported; billing boundary unverified) | – |

`turso db inspect nfl-news --queries` at the time (interval not supplied):

| Statement | Rows read |
| --- | ---: |
| Dedupe existence check | 49,425,957 |
| Dedupe data `SELECT` | 25,942,104 |
| Dedupe `UPDATE` #1 | 25,942,104 |
| Dedupe `UPDATE` #2 | 25,942,104 |
| **Dedupe family total** | **127,252,269** |
| Visible story list | 5,780,472 |

Dashboard "Top Queries (Today UTC)" at the time:

| Query | Rows read | Calls |
| --- | ---: | ---: |
| Dedupe existence | 20.08M | ~1,640 |
| Dedupe data SELECT / UPDATE ×2 | 9.76M each | 718 each |
| Visible story list | 2.99M | 110 (4.8 min total) |
| Rank history | 230.45K | 96 |
| Latest successful full ingest | 34.44K | 78 |
| Latest ingest | 21.33K | 48 |
| Competition delete | 15.77K | ~6,130 |
| Migration versions | 6.49K | 304 |

Data shape at the time: 14,124 story rows; 5,532 `>= now-7d`; 10,394
`>= now-14d`; 13,787 `>= now-30d`; candidates outside 14d = 3,730 (26.4%).

## Measurement method and safety

**Production (read-only, bounded):**

- `turso db list`, `turso db shell nfl-news "<read-only SQL>"` for `PRAGMA
  index_list`, `sqlite_master` definitions and bounded `COUNT(*)`.
- `turso db inspect nfl-news` and `--queries` for per-statement row-read stats.
- Every shell statement is a `PRAGMA`/`EXPLAIN`/`SELECT`; nothing writes.
- Each invocation was wrapped in a `timeout` so no diagnostic can hang.

**Local fixture (query-plan experiments):**

- All 24 migrations applied in `sort -V` order with `/usr/bin/sqlite3`
  (3.54.0), then seeded with a recursive CTE to **23,000 stories** (matching
  current production cardinality of 23,149), **800 `ingest_runs`** and
  **42,000 `story_rank_history`** rows, then `ANALYZE`.
- `EXPLAIN QUERY PLAN` run against the fixture, both with and without the two
  emergency indexes, to produce the measured pre/post baseline below. The
  fixture is a temporary artifact and is not committed.

## Schema verification (production, current)

`PRAGMA index_list('stories')` and `sqlite_master` confirm both DB-PERF-02
indexes exist and match migration 023:

| Index | Definition | Origin |
| --- | --- | --- |
| `idx_stories_dedupe_key` | `CREATE INDEX … ON stories(dedupe_key)` | `c` (created) |
| `idx_stories_published_story_id` | `CREATE INDEX … ON stories(published_at DESC, story_id ASC)` | `c` (created) |
| `idx_stories_membership_status` | `CREATE INDEX … ON stories(membership_status)` | pre-existing |
| `idx_stories_status_firstseen` | `CREATE INDEX … ON stories(status, first_seen_at DESC)` | pre-existing |
| `idx_stories_url_key` | `CREATE INDEX … ON stories(url_key)` | pre-existing |
| `sqlite_autoindex_stories_1` / `_2` | primary key / `story_key` UNIQUE | auto |

`admission_quarantine` carries `idx_admission_quarantine_url` and
`idx_admission_quarantine_run`; `story_rank_history` has only its composite
primary key `(observed_at, story_id)`; `ingest_runs` has only
`idx_ingest_runs_finished(finished_at DESC, status)`.

## Current production state (measured 2026-12-15)

| Metric | 2026-12-08 | 2026-12-15 (measured) |
| --- | ---: | ---: |
| `stories` rows | 14,124 | 23,149 |
| `admission_quarantine` rows | – | 0 |
| `articles` rows | – | 0 |
| Storage | 52.89 MB | 96 MB |
| Rows read (database inspect) | 393.93M (org) | 401,821,741 |
| Rows written | 395.19K | 564,734 |
| Syncs | 35.66 MB | 36 MB |

The database has grown (storage 52.89 → 96 MB; stories 14,124 → 23,149), so
absolute row-read volume will keep rising with data volume even though every
top query is now index-backed.

## Query plans: measured pre/post-index baseline

`EXPLAIN QUERY PLAN` on the local fixture (23,000 stories). "Pre-index" drops
the two DB-PERF-02 indexes to reproduce the incident-era plans.

| Query family | Pre-index plan | Post-index plan |
| --- | --- | --- |
| Content-window story list | `SCAN stories` + `USE TEMP B-TREE FOR ORDER BY` | `SEARCH stories USING INDEX idx_stories_published_story_id (published_at>? AND published_at<?)` + `MULTI-INDEX OR` on the quarantine probe |
| Dedupe `story_key` existence | `SCAN stories` + temp B-tree | `SEARCH stories USING INDEX sqlite_autoindex_stories_2 (story_key=?)` |
| Dedupe `dedupe_key` lookup | `SCAN stories` + temp B-tree | `SEARCH stories USING INDEX idx_stories_dedupe_key (dedupe_key=?)` + small temp B-tree for the `ORDER BY` |
| `ingest_runs` last success | `SCAN ingest_runs` + temp B-tree | `SCAN ingest_runs` + temp B-tree (**unchanged — no index serves it**) |
| Rank-history buckets | covering-index range scan | covering-index range scan (**unchanged — volume-driven**) |

The first three rows are the measured confirmation of the issue's before/after:
the dedupe and list statements moved from full scans to index searches. The
last two rows are the scans that remain.

## Top query families and call-site attribution

Current `turso db inspect nfl-news --queries` (interval not supplied; row reads
for the inspection window). Call paths were traced in the repository.

| # | Query (abridged) | Rows read | Call path | Plan |
| --- | --- | ---: | --- | --- |
| 1 | Content-window story list (`scopedStorySelect` + `NOT EXISTS` + window) | 636,729 | `publishableStories` → `LoadWorkingSetDB.loadStories` → `queryScopedStoryRows` ([membership.go](../internal/adapters/storage/sqlite/membership.go)) | `SEARCH idx_stories_published_story_id` |
| 2 | `SELECT DISTINCT observed_at FROM story_rank_history …` | 375,410 | `LoadWorkingSetDB` → `LoadRankObservationsFor` ([rank_history.go:129](../internal/adapters/storage/sqlite/rank_history.go)) | covering-index range scan |
| 3 | `ingest_runs` last success (`status IN ('ok','partial') … league_scope='' ORDER BY finished_at DESC, started_at DESC LIMIT 1`) | 49,319 | `IngestRunRepository.LastSuccess` ([ingest_runs.go:201](../internal/adapters/storage/sqlite/ingest_runs.go)) | **`SCAN ingest_runs` + temp B-tree** |
| 4 | `SELECT competition_id, role FROM story_competitions WHERE story_id = ?` | 16,902 | story/competition membership lookup during upsert and working-set load | index probe |
| 5 | Dedupe `story_key` existence (`storedStorySelect`) | 4,990 | `Upsert` → `lookupStories` ([upsert.go](../internal/adapters/storage/sqlite/upsert.go)) | `SEARCH sqlite_autoindex_stories_2` |
| 6 | `INSERT INTO stories …` | 2,195 read / 17,560 written | `Upsert` → `insertStoryTx` | write |

Billed row reads are **not** conflated with storage usage, SQL result size or
statement counts: every figure above is the provider's per-statement *rows
read* counter. The inspect does not report per-statement call counts, so
execution counts below come from the supplied 2026-12-08 dashboard, not from
the current interval.

## Runner dispatch: where the list reads come from

The dashboard recorded **110** visible-story-list calls in "Today UTC". The
ticket asks whether those are independent jobs or repeated calls inside one
job. Tracing the runner answers it:

- **Ingest is ingestion-only.** The scheduled ingest calls
  `app.RunIngestOnly` ([runner.go:634](../internal/runner/runner.go)). The code
  comment for issue #428 is explicit: ingest "never reads the story catalogue,
  clusters, ranks or applies correction rules." It issues dedupe/upsert
  statements only — **no story-list read**.
- **The export makes exactly one content-window read.** The scheduled export
  calls `app.RunSnapshot` ([runner.go:1419](../internal/runner/runner.go)) →
  `runSnapshot` → `buildSnapshot` → `publishableStories`
  ([snapshot.go:270](../internal/application/snapshot.go)). Because the Turso
  repository implements `domain.WorkingSetLoader`, `publishableStories` takes
  the `LoadWorkingSet` path ([relevancegate.go:168](../internal/application/relevancegate.go)),
  which performs **one** bounded read transaction
  ([`LoadWorkingSetDB`](../internal/adapters/storage/sqlite/workingset.go))
  whose dominant statement is the content-window story list.
- `publishableStories` has six call sites (`runGrouping`, `RunExportAt`,
  `RunScoring`, `runGroupAndScorePipeline`, `RebuildRanking`, `buildSnapshot`),
  but **only `buildSnapshot` runs in the scheduled export**, and `RunPipeline`
  (which would reach `runGroupAndScorePipeline`) has **no non-test caller**.
- The application counts these loads: `storyReads atomic.Int64`
  ([app.go:143](../internal/application/app.go)) is incremented once per
  `publishableStories` call and surfaced via `app.StoryReads()`.

**Conclusion:** the 110 list calls are ~110 independent export/snapshot
invocations, one list read each — not repeated reads within a single job, and
not all six entry points firing per job. The ingest jobs contribute zero list
reads.

## Quota and daily budget

- **Supplied (2026-12-08):** 393.93M / 500M rows read, **106.07M remaining**,
  reset **January 1, 2027** (operator-reported; the billing boundary is
  unverified and the figure is organization-level).
- **Measured (2026-12-15):** the database inspect reports **401,821,741 rows
  read**, 96 MB storage, 564,734 rows written, 36 MB syncs.
- **No precise post-index delta is claimed.** The 2026-12-08 figure is an
  organization total of unknown interval and the current figure is a database
  total of unknown interval; the issue warns against subtracting overlapping
  totals or reusing an old cumulative metric as a post-change read. Treating
  `401.82M − 393.93M ≈ 7.9M` as "post-index consumption" would be exactly that
  error, so it is recorded only as an observation, not a measurement.

What can be stated safely:

1. The dominant pre-index cost (the 127.25M-row dedupe family) is eliminated —
   the current inspect shows the dedupe existence lookup at **4,990 rows**.
2. The remaining top consumers are one to three orders of magnitude smaller
   than the dedupe family and are index-backed, except the `ingest_runs` scan.
3. Absolute volume still grows with the story table (14,124 → 23,149 rows).

**Bounded daily-budget estimate (conditional, not a measurement):** *if* the
current 401.82M is the same billing period as the 2026-12-08 figure and the
reset is January 1, 2027, then ~98M rows remain with ~17 days to reset, i.e. an
allowable **~5.8M rows/day** to stay under the 500M cap. This number is
explicitly conditional on the unverified billing boundary and must be confirmed
against the dashboard's per-period usage before it is used for budgeting. No
part-day is projected as a full day and no unmeasured savings are promised.

## Prioritized remediation

1. **P0 — index the `ingest_runs` last-success scan.** `LastSuccess` is the
   only remaining full scan among the top consumers and is the exact candidate
   migration 023 deferred. Measured on the fixture: adding
   `CREATE INDEX idx_ingest_runs_finished_started ON ingest_runs(finished_at
   DESC, started_at DESC)` flips the plan from `SCAN ingest_runs` + temp B-tree
   to `SEARCH ingest_runs USING INDEX idx_ingest_runs_finished_started`, so the
   `LIMIT 1` stops at the first qualifying recent row. A partial index limited
   to `league_scope=''` and `status IN ('ok','partial')` is a smaller variant.
   This is a schema change and belongs in its own migration ticket, not here.
2. **P1 — bound the rank-history bucket scan.** `LoadRankObservationsFor`
   intentionally reads every `observed_at` bucket in the 14-day window (to
   compute trend staleness), so its cost scales with rank-observation volume.
   Options: a dedicated bucket/summary table, a retention window on
   `story_rank_history`, or a covering index already in use — measure before
   choosing. It is a covering-index scan, so the per-row cost is low; the
   lever is volume, not the plan.
3. **P1 — consolidate export cadence / reuse the working set.** Each export
   performs one full content-window read. If exports run more often than the
   data changes, cache or reuse the working set across exports (the
   `storyReads` counter makes this measurable). This is DB-PERF-06 (#430)
   territory: incremental snapshot generation.
4. **P2 — confirm the billing boundary.** The January 1, 2027 reset and the
   org-vs-database scope are unverified. Establish a reliable per-period usage
   reading (dashboard or API) so future audits can state a true post-index
   delta and a real daily budget. This is DB-PERF-07 (#431) territory:
   monitoring and read-consumption budgets.
5. **P2 — regression guard.** Add a query-performance regression test that
   fails if a top query family reverts to a scan (e.g. asserts the index is
   used for the list and dedupe statements). This is DB-PERF-08 (#432)
   territory.

Items 1–3 are query/schema changes and are deliberately **not** implemented by
this audit ticket; they are handed to the follow-up DB-PERF tickets listed in
the issue queue (#431 monitoring, #430 incremental snapshots, #432 regression
tests).

## Caveats and non-claims

- The inspect measurement interval was not supplied for either snapshot, so no
  cross-snapshot rate is presented as a measurement.
- Organization and database totals are not proven to be the same scope.
- Row reads are the provider's billed-reads counter; they are not storage,
  result size or statement counts.
- The local fixture reproduces current cardinality but not production data
  distribution; its plans are structural (index vs scan), not a production
  throughput measurement.
- This audit ran no destructive production query, recorded no credential, and
  includes no article payload.

## Reproducing the measurements

```bash
# Production (read-only, bounded)
turso db list
turso db shell nfl-news "PRAGMA index_list('stories');"
turso db shell nfl-news "SELECT name, sql FROM sqlite_master WHERE type='index';"
turso db shell nfl-news "SELECT COUNT(*) FROM stories;"
turso db inspect nfl-news --queries

# Local fixture (query plans) — build with all migrations in sort -V order,
# seed to ~23k stories, then:
sqlite3 fixture.db "EXPLAIN QUERY PLAN <statement>;"
# Pre-index baseline: DROP INDEX idx_stories_dedupe_key;
#                     DROP INDEX idx_stories_published_story_id; then re-run.
```