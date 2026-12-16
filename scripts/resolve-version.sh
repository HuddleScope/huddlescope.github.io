#!/usr/bin/env bash
# resolve-version.sh: Single source of truth for the release version string.
#
# Used by .github/workflows/build-and-release.yaml (issue #203, issue #590)
# and .github/workflows/docker-build.yaml (issue #204) so that every workflow
# resolves the exact same version for a given run. Keep the resolution logic
# here, not inline in a workflow file, so the workflows cannot drift.
#
# Only `v*` tags are considered. The repository also carries `catalog-*`
# release tags (docs/reference-catalogs.md); those are data releases, not
# software versions, and matching them produced asset and image names like
# `vcatalog-cfl-2026-0c88dfa46a03` that no operator could install (issue #590).
#
# Resolution order (deterministic, identical across every job in a run):
#   1. Tag push          -> strip the leading "v" from GITHUB_REF
#                           (e.g. refs/tags/v0.2.0 -> 0.2.0)
#   2. Any other context -> `git describe --tags --match 'v*' --abbrev=0`
#                           (strip "v"), e.g. main -> last reachable v* tag
#   3. No usable tag     -> "sha-" + first 7 chars of GITHUB_SHA
#
# A version resolved from a tag must be a strict X.Y.Z — the same grammar
# scripts/deploy.sh accepts with `--version`. Anything else cannot be
# installed by the deploy script, so it is never published as a version.
#
# Output: the version string on stdout, nothing else.
# Exit codes: 0 on success, 1 on any failure.
#
# Set HSC_REQUIRE_SEMVER=1 to reject a non-semver result (the `sha-` fallback
# included). The release workflow sets it: a release must always carry a
# version an operator can install, while the per-merge image is happy to use
# the fallback.
#
# Locally (no GITHUB_* env vars) the script falls through to the git describe
# path, which makes it testable outside GitHub Actions.

set -euo pipefail

# Strict X.Y.Z, matching the grammar scripts/deploy.sh enforces for
# `--version`. Pre-release and build metadata are deliberately excluded: the
# deploy script would refuse them, so publishing them would produce a release
# nobody can install.
is_semver() {
  printf '%s' "$1" | grep -Eq '^[0-9]+(\.[0-9]+){2}$'
}

strip_v() {
  # Remove a single leading "v" if present; pass through otherwise.
  local v="$1"
  if [[ "$v" == v* ]]; then
    printf '%s' "${v#v}"
  else
    printf '%s' "$v"
  fi
}

resolved=""

# 1) Tag push: extract the version straight from the ref. An unusable tag is
#    a hard error here — it is the operator's explicit request to ship it.
if [[ "${GITHUB_EVENT_NAME:-}" == "push" && "${GITHUB_REF:-}" == refs/tags/* ]]; then
  tag="${GITHUB_REF#refs/tags/}"
  stripped="$(strip_v "$tag")"
  if [[ -n "$stripped" ]]; then
    if ! is_semver "$stripped"; then
      echo "ERROR: tag '${tag}' is not a strict semver version (expected vX.Y.Z, e.g. v1.2.3)" >&2
      echo "ERROR: a release must stay installable via scripts/deploy.sh --version, so refusing to publish '${stripped}'" >&2
      exit 1
    fi
    resolved="$stripped"
  fi
fi

# 2) Fall back to the last reachable v* tag on HEAD. `catalog-*` tags are
#    data releases and must never resolve to a software version; a tag that
#    is present but malformed is skipped rather than fatal, because this path
#    only guesses.
if [[ -z "$resolved" ]] && command -v git >/dev/null 2>&1 &&
  git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  if describe="$(git describe --tags --match 'v*' --abbrev=0 2>/dev/null)"; then
    stripped="$(strip_v "$describe")"
    if [[ -n "$stripped" ]] && is_semver "$stripped"; then
      resolved="$stripped"
    fi
  fi
fi

# 3) No usable tag: the sha fallback names a build, not a release.
if [[ -z "$resolved" ]]; then
  if [[ -n "${GITHUB_SHA:-}" ]]; then
    resolved="sha-$(printf '%s' "$GITHUB_SHA" | cut -c1-7)"
  elif command -v git >/dev/null 2>&1 &&
    git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    sha7="$(git rev-parse --short HEAD 2>/dev/null || true)"
    if [[ -n "$sha7" ]]; then
      resolved="sha-${sha7}"
    fi
  fi
fi

if [[ -z "$resolved" ]]; then
  echo "ERROR: could not resolve a version (no tag, no GITHUB_SHA, no git HEAD)" >&2
  exit 1
fi

if [[ "${HSC_REQUIRE_SEMVER:-}" == "1" ]] && ! is_semver "$resolved"; then
  echo "ERROR: resolved version '${resolved}' is not a strict semver version (expected X.Y.Z)" >&2
  echo "ERROR: cut a release tag first: git tag vX.Y.Z && git push origin vX.Y.Z" >&2
  exit 1
fi

printf '%s\n' "$resolved"