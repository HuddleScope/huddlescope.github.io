#!/bin/bash
# scripts/ux-renders.sh — page-layout renders for design reviews (issue #402 / UX-01).
#
# Usage:
#   scripts/ux-renders.sh [--out <dir>] [--skip-build]
#
# Renders the homepage, /sources/ and the league directory pages at 360, 768
# and 1440 px and writes full-page PNGs plus a JSON report of the vertical gap
# between every major block of each page (page header, section navigation,
# directory, news) and any horizontal overflow. Run it before and after a
# layout change and compare the two output directories.
#
# Two deterministic fixture builds are used, nothing under web/ is written:
#   - dist/visual-site: the visual-test fixture (scripts/visual-build.sh),
#     for the homepage and /sources/ (photos, real publisher names);
#   - dist/ux-league-site: web/fixtures/cases/leagues (NFL, CFL, NCAA with FBS
#     and FCS), for the league, team and conference directories.
# Screenshots run in the pinned Playwright image (like scripts/visual-test.sh).
#
# Environment: HUGO (default scripts/hugo.sh), VISUAL_PLATFORM (default
# linux/amd64).

set -euo pipefail

cd "$(dirname "$0")/.."
REPO="$(pwd)"
# shellcheck source=scripts/lib/site-workspace.sh
source scripts/lib/site-workspace.sh

OUT="dist/ux-renders"
SKIP_BUILD=0
while [[ $# -gt 0 ]]; do
  case "$1" in
    --out) OUT="${2:-}"; shift 2 ;;
    --skip-build) SKIP_BUILD=1; shift ;;
    -h|--help) sed -n '2,21p' "$0"; exit 0 ;;
    *) echo "ERROR: ux-renders: unknown argument: $1" >&2; exit 1 ;;
  esac
done

HUGO="${HUGO:-scripts/hugo.sh}"
LEAGUE_SITE="dist/ux-league-site"

if [[ "$SKIP_BUILD" != 1 || ! -f dist/visual-site/index.html || ! -f "$LEAGUE_SITE/index.html" ]]; then
  bash scripts/visual-build.sh --out dist/visual-site

  WORK="$(mktemp -d "${TMPDIR:-/tmp}/huddlescope-ux-renders.XXXXXX")"
  trap 'rm -rf "$WORK"' EXIT
  site_workspace_prepare web "$WORK/web"
  cp web/fixtures/feeds.json "$WORK/web/data/feeds.json"
  cp web/fixtures/cases/leagues/homepage.json "$WORK/web/data/homepage.json"
  cp web/fixtures/cases/leagues/stories/*.md "$WORK/web/content/stories/"
  rm -rf "$LEAGUE_SITE"
  "$HUGO" -s "$WORK/web" --quiet --destination "$REPO/$LEAGUE_SITE"
fi

command -v docker > /dev/null || { echo "ERROR: docker is required (pinned Playwright image)" >&2; exit 1; }
PW_VERSION=$(sed -n 's/.*"@playwright\/test": "\([0-9.]*\)".*/\1/p' tests/visual/package.json)
IMAGE="mcr.microsoft.com/playwright:v${PW_VERSION}-noble"
mkdir -p "$OUT"

docker run --rm --platform "${VISUAL_PLATFORM:-linux/amd64}" --ipc=host --init \
  --user "$(id -u):$(id -g)" -e HOME=/tmp \
  -v "$REPO:/work" --tmpfs /work/tests/visual/node_modules:exec,mode=1777 \
  -w /work/tests/visual \
  "$IMAGE" \
  sh -c 'npm ci --no-audit --no-fund --no-update-notifier --loglevel=error && node renders.mjs "$@"' renders \
  ../../dist/visual-site "../../$LEAGUE_SITE" "../../$OUT"

echo "Renders and gap report written to $OUT"
