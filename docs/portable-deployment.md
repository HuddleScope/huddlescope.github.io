# Portable Deployment

This document describes how to run the `huddlescope` binary on hosts that do
not sit inside the huddlescope GitHub repository — specifically a VPS and a
Raspberry Pi — using Turso as the shared store. GitHub Actions
(`publish-site.yml`) runs the backup ingest when Turso is stale, exports a v1
JSON snapshot to GHCR and renders the site from it (see the
[runbook](ops-runbook.md#publication-architecture-at-a-glance)). Generated
`web/data/*.json` files are **never committed** to Git.

Issue: #158 (HS-PORT-02).

## Contents

- [Goals](#goals)
- [Configuration precedence](#configuration-precedence)
- [Key environment variables](#key-environment-variables)
- [Path independence](#path-independence)
- [VPS deployment](#vps-deployment)
- [Raspberry Pi deployment](#raspberry-pi-deployment)
- [GitHub Actions](#github-actions)
- [Fail-fast diagnostics](#fail-fast-diagnostics)
- [Security](#security)
- [Cross-compile reference](#cross-compile-reference)
- [Container deployment](#container-deployment)

## Goals

- **VPS / Raspberry Pi**: ingest to Turso without writing to `web/data` or any
  repo path. The binary must work from any working directory with absolute
  paths.
- **GitHub Actions**: export a v1 JSON snapshot, then re-project it into a
  clean workspace (`web/data/*.json`) and deploy to Pages. These files are
  workspace-only (untracked/ignored); they are never committed.
- **Config precedence**: CLI flags > environment variables > `--config` file >
  defaults.
- **Fail-fast**: missing mandatory production config (Turso URL/token,
  non-memory backend) fails clearly, without partial writes.

## Configuration precedence

The documented precedence chain (highest wins):

1. **CLI flags**: `--config`, `--sources-file`, `--teams-file`, `--log-level`,
   `--timeout` (persistent flags on the root command).
2. **Environment variables**: `HSC_*`, `TURSO_*`.
3. **`--config` file**: `KEY=VALUE` lines (e.g., `/etc/huddlescope/deploy.env`).
4. **Built-in defaults**.

Only flags the operator explicitly sets (not left at their default) are applied
as overrides, so a flag left at its default never clobbers an environment
value.

## Key environment variables

| Variable | Purpose | Default |
|---|---|---|
| `HSC_ENV` | `dev` or `production` | `dev` |
| `HSC_STORAGE_BACKEND` | `memory`, `sqlite-file`, or `turso` | `memory` |
| `TURSO_DATABASE_URL` | Turso database URL (required in production) | — |
| `TURSO_AUTH_TOKEN` | Turso auth token (required in production) | — |
| `HSC_SOURCES_FILE` | Absolute path to a YAML sources file or the sources directory (issue #400) | `conf/sources/` |
| `HSC_TEAMS_FILE` | Absolute path to a YAML teams file or the teams directory (issue #515) | `conf/teams/` |
| `HSC_CLUSTERING_FILE` | Story clustering tuning, used by export (issue #268, [clustering.md](clustering.md)); a missing file restores the pre-#268 clusterer | `conf/clustering.yaml` |
| `HSC_LEAGUES_FILE` | Competition registry (issue #306, [leagues.md](leagues.md)); a missing file keeps the legacy NFL-only mode | `conf/leagues.yaml` |
| `HSC_SCORING_FILE` | Homepage ranking knobs, used by export (issue #28, [scoring.md](scoring.md)); a missing file keeps the built-in defaults | `conf/scoring.yaml` |
| `HSC_RELEVANCE_FILE` | NFL relevance ruleset for mixed-sport feeds (issue #177, [nfl-relevance.md](nfl-relevance.md)); a missing file withholds every entry of a gated source | `conf/nfl_relevance.yaml` |
| `HSC_COMPETITION_RULES_FILE` | Competition classifier ruleset (issue #309, [competition-classifier.md](competition-classifier.md)); needs the competition registry; a missing file leaves the NFL relevance gate alone | `conf/competition_rules.yaml` |
| `HSC_PUBLISH_SITE_DATA` | `auto`, `true`, or `false` (site-data writes) | `auto` |
| `HSC_JSON_LOG` | `true`/`false` (opt-in single-line JSON run log) | `false` |
| `HSC_RUNNER_ORIGIN` | Execution origin label (issue #159) | `local` |
| `HSC_HEARTBEAT_FILE` | Path to `heartbeat.json` | `web/data/heartbeat.json` |
| `HSC_FEEDS_FILE` | Path to `feeds.json` | `web/data/feeds.json` |
| `HSC_DATA_DIR` | Hugo data directory | `web/data` |
| `HSC_HUGO_CONTENT_DIR` | Hugo content directory | `web/content` |
| `HSC_STORAGE_PATH` | SQLite file path (only for `sqlite-file` backend) | `data/story.db` |

### `HSC_PUBLISH_SITE_DATA`

Controls whether ingest writes the site-data files
(`web/data/heartbeat.json` + `web/data/feeds.json`):

- **`auto`** (default): dev/test writes the files; **production skips them**.
  This is what a repo-less VPS/Raspberry host wants — ingest never creates
  `web/data` on a production host.
- **`true`**: always write the files, even in production. GitHub Actions sets
  this so the workspace site-data files are written (untracked/ignored, not
  committed) before the Pages deploy.
- **`false`**: never write the files.

The run indicators (ingest run status, feed-health counters) are always
persisted to the shared storage (Turso) regardless of this setting, so the
dashboard can read them from the database later (HS-PORT-07).

### `HSC_JSON_LOG`

Opt-in single-line JSON run log. When `true`, ingest emits one JSON line to
stderr per run with a strict field whitelist: `time`, `run_id`, `origin`,
`command`, `status`, `exit_code`, `committed`, and integer counters
(`entries_fetched`, `stories_created`, `stories_updated`, `stories_skipped`,
`errors`). The whitelist guarantees no secret (Turso token, DSN, etc.) can
appear in the output.

## Path independence

When an operator **explicitly sets** a path (via flag, env, or config file),
it must be an **absolute path**:

- **Input files** (`HSC_SOURCES_FILE`, `HSC_TEAMS_FILE`): absolute paths are
  required in **all** environments. Relative paths are rejected.
- **Output paths** (`HSC_HEARTBEAT_FILE`, `HSC_FEEDS_FILE`, `HSC_DATA_DIR`,
  `HSC_HUGO_CONTENT_DIR`, `HSC_STORAGE_PATH`): absolute paths are required in
  **production**. Relative paths are rejected.

The built-in repo-relative defaults (`conf/sources/`,
`conf/teams/`, `web/data/*`) remain valid so documented dev usage keeps
working. Only an operator-set relative path is rejected.

## VPS deployment

1. Build the binary: `make build-huddlescope` (or cross-compile for the VPS
   architecture).
2. Install the binary: `sudo install -m 0755 dist/huddlescope /usr/local/bin/huddlescope`
3. Install the config:
   ```bash
   cp conf/deploy.production.example.env /tmp/deploy.env
   # edit /tmp/deploy.env: set TURSO_DATABASE_URL and TURSO_AUTH_TOKEN
   sudo scripts/install-config.sh deploy /tmp/deploy.env
   ```
   This writes `/etc/huddlescope/deploy.env` with mode `0600`.
4. Copy `conf/sources/` and `conf/teams/` (recursively, one YAML file per
   league, issues #400 and #515) to absolute locations
   (e.g., `/etc/huddlescope/`) and set `HSC_SOURCES_FILE` / `HSC_TEAMS_FILE`
   to absolute paths in the deploy env.
5. Verify: `huddlescope config check --config /etc/huddlescope/deploy.env`
6. Run ingest: `huddlescope ingest run --config /etc/huddlescope/deploy.env`

With `HSC_PUBLISH_SITE_DATA=auto` (the default) and `HSC_ENV=production`, the
VPS ingest **skips** writing `web/data` files. The run indicators go to Turso.

## Raspberry Pi deployment

The RPi is repo-less and runs ingest to Turso. Export is run from GitHub
Actions.

1. Build the binary (cross-compile for arm64): `make build-huddlescope-rpi`
   (or `GOARCH=arm64 GOOS=linux go build ...`).
2. Install under `/opt/huddlescope`:
   ```bash
   sudo mkdir -p /opt/huddlescope
   sudo install -m 0755 dist/huddlescope /opt/huddlescope/huddlescope
   sudo cp -R conf/sources conf/teams /opt/huddlescope/
   ```
3. Install the config:
   ```bash
   cp conf/rpi.production.example.env /tmp/rpi.env
   # edit /tmp/rpi.env: set TURSO_DATABASE_URL and TURSO_AUTH_TOKEN
   sudo scripts/install-config.sh rpi /tmp/rpi.env
   ```
   This writes `/opt/huddlescope/huddlescope.env` with mode `0600`.
4. Verify: `/opt/huddlescope/huddlescope config check --config /opt/huddlescope/huddlescope.env`
5. Run ingest: `/opt/huddlescope/huddlescope ingest run --config /opt/huddlescope/huddlescope.env`

The RPi config uses absolute paths under `/opt/huddlescope/` and
`HSC_RUNNER_ORIGIN=raspberry`. With `HSC_PUBLISH_SITE_DATA=auto` and
`HSC_ENV=production`, the RPi ingest skips writing `web/data`.

## GitHub Actions

The `supervisor` job of `publish-site.yml` runs the backup ingest (issue
#160) and the export. It sets:

- `HSC_ENV=production`
- `HSC_STORAGE_BACKEND=turso`
- `HSC_RUNNER_ORIGIN=github-backup`

Reference catalogs are pulled with `huddlescope entities pull` (see
`docs/reference-catalogs.md`): the same command runs on the Raspberry Pi and
the GitHub backup runner, and a failed pull keeps the last known good cached
catalog, so a runner never depends on the network for catalog data.

The site data reaches Hugo through the v1 snapshot, not through workspace
files of the ingest: the `publish` job re-projects the snapshot
(`snapshot project`) into a clean workspace. After a successful deploy the
`deploy` job records the deploy binding in GHCR (`snapshot binding put`).
Nothing is committed to Git.

## Fail-fast diagnostics

In production, the following are required and produce clear errors if missing:

- `HSC_STORAGE_BACKEND` must be non-memory (`turso` or `sqlite-file`).
- `TURSO_DATABASE_URL` must be set.
- `TURSO_AUTH_TOKEN` must be set.
- Explicitly-set relative paths are rejected (see Path independence above).

Turso is fail-fast: the repository constructor performs a `Ping` on
construction, so a bad DSN or token fails immediately with a redacted error
message (the DSN is never logged).

One-line warnings (non-fatal) are emitted for:

- **memory / sqlite-file backend**: `Warning: storage backend "memory" is not
  shared/persistent; data is per-host only` — reminds the operator that the
  data is not shared across hosts.

## Security

- Config files installed by `scripts/install-config.sh` have mode `0600`
  (owner read/write only), protecting Turso tokens from other users.
- The JSON run log uses a strict field whitelist; no secret can appear.
- Error messages redact the Turso DSN (existing behavior).
- `config check` output uses `MarshalJSON` which omits `TursoAuthToken` and
  `HugoDraftsToken` (redacted to `***`).

## Cross-compile reference

Prefer a release asset over a local toolchain: `scripts/deploy.sh` picks the
right one for the host and verifies it against `SHA256SUMS`.

```bash
# Either host, once a release exists:
sudo bash scripts/deploy.sh --version 1.2.3
```

To build from source instead:

```bash
# Raspberry Pi (arm64 Linux)
GOARCH=arm64 GOOS=linux go build -o dist/huddlescope-rpi ./cmd/huddlescope

# VPS (amd64 Linux)
GOARCH=amd64 GOOS=linux go build -o dist/huddlescope-vps ./cmd/huddlescope
```

The binary is fully static and portable; no repo or web-data is required at
runtime when using the turso backend with absolute paths.

## Container deployment

The same binary runs inside a container with **identical configuration** to the
native (VPS/RPi) deployment — the container and native binary share the same
precedence chain (flags > env > `--config` file > defaults) and execution model.
No repo, web-data, or `.env` is baked into the image; config is supplied as
environment variables at `docker run` time.

The published image is multi-arch (linux/amd64 + linux/arm64, issue #590), so
both a VPS and a Raspberry Pi pull the same tag with no `--platform` flag:

```bash
docker pull ghcr.io/huddlescope/huddlescope.github.io:latest   # tracks main
docker pull ghcr.io/huddlescope/huddlescope.github.io:v1.2.3   # a release
```

See [deploy/docker/README.md](../deploy/docker/README.md) for the tag table,
image properties and scheduling.

Build the image locally, or pull the published image (issue #204 publishes
`ghcr.io/huddlescope/huddlescope.github.io` on every merge to `main`):

```bash
# Local build:
make docker-build
# tags huddlescope:<version>

# Or pull the published image:
docker pull ghcr.io/huddlescope/huddlescope.github.io:latest
```

Run it, mirroring the native production config (`HSC_ENV=production`,
`HSC_STORAGE_BACKEND=turso`): pass the Turso DSN and token, and the absolute
sources/teams paths, as env:

```bash
docker run --rm \
  -e HSC_ENV=production \
  -e HSC_STORAGE_BACKEND=turso \
  -e TURSO_DATABASE_URL=... \
  -e TURSO_AUTH_TOKEN=... \
  -e HSC_SOURCES_FILE=/abs/path/sources.yaml \
  -e HSC_TEAMS_FILE=/abs/path/teams.yaml \
  -e HSC_RUNNER_ORIGIN=docker \
  huddlescope:$(git describe --tags --abbrev=0 | sed 's/^v//') ingest run
```

Image invariants (enforced by `TestDockerfileSafeguards` / `TestNoImagePushWorkflow`):

- multi-stage build; build stage sets `CGO_ENABLED=0` and uses `-trimpath`;
- runtime stage is `gcr.io/distroless/static` (ships CA certs, no shell) and
  runs as a non-root `USER`;
- the binary is installed at `/usr/local/bin/huddlescope` and set as the
  `ENTRYPOINT`;
- no `COPY` of `.env` or credentials into any layer;
- image publication is restricted to the approved Docker workflow
  (`.github/workflows/docker-build.yaml`, issue #204); no other workflow may
  log in to or push to a container registry.

Because the container uses env for config exactly like the native binary, the
fail-fast production checks (Turso URL/token required, non-memory backend,
absolute paths) apply unchanged inside the container, and `config check`
redacts secrets the same way.
