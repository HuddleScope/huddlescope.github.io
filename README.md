# huddlescope.github.io
HuddleScope — independent NFL news discovery and story aggregation (Go + Turso + Hugo).

## Purpose
This is a non-commercial, independent news aggregator for NFL-related content. The project's goal is to provide a clean, modular codebase for ingesting news feeds, storing stories, and exporting to Hugo-based static sites.

## Architecture
The application follows a layered architecture with clear separation of concerns:

- **cmd/huddlescope/** — Unified CLI entry point (subcommands: `ingest run`, `export`, `heartbeat check`, `config`)
- **internal/application/** — Business logic and orchestration
- **internal/domain/** — Core domain models and interfaces (Story, Source, FeedEntry)
- **internal/adapters/** — Pluggable implementations (RSS fetcher, storage backends, Hugo publisher)
- **internal/config/** — Configuration loading and validation (sources, teams)

The Go engine is independent of hosting, database, and rendering adapters. Adapters implement domain interfaces (Repository, FeedFetcher) to enable swapping storage or feed sources without affecting core logic.

## Repository Layout

| Path | Description |
|------|-------------|
| `cmd/huddlescope` | Unified CLI: `ingest run` (fetch RSS feeds and store stories), `export` (export stories to Hugo data), `heartbeat check` (heartbeat health/staleness), `config` (validate config) |
| `internal/domain` | Core domain models and interfaces |
| `internal/application` | Application orchestration and business logic |
| `internal/adapters/rss` | RSS feed fetching adapter |
| `internal/adapters/storage` | Storage adapters (in-memory, SQLite file, Turso) |
| `internal/adapters/hugo` | Hugo data/snapshot publisher adapter |
| `internal/adapters/publish` | Story publishing adapter |
| `internal/config` | Configuration loading and validation |
| `web/` | Hugo site source (see Website section below) |
| `scheduler/` | Cloudflare Worker cron dispatcher (HS-019) |
| `internal/adapters/storage/sqlite/migrations` | SQLite schema migrations |
| `docs/` | Project documentation |

## Development

### Prerequisites
- Go 1.27.4+ (go.mod declares `go 1.27.4`)
- Node.js 20+ (for scheduler/ worker)
- Make (optional; used for convenience targets)

### Clone and setup
```sh
git clone https://github.com/HuddleScope/huddlescope.github.io.git
cd huddlescope.github.io
cp .env.example .env
# Edit .env with your local values (optional; defaults will be used if omitted)
```

### Build Go binaries
```sh
make build
# Unified binary appears in dist/huddlescope
```

The binary is built static (`CGO_ENABLED=0`) with `-trimpath` and stamped at
build time with the version, commit, and a deterministic build-time stamp, so
`huddlescope version` reports exactly where it came from:

```sh
$ ./dist/huddlescope version
huddlescope version 0.3.0
revision 8ccf026
built 2026-11-25T10:53:29Z
linux/amd64
```

The stamp is overridable (useful for reproducible builds and cross-compiles):

```sh
# Override any of these; defaults resolve from the repo (tag -> git describe
# -> sha-<short>) and the HEAD commit timestamp (honoring SOURCE_DATE_EPOCH).
make build VERSION=0.3.0 COMMIT=8ccf026 BUILT_AT=2026-11-25T00:00:00Z GOOS=linux GOARCH=arm64

# Build the full release matrix (linux amd64/arm64/armv7l + darwin/arm64) into dist/
make cross-build
```

### Build scheduler worker
```sh
cd scheduler
npm install
# Local dev: npm run dev
# Deploy: wrangler deploy
```

### Run checks (CI pipeline)
```sh
make check
# Runs fmt, lint, test, coverage, security in sequence
```

### Run scheduler tests
```sh
cd scheduler
npm test
```

### Available Make targets

**Go targets**
- `make help` — Show all available targets
- `make fmt` — Format Go files with gofmt
- `make tools` — Install the pinned golangci-lint, gosec and govulncheck (`tools/ci-tools.txt`, the CI versions) into `~/go/bin`
- `make lint` — Run golangci-lint
- `make test` — Run the full `go vet ./...`, then the Go suite once with the race detector and coverage together; writes `coverage.out` and `test-events.jsonl`
- `make coverage` — Run the suite once (race + coverage) and print per-function coverage
- `make check-coverage` — Coverage gate (>= 80% application/config/domain, >= 70% other internal packages); runs the suite once itself
- `make check-coverage-report` — Same gate from the reports `make test` wrote; runs no tests (CI)
- `make security` — Run gosec and govulncheck
- `make build` — Build binaries to dist/ (stamped, static, -trimpath)
- `make cross-build` — Build the release matrix (linux amd64/arm64/armv7l + darwin/arm64)
- `make docker-build` — Build the huddlescope runtime image locally
- `make e2e` — Run the offline end-to-end matrix (every `e2e`-tagged test: binary, failover and guard suites; `make test` does NOT run them). Builds the CLI once, or reuses `E2E_BINARY=/abs/path` (verified against this checkout and platform)
- `make clean` — Remove build artifacts
- `make check` — Run fmt, lint, test (suite runs once), coverage gate from its reports, security

**Site targets**
- `make site` — Local development build of web/ in place (not for publication)
- `make site-build SNAPSHOT=<site-snapshot.tar.gz>` — Production build: renders only the validated snapshot into a clean web/public/ (fails without one)
- `make site-test` — Fixture verification in a temporary directory (never touches web/)
- `make site-build-test` — Tests for the production build (synthetic snapshots, offline)
- `make site-watch` — Run Hugo server locally

### Run ingest (fetch feeds)
```sh
./dist/huddlescope ingest run
# or with config:
./dist/huddlescope ingest run -config .env
# only the sources of one league (not counted as a full ingest):
./dist/huddlescope ingest run --league cfl
```

### Run export (export stories to Hugo data)
```sh
./dist/huddlescope export
# or with config:
./dist/huddlescope export -config .env
```

### Check heartbeat staleness
```sh
./dist/huddlescope heartbeat check --file web/data/heartbeat.json --stale-after 90m
```

### Check freshness (cron-ready)
```sh
./dist/huddlescope ingest should-run --stale-after 75m --output json
# -> {"should_run": true|false, "reason": "never_succeeded"|"stale"|"fresh", ...}
```

### Measure story clustering
```sh
./dist/huddlescope cluster eval          # precision/recall/F1 vs the pre-#268 baseline
./dist/huddlescope cluster eval --gate   # exit 1 on an F1 or precision regression (CI)
```
Offline: scores `conf/clustering.yaml` against the labelled corpus in
`internal/clustereval/testdata/corpus.json`. See [docs/clustering.md](docs/clustering.md).

### Run the offline e2e matrix
```sh
make e2e   # builds the CLI once (make build) and runs every `e2e`-tagged test:
           # the binary suites, the 8 failover scenarios against the real
           # sqlite-file backend and the guard self-tests.
           # Offline: 127.0.0.1 fixture server, temp-dir DBs, no web/data writes.
make build && make e2e E2E_BINARY="$PWD/dist/huddlescope"   # reuse a build
           # of this checkout; a binary of another commit or platform fails.
```

### Migrating from the legacy cron scripts / recovery

Issue #165 (HS-PORT-09) consolidates the legacy cron pipeline into the unified
CLI. The full **migration guide** (legacy-step → CLI-command mapping) and the
**controlled cut + rollback procedure** (with an evidence template) live in
[`docs/ops-runbook.md`](docs/ops-runbook.md) — see the “Migrating from the
legacy cron scripts” and “Recovery: controlled cut and rollback” sections.

## Releases

Release binaries are built and uploaded as assets of a GitHub Release by the
`build-and-release.yaml` workflow (on `v*` tag push or manual dispatch).
Releases are **Linux-only** (amd64, arm64, armv7l); a `darwin/arm64` dev
artifact is also built but kept as a GitHub artifact, never attached to the
release.

Each release includes a `SHA256SUMS` manifest. Verify an artifact before use:

```sh
# Download huddlescope_<version>_linux_<arch> and SHA256SUMS from the release,
# then:
sha256sum -c SHA256SUMS
```

Artifacts are built with `CGO_ENABLED=0 -trimpath` and a deterministic build
stamp, are statically linked (verified with `readelf` in CI), and embed only
non-secret build metadata (version, commit, time). No secrets are ever
embedded in the binaries.

## Docker

A multi-stage `Dockerfile` at the repo root yields a minimal runtime image:
the static binary at `/usr/local/bin/huddlescope` on a `gcr.io/distroless/static`
base (no shell, no package manager, ships CA certs), running as a non-root
user. No `.env` or credentials are baked into the image — runtime config is
supplied as environment variables at `docker run` time, identical to the
native binary's precedence chain (flags > env > file > defaults), so the
container and native binary share the same execution model.

The image is published to GitHub Container Registry on every merge to `main`
by `.github/workflows/docker-build.yaml` (issue #204), tagged `latest`,
`v{semver}`, and `sha-{short}` — the semver tag always matches the release
binary version from #203 (both call `scripts/resolve-version.sh`):

```sh
# Pull the published image (any of the tags):
docker pull ghcr.io/huddlescope/huddlescope.github.io:latest

# Run it, supplying config as env (matches native):
docker run --rm \
  -e HSC_ENV=production \
  -e HSC_STORAGE_BACKEND=turso \
  -e TURSO_DATABASE_URL=... \
  -e TURSO_AUTH_TOKEN=... \
  ghcr.io/huddlescope/huddlescope.github.io:latest version

# Build the image locally (equivalent to what CI publishes):
make docker-build
```

See `deploy/docker/README.md` for oneshot usage and external scheduling
options (system cron or a systemd timer).

## Website (Hugo)

The site is built with Hugo and hosted as a static site.

### Prerequisites
- Go only: Hugo is pinned in `tools/hugo/go.mod` and run through
  `scripts/hugo.sh` (`go tool`), the same version CI uses. Dependabot keeps it
  current. The first build compiles Hugo (about a minute). `HUGO=hugo make site`
  uses a system install instead.

### Build
```sh
make site
# Local development build of web/ to web/public/ (uses whatever is in web/data)
```

Production builds go through `scripts/site-build.sh` (issue #251), which
renders only a validated site-snapshot archive, in a fresh copy of the Hugo
source, into a clean output directory, and fails without a valid snapshot:
```sh
make site-build SNAPSHOT=dist/site-snapshot.tar.gz   # SITE_OUT=web/public by default
```

### Verify (CI tests)
```sh
make site-test        # fixtures, built in a temporary directory; web/ is never modified
make site-build-test  # production build with synthetic snapshots (failures, cleanup, consecutive builds)
```

### Local development
```sh
make site-watch
# Runs Hugo server on http://localhost:1313
```

### Available site Make targets
- `make site` — Local development build of web/ in place (not for publication)
- `make site-build SNAPSHOT=<site-snapshot.tar.gz>` — Production build: renders only the validated snapshot into a clean web/public/ (fails without one)
- `make site-test` — Fixture verification in a temporary directory (never touches web/)
- `make site-build-test` — Tests for the production build (synthetic snapshots, offline)
- `make site-watch` — Run Hugo server in watch mode

### Content structure
- `web/content/_index.md` — Homepage
- `web/content/stories/*.md` — Story pages
- `web/content/sources/*.md` — Source pages
- `web/content/about.md` — About page

### Customization
- Edit `web/layouts/` for template changes
- Edit `web/assets/css/main.css` for styles (change `--hs-*` tokens, not component colours; `make css-check` validates it — see `web/README-site.md`)
- Edit `web/static/js/main.js` for JS enhancements (minimal, no tracking)

### Deployment

The built site in `web/public/` can be deployed to GitHub Pages, Netlify, Vercel, or any static host.

#### GitHub Pages (automatic via workflow)

This repository uses a single GitHub Actions workflow (`.github/workflows/publish-site.yml`) to refresh news and deploy to GitHub Pages. It is the only production publication path (issue #248).

- **Triggers**: the Cloudflare Worker cron (`workflow_dispatch` every 30 minutes), a successful `CI` run on `main` (so frontend merges publish right away), and manual dispatch. Pull requests never deploy; `site.yml` is fixture-only verification.
- **Manual trigger**: Open the repository Actions tab and select **Run workflow** on the Publish site workflow.
- **Inputs**:
  - `publish` (default `true`): Set to `false` to build the site without deploying.
- **Secrets required**: `TURSO_DATABASE_URL` and `TURSO_AUTH_TOKEN` must be configured in repository settings for production mode.
- **Environment**: The workflow uses the `github-pages` environment and deploys via GitHub Pages with `pages: write` and `id-token: write` permissions.
- **Publish gate (HS-056, PUB-01/04)**: After export, the workflow compares the snapshot with the deployed manifest stored in Turso (`publish gate --require-manifest`). Nothing is committed to Git:
  - new or changed snapshot with **≥ 1 story** → deploy it, then record the manifest in Turso;
  - **identical** snapshot → skip the deploy; a newer commit with identical data (a frontend-only merge) is still deployed;
  - **zero stories**, no manifest, or a superseded source commit → **deny**: the last successfully deployed content is retained.
  A failed ingest or export fails the build job, so the deploy job is skipped and the last-good Pages deployment is preserved. A hard "Verify no demo markers" step greps the built `web/public/` for sample-data signatures and blocks any Pages upload that would present the sample as real news. See `web/README-data.md` for the full contract.
- **Production backend**: The refresh workflow sets `HSC_STORAGE_BACKEND=turso`. The Turso backend is implemented via `libsql-client-go` (`internal/adapters/storage/turso`); production mode requires `TURSO_DATABASE_URL` and `TURSO_AUTH_TOKEN`, which are validated at startup (a missing value fails the ingest step with a clear, redacted error). Use `sqlite-file` for local runs.

See issue #17 for Turso→Hugo JSON export and issue #18 for the refresh workflow.

**Source of truth:** Git holds code, config and fixtures (never generated news data). Turso holds news, ingest history and the deployed manifest. Actions artifacts hold the temporary, versioned site snapshots (7 days). Pages serves the rendered HTML. Credentials: `TURSO_*` (repo secrets), the Worker's dispatch PAT (Cloudflare secret only), and optionally `CLOUDFLARE_*` and `RETENTION_ARCHIVE_PAT`. The old data-PR credential `SITE_DATA_PAT` and the `refresh-news.yml` trigger are retired (issue #253). The responsibilities of each component, the operating modes, the credentials inventory and the migration steps are in [docs/ops-runbook.md](docs/ops-runbook.md) ("Publication architecture at a glance").

#### Architecture flows

Two independent flows feed and publish the site. They share Turso as the store but never run inside each other.

```
Primary ingest (repo-less host):
  Raspberry/VPS  ──►  RSS  ──►  Turso (shared store)

Publication dispatch (Cloudflare Worker, cron `7,37 * * * *` UTC):
  Worker  ──►  GitHub Actions [freshness check → optional backup ingest
               → export → Hugo → Pages]
```

- The **primary ingest** runs on a Raspberry Pi or VPS *outside* the repo; it pulls RSS feeds and writes to Turso. See [docs/portable-deployment.md](docs/portable-deployment.md).
- The **Cloudflare Worker** only *triggers* publication: it sends a `workflow_dispatch` to `publish-site.yml` with `inputs.publish=true` on ref `main`. It **never touches Turso**, fetches RSS, exports, or builds Hugo — the Actions workflow makes all of those decisions. See [docs/worker-deployment.md](docs/worker-deployment.md).

Release and operations documentation: [docs/release-checklist.md](docs/release-checklist.md) (operator release checklist and evidence rule), [docs/ops-runbook.md](docs/ops-runbook.md) (provisioning, manual refresh, failure diagnosis, cost review), [docs/release-gate.md](docs/release-gate.md) (HS-058 release gate).

## Configuration

### Portable Deployment

The `huddlescope` binary is fully portable. It can run on a VPS or Raspberry Pi
that does **not** sit inside the huddlescope repo, using Turso as the shared
store. See [docs/portable-deployment.md](docs/portable-deployment.md) for the
detailed guide.

- **Config precedence**: CLI flags (`--config`, `--sources-file`, `--teams-file`,
  `--log-level`, `--timeout`) > environment variables > `--config` file > defaults.
- **`HSC_PUBLISH_SITE_DATA`**: `auto` (default) skips `web/data` writes in
  production (repo-less hosts); `true` always writes (GitHub Actions); `false`
  never writes.
- **Absolute paths**: explicitly-set input paths (`HSC_SOURCES_FILE`,
  `HSC_TEAMS_FILE`) must be absolute in all envs; output paths must be absolute
  in production.
- **`scripts/install-config.sh`**: installs a deployment config with `0600`
  permissions (`deploy` → `/etc/huddlescope/deploy.env`, `rpi` →
  `/opt/huddlescope/huddlescope.env`).
- **Fail-fast**: production requires `HSC_STORAGE_BACKEND=turso`,
  `TURSO_DATABASE_URL`, and `TURSO_AUTH_TOKEN`; missing values fail clearly
  without partial writes.

### Environment Variables

| Variable | Default | Production | Description |
|----------|---------|------------|-------------|
| `HSC_LOG_LEVEL` | `info` | No | Log level: debug, info, warn, error |
| `HSC_USER_AGENT` | `HuddleScope/0.1 (+https://huddlescope.github.io)` | No | Global default User-Agent of feed requests; a source's `http.user_agent` wins. Must identify HuddleScope honestly: browser identities (`Mozilla/...`) are rejected |
| `HSC_FEED_ACCEPT` | built-in RSS/Atom/XML list | No | Global default `Accept` of feed requests; a source's `http.accept` wins |
| `HSC_REQUEST_TIMEOUT` | `30s` | No | Request timeout (e.g., `60s`) |
| `HSC_HUGO_BASE_URL` | `https://huddlescope.github.io/` | No | Base URL for Hugo exports |
| `HSC_STORAGE_BACKEND` | `memory` | Yes | Storage backend: memory, turso, sqlite-file; turso is implemented via libsql-client-go and requires `TURSO_DATABASE_URL` + `TURSO_AUTH_TOKEN` in production |
| `HSC_SOURCES` | (none) | No | Source list: `id,name,url[,interval];...` (legacy; prefer `HSC_SOURCES_FILE`) |
| `HSC_SOURCES_FILE` | `conf/sources/` | No | Path to the YAML sources file |
| `HSC_TEAMS_FILE` | `conf/teams.yaml` | No | Path to the YAML teams file |
| `HSC_CLUSTERING_FILE` | `conf/clustering.yaml` | No | Story clustering tuning, measured with `huddlescope cluster eval` ([docs/clustering.md](docs/clustering.md)) |
| `HSC_RELEVANCE_FILE` | `conf/nfl_relevance.yaml` | No | NFL relevance ruleset every entry passes before storage ([docs/nfl-relevance.md](docs/nfl-relevance.md)); a missing file withholds every entry |
| `HSC_COMPETITION_RULES_FILE` | `conf/competition_rules.yaml` | No | Competition classifier ruleset: which enabled competitions an entry is about, with stable league IDs ([docs/competition-classifier.md](docs/competition-classifier.md)); needs `HSC_LEAGUES_FILE`; a missing file leaves the NFL relevance gate alone |
| `HSC_EVIDENCE_FILE` | `conf/evidence.yaml` | No | Article evidence ruleset (rumor, reported, corroborated, confirmed; [docs/evidence.md](docs/evidence.md)); a missing file makes every story's evidence `unknown` |
| `HSC_MEDIA_FILE` | `conf/media.yaml` | No | Image preparation limits: responsive widths, per-variant size targets, download/pixel/time limits and the per-export media budget ([docs/image-policy.md](docs/image-policy.md#prepared-thumbnails)); a missing file keeps the built-in defaults |
| `HSC_LEAGUES_FILE` | `conf/leagues.yaml` | No | Competition registry: NFL, CFL, NCAA FBS/FCS, hierarchy, enabled state, seasons, conferences ([docs/leagues.md](docs/leagues.md)); a missing file keeps the legacy NFL-only mode |
| `HSC_SCORING_FILE` | `conf/scoring.yaml` | No | Homepage ranking knobs: time decay, source independence, outlet flooding, topic diversity, rumor confidence ([docs/scoring.md](docs/scoring.md)); a missing file keeps the built-in defaults |
| `HSC_LOOKBACK` | `24h` | No | Lookback window for incremental ingestion (e.g., `6h`) |
| `HSC_PUBLICATION_SKEW` | `5m` | No | Clock skew tolerance of the publication timestamp policy: an entry further ahead of the run clock is withheld, never stored or ranked ([docs/publication-timestamps.md](docs/publication-timestamps.md)) |
| `HSC_WORKING_SET_MAX_*` | domain defaults | No | Capacity guardrails of the bounded working-set load (`MAX_STORIES` 20000, `MAX_ARTICLES` 50000, `MAX_RULES` 2000, `MAX_TOMBSTONES` 5000, `MAX_BYTES` 32MiB); an exceeded bound fails the load instead of silently dropping rows ([docs/working-set.md](docs/working-set.md)) |
| `HSC_ENV` | `dev` | Yes | Environment: dev, production |
| `TURSO_DATABASE_URL` | (none) | Yes | Turso database URL |
| `TURSO_AUTH_TOKEN` | (none) | Yes | Turso authentication token |
| `HSC_RUNNER_ORIGIN` | `local` | No | Execution origin recorded on ingest run rows (e.g., `vps`, `raspberry`, `github-backup`) |
| `HSC_PUBLISH_SITE_DATA` | `auto` | No | Site-data writes: `auto` (dev writes, production skips), `true` (always), `false` (never) |
| `HSC_JSON_LOG` | `false` | No | Opt-in single-line JSON run log (no secrets) |

### Source Configuration

Sources define RSS feed URLs with optional fetch intervals and registry metadata.

#### YAML Configuration (Recommended)

Sources are configured in a YAML registry (default: the `conf/sources/`
directory, one file per league; every `*.yaml` file inside it is loaded,
issue #400). A single YAML file also works via `HSC_SOURCES_FILE`.

```yaml
sources:
  - id: espn-nfl
    name: ESPN — NFL
    url: https://www.espn.com/espn/rss/nfl/news
    category: national
    enabled: true
    verification: confirmed_xml
    publication: ESPN NFL
    priority: 1
    language: en
    license: RSS syndication permitted
    acceptable_use: allowed
```

Available fields:
- `id`: Unique identifier (snake_case)
- `name`: Human-readable name
- `url`: HTTP/HTTPS feed URL
- `category`: Type of source (draft, national, aggregator, all-sports, team-official)
- `enabled`: true to poll, false to skip
- `verification`: How the feed was verified (access only, never content scope); `requires_nfl_filter` forces the strict admission policy
- `admission`: **Required** content admission policy: `strict`, `nfl_dedicated` or `team_dedicated`, plus `admission_reason` for dedicated feeds ([docs/nfl-admission-policy.md](docs/nfl-admission-policy.md))
- `publication`: Publisher name for display (optional)
- `priority`: Lower number polled first; tiebreak by ID
- `team`: team of a team feed: abbreviation, slug or team ID from `conf/teams.yaml`, among the source's leagues (optional)
- `language`: BCP-47 language tag (default: en)
- `leagues`: competitions the source may cover (league IDs or groupings of `conf/leagues.yaml`; default: the registry default)
- `scope`: `dedicated` (one competition) or `mixed` (default: from `admission`)
- `league_priority`: per-league polling priority, e.g. `{cfl: 1}` (optional)

Each endpoint is registered once, whatever the number of leagues it covers. Registration rules and the onboarding
checklist: [docs/source-onboarding.md](docs/source-onboarding.md). CFL sources, evidence and gaps:
[docs/cfl-coverage.md](docs/cfl-coverage.md). NCAA FBS registry, sources, evidence and gaps:
[docs/ncaa-fbs-coverage.md](docs/ncaa-fbs-coverage.md); NCAA FCS: [docs/ncaa-fcs-coverage.md](docs/ncaa-fcs-coverage.md); UFL: [docs/ufl-coverage.md](docs/ufl-coverage.md).
- `timeout`: HTTP timeout in seconds (default: 0 = global)
- `license`: License or acceptable-use notes (optional)
- `acceptable_use`: allowed/restricted/unknown (default: unknown)
- `poll_interval`: minimum time between two fetches, e.g. `1h` (optional, max
  `12h`; default: every ingest run). A source that is not due is skipped and
  listed under "Not due" in the `ingest run` summary, never counted as failing
- `max_entries`: keep at most this many items per fetch, newest first
  (optional; default: every item)
- `http`: optional request profile for this source, with only two keys:
  `user_agent` and `accept`. See [Feed request profiles](#feed-request-profiles)
- `images`: optional article image policy (`status: unknown|denied|allowed`,
  `evidence`, `attribution`, `allowed_hosts`, `delivery: none|remote|copy`,
  `cache`, ...). Absent means `unknown`: no image of the source is used and
  no extra request is made. Without `delivery: remote` (embed) or
  `delivery: copy` (prepared thumbnails) no photograph is published. See
  [docs/image-policy.md](docs/image-policy.md)
- `logo`: optional publisher-logo policy, separate from `images`
  (`status: unknown|denied|allowed`, `evidence`, `allowed_hosts`,
  `delivery: none|remote`). Only an `allowed` source records the feed's own
  RSS channel image or Atom logo/icon; a missing logo never blocks anything.
  See [docs/publisher-logos.md](docs/publisher-logos.md)

See `conf/sources/` for the complete list of NFL sources.

#### Feed request profiles

Every feed request sends a User-Agent and an Accept header and nothing else
apart from conditional GET validators. Each header comes from the first level
that sets it:

1. the source's `http:` block in `conf/sources/`
2. the configured global defaults, `HSC_USER_AGENT` and `HSC_FEED_ACCEPT`
3. the built-in profile: `HuddleScope/0.1 (+https://huddlescope.github.io)` and
   `application/rss+xml, application/atom+xml, application/xml;q=0.9, text/xml;q=0.8, */*;q=0.5`

```yaml
  - id: example-publisher
    url: https://publisher.example/feed.xml
    http:
      # Only when the publisher documents this requirement (record the
      # evidence in docs/feed-access-audit.md)
      accept: application/rss+xml
