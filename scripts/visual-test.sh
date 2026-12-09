#!/bin/bash
# scripts/visual-test.sh — visual regression and WCAG 2.2 AA smoke tests
# (issue #150 / BRAND-07).
#
# Usage:
#   scripts/visual-test.sh [playwright args...]
#   scripts/visual-test.sh --update-snapshots   # refresh the baselines
#
# 1. Builds the deterministic fixture site (scripts/visual-build.sh: the
#    production snapshot -> site-build.sh path) into dist/visual-site, and
#    the complete team directory (scripts/team-directory-build.sh, issue
#    #406) into dist/team-directory-site.
# 2. Runs the Playwright suite in tests/visual inside the pinned Playwright
#    Docker image, always as linux/amd64, so a run on a laptop renders the
#    same pixels (fonts, anti-aliasing) as CI. The image tag follows the
#    @playwright/test version in tests/visual/package.json.
# On failure, screenshots, diffs and traces are in tests/visual/test-results
# and the HTML report in tests/visual/playwright-report.
#
# Environment:
#   VISUAL_SKIP_BUILD=1   reuse an existing dist/visual-site
#   VISUAL_BUILD          build marker the release-integrity spec expects
#                         (default visual-fixture; CI passes the commit SHA)
#   VISUAL_PLATFORM       Docker platform (default linux/amd64, what CI and
#                         the committed baselines use). On an Apple Silicon
#                         machine with a small Docker VM, emulated Chromium
#                         can be OOM-killed; VISUAL_PLATFORM=linux/arm64
#                         runs natively and still checks every layout and
#                         accessibility rule, but its screenshots can differ
#                         from the amd64 baselines by a few anti-aliased
#                         pixels (see docs/visual-testing.md).

set -euo pipefail

cd "$(dirname "$0")/.."
REPO="$(pwd)"

if [[ "${VISUAL_SKIP_BUILD:-}" != 1 || ! -f dist/visual-site/index.html ]]; then
  bash scripts/visual-build.sh --out dist/visual-site
fi
# Issue #406: the complete team directory for team-directory.spec.mjs.
if [[ "${VISUAL_SKIP_BUILD:-}" != 1 || ! -f dist/team-directory-site/teams/index.html ]]; then
  bash scripts/team-directory-build.sh --out dist/team-directory-site
fi

command -v docker > /dev/null || { echo "ERROR: docker is required (pinned Playwright image)" >&2; exit 1; }
PW_VERSION=$(sed -n 's/.*"@playwright\/test": "\([0-9.]*\)".*/\1/p' tests/visual/package.json)
[[ -n "$PW_VERSION" ]] || { echo "ERROR: cannot read the @playwright/test version" >&2; exit 1; }
IMAGE="mcr.microsoft.com/playwright:v${PW_VERSION}-noble"

echo "Running the visual suite in $IMAGE (${VISUAL_PLATFORM:-linux/amd64})"
rm -rf tests/visual/test-results tests/visual/playwright-report

# node_modules lives on a tmpfs: Linux binaries never land in
# the working tree, and the installed tree is never a shared writable
# volume. --user keeps written baselines/results owned by the caller.
# Issue #439 / CI-PERF-06: the npm *download* cache lives under the repo
# (.cache/visual-npm, gitignored; CI caches it keyed by
# tests/visual/package-lock.json) so `npm ci` reuses tarballs across runs
# without sharing node_modules. --prefer-offline uses those tarballs and
# only reaches the network for what the lockfile pins are missing.
NPM_CACHE_DIR="${VISUAL_NPM_CACHE:-$REPO/.cache/visual-npm}"
mkdir -p "$NPM_CACHE_DIR"
docker run --rm --platform "${VISUAL_PLATFORM:-linux/amd64}" --ipc=host --init \
  --user "$(id -u):$(id -g)" -e HOME=/tmp -e CI="${CI:-}" -e VISUAL_BUILD="${VISUAL_BUILD:-visual-fixture}" \
  -e npm_config_cache=/work/.cache/visual-npm \
  -v "$REPO:/work" --tmpfs /work/tests/visual/node_modules:exec,mode=1777 \
  -w /work/tests/visual \
  "$IMAGE" \
  sh -c 'npm ci --prefer-offline --no-audit --no-fund --no-update-notifier --loglevel=error && npx playwright test "$@"' playwright "$@"
