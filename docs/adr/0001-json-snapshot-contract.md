# ADR-0001: Presentation-independent JSON snapshot contract

- **Status:** Accepted
- **Date:** 2026-12-08
- **Issue:** #450 (SNAP-01), first record of the snapshot series #450–#459
- **Deciders:** HuddleScope maintainers

## Context

The Go news engine and the website are coupled through a legacy publication
contract: export writes Hugo data files, Markdown story pages and front
matter, and publication reads the Turso database directly. Ingest is
therefore in the business of presentation — it generates Markdown and Hugo
page definitions, and a website change can require an ingestion or database
change.

Turso is the durable source of truth and must stay that way. What the
website needs is a **projection**: an immutable, versioned, JSON-only
description of the current editorial state that any website revision can
consume without touching the engine or the database.

Existing infrastructure to reuse: `export package`, `export validate`,
`export restore` and the publication gates already implement a checksummed,
versioned site artifact with a self-describing manifest
(`domain.SnapshotManifest`, issue #249/#253). Their archive/validation
machinery is sound; the legacy *presentation payload* inside it is what gets
replaced. Bounded reads (DB-PERF-03 #427, DB-PERF-04 #428) are closed and
reused, not reopened.

## Decision

### 1. The interchange format

An immutable, versioned **snapshot archive** is the only interchange format
between engine and website. Inside the compressed archive there is
**JSON exclusively**: no binary database dumps, images, HTML, Markdown, RSS,
Hugo page definitions or executable files. Presentation formats (HTML, RSS,
Hugo templates) are produced by the *consumer* from the JSON, never by the
engine. Ingestion generates no presentation artifacts at all (enforced by
SNAP-05 for generation and SNAP-10 for removal of the legacy path).

### 2. Datasets

The archive contains `manifest.json` plus nine normalized datasets
(exact names may only be refined by a new ADR):

`manifest.json`, `articles.json`, `stories.json`, `rankings.json`,
`competitions.json`, `teams.json`, `entities.json`, `sources.json`,
`feed-health.json`, `heartbeat.json`.

The field-level contract is `schema/snapshot/v1/*.schema.json` (JSON Schema
draft 2020-12), mirrored exactly by the Go types in
`internal/snapshotcontract`. Deterministic representative fixtures live in
`internal/snapshotcontract/testdata/v1/` for the three required scenarios:
**empty**, **mixed-league** and **updated** (corrections and ranking
changes). `scripts/snapshot-fixture-manifest.sh` recomputes the derived
manifest fields; `go test ./internal/snapshotcontract/` verifies checksums,
generation ID, ordering, referential integrity and timestamp validity.

### 3. Identity

- **Story IDs and article IDs are stable**, presentation-independent and
  never reused. Articles are stored exactly once (`articles.json`); stories
  reference article IDs (`stories.json`), so duplicate text is stored once
  and shared reporting keeps one identity.
- First-seen, first/last publication, source attribution, evidence,
  competition/team membership, corrections (`correctedAt` — a correction is
  an update to the same identity, never a second story), ranking
  scores/trends, and allowed image metadata (URL + attribution only) are
  part of the datasets; everything the existing public pages render must be
  derivable from them.
- **Editorial ranking stays in Go.** The snapshot carries scores, ranks and
  trends; card capacity, featured selection, paging, HTML/RSS generation and
  SEO are the consumer's business.

### 4. Ordering, optional fields and validity

- Every list has a fixed order: datasets sorted by their key (story ID,
  article ID, team slug, source ID, person slug, source ID for feed
  health); `rankings` carry a contiguous rank from 1. Consumers must not
  rely on map iteration order anywhere.
- Optional fields are omitted, not nulled; collections are **empty arrays**,
  never `null` or missing (the empty scenario fixture proves it).
- All timestamps are canonical UTC RFC 3339 with a literal `Z`; a
  publication timestamp never exceeds `generatedAt` (the issue #446
  policy). Timestamp validity is a hard consumer check, not a warning.

### 5. Versioning and compatibility

- `manifest.json` carries `schemaVersion` (pinned `"1"`), a
  **generation ID**, the committed **state revision / fencing identity**
  (`stateRevision`), `generatedAt`, the fixed `dataAsOf`,
  `lastSuccessfulIngestAt`, `expiresAt`, the relevant rule/catalog
  revisions (`rules`), counts, and per-file size + SHA-256 checksums.
- **Hashes are non-circular and layered**: each file's SHA-256 covers its
  exact bytes; the generation ID is the first 32 hex characters of the
  SHA-256 over the sorted `path size sha256` lines (the manifest is not
  part of its own derivation); the archive digest is computed over the
  packaged bytes and recorded by the storage layer (SNAP-06). The three
  identities answer three questions: *is this the same bytes* (file
  checksum), *is this the same logical content* (generation ID — stable
  across regenerations of the same state), and *is this fresh* (as-of and
  expiry, below).
- A schema change requires a new `schemaVersion` **and** an ADR. A
  consumer rejects an unsupported mandatory semantic outright; it must
  never silently produce a partial site. Additive optional fields do not
  bump the version; removal or semantic change does.

### 6. Public projection whitelist and limits

Only the whitelisted public projection is exported: no credentials, no
private operational payloads, no raw rejected or quarantined articles, no
full publisher text (article/story summaries are short excerpts) and no
media without usage rights. Expanded size limits: `manifest` 256 KiB,
`articles` and `stories` 2 MiB each, `rankings` and `entities` 1 MiB,
`teams`/`sources`/`feed-health` 256 KiB, `heartbeat` 16 KiB; total expanded
16 MiB; compressed archive 8 MiB. A generator that exceeds a limit fails
the run instead of shipping an oversized snapshot.

### 7. Retention: logical window vs physical lifetime

Two clocks, defined separately:

- The **logical content window** is 14 days: the snapshot describes the
  current 14-day editorial window with a fixed UTC `dataAsOf`.
- The **physical snapshot lifetime** is 14 days from generation:
  `expiresAt = generatedAt + 14d`, compared **exclusively** (a snapshot at
  exactly `expiresAt` is expired).

Historical snapshots may contain older content (a snapshot generated on day
N describes what was current then). Re-publication from an older snapshot
must enforce the *current* retention/admission policy and must not
resurrect expired or corrected stories. Strict physical deletion of every
expired article from every historical archive is **not** promised by
rolling full snapshots; when that guarantee is required, a separate
shorter archive-history policy must be documented instead (out of scope
here).

### 8. Scope ownership and rollout boundaries

- **DB-PERF-03 #427 / DB-PERF-04 #428 (closed):** their bounded reads and
  pipeline improvements are reused; this ADR does not reopen them.
- **DB-PERF-05 #429, DB-PERF-06 #430, DB-PERF-07 #431 (open at planning
  time):** independent urgent fixes keep their scope; the snapshot work
  builds on top of their outcomes and does not duplicate them.
- **RSS-OUT #441–#445 (closed):** RSS stays a Hugo output format generated
  by the site from the snapshot (SNAP-07); the engine never emits RSS.
- **Incremental snapshot generation** is optional future work, not a
  competing implementation: v1 always writes full snapshots.
- Series split: SNAP-02 #451 bounded working set, SNAP-03 #452 in-memory
  ingest, SNAP-04 #453 transactional batches, SNAP-05 #454 snapshot
  generation, SNAP-06 #455 GHCR storage/retention, SNAP-07 #456 Hugo
  adapters, SNAP-08 #457 publication decoupled from Turso, SNAP-09 #458
  compatibility validation, SNAP-10 #459 legacy removal.

## Consequences

- The website can change layout, or even be rebuilt by a different
  consumer, from an unchanged compatible snapshot with no ingestion and no
  Turso access (SNAP-07/SNAP-08 prove it).
- The engine gets a stable, testable output boundary: the contract tests
  run on every change, and consumers fail closed on unknown semantics.
- Storage gains an immutable artifact chain (GHCR, SNAP-06) with
  checksums; the legacy Markdown/Hugo-data export keeps working until
  SNAP-10 removes it.
- Cost: one more artifact per publish cycle, bounded by the limits above;
  historical re-publication needs the policy in section 7.
## Amendment (SNAP-08, issue #457)

Section 1's "JSON exclusively" excludes binary images; SNAP-08 extends the
artifact so publication can be a read-only consumer without re-fetching or
re-deciding anything:

- `stories.json` gains an **optional representative-image object** (the same
  shape the site already renders: URL, dimensions, credit/license,
  attribution, permitted transformations, source identity, provenance,
  delivery mode and prepared variants). Under section 5's rule an additive
  optional field does not bump the schema version: it stays `1`.
- The archive gains **content-addressed media members**
  (`media/<sha256 prefix>.<jpg|png>`) carrying the prepared responsive
  variants of local-delivery images. The manifest path whitelist accepts
  them; every member must be listed, checksummed and referenced by exactly
  the story images that render it, and orphaned media fails closed.
- Remote-delivery images keep carrying only their metadata: no bytes travel.

Section 6 still holds: a variant is bundled only because the pipeline
verified the source's image policy and prepared the copy, so no media
without usage rights ships, and no rejected or quarantined content can
resurface from a historical snapshot (section 7 unchanged).
