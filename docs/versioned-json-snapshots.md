# Versioned JSON snapshots (SNAP-05)

Issue #454 turns the export commit into an immutable, versioned,
JSON-only artifact: a deterministic `.tar.gz` whose members are exactly
the presentation-independent contract documents of
[`schema/snapshot/v1`](../schema/snapshot/v1) plus `manifest.json` — never
Markdown, front matter, HTML, RSS, Hugo page definitions, images, binaries
or anything executable. `homepage.json` is not the primary contract; it is
one Hugo-facing projection of the same committed state.

## Contents

- [Building](#building)
- [Artifact layout and limits](#artifact-layout-and-limits)
- [Determinism and content identity](#determinism-and-content-identity)
- [Validation (fail closed)](#validation-fail-closed)
- [Pending spool semantics](#pending-spool-semantics)
- [Offline operations](#offline-operations)
- [Re-projecting a committed generation (SNAP-08)](#re-projecting-a-committed-generation-snap-08)

## Building

The artifact is built by the export pipeline:

```sh
huddlescope export run --json-artifact dist/snapshot.tar.gz
```

The projection runs **only after a successful snapshot commit** and uses
the exact in-memory state the export just built — no second database read,
no re-fetch, no re-clustering, no Hugo export. A failed commit never
produces an artifact; a projection or build failure is reported in the
export errors and leaves the committed snapshot untouched (delivery of the
artifact is retried from the pending spool, never by rerunning the
export).

The implementation lives in `internal/snapshotv1` (archive mechanics) and
`internal/application/jsonsnapshot.go` (the projection). The legacy Hugo
archive reader (`internal/snapshot`) and the `export package|restore|validate`
commands are retired (issue #459 / SNAP-10): `internal/snapshotv1` is the only
packaging and validation path, and `snapshot validate|inspect|restore|project`
are the only offline operations on an artifact.

## Artifact layout and limits

Members are the whitelist, flat and sorted:

```
articles.json  competitions.json  entities.json  feed-health.json
heartbeat.json  rankings.json  sources.json  stories.json  teams.json
manifest.json
```

Anything else — any extension, any directory, any nested path — fails
closed on both write and read. Limits (archive-bomb protection):
`MaxArchiveBytes` (64 MiB uncompressed), `MaxMemberBytes` (32 MiB per
member) and `MaxMembers` (64).

## Determinism and content identity

- Every document is canonically serialized; the manifest carries per-file
  size and SHA-256.
- The logical content identity (`snapshotcontract.GenerationID`) derives
  from the file list alone: the same dataset always yields the same
  generation ID, wherever and whenever it is built.
- Volatile operational facts (build timestamp, revision, expiry) live in
  the manifest only, which is outside the identity hash. Repackaging the
  same committed state reproduces byte-identical documents; real
  freshness, expiry, health, decay or policy changes change the documents
  and therefore the identity. Freshness is never advanced by repackaging
  old content: `dataAsOf` must not postdate `generatedAt`, and
  `expiresAt` must postdate `generatedAt` — a stale artifact is never
  publishable.
- State documents (heartbeat, feed health) are stamped with the committed
  `dataAsOf`, never the build time, so a retried delivery of the same
  generation is byte-identical (retry-safe).
- **The anchor is the committed state, not the export clock** (issue #580 /
  SNAP-11). `dataAsOf` is the start of the most recent successful ingest run
  (`ingest_runs`) that **changed editorial content** — `stories_created` or
  `stories_updated` above zero — read through
  `domain.CommittedStateAsOf`. `rankings.json`, `feed-health.json` and
  `heartbeat.json` are identity members, so stamping them with the packaging
  clock would hand every cycle a new generation: the publication gate could
  then never report `skip-identical`, and a quiet news cycle would redeploy
  byte-identical content forever. A run that re-read the same feeds and
  changed nothing is not an anchor, and neither is a run that failed or was
  abandoned mid-flight: the anchor only moves when content does.
  The export reports where its anchor came from
  (`JSON artifact: … data as of <ts> [committed state]`); a backend that
  records no content-changing run degrades to the packaging clock **and says
  so** in the report and in a warning, because that fallback re-enables the
  churn.
- **The projection is evaluated at the anchor as well** (issue #580 /
  SNAP-11). Freshness decay, momentum, the diversity windows, the ranking
  trends and the tag cloud are properties of the committed state, so they
  are pinned to `dataAsOf` (`domain.Scorer.WithScoreAt`) on **both** sides:
  the producer that builds the artifact and the consumer that re-projects a
  restored one. Scoring against the packaging clock keeps mutating every
  score in `rankings.json` between quiet cycles even with a fixed anchor, so
  the identity would still never quiesce. What must see the present keeps
  the packaging instant: the content window that decides what is publishable,
  the #446 future-dated checks, and the manifest's `generatedAt` /
  `expiresAt`, which stay outside the identity hash.
- The site's own `data/heartbeat.json` is projected from the artifact with
  every stamp taken from it: `ingested_at` is the committed anchor and
  `published_at` the generation's packaging instant. Publication freshness is
  therefore measured as **lag** (deployed anchor vs. committed anchor), never
  as the age of `published_at`: publication quiesces by design, so an old
  `published_at` on an unchanged site is the expected state, not a failure.

## Validation (fail closed)

`snapshotv1.Validate` enforces, before anything is restored or published:

- whitelist membership, path traversal, duplicate members, symlinks,
  directories and special files, size and member-count limits;
- per-document JSON validity, UTF-8 and raw-C0 control characters;
- schema version pinning, manifest checksums and generation-ID
  recomputation, content counts;
- unique IDs (articles, stories, teams, people, tags, sources,
  competitions);
- reference integrity (story → article/team/entity/competition, ranking →
  story, article → source, feed-health → source);
- date ordering (`dataAsOf ≤ generatedAt`, `expiresAt > generatedAt`,
  `firstPublishedAt ≤ lastPublishedAt`, nothing published after
  generation), rankings `dataAsOf` agreement with the manifest, and ranks
  `1..n` with no gaps.

Checksums are integrity evidence, **never publisher authentication**: the
caller authenticates the artifact through its delivery channel.

## Pending spool semantics

The artifact file is the pending local spool. It is written atomically
(temporary file + rename), so a failed build never replaces the previous
artifact, and it is preserved until confirmed delivery: the SNAP-04
transactional commit records the generation in the snapshot outbox
(`pending`), delivery confirms it (`delivered`), and committing a newer
generation explicitly supersedes it (`superseded` with `superseded_by`).
A spool is only ever reconstituted from a matching committed state or
explicitly superseded — see
[transactional generation commit](transactional-generation-commit.md).

## Offline operations

The `snapshot` command group needs no storage backend, no Turso and no
credentials — it reads exactly one file:

```sh
huddlescope snapshot validate dist/snapshot.tar.gz
huddlescope snapshot inspect  dist/snapshot.tar.gz
huddlescope snapshot restore  dist/snapshot.tar.gz --to restored/
```

`validate` and `inspect` re-run every guard above; `restore` extracts the
JSON members into a directory after validation passes.

## Re-projecting a committed generation (SNAP-08)

Publication's read-only consumer path (issue #457) turns a committed
generation back into the site without touching storage:

```sh
huddlescope snapshot resolve                      # newest eligible committed generation (pinned digest)
huddlescope snapshot fetch sha256:<digest> --output dist/snapshot.tar.gz --expected-sha256 <sha>
huddlescope snapshot validate dist/snapshot.tar.gz
huddlescope snapshot project dist/snapshot.tar.gz --data-dir web/data --media-dir web/static/media
```

`snapshot project` re-runs the producer's projection (same scoring engine,
competition registry and source registry from the site revision's `conf/`)
over the committed state, then lets the committed state win over anything
recomputed: rank order, score, trend, evidence, coverage terms, summary,
publishers, the story page's article listing, page status/aliases and the
representative image with its prepared variants (`--media-dir` places the
content-addressed members). It writes `homepage.json`, `feeds.json`,
`heartbeat.json` and `sources.json` — the exact data files Hugo renders.
`scripts/site-build.sh` detects a v1 artifact and drives this path end to
end, including the rendered-site checks.