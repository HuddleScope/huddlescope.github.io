# Bounded working set (SNAP-02, issue #451)

Every publication generation reads its story catalogue through **one
coherent, bounded working-set load** instead of dumping tables or replaying
historical rows. The load is defined in the domain, implemented by the SQLite
adapter, and reused unchanged by the Turso adapter.

## What the working set is

`internal/domain/workingset.go` defines:

- `WorkingSetLoader` — the storage contract: `LoadWorkingSet(ctx, scope, asOf)`.
- `WorkingSet` — the loaded datasets (eligible active stories, their linked
  articles, correction rules, quarantine tombstones, source health and the
  bounded ranking inputs) plus in-memory indexes keyed by stable IDs.
- `WorkingSetLimits` / `WorkingSetStats` — the configurable capacity
  guardrails and the instrumentation of one load.

`internal/application` loads one working set per generation through
`publishableStories`: a repository that implements `WorkingSetLoader` is read
exactly once per publication path; a repository that cannot provide one falls
back to the bounded scoped lister (issue #427). Nothing is cached across
cycles: the next generation loads again, so no indefinitely stale set can be
published.

## Fail closed, never an empty database

The load runs in **one read-only transaction** (a consistent snapshot under
the existing distributed lease) and fails on:

- any SQL error or incomplete read (`rows.Err`, a short batch result);
- an unknown scope or an internally inconsistent assembly (duplicate stable
  IDs, a story or article without an ID);
- an exceeded guardrail. An exceeded bound fails the load — rows are never
  silently dropped and never truncated.

A failed load returns no working set and records no stats: a storage failure
can never present as an empty catalogue or a stale cross-cycle set.

## Deterministic keys

- Non-unique dedupe keys (legacy duplicates share a key; no constraint
  forbids them) keep **every** row in a deterministic order — newest
  publication first, then story ID. No arbitrary row is chosen and rows from
  different sources are never merged by the index itself.
- Empty dedupe keys or URLs never match anything, so an entry without an
  identity cannot pull another source's story into its group.
- `URLMatches` also folds the canonical URL form, but the index never merges
  identities; grouping stays the clustering layer's decision.

## Capacity guardrails

Defaults (`domain.DefaultWorkingSet*`) bound the expanded working set, not
the on-disk database size, and on-disk size is not a RAM estimate. The
December 8 diagnostic found 10,394 of 14,124 story rows inside the 14-day
window; by 2026-12-31 multi-league coverage had grown the window to 21,332
stories, exceeding the old 20,000 bound and failing the daily Snapshot
publish (issue #650). The bounds below are sized against that measured
volume:

| Bound | Default |
| --- | --- |
| `MaxStories` | 30,000 |
| `MaxArticles` | 50,000 |
| `MaxRules` | 2,000 |
| `MaxTombstones` | 5,000 |
| `MaxBytes` | 64 MiB (estimated) |

The 2027-01-01 export (run 53129036803) serialized 7,629 window stories
into ~6.9 MB of `stories.json` (~0.9 KB/story), so the 14-day window at
~21.3k stories carries ~19 MB of story payload alone; 64 MiB covers stories
plus linked articles with headroom.

A zero bound takes the default; a negative bound is a configuration error.

## Instrumentation

`WorkingSetStats` records rows returned per dataset, query count, estimated
bytes loaded, wall time and rank-bucket counts. `BilledReads` is **always
false**: these are engine-side counters, never Turso billed reads (the
provider-side billing metric is not observable locally). The application
records the last load via `Application.LastWorkingSetStats()`.

## Query shape

`internal/adapters/storage/sqlite/workingset.go` reads:

1. the index-backed window query (issue #427) plus the persisted group rows;
2. article links batched by story (`story_articles`, chunks of 200 — no
   per-story lookup, no N+1);
3. articles batched by primary key;
4. correction rules, tombstones and source health once each;
5. rank observations bounded to the trend window and the loaded stories.

The statement count grows with the batch count, not with the row count: a
14,124-row fixture loads in a constant number of statements (measured by
`BenchmarkLoadWorkingSet14K` in the SQLite adapter tests).

## Scope safety

A scoped (partial-league) load contains only that league's coverage and its
own articles; it never erases unrelated coverage. Tombstones are loaded
bounded-full (not window-scoped), so a cycle can never republish quarantined
content. The as-of instant and the loaded content feed the derived
`Revision`, so two loads of unchanged content agree and any change moves it.