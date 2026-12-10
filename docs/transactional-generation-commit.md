# Transactional generation commit (SNAP-04, issue #453)

The in-memory ingest layer ([SNAP-03](in-memory-ingest.md)) decides *what*
changed; this document covers *how* the change set reaches storage: one
atomic, bounded, fenced generation commit per ingest run.

## Contents

- [The commit path](#the-commit-path)
- [Generation identity and idempotent retries](#generation-identity-and-idempotent-retries)
- [Fencing and the revision check](#fencing-and-the-revision-check)
- [Generation record and snapshot outbox](#generation-record-and-snapshot-outbox)
- [What is preserved](#what-is-preserved)
- [Configuration](#configuration)
- [Tests](#tests)

## The commit path

```
RunIngest (per league entry)
  └─ ingestDecision(...)          // SNAP-03: created/updated/unchanged/quarantined
       └─ batched in memory        // the generation's change set
            └─ CommitIngest        // ONE transaction per generation
                 ├─ 0. idempotency: the generation ID already exists?
                 ├─ 1. lease fence: holder + fencing token vs the lease row
                 ├─ 2. revision check: as-of monotonicity vs committed generations
                 ├─ 3. explicit supersede of earlier pending snapshots
                 ├─ 4. per-story parameterized writes (merge semantics preserved)
                 ├─ 5. expected-row-count check
                 └─ 6. generation record + pending-snapshot marker
```

Everything between steps 0 and 6 is one SQLite transaction: a failure before
the commit rolls back **all** story writes, the generation record and the
outbox marker. Nothing is published from a partially applied generation —
there is no staged/partial commit protocol, because the whole change set
always fits in one bounded batch (`commitMaxStories = 5000`; an over-sized
batch fails instead of silently splitting).

## Generation identity and idempotent retries

Each run derives a deterministic generation ID from
`sha256(base revision | as-of)`. A retry after a failed *delivery* re-derives
the same ID; the committer detects the existing record and returns
`already_exists` without re-writing stories, the generation or the marker. No
duplicate articles, duplicate IDs or duplicate markers.

## Fencing and the revision check

Two guards protect the committed state, both evaluated **inside** the commit
transaction:

1. **Lease fence.** When the run presents an ingest identity (holder +
   fencing token from the distributed lease), the committer verifies the
   presented identity against the live `ingest_lease` row — including the
   lease expiry, evaluated by SQL so a skewed client clock cannot pass. A
   deposed or expired holder gets `ErrGenerationFenced` and writes nothing.
   Runs without an identity (single-host dev) present token `0` and skip the
   fence check; a run that *presents* a token without a live lease is fenced.
2. **Committed-revision check.** A generation whose as-of predates a
   committed generation is rejected with `ErrGenerationSuperseded` — a stale
   writer can never advance the committed state. The base revision is
   retained on the generation record: a pending generation is always
   reconstructible from its exact revision.

## Generation record and snapshot outbox

Migration `024` adds two bounded tables:

- `ingest_generations` — one row per committed generation: ID, base
  revision, as-of, holder/fencing identity, status
  (`committed`/`superseded`/`delivered`), created/updated/skipped counts and
  a bounded operational metadata field (heartbeat/fetch-health observations;
  truncated to 4096 bytes). Secret-free by construction.
- `snapshot_outbox` — the pending-delivery marker: generation ID (foreign
  key to the generation), the exact revision, as-of, status
  (`pending`/`delivered`/`superseded`), superseded-by pointer and attempt
  count. Written **in the same commit as the data**, so a crash can never
  leave committed data without a delivery marker, nor a marker without data.

### Delivery and recovery semantics

- `ListPendingSnapshots` returns the pending markers (bounded, indexed).
- `MarkSnapshotDelivered` records delivery against the exact revision;
  re-delivery is idempotent; a **superseded** marker is refused with
  `ErrGenerationSuperseded` — an older delivery is never relabeled as newer
  data.
- Committing a newer generation explicitly supersedes every pending marker
  (`superseded_by` points at the newer generation), so superseded deliveries
  are retired, never silently dropped.
- A failure *after* the commit (snapshot delivery) retries delivery from the
  outbox marker without rerunning RSS ingestion and without pretending the
  database commit failed.

## What is preserved

- **Merge semantics unchanged**: per-story writes go through the same
  `upsertStoryTx` as the legacy path — first-seen preservation, entity
  unions, article/competition/link writes are identical. The committer only
  changes *when and how many* writes happen: one bounded batch per
  generation instead of one transaction per entry.
- **No delete/reinsert churn**: unchanged stories are skipped by the
  identity layer (SNAP-03) and never reach the commit; a generation with no
  changes writes zero editorial rows (a no-op generation is still recorded
  so heartbeat/fetch-health observations remain observable).
- **Referential integrity**: article and competition links are written with
  parameterized statements inside the same transaction; FK violations fail
  the whole commit.
- **Retention and corrections** keep their existing consistency contracts;
  the generation commit adds no new deletion paths and performs no
  unbounded deletes.

## Configuration

No new configuration. The commit is active whenever the repository implements
`domain.IngestCommitter` (SQLite and Turso backends). Memory-repository tests
and other non-batch repositories keep the legacy per-entry path.

## Tests

- `internal/adapters/storage/sqlite/ingestcommit_test.go` — atomic happy
  path, zero editorial writes on identical input, fencing (no lease, other
  holder, expired lease), stale-writer supersede, explicit supersede of
  pending snapshots, idempotent retry, rollback on failure, bounded batch,
  outbox recovery, repository wiring.
- `internal/adapters/storage/turso/ingestcommit_test.go` — the same contract
  over a driver-agnostic handle (the production libsql path).
- `internal/application/ingestmemory_test.go` — batch commit lifecycle at the
  application layer: one pending marker per committed generation, fenced
  runs write nothing, newer generations supersede older pending markers.