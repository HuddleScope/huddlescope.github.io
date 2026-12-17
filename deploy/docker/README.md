# Docker deployment (issues #204, #590)

huddlescope publishes a minimal runtime image to GitHub Container Registry.
`.github/workflows/docker-build.yaml` builds it on every merge to `main`, and
`.github/workflows/build-and-release.yaml` builds it again on a `v*` tag so the
release carries a matching multi-arch image. The image is built from the
repo-root `Dockerfile` (multi-stage: static `CGO_ENABLED=0` binary on a
`gcr.io/distroless/static` base).

| Tag | Published by | Meaning |
|-----|-------------|---------|
| `ghcr.io/huddlescope/huddlescope.github.io:latest` | every merge to `main` | Always points to newest `main` |
| `ghcr.io/huddlescope/huddlescope.github.io:sha-{short}` | every merge to `main` | Exact commit |
| `ghcr.io/huddlescope/huddlescope.github.io:v{semver}` | a `v*` tag push only | Pinned to a release (matches the release binary version from #203) |

The immutable `v{semver}` tag is owned by the release workflow, so merging to
`main` can never overwrite the image a release shipped. Its digest is recorded
in that release's notes; pull by digest to pin exactly:

```sh
docker run --rm ghcr.io/huddlescope/huddlescope.github.io@sha256:... version
```

## Image properties

- **No shell, no package manager.** The runtime base is
  `gcr.io/distroless/static`; the entrypoint is the binary directly.
- **Non-root.** The container runs as `65534:65534` (nobody).
- **CA certificates.** The distroless base ships the system CA bundle, so the
  Turso HTTPS connection works out of the box.
- **No baked-in secrets.** No `.env` or credentials are copied into any image
  layer; runtime config is supplied as environment variables at `docker run`
  time (or via `--env-file`), identical to the native binary's precedence
  chain (flags > env > file > defaults).
- **Multi-arch: linux/amd64 and linux/arm64** (issue #590). Every tag is a
  manifest list, so `docker pull` on a Raspberry Pi selects arm64 with no
  `--platform` flag. The Dockerfile pins its build stage to
  `--platform=$BUILDPLATFORM` and cross-compiles with `GOARCH=$TARGETARCH`, so
  the arm64 binary is produced by the Go toolchain on an amd64 runner — **no
  binfmt/qemu emulation**. CI extracts each variant and reads its ELF header,
  so a manifest list can never hide an amd64-only arm64 tag.

  A pre-issue #590 image was amd64-only (issue #161) and arm64 hosts needed
  binfmt/qemu; that is no longer true.

## One-shot run

The container runs a single command and exits. Configuration comes from an
operator-provided env file (mode `0600`, never committed — see
`deploy/examples/huddlescope.env.example` for the shape):

```bash
docker run --rm \
  --env-file /etc/huddlescope/huddlescope.env \
  ghcr.io/huddlescope/huddlescope.github.io:latest ingest run --mode primary
```

Verify the stamp or config without running the pipeline:

```bash
docker run --rm ghcr.io/huddlescope/huddlescope.github.io:latest version
docker run --rm ghcr.io/huddlescope/huddlescope.github.io:latest config check
```

## Scheduling

Because the container is oneshot, scheduling is **external** — the same
pattern as the systemd timer in #162. There is never an in-container loop and
no orchestrator. Pick one of the two options below; no automation script is
delivered, you set this up yourself.

### Option A: system cron

Run every 30 minutes at minute 0 and 30:

```cron
0,30 * * * * /usr/bin/docker run --rm --env-file /etc/huddlescope/huddlescope.env ghcr.io/huddlescope/huddlescope.github.io:latest ingest run --mode primary
```

### Option B: systemd timer + oneshot service

A thin systemd unit that invokes `docker run` once per timer tick:

```ini
# /etc/systemd/system/huddlescope-ingest.timer
[Unit]
Description=Run huddlescope ingest every 30 minutes

[Timer]
OnCalendar=*-*-* *:00,30:00
Persistent=true

[Install]
WantedBy=timers.target
```

```ini
# /etc/systemd/system/huddlescope-ingest.service
[Unit]
Description=huddlescope ingest oneshot

[Service]
Type=oneshot
ExecStart=/usr/bin/docker run --rm --env-file /etc/huddlescope/huddlescope.env ghcr.io/huddlescope/huddlescope.github.io:latest ingest run --mode primary
TimeoutStartSec=300
```

Enable with:

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now huddlescope-ingest.timer
```

### Alternative: committed compose file

The repo ships `compose.yaml` (one-shot, non-root, `env_file:
./huddlescope.env`). You can also build locally with `make docker-build` and
run `docker compose run --rm ingest`; this is equivalent to pulling the
published image above. A local build produces the image for *your* machine's
architecture, so on a Raspberry Pi it is the fastest route; the published
multi-arch image is the one to use when you do not want a toolchain on the host.

## Native alternative

For a fully static binary on the host (no container runtime at all), see
`deploy/systemd/` and `docs/systemd-deployment.md`. `scripts/deploy.sh`
installs the release asset matching the host (`x86_64`, `aarch64` or `armv7l`)
and verifies it against `SHA256SUMS`:

```bash
sudo bash scripts/deploy.sh --version 1.2.3
```

Neither path needs a GitHub token, a Cloudflare token, or a write access to
the repository: the host only downloads.