```

Ingestion and the feed validator resolve the profile with the same code, so a
validator verdict describes the request ingestion sends. ETag/Last-Modified
validators are cached per URL and profile, and they are dropped when a
redirect goes to another host.

To reproduce how ingestion reaches one source, run
`huddlescope ingest sources check --source <id> [--output json]`: one
request with the source's profile, no retries, nothing stored, credentials
redacted, and no request at all while the source or its host is cooling
down after a `Retry-After` or a denial. See "Reproducing one source" in
[docs/ops-runbook.md](docs/ops-runbook.md) for the report fields and exit codes.

Use overrides only for requirements the publisher documents, and keep one
identity per source. Configuration validation rejects other keys (cookies,
authorization, arbitrary headers), control characters, values longer than 512
characters, Accept values that are not media ranges, and browser User-Agents.
HuddleScope never switches profiles automatically when a feed answers with a
block or a challenge.

Every entry of every source passes a deterministic NFL relevance gate before
storage, under the source's explicit `admission:` policy (issue #334). Strict
sources (mixed-sport and other mixed-content publishers) store only entries
classified `accept_nfl`. Dedicated NFL and team feeds store everything except
entries with explicit evidence of another sport. Withheld entries are dropped
and counted per source in `web/data/feeds.json` (`nfl_gate`). See
[docs/nfl-relevance.md](docs/nfl-relevance.md) and
[docs/nfl-admission-policy.md](docs/nfl-admission-policy.md).
`huddlescope relevance shadow` classifies a feed's live entries without
storing anything. Validate a source with it before enabling it, following
[docs/nfl-relevance-rollout.md](docs/nfl-relevance-rollout.md), which also
covers monitoring and the per-source rollback.
`huddlescope relevance reclassify` re-runs the current gate and team
attribution over stories already stored. It quarantines what is no longer
admitted and rewrites stale team associations: dry run by default, bounded,
backed up and reversible. See [docs/reclassify.md](docs/reclassify.md).
`huddlescope storage memberships` migrates stored news to league-aware
records (plan, backed-up apply, validate, rollback). See
[docs/league-storage.md](docs/league-storage.md).
`huddlescope export audit` compares a recomputed export with the deployed
snapshot, read-only. It reports evidence and team changes, cluster splits,
and story pages that disagree with the homepage. See
[docs/evidence-recompute.md](docs/evidence-recompute.md). The evidence and
team-role golden regressions from the Tyler Shough incident, a reviewed
production sample and the known limitations are in
[docs/evidence-golden.md](docs/evidence-golden.md).
`huddlescope relevance explain` says, offline and from metadata only, why one
article of a source would be admitted or withheld. The export publishes only
stories with a valid admission decision, or legacy rows the current gate
admits, before any ranking. See
[docs/admission-diagnostics.md](docs/admission-diagnostics.md).
`huddlescope catalog build` and `catalog verify` generate and check
per-league reference catalogs (teams, conferences, seasonal affiliations)
with checksums, schema version and licenses. They are published as GitHub
Release assets under `catalog-*` tags, never in Git or Turso. See
[docs/reference-catalogs.md](docs/reference-catalogs.md).
People are published from a controlled entity registry (roster players and
coaching staff with aliases and temporal team associations) plus dynamic
title/summary extraction; entity pages exist only for confidently
identified entities, and shared aliases disambiguate by team context and
time. See [docs/entity-registry.md](docs/entity-registry.md).
The engine's output boundary is a presentation-independent, versioned,
JSON-only snapshot contract (SNAP series, starting at #450): normalized
datasets with stable identities, checksums and compatibility rules that any
website revision consumes without ingestion or Turso. See
[docs/adr/0001-json-snapshot-contract.md](docs/adr/0001-json-snapshot-contract.md)
and `schema/snapshot/v1`. Every generation reads its catalogue through one
bounded, fail-closed working-set load (SNAP-02, #451): index-backed queries,
batched relationships, configurable guardrails and engine-side instrumentation
(never Turso billed reads). See [docs/working-set.md](docs/working-set.md).
Ingestion itself runs against one in-memory working-set-derived state per
generation (SNAP-03, #452): identity, dedupe and quarantine decisions use map
lookups instead of per-entry SQL, unchanged replays write nothing, and the
durable merge stays authoritative. See
[docs/in-memory-ingest.md](docs/in-memory-ingest.md). The change set then
persists as one atomic, fenced generation commit with an ingest-generation
record and a snapshot outbox marker (SNAP-04, #453). See
[docs/transactional-generation-commit.md](docs/transactional-generation-commit.md).
From that committed state the export also projects the immutable,
versioned, JSON-only snapshot artifact (SNAP-05, #454): a deterministic
`.tar.gz` of the `schema/snapshot/v1` contract documents with a manifest,
checksums and fail-closed validation, plus offline `snapshot validate /
inspect / restore` operations. See
[docs/versioned-json-snapshots.md](docs/versioned-json-snapshots.md).
That artifact is distributed through a registry-backed publisher (SNAP-06,
#455): immutable generation/revision tags plus the OCI digest, the exact
archive SHA-256, created/expiry timestamps and the schema identity are
carried in the manifest annotations of `ghcr.io/huddlescope/site-snapshot`;
consumers resolve the highest eligible committed generation from trusted
producer metadata — never from a mutable tag — and a 14-day application-level
retention sweep prunes the package (dry-run by default). See
[docs/snapshot-registry.md](docs/snapshot-registry.md).
The SNAP-09 validation suite (issue #458) proves the direct and the
re-projected site data are functionally equivalent and records the measured
resource consumption of the pipeline against the DB-PERF budgets: see
[docs/snap-09-resource-report.md](docs/snap-09-resource-report.md).
The static site is one all-football homepage plus one section per
competition (`/nfl/`, `/cfl/`, `/ncaa/fbs/`, ...) with its stories, teams
and conferences, built from the snapshot; the publish gate keeps an
unexpectedly empty league from wiping a populated section. See
[docs/site-sections.md](docs/site-sections.md).
The multi-league release gate (measurements, regression budgets, per-league
freshness in `ingest status`, rollout and rollback by league flag) is
[docs/multi-league-release.md](docs/multi-league-release.md); adding a
league is configuration only, see [docs/adding-a-league.md](docs/adding-a-league.md).

#### Environment Variable Configuration (Legacy)

```bash
# Single source with 5-minute interval
HSC_SOURCES=nfl-news,NFL News,http://example.com,300

