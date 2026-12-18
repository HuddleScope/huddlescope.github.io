# Reference catalogs

Issue #312 (ML-07). Reference catalogs are small per-league datasets: teams with stable IDs, the league's conferences
and divisions, and seasonal affiliations. They are generated and verified by the `huddlescope catalog` commands and
published as GitHub Release assets. They are never committed to Git and never loaded into Turso. Git keeps only the
code, the curated configuration (`conf/leagues.yaml`, `conf/teams/`) and test fixtures.

## Files

One directory per league and season:

| File | Content |
|---|---|
| `teams.json` | `schema_version`, `league`, `season`, the `competition` (name, parent, conferences, divisions) and its `teams` |
| `manifest.json` | `kind`, `schema_version`, `league`, `season`, `tag`, `content_digest`, record counts, the data files with size and SHA-256, the `sources` with their license, and the generator and source revision |
| `SHA256SUMS` | `sha256sum -c` input covering `teams.json` and `manifest.json` |

Each team carries its stable `id` (`nfl:detroit-lions`, `ncaa:<key>`), `slug`, names, abbreviation, aliases, its
`league`, the `conference` and `division` IDs for the catalog season, and every recorded `affiliations` entry. An NCAA
team keeps its `ncaa:<key>` identity across FBS/FCS reclassification and conference moves. Only its affiliations
change, so it appears in the FBS catalog of one season and the FCS catalog of another under the same ID.

A team belongs to a league's catalog for a season when its affiliation for that season names the league. Without an
affiliation for that season, it belongs when it plays in the league now. Without an affiliation, a configured division
label (`afc east`) is resolved to the league's conference and division IDs by ID or name.

The catalogs hold no personal data. Person records wait for the global person identity (#376).

## Building

```bash
huddlescope catalog build                     # active leagues, latest configured season, into dist/catalog/
huddlescope catalog build --league nfl --season 2026 --out /var/lib/huddlescope/catalog
huddlescope catalog build -o json --revision "$(git rev-parse HEAD)"
```

The build is offline (no database, no network). Each league is built independently:

1. The provider returns the league's teams for the season. Without `--season`, the season is the last one configured
   for the league in `conf/leagues.yaml`, or else for its nearest grouping (NCAA).
2. The records are normalized (sorted by ID, aliases de-duplicated) so the same input always produces the same bytes.
3. The records are validated: namespaced, unique IDs, unique slugs, names, the right league. At least one source must
   be recorded, each with a license. No file may exceed 8 MiB or contain secret-like content (GitHub or cloud tokens,
   private keys, JWTs, `libsql://` URLs, `TURSO_*` names).
4. The files are written to a hidden staging directory next to the target and verified there. Only then do they
   replace `--out/<league>/`.

A league whose provider fails, returns no teams or returns invalid records is reported as `failed`. Its previous
catalog directory is left byte-for-byte untouched, the other leagues are still built, and the command exits 1. A
league whose content did not change is reported as `unchanged` and nothing is rewritten.

## Verifying

```bash
huddlescope catalog verify dist/catalog        # every league directory
huddlescope catalog verify dist/catalog/nfl    # one catalog
sha256sum -c SHA256SUMS                        # without HuddleScope
```

`verify` checks the manifest kind and schema version, rejects unknown fields, and checks every listed file's size and
SHA-256, `SHA256SUMS`, the content digest and the tag derived from it, the record count, the team records and the
source licenses. It also scans every file for secret-like content. It reads each file with a size limit, so a corrupt
or oversized asset cannot exhaust memory on a Raspberry Pi. A consumer loads only the league files it uses.

## Publication

`.github/workflows/catalog-release.yml` runs weekly and on demand. You can pass `leagues` and `season` as inputs.

- The **build** job checks out `main`, builds the catalogs, verifies them and uploads them as a run artifact. It has
  `contents: read` and no secrets.
- The **publish** job verifies the downloaded bytes again. Then, for each league, it creates a release under the tag
  `catalog-<league>-<season>-<first 12 hex of the content digest>`, with the three files as assets. It is the only job
  with `contents: write`.

Tags are content-addressed. An unchanged catalog maps to a tag that already exists and is skipped, so a release is
only published when the content changes. Catalog releases are created with `--prerelease --latest=false`, so they never
become the repository's latest release. Their `catalog-*` tags never match the `v*` tags that trigger
`build-and-release.yaml`, and no workflow runs on release events. A failed league publishes nothing and never deletes an
earlier release. The run still publishes the other leagues, then fails so the failure is visible. Nothing is committed
to Git and no pull request is opened.

### Pinning and offline use

A tag identifies one exact catalog. To fetch and check one by hand:

```bash
gh release download catalog-nfl-2026-<digest> --repo HuddleScope/huddlescope.github.io --dir catalog/nfl
huddlescope catalog verify catalog/nfl
```

### Pulling with `huddlescope entities` (issue #377)

The automated consumer path is the `entities` command group:

```bash
huddlescope entities pull                      # active leagues, newest release, into the cache
huddlescope entities pull --league nfl --season 2026 --cache /var/lib/huddlescope/catalog-cache
huddlescope entities validate --cache /var/lib/huddlescope/catalog-cache   # offline
huddlescope entities status   --cache /var/lib/huddlescope/catalog-cache   # offline
```

- **Cache layout:** one verified catalog directory per league plus an `index.json` recording each league's tag, content
  digest and pull time. The cache is runtime state on the host — it is never committed to Git and never loaded into
  Turso. `HSC_CATALOG_CACHE` and `HSC_CATALOG_REPO` set the defaults for runners; `--repo`/`--api-base` point at a
  mirror or enterprise instance.
- **Pull** is the only network step: it lists the repository's releases, picks the newest `catalog-<league>-*` tag (or
  the pinned `--season`), downloads the release assets and verifies them in a staging directory before they are
  swapped into place. A league whose content is unchanged is reported `unchanged` and is not rewritten.
- **Failure keeps the last known good catalog.** A download that fails checksums, schema validation or the tag check
  never replaces the cached catalog, byte for byte. A league with no release (`missing`) or a failed pull (`failed`)
  is reported and the other leagues are unaffected; the command exits 1 only when a league ends with no valid catalog
  at all. Consumers of a degraded league skip it or serve the cached one — they never block on the network.
- **Offline by design.** `validate` and `status` never touch the network, and after one successful pull the ingest
  needs no network for catalog data: the same behavior runs on the primary and the backup runner.

An optional `HSC_CATALOG_GH_TOKEN` authenticates the GitHub API calls (public pulls need no token).

## Providers and licenses

Catalogs come from a `catalog.Provider` (`internal/catalog`), and every provider records its source and license in the
manifest. The only provider today is the curated configuration in this repository (MIT, see `LICENSE`).

External directories need a provider each. Candidates are nflverse, official CFL league and team directories, official
school and conference directories, and CollegeFootballData's free tier. Add one only after its redistribution terms and
quotas have been reviewed and recorded as its `Source.License`. Never add one that depends on paid access. A provider
must return only the fields above, never unnecessary personal data. When it fails, the last good catalog is kept as
described in [Building](#building).
