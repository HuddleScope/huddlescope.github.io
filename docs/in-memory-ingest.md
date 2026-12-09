# In-Memory Ingest Pipeline (SNAP-03, issue #452)

Generation 3 of the SNAP series moves ingestion, deduplication and identity
decisions off the per-entry SQL path and onto the bounded working set loaded
by SNAP-02 (#451): **one load per generation, decisions in memory, only the
deterministic change set persisted.**

## Architecture

```
fetch -> normalize -> relevance gate -> canonicalize
        \-> IngestMemory.Apply (map lookups, no SQL)
               \-> created/updated: repo.Upsert (transactional, authoritative)
               \-> unchanged/quarantined: skipped, no write
```

- `internal/domain/workingset.go` — the bounded, fail-closed working set
  (SNAP-02): stories, articles, rules, tombstones and source health in one
  read transaction.
- `internal/domain/ingestmemory.go` — `IngestMemory`: the generation's
  in-memory story state built from the working set. `Apply` resolves an
  incoming story's identity (story ID, then non-blank dedupe key, then
  canonical URL — in that order) and decides created, updated, unchanged or
  quarantined. `MergeIngestStory` applies the storage contract's merge rules
  in memory: first-seen preserved, entities unioned, `TeamsAttributed`
  replaces, membership and byline kept when the copy lacks them, images
  merged, run-stamped values excluded from change detection.
- `internal/application/ingestmemory.go` — orchestration: one working-set
  load per ingest (`beginIngestMemory`), the per-entry decision
  (`ingestDecision`), and the deterministic change set (`IngestChanges`).

## What is reused, not reimplemented

The editorial pipeline is unchanged and is **not** duplicated: RSS fetching
and scheduling, HTTP conditional requests (304), source backoff, timestamp
admission (#446), the relevance gate, the competition classifier, entity
extraction and the entity registry (#32), evidence rules, correction rules,
ranking and trend policies all run exactly as before. The durable write still
happens per changed story through the repository, whose transactional merge
stays authoritative; the in-memory graph only decides *which* stories reach
it.

## Guarantees

- **Determinism**: the graph preserves insertion order, identity groups keep
  first-seen order, and the change set (`ChangesByID`) is a sorted derivation
  from the initial and final states. Identical input state, rules and clock
  produce equivalent groups, identities, evidence and rankings.
- **No SQL in the hot path**: identity resolution is map lookups against the
  loaded working set. The statement count does not grow with the entry count.
- **Non-unique dedupe keys**: every row carrying a legacy duplicate key is
  kept; the earliest-seen row is the deterministic identity target and the
  collision is surfaced (`IngestMemory.Collisions`), never silently merged
  across sources.
- **Empty keys never match**: a blank dedupe key or URL is not an identity.
- **Quarantine reconciled in memory**: a story key or canonical URL in the
  loaded tombstones is never stored again, whatever the entry carries.
- **Feed errors are not vanishing stories**: a failed fetcher surfaces its
  error and the generation keeps every stored story; an unchanged 304
  response records zero changes. A failed working-set load is reported in the
  ingest errors and the legacy per-entry path runs — it never becomes an
  empty state.
- **Time-based changes still tracked**: decay, expiry, source health and
  catalog/rules changes are recomputed each generation from the working set
  even when a generation ingests no new items.

## Fallback

A repository that does not implement `domain.WorkingSetLoader` (the memory
repository) keeps the legacy per-entry path; the differential test
`TestRunIngestInMemoryDifferentialLegacyPath` pins that both paths decide
identically on the same input.

## Scope of SNAP-03

No Hugo, page or image work. Correction reconciliation happens at export
time from the same working-set state; the ingest graph reconciles identity,
dedupe, membership and quarantine. Persisting the change set as one atomic,
fenced generation commit is covered by
[transactional-generation-commit.md](transactional-generation-commit.md)
(SNAP-04, #453).