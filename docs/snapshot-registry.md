# Snapshot registry distribution (SNAP-06, issue #455)

The JSON-only v1 snapshot artifact built by SNAP-05 (`snapshot validate /
inspect / restore`, [docs/versioned-json-snapshots.md](versioned-json-snapshots.md))
is distributed through a **registry-backed publisher**: GHCR OCI artifacts
under the dedicated package `ghcr.io/huddlescope/site-snapshot`. No news
data is ever committed to Git; the registry is the distribution channel and
the storage of record for downstream consumers (the site builder, mirrors,
the Raspberry Pi backup host).

Implementation: `internal/snapshotregistry` (client, publisher, resolver,
retention) + `snapshot publish / resolve / cleanup` CLI subcommands +
`.github/workflows/snapshot-publish.yml` and `.github/workflows/snapshot-cleanup.yml`.

## Contents

- [Package naming, media types and limits](#package-naming-media-types-and-limits)
- [What is stored per generation](#what-is-stored-per-generation)
- [Publishing (`snapshot publish`)](#publishing-snapshot-publish)
- [Resolving (`snapshot resolve`)](#resolving-snapshot-resolve)
- [Credentials (least privilege)](#credentials-least-privilege)
- [Retention: 14 days, application-level (issue #455)](#retention-14-days-application-level-issue-455)
- [Fallback, recovery and honesty](#fallback-recovery-and-honesty)
- [Measuring](#measuring)

## Package naming, media types and limits

| Fact | Value | Source |
|---|---|---|
| Package | `ghcr.io/huddlescope/site-snapshot` (lowercase namespace/name, derived from the image reference) | GHCR naming rules |
| Manifest | OCI image manifest v1 (`application/vnd.oci.image.manifest.v1+json`) with annotations | OCI spec / GHCR supports OCI manifests + annotations |
| Config layer | empty `{}` (`application/vnd.oci.image.config.v1+json`) — fixed digest, deterministic | OCI spec |
| Artifact layer | `application/vnd.huddlescope.snapshot.v1.tar+gzip` (the SNAP-05 `.tar.gz`) | this repo |
| Layer limit | 10 GB per layer, 10-minute upload timeout | [GHCR container registry docs](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry) |
| Package visibility | private by default; **public packages are free** (storage + transfer) and the container registry's storage/bandwidth is currently free | [GHCR billing docs](https://docs.github.com/en/billing/concepts/product-billing/github-packages) |
| Private quota | shared with Actions artifacts (free plan: 500 MB); **no payment method ⇒ usage is blocked, never silently overage-billed** | GHCR billing docs |

The package should be created **public** (the artifact is public data only):
public packages are free, avoid the private-quota accounting entirely, and
still require auth for pushes. A private package works too — consumers then
need `read:packages` — but there is no reason to pay the quota.

## What is stored per generation

The OCI manifest annotations carry the trusted producer record
(`com.huddlescope.snapshot.*`):

- `generation-id` — the logical content identity (SNAP-05 generation ID).
- `state-revision` — the committed state revision hash.
- `generated-at`, `data-as-of`, `expires-at` — committed timestamps
  (RFC3339 UTC). `data-as-of` is the ordering key; `expires-at` is the hard
  expiry (generation + 14 days).
- `schema-version` — pinned contract identity (`1`). A consumer rejects any
  other schema, whatever the tag says.
- `archive-sha256`, `archive-size` — the exact artifact checksum/size.
- `empty-reason`, `producer-host`, plus the OCI standard `created`
  (the committed generation time — **not** the wall-clock push time, so
  republishing the same committed state reproduces byte-identical manifest
  bytes and therefore the same digest), `source`, `description`, `licenses`.

Tags: `g-<generation-id-prefix>` and `r-<state-revision>` are immutable
pointers, plus `latest` as a convenience pointer **only**. The mutable tag
is never the ordering or commit guarantee.

## Publishing (`snapshot publish`)

`snapshot publish <artifact.tar.gz>` is fail-closed end to end:

1. The artifact passes the full SNAP-05 semantic validation (whitelist,
   path traversal, symlinks, bombs, IDs, references, date ordering,
   freshness, ranks) **before anything is sent**.
2. The manifest is rendered deterministically from the producer record; the
   same artifact always yields the same digest, so **retrying the same
   digest is idempotent** (the registry already holds it ⇒ a no-op receipt).
3. If the registry already holds a **newer** committed generation (ordered
   by `dataAsOf`, then `generatedAt`, then `generationId`), the push is
   refused with `ErrStalePublish`. A delayed upload from an expired or
   superseded lease holder carries older producer metadata and can never
   displace newer content. `--force` is the only override.
4. After the put, the manifest and the blob are **read back** and their
   checksums re-verified. Delivery is confirmed only by that verified
   receipt (`Receipt{Digest, GenerationID, ArchiveSHA256, ...}`); a registry
   outage or a corrupt upload never produces one and never marks delivery
   confirmed.

The publisher is used identically by the primary host (Pi/macOS/Linux) and
by the scheduled Actions backup (`snapshot-publish.yml`), so either can feed
the registry; the stale guard and the storage-side lease fence (SNAP-04)
keep them from conflicting.

## Resolving (`snapshot resolve`)

`snapshot resolve` lists every tag, parses each manifest, keeps only
**eligible** generations (pinned schema `1`, coherent dates, hard expiry
still in the future) and picks the highest by the order key
`(dataAsOf, generatedAt, generationId)`. It never trusts a tag: a rogue or
delayed writer that force-pushes older content under `latest` cannot change
what resolves. `resolve --out <dir>` then pulls the winner **pinned to its
verified digest**, validates the archive again and restores it.

Downloads (`Pull`) check three things before the bytes are usable: the
manifest hashes to the requested digest, the layer digest matches the
pinned `archive-sha256`, and the blob re-hashes to the pinned value with
the pinned size. A tag is never substituted mid-run; a corrupted upload
fails closed instead of entering use.

## Credentials (least privilege)

GHCR supports **classic PATs only** for package auth
([docs](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry)):

- **Publish**: `HSC_GHCR_USER` + `HSC_GHCR_TOKEN` — a classic PAT with
  `write:packages` **only** (no `repo` scope). Create it at
  <https://github.com/settings/tokens/new?scopes=write:packages> and store
  it as the repo/org secret `HSC_GHCR_TOKEN`. Rotate quarterly.
- **Cleanup**: the same PAT needs `read:packages` + `delete:packages`
  (still no `repo` scope).
- **In Actions**: the workflow's `GITHUB_TOKEN` (with `packages: write`)
  can publish to and delete versions of packages linked to this repository —
  the documented Actions path; REST deletes via `GITHUB_TOKEN` require
  admin permission to the package (public preview), which repo-linked
  packages grant by default. The workflows prefer the scoped PAT secrets
  when present and fall back to `GITHUB_TOKEN`.
- The token is injected only as the command's environment; it is never
  echoed, never written to artifacts or summaries, and never granted
  broadly. Only approved writers (this repo's workflows and the operator's
  PAT) push.

## Retention: 14 days, application-level (issue #455)

GHCR has **no native TTL** for container packages, so retention is an
application policy applied through the GitHub REST packages API
(`GET/DELETE /orgs/huddlescope/packages/container/site-snapshot/versions`):

- **Age is measured from the generation** — the manifest's `data-as-of`
  annotation when readable, falling back to the version's `created-at` for
  manifests that cannot be read. A version is a candidate only when its age
  **strictly exceeds** the window (default 14 days, `--older-than`).
- **Hard-expiry protection**: a version whose `expires-at` annotation has
  not passed yet is never deleted, whatever its age says — in-flight
  consumers inside the hard expiry rules are protected.
- **Tagged and untagged manifests** are both considered: the package version
  (manifest + its tags) is the unit of deletion. Shared blobs are reclaimed
  by GHCR's asynchronous GC; the sweep never tries to delete blobs itself.
- **Deletion semantics**: deleting a version of a private package is
  always allowed; of a public package, allowed unless that version exceeds
  5,000 downloads (the snapshot package is expected to stay far below).
  Deleted versions are restorable within 30 days while the namespace is
  available ([docs](https://docs.github.com/en/packages/learn-github-packages/deleting-and-restoring-a-package)).
- **Dry-run by default**: `snapshot cleanup` plans and prints the candidate
  list with evidence (generation, age, reason) and deletes nothing;
  `--apply` is the only path that deletes. The scheduled workflow applies
  the standing policy automatically; a manual dispatch is a dry-run unless
  the operator sets `apply=true` (same convention as `retention.yml`).
- **Verification + alerts**: after deleting, the sweep re-lists versions and
  confirms each deletion (or reports it as pending while GHCR's GC catches
  up). Any unconfirmed deletion makes the run exit non-zero, failing the
  workflow — repo notification settings turn that into the alert.
- **Scope**: the client is constructed for exactly one package; the REST
  paths are hard-scoped to `site-snapshot`. CLI images and unrelated
  packages are untouched by construction, and the sweep never deletes
  package versions it did not list itself.

## Fallback, recovery and honesty

- If the registry is unreachable, nothing is confirmed: the export spool
  (SNAP-04) keeps the pending generation and `snapshot publish` is retried
  with the same artifact — the same digest, idempotently.
- Consumers that cannot reach the registry keep serving the **last deployed
  site** with honest timestamps (`dataAsOf`, `expiresAt` from the last
  verified artifact); they never fabricate freshness.
- A pulled artifact that fails validation is quarantined, not deployed: the
  digest pin is verified before the archive is unpacked, and the SNAP-05
  validator runs again on restore.

## Measuring

```sh
# Build and run the registry tests offline (fake registry + protocol sim).
go test ./internal/snapshotregistry/ ./internal/cli/ -run 'Snapshot|GHCR|Cleanup|Publish|Resolve|Pull'

# Publish a locally built artifact (scoped PAT required).
HSC_GHCR_USER=bot HSC_GHCR_TOKEN=*** ./dist/huddlescope snapshot publish dist/snapshot.tar.gz

# Show what the registry resolves to (never the mutable tag).
./dist/huddlescope snapshot resolve

# Download exactly the resolved bytes, pinned to the verified digest.
./dist/huddlescope snapshot fetch sha256:<digest> --output dist/snapshot.tar.gz --expected-sha256 <sha>

# Re-project a committed generation into the site data files (read-only).
./dist/huddlescope snapshot project dist/snapshot.tar.gz --data-dir web/data --media-dir web/static/media

# Read / record the durable last-deployed binding (monotonic put).
./dist/huddlescope snapshot binding get
./dist/huddlescope snapshot binding put --digest sha256:<digest> --generation-id <gen> \
  --data-as-of <rfc3339> --source-commit <sha> --run-id <run>

# Plan (default) and then apply the retention sweep.
./dist/huddlescope snapshot cleanup
./dist/huddlescope snapshot cleanup --apply

# Restore the resolved generation into a directory.
./dist/huddlescope snapshot resolve --out /tmp/snapshot-restore
```