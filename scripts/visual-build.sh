#!/bin/bash
# scripts/visual-build.sh — build the deterministic visual-test site
# (issue #150 / BRAND-07).
#
# Usage:
#   scripts/visual-build.sh [--out <dir>] [--build <marker>]
#
# Builds the committed visual fixture artifact (web/fixtures/visual/
# snapshot.tar.gz: short, long and multi-source stories with their committed
# state and prepared photo variants (issue #323), no demo markers) with
# scripts/site-build.sh, the same validate -> project -> clean Hugo build ->
# verify-html path that publish-site.yml uses in production. Since issue
# #459 / SNAP-10 the artifact is committed and generated through the real
# ingest contract (internal/fixturegen), never packaged at build time. The
# build marker (<meta name="huddlescope-build">) is set the same way
# production sets it, through HUGO_PARAMS_BUILD.
#
# The output (default: dist/visual-site) is what the Playwright suite in
# tests/visual serves and screenshots. Nothing under web/ is written.
#
# Environment: HUGO (default scripts/hugo.sh), HUDDLESCOPE (default
# dist/huddlescope; built with `make build` when missing).

set -euo pipefail

cd "$(dirname "$0")/.."

OUT="dist/visual-site"
# A fixed marker keeps the screenshots byte-stable; CI passes the commit SHA.
BUILD="visual-fixture"
FIXTURE="web/fixtures/visual"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --out) OUT="${2:-}"; shift 2 ;;
    --build) BUILD="${2:-}"; shift 2 ;;
    -h|--help) sed -n '2,20p' "$0"; exit 0 ;;
    *) echo "ERROR: visual-build: unknown argument: $1" >&2; exit 1 ;;
  esac
done

export HUGO="${HUGO:-scripts/hugo.sh}"
export HUDDLESCOPE="${HUDDLESCOPE:-dist/huddlescope}"
if [[ ! -x "$HUDDLESCOPE" ]]; then
  make build >/dev/null
fi

SNAPSHOT="$FIXTURE/snapshot.tar.gz"
[[ -f "$SNAPSHOT" ]] || { echo "ERROR: visual-build: missing fixture artifact $SNAPSHOT" >&2; exit 1; }

# The visual fixture ships its own source directory (issue #459 / SNAP-10):
# the projection re-creates sources.json from configuration, so the fixture
# points the projection at its curated directory instead of conf/sources/.
export HSC_SOURCES_FILE="${HSC_SOURCES_FILE:-$PWD/$FIXTURE/sources.yaml}"

HUGO_PARAMS_BUILD="$BUILD" bash scripts/site-build.sh \
  --snapshot "$SNAPSHOT" \
  --out "$OUT" \
  --games "$PWD/web/fixtures/games.json"

echo "Visual-test site built into $OUT (build marker: $BUILD)"