# Multiple sources with registry fields
HSC_SOURCES=nfl-news,NFL News,http://a.com,300,1,true,ESPN,en,60,RSS syndication permitted,allowed
```

Format: `id,name,url[,interval][,priority][,enabled][,publication][,language][,timeout][,license][,accept-use];...`

Environment variables take precedence over YAML configuration.

### Runtime Status

The application tracks runtime polling status for each source:
- Last attempt timestamp
- Success/failure flag
- Error details (if failed)

Status is recorded in memory and logged. For persistent tracking, check application logs or integrate with monitoring.

### Feed Registry

Feed sources are configured in `conf/sources/` and loaded by `internal/config`, which builds the domain `FeedRegistry` (`Config.SourceRegistry()`). The registry supports:

- **Per-source failure isolation**: One failing source never blocks others
- **Priority-based ordering**: Sources polled in priority order
- **Selective disabling**: Set `enabled=false` to skip a source without deleting it
- **Acceptable-use policy**: Mark restricted/paywalled feeds appropriately

To add a feed, append an entry under `sources:` in `conf/sources/` (the field reference is under "Source Configuration" above) using a unique `id`; to remove a feed, delete its entry. No code changes are required. If no sources are configured, `ingest` exits with an error.

#### Acceptable-Use Policy

- **Allowed**: RSS/Atom syndication is permitted; publicly available content may be cached and displayed.
- **Restricted**: Paywalled or subscription-required content. Set `enabled: false` so the feed is never fetched, preventing access attempts.

HuddleScope honors publisher terms of service and never attempts to bypass access controls.

#### Best Practices

- Prefer public, well-known NFL feeds that explicitly permit RSS syndication.
- Mark paywalled or restricted feeds as `enabled: false`.
- Never hardcode credentials.
- Use descriptive, stable IDs (`snake_case`; include the domain if it helps).

### Issue tracking

See [docs/ops-runbook.md](docs/ops-runbook.md) for issue tracking and CI status.

See [docs/worker-deployment.md](docs/worker-deployment.md) for step-by-step Cloudflare Worker first-time deployment.

### Production Mode

Set `HSC_ENV=production` to enable production mode. Production requires:
- `HSC_STORAGE_BACKEND` must be `turso` or `sqlite-file` (not `memory`)
- `TURSO_DATABASE_URL` must be set
- `TURSO_AUTH_TOKEN` must be set

The Turso backend is implemented via `libsql-client-go`; it requires `TURSO_DATABASE_URL` and `TURSO_AUTH_TOKEN` (validated at startup). `sqlite-file` is available for local runs and does not require credentials.

Invalid production configuration causes the application to fail with a clear error message listing all missing/invalid fields.

### Secrets Handling

- Tokens and sensitive data are never logged
- The `-check` mode prints a redacted configuration (secrets replaced with `***`)
- JSON serialization of the config never includes secrets
- The `.env` file is git-ignored (see `.gitignore`)

## Legal

### Content
- This project does not commit full copyrighted articles.
- No unlicensed images are stored or distributed.
- Only images a publisher attached to its own article, under a documented
  per-source image policy, can be used; no image files are downloaded or
  stored ([docs/image-policy.md](docs/image-policy.md)).
- All data comes from publicly available RSS feeds; users are responsible for complying with feed source terms of service.

### Privacy
- No external tracking scripts (Google Analytics, Facebook Pixel, etc.)
- No cookies or persistent storage beyond browser caching
- No user profiling or behavioral tracking

See `web/content/about.md` for more details.