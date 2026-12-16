# huddlescope runtime image (issue #161 AC-5, published by issue #204;
# multi-arch amd64/arm64 by issue #590).
#
# Multi-stage: stage 1 cross-compiles the static binary (CGO_ENABLED=0,
# -trimpath, stamped with the same version/commit/built-at the Makefile and
# release workflow use); stage 2 is the minimal gcr.io/distroless/static
# runtime (no shell, no package manager, ~2 MB) running as a non-root user.
# distroless/static ships the ca-certificates bundle, so the Turso HTTPS
# connection works without any package-manager install step.
# No `.env` or credentials are ever copied into the image — runtime config is
# supplied as environment variables at `docker run` time, identical to the
# native binary's precedence chain (flags > env > file > defaults), so
# container and native share the same execution model.
#
# Multi-arch (issue #590): the build stage is pinned to `--platform=$BUILDPLATFORM`,
# so the Go compiler always runs on the builder's own architecture, and
# `GOARCH=$TARGETARCH` cross-compiles the binary Go's way. Building `linux/arm64`
# therefore needs **no QEMU emulation** — it is an amd64 runner producing an
# arm64 binary, which is why a Raspberry Pi can both build and pull it.
# `gcr.io/distroless/static` is itself a multi-arch manifest list, so stage 2
# selects the matching base per platform with no change.
#
# The image is published to ghcr.io on every merge to main by
# .github/workflows/docker-build.yaml (issue #204) and, on every `v*` tag,
# by .github/workflows/build-and-release.yaml (issue #590). Local builds
# remain available via `make docker-build`.

# ---- Stage 1: build the static binary -------------------------------------
# The golang base tag is kept in sync with go.mod (see dependabot docker
# group `docker-base` tracking `golang*`); CGO_ENABLED=0 below keeps the
# binary static regardless of the base.
# $BUILDPLATFORM is supplied by BuildKit; it keeps this stage on the builder's
# native architecture even when the target is a different one.
FROM --platform=$BUILDPLATFORM golang:1.27 AS build

# TARGETARCH/TARGETOS are supplied by BuildKit from the requested --platform.
# A plain (non-buildx) `docker build` leaves them empty, so fall back to the
# builder's own architecture to keep `make docker-build` working unchanged.
ARG TARGETARCH
ARG TARGETOS

# Build args mirror the Makefile stamp defaults so the image's binary reports
# the same version/revision/build-info as a `make build` of the same commit.
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILT_AT=dev

WORKDIR /src

# Cache module downloads separately from source for faster rebuilds.
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY . .

# Resolve the target from BuildKit, defaulting to the build platform so a
# plain (non-buildx) `make docker-build` keeps working unchanged.
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    set -eu; \
    target_os="${TARGETOS:-}"; \
    target_arch="${TARGETARCH:-}"; \
    if [ -z "$target_os" ] || [ -z "$target_arch" ]; then \
      target_os="$(go env GOOS)"; \
      target_arch="$(go env GOARCH)"; \
    fi; \
    echo "building huddlescope for $target_os/$target_arch"; \
    CGO_ENABLED=0 GOOS="$target_os" GOARCH="$target_arch" \
    go build -trimpath \
      -ldflags="-s -w \
        -X github.com/HuddleScope/huddlescope.github.io/internal/cli.cliVersion=${VERSION} \
        -X github.com/HuddleScope/huddlescope.github.io/internal/cli.cliCommit=${COMMIT} \
        -X github.com/HuddleScope/huddlescope.github.io/internal/cli.cliBuiltAt=${BUILT_AT}" \
      -o /out/huddlescope ./cmd/huddlescope

# ---- Stage 2: minimal runtime ---------------------------------------------
FROM gcr.io/distroless/static

# The distroless/static base ships the system ca-certificates bundle and has
# no shell or package manager; nothing to install.

# Copy only the compiled binary; no source, no .env, no secrets in layers.
COPY --from=build /out/huddlescope /usr/local/bin/huddlescope

# Non-root user (nobody, uid/gid 65534) — the binary does not need privileges.
USER 65534:65534

# Runtime configuration is supplied via environment variables at `docker run`
# time (HSC_*, TURSO_*) — identical to the native binary. Example:
#   docker run --rm -e TURSO_DATABASE_URL=... -e TURSO_AUTH_TOKEN=... \
#     -e HSC_STORAGE_BACKEND=turso ghcr.io/huddlescope/huddlescope.github.io:latest ingest run
ENTRYPOINT ["/usr/local/bin/huddlescope"]
