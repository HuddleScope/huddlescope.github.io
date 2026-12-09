# Publication timestamp policy (issue #446)

One shared policy governs every publication timestamp HuddleScope ingests,
ranks and publishes. It exists because the NFL section once displayed a
last article dated **2026-12-09 01:30 UTC** under a snapshot generated at
**2026-12-08 17:40 UTC** — 7 h 50 m into the future. No public timestamp
may exceed the snapshot generation time (`generatedAt` / "Data as of").

## The clock skew tolerance

`domain.PublicationSkew` is **5 minutes** — publisher clock skew tolerance,
not a future date. A timestamp more than the skew ahead of the run clock is
a *substantially future-dated* entry (`domain.IsFutureDated`). The tolerance
is configurable:

```bash
HSC_PUBLICATION_SKEW=10m   # Config.PublicationSkew, validated non-negative
```

Valid timezone offsets are resolved to their true UTC instant before the
comparison (`domain.ParseStoredTimestamp`); a stored timestamp is normalized
to UTC exactly once, in the canonical fixed-width form
(`stories.published_at`, `domain.FormatStoredTimestamp`), so bound
parameters compare and order lexicographically as time. A DST-boundary
offset behaves like any other offset: the instant decides, never the wall
clock.

## Ingestion: withhold, never store, never rank

The gate runs on **every ingestion path** — including the lookback-disabled
mode (`HSC_LOOKBACK=0`) — before the admission gate and storage:

- A substantially future-dated entry is **withheld**: not stored, not
  clustered, not ranked. One malformed or future-dated timestamp never
  blocks the other entries of the same source.
- **Missing dates are deterministic**: an entry with no usable date is kept
  by the undated path (never gated, never assumed recent; it sorts last and
  scores neutral freshness).
- The fetcher is stateless: a retry re-reads the feed, and an HTTP
  **304 Not Modified** leaves storage exactly as it is — withheld entries
  stay withheld. When a publisher **corrects** the timestamp, the corrected
  entry is stored on the next poll under the same stable story identity —
  never a duplicate.
- **Per-source diagnostics**: each source's run status carries a
  `FutureDated` count (entries withheld by the gate), so an anomalous
  publisher is visible per run.

## Ranking: no benefit, ever

- Freshness never rewards a substantially future-dated story: it is the
  neutral 50, never the maximum. Clock skew within tolerance is still "just
  published".
- Momentum and source diversity never count a substantially future-dated
  report (`ExtractSourceBreakdown`).
- Story timestamps are recomputed from eligible articles (the content
  window reads the working set once), and the snapshot projection caps them
  at `generatedAt` (`capPublicationTime`): first and last publication are
  valid and chronologically consistent, and `LastPublishedAt` of every
  league section and competition never exceeds `generatedAt`.

## Audit and repair of stored records

Contaminated Turso records are audited and corrected with the existing
read-only/dry-run tooling (`huddlescope storage timestamps …`, issue #427):

```bash
huddlescope storage timestamps audit    # read-only report (issue, canonical UTC)
huddlescope storage timestamps repair   # dry run; add --apply to write
```

- Repair rewrites non-canonical timestamps into the canonical UTC form
  **without changing the instant**, and never touches `story_id`,
  `story_key` or any other column — stable identities, no duplicates.
- Future-dated rows **keep their instant**: they are withheld by the content
  window until eligible or corrected, never clamped or deleted.
- Unparseable and missing values are reported, never guessed.
- Each reported anomaly carries the **source** of the story's earliest
  stored article (`source` in the JSON report) — the per-source timestamp
  anomaly diagnostic.

## Publication

The corrected site is republished by the routine pipeline: the export reads
the content window once per run, so withheld rows simply do not appear, and
the next scheduled publish produces the corrected static website. No
separate deployment, no additional Turso operation and no manual repair is
needed for the public site to be consistent.

## Regression fixtures

The reported December 8/9, 2026 incident is reproduced with a fixed clock
in `internal/application/publicationtime_test.go` (ingestion gating,
lookback independence, timezone offsets, undated entries, retry and
correction) and `internal/domain/publicationtime_test.go` (classification,
scoring protection, snapshot and competition caps).