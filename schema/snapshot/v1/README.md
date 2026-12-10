# Snapshot contract schemas (v1)

JSON Schema (draft 2020-12) definitions of the presentation-independent
snapshot introduced by [SNAP-01](../../../docs/adr/0001-json-snapshot-contract.md)
(issue #450). The decision record, invariants and compatibility rules live
in the ADR; this directory is the field-level contract.

The Go types in `internal/snapshotcontract` mirror these schemas exactly;
`go test ./internal/snapshotcontract/` proves the bundled fixtures
(`internal/snapshotcontract/testdata/v1/{empty,mixed-league,updated}`)
against them, including checksums, ordering, referential integrity and UTC
timestamp validity.

## Files

| File            | Dataset          | Purpose                                                        |
| --------------- | ---------------- | -------------------------------------------------------------- |
| `manifest`      | `manifest.json`  | Version, generation ID, as-of/expiry, state revision, rules, counts, per-file SHA-256 |
| `articles`      | `articles.json`  | Publisher articles, stored once, referenced by stories          |
| `stories`       | `stories.json`   | Deduplicated, admitted stories with identity, evidence and the optional representative image |
| `rankings`      | `rankings.json`  | Editorial scores and trends (ranking stays in Go)               |
| `competitions`  | `competitions.json` | League sections                                              |
| `teams`         | `teams.json`     | Team registry membership                                        |
| `entities`      | `entities.json`  | Published people (registry-backed flag) and topic tags          |
| `sources`       | `sources.json`   | Feed source registry                                            |
| `feed-health`   | `feed-health.json` | Per-source fetch health                                       |
| `heartbeat`     | `heartbeat.json` | Liveness summary                                                |

## Rules encoded in the schemas

- **JSON plus prepared media only**: `manifest.files[].path` matches
  `^[a-z0-9-]+\.json$` or `^media/[0-9a-f]{32}\.(jpg|png)$`. No Markdown,
  HTML, RSS, database dumps or executables; the only non-JSON members are
  the content-addressed prepared image variants a local-delivery story
  image references (issue #457 / SNAP-08), so publication renders exactly
  what the producer decided without re-fetching or re-deciding images.
- **UTC timestamps**: every instant matches RFC 3339 with a literal `Z`;
  the contract test additionally requires canonical UTC and
  `publishedAt <= generatedAt` (issue #446 policy).
- **Stable identities**: story and article IDs match `^[0-9a-z][0-9a-z-]*$`
  and are never reused; corrections set `correctedAt`, they never create a
  second story.
- **Counts**: `manifest.counts` must equal the dataset lengths; an empty
  snapshot carries `emptyReason`.
- **Source logos are optional**: a `sources[]` entry may carry `logo` — an
  https `url` plus its declared `width`/`height` (positive integers) —
  checked at build and validate time with the same candidate rules the
  ingestion gate applies (issue #407, delivered with #459). The feed-health
  `status` enum stays frozen at `ok`, `stale`, `error`, `disabled`: adding an
  enum value is not an additive change under ADR §5, so health rendering
  decisions live on the projection side.
- **Ordering** (verified by the contract test): `articles`, `stories`,
  `teams`, `sources`, `people` and feed-health rows are sorted by their key;
  `rankings` carry a contiguous `rank` from 1.
- **Generation ID**: the first 32 hex characters of the SHA-256 over the
  sorted `path size sha256` file lines — non-circular (the manifest is not
  part of its own derivation) and independent of the wall clock.

## Limits (public projection whitelist)

Per-file expanded size caps and the total (documented in the ADR):
`manifest` 256 KiB, `articles`/`stories` 2 MiB each, `rankings`/`entities`
1 MiB, `teams`/`sources`/`feed-health` 256 KiB, `heartbeat` 16 KiB; total
expanded 16 MiB, compressed archive 8 MiB. Only whitelisted projections are
exported: no credentials, no private operational payloads, no rejected or
quarantined articles, no full publisher text (summaries are short excerpts)
and no media without usage rights — a bundled variant exists only because
the pipeline verified the source's image policy and prepared the copy.