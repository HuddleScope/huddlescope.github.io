# Query performance regression harness (DB-PERF-08)

Issue: #432 `[DB-PERF-08] Benchmark database consumption and enforce query
performance regression tests`.

Status: implemented. Test and documentation only — no production code paths
change. The harness lives in
[`internal/adapters/storage/sqlite/perf_fixture_test.go`](../internal/adapters/storage/sqlite/perf_fixture_test.go)
and
[`perf_regression_test.go`](../internal/adapters/storage/sqlite/perf_regression_test.go).

## Purpose

The database is the scarcest resource in the system: Turso bills row reads,
and the production row audit (DB-PERF-01) showed the content-window list,
rank-history DISTINCT and an `ingest_runs` SCAN dominating consumption before
the DB-PERF-02/03/04/05 indexes landed. This harness:

1. builds a deterministic ~14K-story fixture that reproduces the production
   row shapes (quarantines, duplicate URLs, dedupe-hit replicas, dual-league
   memberships, operational run history, rank history);
2. asserts the **access patterns** the bounded and operational queries must
   keep — index probes instead of scans, bounded statement counts for ingest
   workloads, stable cardinalities instead of brittle plan text;
3. benchmarks the dominant families (upsert ingest, dedupe lookup, bounded
   list, no-change replay) and records the results;
4. proves the plans are identical across fresh, upgraded and manually
   hotfixed schemas, and that a dropped performance index is **detected** by
   the existing verification gate instead of silently degrading.

## Assertion policy

The issue is explicit that regression tests must not encode noise:

- **Asserted**: index usage (probe vs scan), covering-index shape for the
  dedupe probe, statement cardinality of ingest workloads, ordering rules,
  fixture cardinality identities, plan parity across schema variants.
- **Never asserted**: wall-clock thresholds, planner IDs, planner cost
  estimates, or SQLite's parenthesized bound normalisation (for example
  `(published_at>?)` vs `(published_at>=?)`). Index names are stable
  identifiers and are asserted; bound text is not.
- Rank-history per-bucket ordering legitimately requires a sort, so the
  `TEMP B-TREE` prohibition applies to the bounded list only, where the
  published_at index provides the order.

## Fixture

`perfSeedFixture` seeds inside one transaction and is fully deterministic
(no wall clock, no randomness, fixed block layout):

| Rows | Meaning |
| --- | --- |
| 14,000 base stories | block layout below |
| 200 dedupe-hit replicas | republished variants sharing their original's `dedupe_key` (total 14,200 story rows) |
| 100 + 50 quarantine rows | `story_key` and canonical-URL quarantine |
| 100 duplicate-URL pairs | original + re-ingested copy (utm parameter stripped by canonicalization) |
| 96 `ingest_runs` | 30-min cadence, ok/partial/failed mix, league scope variants |
| 350 `story_rank_history` | 7 daily buckets × top 50 recent stories |

Block layout within `[0, 14000)`:

- `[0, 100)` quarantined by `story_key`
- `[100, 150)` quarantined by canonical URL
- `[150, 250)` duplicate-URL originals
- `[250, 350)` duplicate-URL re-ingested copies (+90 min, distinct GUID)
- `[350, 550)` dedupe-hit originals (their replicas live at block IDs 1)
- `[0, 10400)` recent (inside the 14-day window), `[10400, 13950)` old,
  `[13950, 14000)` future

Sources cycle six single/dual-league identities; dual-league stories carry a
resolved membership (primary + related), mirroring what ingestion persists.
`TestPerfRegression_FixtureShape14K` pins the shape identities: total rows,
listed-window size, membership cardinality (`stories + dual-league stories`),
shared dedupe keys (200, exactly twice each), shared URL keys (300 = 100
duplicate pairs + 200 replica shares), and zero stories without membership
rows.

Seeding reproduces the exact row shape of the production insert path
(`insertStoryTx`: merged entities, sanitized images, `storyURLKey`,
`nextMembershipStatus`), while **write-path statement realism** comes from the
real `Upsert` path (`perfUpsertCatalog`, ingest-only, burst and
no-change-replay tests), so the counting driver observes genuine statement
families rather than a synthetic approximation.

## Test inventory

| Test | Guards |
| --- | --- |
| `TestPerfRegression_FixtureShape14K` | fixture cardinality identities above |
| `TestPerfRegression_BoundedListAtScale` | bounded list probes `idx_stories_published_story_id`, quarantine `NOT EXISTS` probes both quarantine indexes, **no `SCAN stories`, no `TEMP B-TREE`**; quarantined/future/replica/duplicate membership in the result set |
| `TestPerfRegression_DedupeStatementsAtScale` | dedupe probe uses the covering `idx_stories_dedupe_key`; the UPDATE content-changed statement keeps the dedupe predicate (regression guard for the DB-PERF-01 content-window attribution) |
| `TestPerfRegression_RankHistoryPlansAtScale` | bucket query probes `story_rank_history` PK prefix (`observed_at=?`), no scan, order preserved; per-story window scan uses the PK prefix; the trends summary aggregates the bounded window |
| `TestPerfRegression_MembershipPlansAtScale` | membership sync probes the PK `story_id` prefix; scoped list keeps covering `story_competitions` probes and the quarantine OR, no scan |
| `TestPerfRegression_IngestOnlyNoListReads` | 200 fresh ingest cycles: statements only in the stories/membership families, **zero** `SELECT … FROM stories` list reads |
| `TestPerfRegression_NoChangeReplayAtScale` | 2,000 unchanged replays: no insert/update/delete statements, story_key hit probe, bounded statement count per entry |
| `TestPerfRegression_BurstAtScale` | 2,000-entry burst: exactly one dedupe probe per new entry, all rows land |
| `TestPerfRegression_SchemaVariantPlanParity` | fresh install, upgrade from migration 22 (real pre-index rows), and manually hotfixed schema produce **identical** bounded-list, dedupe and membership plans |
| `TestPerfRegression_MissingIndexIsDetected` | dropping `idx_stories_dedupe_key` / `idx_stories_published_story_id`: `verifyStoryPerformanceIndexes` and the `MigrateDB` gate refuse (migration 023 is recorded as applied, so re-running reports the exact fix), the bounded list degrades to `SCAN stories`, and applying the reported DDL restores the verified state |
| `TestPerfRegression_PeakMemory14K` | peak-memory report for seed + full bounded list (see below) |

## Benchmarks

`go test ./internal/adapters/storage/sqlite/ -run '^$' -bench BenchmarkPerf
-benchmem -benchtime 3x`. These are **tracking** benchmarks, not CI gates —
host-dependent numbers would make a time threshold flaky, and the issue
forbids encoding noise as assertions.

Environment: Apple M1 Pro (`goarch: arm64`), `-benchtime 3x`, local SQLite
(`mattn/go-sqlite3`, cgo). Numbers are **not** Turso numbers.

| Benchmark | Result (mean per op) | B/op | allocs/op |
| --- | --- | --- | --- |
| `BenchmarkPerfSeedUpsert/1K` | 908.8 ms | 24.9 MB | 219,345 |
| `BenchmarkPerfSeedUpsert/14K` | 14.52 s | 347.9 MB | 3,068,048 |
| `BenchmarkPerfSeedUpsert/50K` | 51.04 s | 1.24 GB | 10,957,145 |
| `BenchmarkPerfDedupeLookup` | 34.9 µs | 1,058 B | 19 |
| `BenchmarkPerfBoundedList` | 24.1 ms | 13.8 MB | 189,929 |
| `BenchmarkPerfNoChangeReplay` | 133.4 ms | 39.0 MB | 305,953 |

Interpretation notes:

- `BenchmarkPerfSeedUpsert` seeds N stories through the real `Upsert` path;
  per-iteration offsets keep every iteration's entries fresh, so each
  iteration measures a full ingest pass of N stories (the database file is
  shared across iterations and grows). It measures ingest-cycle cost at
  1K/14K/50K scale (the production catalog is ~14K).
- `BenchmarkPerfDedupeLookup` is the existence probe the upsert path runs per
  candidate; after migration 023 it is a single-row covering-index probe.
- `BenchmarkPerfBoundedList` drains the full 14-day bounded list (10,500
  rows) — the query shape behind the content-window list and the site build.
- `BenchmarkPerfNoChangeReplay` replays 2,000 unchanged entries through
  `Upsert`; it measures the cheap "already have this" path.

## Peak memory (seed + bounded list at 14K)

`TestPerfRegression_PeakMemory14K` logs, for the record:

```
fixture: 14200 stories, 10500 listed, 16566 memberships
heap alloc after seed+list: 0 MiB (sys 11 MiB, total alloc 265 MiB, peak heap 11 MiB)
alloc delta over seed+list: 264 MiB total, 1880165 allocations
```

Reading: seeding 14,200 stories and draining the full 10,500-row bounded
list allocates ~264 MiB cumulatively (≈1.88 M allocations) but returns the
Go heap to ~0 MiB after GC — the resident footprint stays around 11 MiB of
system memory, because rows are scanned and released rather than retained.
The cgo SQLite library's own caches sit outside the Go heap figures.

The assertion is the identity (fixture seeds and lists the expected row
counts); the memory figures are a **report**, not a gate.

## Before/after on the same fixture (migration 023)

One-shot capture on the same 14,200-row fixture (local SQLite, Apple M1 Pro;
the bounded list ran 10 times, the dedupe probe 200 times — indicative, not
a gate):

| Query | Before (migration ≤ 22) | After (migration 023) |
| --- | --- | --- |
| Bounded 14-day list | `SCAN stories` + `USE TEMP B-TREE FOR ORDER BY`, ~66.1 ms avg | `SEARCH stories USING INDEX idx_stories_published_story_id`, ~27.9 ms avg |
| Dedupe existence probe | `SCAN stories`, ~7.52 ms avg | `SEARCH stories USING COVERING INDEX idx_stories_dedupe_key`, ~12.7 µs avg (**≈590×**) |

The dedupe probe is the billing-relevant shape change: on a
row-metered engine the before plan touches the whole catalog per probe
(14,200 rows at this fixture's scale), the after plan touches one row and is
satisfied entirely from the covering index. The DB-PERF-01 audit attributed
4,990 billed row reads to dedupe existence probes alone; the harness now
fails if that probe ever regresses to a scan.

## Billed reads vs local counters — measurement provenance

- The counting driver in this suite counts **local SQLite statements**
  (selects/inserts/updates/deletes, dedupe-predicate statements, affected and
  returned rows). These are proxies for access shape and cardinality; they
  are **not** Turso billed row reads and must not be reported as such.
- Turso bills rows read **server-side**. Authoritative numbers come only from
  the provider usage surfaces: `turso db inspect <db>` or the `usage` CLI
  (DB-PERF-07a/b/c). When usage is unavailable or stale, report it as
  unavailable/stale — never as zero, and never a fabricated count.
- The same discipline applies here: the benchmark and memory tables above are
  labelled local and host-specific.

### Optional Turso smoke (manually authorized)

Plan assertions live in the SQLite suite because the Turso adapter is tested
at the HTTP level (`turso_test.go`, `httptest`) and libSQL plan text can
differ from SQLite's. If a production-shaped plan confirmation is ever
needed:

1. authorize manually (an operator runs it; the harness never does);
2. create an **isolated, disposable** database — never the production DB;
3. seed the fixture with a small budget (1K stories is enough for plan
   parity checks);
4. run only bounded, read-only diagnostics (`EXPLAIN QUERY PLAN`, the
   bounded-list query with the same cutoff);
5. record the plan shape next to the SQLite assertions above;
6. destroy the database afterwards.

## Coordination with other issues

- **#317 (ML-12, multi-league resource budget)**: not in this batch. This
  harness exports `perfSeedFixture`/`perfCounts` for reuse; a multi-league
  resource budget can build on the same fixture without new seeding code.
- **#430 (DB-PERF-06)**: the incremental snapshot gate shipped as a
  documented **NO-GO** ([db-perf-06](db-perf-06-incremental-snapshot-gate.md)).
  This harness is complementary: it guards the simple pipeline that decision
  kept, and its ingest-only/no-redundant-read counters are exactly the
  evidence an incremental gate would need if re-evaluated later.
- **DB-TTL**: no DB-TTL ticket exists in the tracker (searched — no result).
  The "bounded physical cleanup and non-revival" clause is therefore
  **N/A until such a ticket is delivered**; when it is, extend this harness
  with cleanup-bound and non-revival assertions on the same fixture. In the
  meantime `story_rank_history` pruning is already bounded by design
  (migration 017 prunes beyond the trends retention window on every write),
  and the rank-history assertions above exercise the bounded window.

## Verification

- `gofmt` clean; `go vet ./...` and `go vet -tags e2e ./...` clean.
- `go test ./...` green (the sqlite package runs the full harness).
- `make check-coverage` gate unchanged (test-only change).
- `gosec`, `govulncheck`, `golangci-lint` clean on the new files.

## Known limitations

- Local SQLite is not Turso: wall-clock numbers do not transfer, and libSQL
  plan text may differ in cosmetic details. Assertions are written against
  access patterns precisely so they survive that difference.
- Benchmark and memory figures are tracking data recorded at merge time;
  re-run the commands above to refresh them.