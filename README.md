# huddlescope.github.io

HuddleScope is an independent, non-commercial football news aggregator (NFL,
CFL, NCAA FBS/FCS, UFL). A Go engine ingests RSS feeds into Turso, groups
articles into stories, ranks them, and publishes an immutable JSON snapshot
that a Hugo site renders on GitHub Pages.

**Documentation index: [docs/README.md](docs/README.md)** ·
Operations: [docs/ops-runbook.md](docs/ops-runbook.md)

## Contents

- [How it works](#how-it-works)
- [Repository layout](#repository-layout)
- [Development](#development)
- [CLI overview](#cli-overview)
- [Make targets](#make-targets)
- [Configuration](#configuration)
- [Sources](#sources)
- [Website (Hugo)](#website-hugo)
- [Publication](#publication)
- [Releases and Docker](#releases-and-docker)
- [Legal and privacy](#legal-and-privacy)

## How it works

```
Primary ingest (Raspberry Pi / VPS, every 30 min)
  RSS ──► huddlescope ingest run ──► Turso

Publication (GitHub Actions, dispatched every 30 min by a Cloudflare Worker)
  supervisor: backup ingest if Turso is stale ──► export ──► v1 JSON snapshot ──► GHCR
  publish:    resolve + fetch snapshot ──► gate ──► Hugo build ──► verify
  deploy:     GitHub Pages ──► record the deploy binding ──► live smoke test
```

- **Ingestion** admits each entry through the NFL relevance gate and the
  competition classifier, then commits each generation atomically.
- **Export** clusters, scores and ranks the stored stories and writes a
  versioned, JSON-only snapshot ([ADR-0001](docs/adr/0001-json-snapshot-contract.md)).
- **Publication** never reads Turso. It renders exactly the snapshot it
  fetched from GHCR, pinned by digest.

The engine is layered: domain models and interfaces in `internal/domain`,
orchestration in `internal/application`, and pluggable adapters (RSS,
storage, Hugo, media) in `internal/adapters`. Adapters can be swapped
without touching the core logic.

## Repository layout

| Path | Contents |
|------|----------|
| `cmd/huddlescope` | The single CLI binary |
| `internal/domain` | Domain models and interfaces |
| `internal/application` | Orchestration and business logic |
| `internal/adapters` | RSS, storage (memory, SQLite file, Turso), Hugo, media, heartbeat adapters |
| `internal/snapshotcontract`, `internal/snapshotv1`, `internal/snapshotregistry` | Snapshot contract, v1 artifact, GHCR registry |
| `internal/config` | Configuration loading and validation |
| `internal/cli`, `internal/runner` | CLI commands and the pipeline runner |
| `internal/adapters/storage/sqlite/migrations` | SQLite/Turso schema migrations |
| `conf/` | Sources, teams, leagues and tuning (YAML) |
| `schema/snapshot/v1` | JSON Schema of the snapshot contract |
| `web/` | Hugo site |
| `scheduler/` | Cloudflare Worker cron dispatcher |
| `deploy/`, `scripts/` | Deployment examples and helper scripts |
| `docs/` | Documentation ([index](docs/README.md)) |

## Development

### Prerequisites

- Go 1.27.4+ (`go.mod` declares `go 1.27.4`)
- Node.js 20+ (only for `scheduler/`)
- Make
- Hugo is **not** required: it is pinned in `tools/hugo/go.mod` and run
  through `scripts/hugo.sh` (`go tool`), the same version CI uses. The first
  build compiles it (about a minute). `HUGO=hugo make site` uses a system
  install instead.

### Setup, build and check

```sh
git clone https://github.com/HuddleScope/huddlescope.github.io.git
cd huddlescope.github.io
cp .env.example .env    # optional: defaults work for local development

make build              # binary in dist/huddlescope
make check              # fmt, lint, test, coverage gate, security (what CI runs)
```

To run the CI checks one by one, see [.local-checks.md](.local-checks.md).

### Run the pipeline locally

```sh
./dist/huddlescope ingest run                    # fetch feeds and store stories
./dist/huddlescope ingest run --league cfl       # one league only (not a full ingest)
./dist/huddlescope export run                    # write the site data to web/data/
make site-watch                                  # Hugo server on http://localhost:1313
```

The local default backend is `memory`. Use `HSC_STORAGE_BACKEND=sqlite-file`
to keep data between runs.

### Version stamp

The binary is static (`CGO_ENABLED=0`, `-trimpath`) and stamped at build time:

```sh
$ ./dist/huddlescope version
huddlescope version 0.3.0
revision 8ccf026
built 2026-11-25T10:53:29Z
linux/amd64
```

The stamp can be overridden, which is useful for reproducible builds and
cross-compiles. By default the version comes from the tag (or `git describe`,
or `sha-<short>`) and the time from the HEAD commit (honoring
`SOURCE_DATE_EPOCH`):

```sh
make build VERSION=0.3.0 COMMIT=8ccf026 BUILT_AT=2026-11-25T00:00:00Z GOOS=linux GOARCH=arm64
make cross-build        # linux amd64/arm64/armv7l + darwin/arm64
```

### Scheduler (Cloudflare Worker)

```sh
cd scheduler
npm install
npm test
npm run dev             # local; deploy with `wrangler deploy`
```

See [scheduler/README.md](scheduler/README.md) and
[docs/worker-deployment.md](docs/worker-deployment.md).

## CLI overview

Everything runs through one binary. `huddlescope <command> --help` lists the
flags of each command.

| Command | What it does | Docs |
|---------|--------------|------|
| `ingest run` | Fetch feeds, admit entries, commit one generation | [in-memory-ingest](docs/in-memory-ingest.md), [generation commit](docs/transactional-generation-commit.md) |
| `ingest should-run` | Cron-ready freshness decision (`--stale-after 75m --output json`) | [runbook](docs/ops-runbook.md) |
| `ingest status`, `ingest sources` | Run history and per-source feed health | [runbook](docs/ops-runbook.md) |
| `ingest sources check --source <id>` | Reproduce one feed request exactly as ingestion sends it | [runbook](docs/ops-runbook.md) |
| `export run` | Cluster, score and rank; write site data and (`--json-artifact`) the v1 snapshot | [versioned-json-snapshots](docs/versioned-json-snapshots.md) |
| `export audit` | Compare a recomputed export with the deployed snapshot (read-only) | [evidence-recompute](docs/evidence-recompute.md) |
| `snapshot validate / inspect / restore / project` | Offline operations on a v1 snapshot artifact | [versioned-json-snapshots](docs/versioned-json-snapshots.md) |
| `snapshot publish / resolve / fetch / cleanup / binding` | GHCR distribution and the last-deployed binding | [snapshot-registry](docs/snapshot-registry.md) |
| `relevance shadow` | Classify a feed's live entries without storing anything | [nfl-relevance-rollout](docs/nfl-relevance-rollout.md) |
| `relevance explain / trace` | Why one article would be admitted or withheld | [admission-diagnostics](docs/admission-diagnostics.md) |
| `relevance reclassify` | Re-run the gate over stored stories (dry run by default, reversible) | [reclassify](docs/reclassify.md) |
| `storage memberships` | Migrate stored news to league-aware records | [league-storage](docs/league-storage.md) |
| `storage timestamps / window` | Audit timestamps; report the content window | [publication-timestamps](docs/publication-timestamps.md), [runbook](docs/ops-runbook.md#routine-content-window-issue-427) |
| `catalog build / verify` | Per-league reference catalogs (release assets) | [reference-catalogs](docs/reference-catalogs.md) |
| `cluster eval` | Score clustering against the labelled corpus (`--gate` for CI) | [clustering](docs/clustering.md) |
| `rank`, `people`, `tags` | Inspect ranking, people extraction and topic tags | [scoring](docs/scoring.md), [runbook](docs/ops-runbook.md) |
| `heartbeat check` | Heartbeat staleness (`--stale-after 90m`) | [README-heartbeat](web/README-heartbeat.md) |
| `retention` | Archive and delete expired rows | [runbook](docs/ops-runbook.md) |
| `publish verify-html` | Check the rendered site against the snapshot | [runbook](docs/ops-runbook.md) |
| `config check` | Validate and print the configuration, secrets redacted | — |

## Make targets

`make help` lists them all.

| Target | What it does |
|--------|--------------|
| `make build` | Stamped static binary in `dist/` |
| `make cross-build` | Release matrix (linux amd64/arm64/armv7l, darwin/arm64) |
| `make check` | fmt, lint, test, coverage gate, security |
| `make fmt` / `make lint` | gofmt / golangci-lint |
| `make tools` | Install the pinned golangci-lint, gosec and govulncheck (`tools/ci-tools.txt`) |
| `make test` | `go vet`, then the suite once with race detector and coverage (writes `coverage.out`, `test-events.jsonl`) |
| `make coverage` | Run the suite and print per-function coverage |
| `make check-coverage` | Coverage gate: ≥ 80% application/config/domain, ≥ 70% other internal packages ([methodology](docs/coverage-methodology.md)) |
| `make check-coverage-report` | Same gate from the reports `make test` wrote (CI) |
| `make security` | gosec and govulncheck |
| `make e2e` | Offline end-to-end matrix (`e2e`-tagged tests; `make test` does not run them). Reuse a build with `E2E_BINARY=$PWD/dist/huddlescope` |
| `make docker-build` | Build the runtime image locally |
| `make site` | Local development build of `web/` in place (not for publication) |
| `make site-build SNAPSHOT=<archive>` | Production build: renders only a validated snapshot into a clean `web/public/` |
| `make site-test` | Fixture verification in a temporary directory |
| `make site-build-test` | Tests of the production build (synthetic snapshots, offline) |
| `make site-watch` | Hugo dev server |
| `make css-check` | Validate the CSS design tokens ([web/README-site.md](web/README-site.md)) |
| `make visual-test` | Visual regression tests ([visual-testing](docs/visual-testing.md)) |
| `make release-gate` | Production release gate ([release-gate](docs/release-gate.md)) |
| `make clean` | Remove build artifacts |

## Configuration

Settings are resolved in this order: **CLI flags > environment variables >
`--config` file (`.env` format) > defaults.** The full, commented list of
variables is [.env.example](.env.example).

### Main environment variables

| Variable | Default | Description |
|----------|---------|-------------|
| `HSC_ENV` | `dev` | `dev` or `production` (see [Production mode](#production-mode)) |
| `HSC_STORAGE_BACKEND` | `memory` | `memory`, `sqlite-file` or `turso` |
| `TURSO_DATABASE_URL`, `TURSO_AUTH_TOKEN` | — | Turso credentials (required in production) |
| `HSC_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `HSC_JSON_LOG` | `false` | Single-line JSON run log (no secrets) |
| `HSC_REQUEST_TIMEOUT` | `30s` | Feed request timeout |
| `HSC_FETCH_CONCURRENCY` | `4` | Feeds fetched at the same time during an ingest cycle (1 = strictly sequential, max 32). Feeds that share a host stay rate-limited, so raising it never makes HuddleScope louder to one publisher ([ingest-fetch-concurrency](docs/ingest-fetch-concurrency.md)) |
| `HSC_USER_AGENT` | `HuddleScope/0.1 (+https://huddlescope.github.io)` | Default feed User-Agent. Must identify HuddleScope honestly: browser identities are rejected |
| `HSC_FEED_ACCEPT` | RSS/Atom/XML list | Default feed `Accept` header |
| `HSC_LOOKBACK` | `24h` | Lookback window for incremental ingestion |
| `HSC_PUBLICATION_SKEW` | `5m` | Entries further in the future are withheld ([publication-timestamps](docs/publication-timestamps.md)) |
| `HSC_RUNNER_ORIGIN` | `local` | Origin recorded on ingest runs (`vps`, `raspberry`, `github-backup`) |
| `HSC_PUBLISH_SITE_DATA` | `auto` | `web/data` writes: `auto` (dev writes, production skips), `true`, `false` |
| `HSC_HUGO_BASE_URL` | `https://huddlescope.github.io/` | Base URL of the site |
| `HSC_WORKING_SET_MAX_*` | domain defaults | Capacity guardrails of the working-set load ([working-set](docs/working-set.md)) |

### Configuration files

Each file has a `HSC_*_FILE` variable. A missing file keeps the behavior noted.

| Variable | Default | Contents | If missing |
|----------|---------|----------|------------|
| `HSC_SOURCES_FILE` | `conf/sources/` | Feed registry, one YAML per league ([conf/sources/README.md](conf/sources/README.md)) | `ingest` fails |
| `HSC_TEAMS_FILE` | `conf/teams/` | Teams of every competition, one YAML per league ([conf/teams/README.md](conf/teams/README.md), [team-identity](docs/team-identity.md)) | — |
| `HSC_LEAGUES_FILE` | `conf/leagues.yaml` | Competition registry ([leagues](docs/leagues.md)) | Legacy NFL-only mode |
| `HSC_RELEVANCE_FILE` | `conf/nfl_relevance.yaml` | NFL relevance ruleset ([nfl-relevance](docs/nfl-relevance.md)) | Every entry is withheld |
| `HSC_COMPETITION_RULES_FILE` | `conf/competition_rules.yaml` | Competition classifier ([competition-classifier](docs/competition-classifier.md)) | NFL gate only |
| `HSC_EVIDENCE_FILE` | `conf/evidence.yaml` | Evidence ruleset ([evidence](docs/evidence.md)) | Evidence is `unknown` |
| `HSC_CLUSTERING_FILE` | `conf/clustering.yaml` | Clustering tuning ([clustering](docs/clustering.md)) | Pre-#268 clusterer |
| `HSC_SCORING_FILE` | `conf/scoring.yaml` | Ranking knobs ([scoring](docs/scoring.md)) | Built-in defaults |
| `HSC_MEDIA_FILE` | `conf/media.yaml` | Image preparation limits ([image-policy](docs/image-policy.md#prepared-thumbnails)) | Built-in defaults |
| `HSC_ENTITIES_FILE` | `conf/entities.yaml` | People extraction tuning ([entity-registry](docs/entity-registry.md)) | — |

Explicitly set input paths must be absolute. In production, output paths
must be absolute too.

### Production mode

`HSC_ENV=production` requires:

- `HSC_STORAGE_BACKEND` set to `turso` or `sqlite-file` (not `memory`);
- `TURSO_DATABASE_URL` and `TURSO_AUTH_TOKEN`.

A missing or invalid value fails at startup with one error listing every
problem, before anything is written.

The binary runs fine outside this repository (a VPS or a Raspberry Pi with
Turso as the shared store). See [docs/portable-deployment.md](docs/portable-deployment.md)
and [docs/systemd-deployment.md](docs/systemd-deployment.md).
`scripts/install-config.sh` installs a deployment config with `0600`
permissions.

### Secrets

- Tokens are never logged. `huddlescope config check` prints them as `***`.
- JSON serialization of the config never includes secrets.
- `.env` is git-ignored.

## Sources

Feeds are configured in `conf/sources/`, one YAML file per league; every
`*.yaml` inside is loaded. Adding or removing a feed needs no code change.
Each endpoint is registered once, whatever the number of leagues it covers.

```yaml
sources:
  - id: espn-nfl
    name: ESPN — NFL
    publication: ESPN
    url: https://www.espn.com/espn/rss/nfl/news
    category: national
    enabled: true
    verification: confirmed_xml
    admission: nfl_dedicated
    admission_reason: ESPN NFL news section feed (/rss/nfl/); the publisher scopes it to the NFL
    priority: 1
    acceptable_use: allowed
    poll_interval: 1h
    license: "ESPN RSS terms: display feed content unmodified (headline, summary, URL), link to espn.com, no advertising in ESPN RSS content"
```

**Step-by-step onboarding checklist:
[docs/source-onboarding.md](docs/source-onboarding.md). Full field
reference: [conf/sources/README.md](conf/sources/README.md).** The legacy
`HSC_SOURCES` variable is deprecated (format in [.env.example](.env.example)).

### Fields (summary)

| Field | Required | Meaning |
|-------|----------|---------|
| `id` | yes | Unique, stable `snake_case` identifier |
| `name`, `url` | yes | Display name and HTTP(S) feed URL |
| `admission` | yes | `strict`, `nfl_dedicated` or `team_dedicated`, plus `admission_reason` for dedicated feeds ([policy](docs/nfl-admission-policy.md)) |
| `enabled` | | `false` skips the source without deleting it |
| `category` | | `draft`, `national`, `aggregator`, `all-sports`, `team-official` |
| `verification` | | How access was verified (never content scope); `requires_nfl_filter` forces `strict` |
| `publication` | | Publisher name for display |
| `priority`, `league_priority` | | Polling order (lower first; ties by ID), optionally per league (`{cfl: 1}`) |
| `team` | | Team of a team feed (abbreviation, slug or ID from `conf/teams/`) |
| `leagues`, `scope` | | Competitions the source may cover; `dedicated` or `mixed` |
| `language` | | BCP-47 tag (default `en`) |
| `timeout` | | HTTP timeout in seconds (0 = global) |
| `poll_interval` | | Minimum time between fetches (max `12h`). A source not due is listed as "Not due", not as failing |
| `max_entries` | | Keep at most this many items per fetch, newest first |
| `license`, `acceptable_use` | | License notes; `allowed`, `restricted` or `unknown` |
| `http` | | Request profile, only `user_agent` and `accept` (see below) |
| `images` | | Article image policy. Absent means no image is used ([image-policy](docs/image-policy.md)) |
| `logo` | | Publisher logo policy ([publisher-logos](docs/publisher-logos.md)) |

Coverage per league: [CFL](docs/cfl-coverage.md),
[NCAA FBS](docs/ncaa-fbs-coverage.md), [NCAA FCS](docs/ncaa-fcs-coverage.md),
[UFL](docs/ufl-coverage.md). Disabled feeds and why:
[feed-access-audit](docs/feed-access-audit.md).

### Feed request profiles

Every feed request sends a User-Agent and an Accept header, and nothing else
apart from conditional GET validators. Each header comes from the first level
that sets it:

1. the source's `http:` block in `conf/sources/`;
2. the global defaults `HSC_USER_AGENT` and `HSC_FEED_ACCEPT`;
3. the built-in profile: `HuddleScope/0.1 (+https://huddlescope.github.io)` and
   `application/rss+xml, application/atom+xml, application/xml;q=0.9, text/xml;q=0.8, */*;q=0.5`.

```yaml
  - id: example-publisher
    url: https://publisher.example/feed.xml
    http:
      # Only when the publisher documents this requirement (record the
      # evidence in docs/feed-access-audit.md)
      accept: application/rss+xml
```

Use overrides only for requirements the publisher documents, and keep one
identity per source. Validation rejects other keys (cookies, authorization,
arbitrary headers), control characters, values over 512 characters, Accept
values that are not media ranges, and browser User-Agents. HuddleScope never
switches profiles automatically when a feed answers with a block or a
challenge.

Ingestion and the feed validator resolve the profile with the same code.
ETag/Last-Modified validators are cached per URL and profile, and dropped when
a redirect goes to another host. To reproduce how ingestion reaches one
source, run `huddlescope ingest sources check --source <id>` (see
[Reproducing one source](docs/ops-runbook.md#reproducing-one-source-ingest-sources-check)).

### Acceptable use

- **Allowed**: RSS/Atom syndication is permitted; public content may be
  cached and displayed.
- **Restricted**: paywalled or subscription content. Set `enabled: false` so
  the feed is never fetched.

HuddleScope honors publisher terms of service and never attempts to bypass
access controls. Never hardcode credentials in a source.

## Website (Hugo)

The site is one all-football homepage plus one section per competition
(`/nfl/`, `/cfl/`, `/ncaa/fbs/`, ...), built only from the snapshot. Story,
people and team pages are generated by Hugo content adapters
(`_content.gotmpl`), not by Markdown files.

| Path | Contents |
|------|----------|
| `web/content/` | Hand-written pages (`about.md`, sections) and content adapters |
| `web/layouts/` | Templates |
| `web/assets/css/main.css` | Styles: change the `--hs-*` tokens, not component colors (`make css-check`) |
| `web/static/js/main.js` | Minimal JS, no tracking |
| `web/data/` | Site data written by export/projection (git-ignored) |
| `web/fixtures/` | Fixture data used by the tests |

More: [web/README-site.md](web/README-site.md) (templates and design),
[web/README-data.md](web/README-data.md) (data files),
[docs/site-sections.md](docs/site-sections.md),
[docs/rss-publication.md](docs/rss-publication.md).

## Publication

`.github/workflows/publish-site.yml` is the only production publication path.
It is dispatched every 30 minutes by the Cloudflare Worker, after every
successful CI run on `main`, or by hand. Pull requests never deploy;
`site.yml` only verifies fixtures.

It runs three jobs:

1. **supervisor** (the only job with Turso credentials): runs a backup ingest
   when Turso is stale (> 75 min), exports, builds the v1 JSON snapshot,
   validates it and publishes it to GHCR.
2. **publish** (read-only): resolves the newest eligible generation, fetches
   it by digest, compares it with the last-deployed binding, re-projects it
   into a clean workspace, builds Hugo and verifies the rendered HTML.
3. **deploy**: re-checks the binding, deploys to Pages, records the new
   binding and runs the live smoke test.

The gate never deploys older data over newer data. Identical data from a
newer commit (a frontend-only merge) is deployed; identical data and commit
is skipped. Any failure keeps the last good deployment live.

**Where things live.** Git holds code, config and fixtures, never generated
news data. Turso holds news and ingest history. GHCR holds the snapshots
(14 days) and the last-deployed binding. Pages serves the HTML.

Manual runs, recovery by digest, credentials and failure diagnosis are in the
runbook: [Publication architecture at a glance](docs/ops-runbook.md#publication-architecture-at-a-glance).

## Releases and Docker

### Release binaries

`build-and-release.yaml` builds and uploads release assets on a `v*` tag. A
release is Linux-only (amd64, arm64, armv7l); a `darwin/arm64` artifact is
built but never attached. Binaries are static (checked with `readelf` in CI)
and each one is confirmed to target its own architecture by
`scripts/verify-elf-arch.sh`, which reads the ELF `e_machine` field. They embed
only non-secret build metadata. The tag must be a strict `X.Y.Z`
(`v1.2.3`): anything else fails the release, because
`scripts/deploy.sh` only installs a plain semver.

```sh
git tag -a v1.2.3 -m "huddlescope 1.2.3" && git push origin v1.2.3
```

Install that version on any Linux machine — the script picks the right asset
for the host and verifies it against `SHA256SUMS`:

```sh
sudo bash scripts/deploy.sh --version 1.2.3
```

Verify a download by hand:

```sh
sha256sum -c SHA256SUMS
```

### Docker image

The multi-stage `Dockerfile` produces a distroless image (static binary at
`/usr/local/bin/huddlescope`, non-root, CA certificates, no shell). No `.env`
or credential is baked in: configuration comes from environment variables
with the same precedence as the native binary.

Both published images are **multi-arch** (linux/amd64 + linux/arm64), so a
Raspberry Pi pulls a working image with a plain `docker pull` — no
`--platform` flag. The arm64 variant is cross-compiled by Go on the amd64
runner (the build stage is pinned to `--platform=$BUILDPLATFORM`), so no QEMU
emulation is involved, and each variant is verified to contain a matching-arch
binary by reading its ELF header.

| Tag | Published by | Meaning |
| --- | --- | --- |
| `latest` | every merge to `main` | tracks `main` |
| `sha-{short}` | every merge to `main` | immutable, one per commit |
| `v{semver}` | a `v*` tag push only | immutable; matches the release binaries |

```sh
docker pull ghcr.io/huddlescope/huddlescope.github.io:latest
docker run --rm \
  -e HSC_ENV=production \
  -e HSC_STORAGE_BACKEND=turso \
  -e TURSO_DATABASE_URL=... \
  -e TURSO_AUTH_TOKEN=... \
  ghcr.io/huddlescope/huddlescope.github.io:latest version
```

Pin a release exactly — the digest is recorded in that release's notes:

```sh
docker pull ghcr.io/huddlescope/huddlescope.github.io:v1.2.3
docker run --rm ghcr.io/huddlescope/huddlescope.github.io@sha256:... version
```

Oneshot usage and scheduling (cron, systemd timer):
[deploy/docker/README.md](deploy/docker/README.md).

## Legal and privacy

### Content

- No full copyrighted articles are stored or published: only metadata and
  short summaries ([editorial policy](docs/editorial-policy.md)).
- Only images a publisher attached to its own article are used, and only
  under that source's documented image policy. Thumbnails are prepared only
  when the policy explicitly allows copying (`delivery: copy`)
  ([image policy](docs/image-policy.md)).
- All data comes from publicly available RSS feeds. Users are responsible for
  complying with each source's terms of service.

### Privacy

- No external tracking scripts (Google Analytics, Facebook Pixel, ...).
- No cookies or persistent storage beyond browser caching.
- No user profiling or behavioral tracking.
