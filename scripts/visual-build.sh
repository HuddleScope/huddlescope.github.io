#!/bin/bash
# scripts/visual-build.sh — build the deterministic visual-test site
# (issue #150 / BRAND-07).
#
# Usage:
#   scripts/visual-build.sh [--out <dir>] [--build <marker>]
#
# Packages the committed visual fixture (web/fixtures/visual: short, long and
# multi-source stories, prepared photo variants (issue #323), no demo
# markers) into a site-snapshot archive with
# `huddlescope export package` and renders it with scripts/site-build.sh, the
# same validate -> restore -> clean Hugo build -> verify-html path that
# publish-site.yml uses in production. The build marker
# (<meta name="huddlescope-build">) is set the same way production sets it,
# through HUGO_PARAMS_BUILD.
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
# Fixed so the rendered freshness label never depends on the build time.
LAST_INGEST="2026-11-20T12:00:00Z"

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

WORK="$(mktemp -d "${TMPDIR:-/tmp}/huddlescope-visual-build.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT

"$HUDDLESCOPE" export package \
  --data-dir "$FIXTURE/data" \
  --content-dir "$FIXTURE/stories" \
  --media-dir "$FIXTURE/media" \
  --out "$WORK/visual-snapshot" \
  --last-ingest "$LAST_INGEST" \
  --source-commit "$BUILD" \
  --output json > /dev/null

HUGO_PARAMS_BUILD="$BUILD" bash scripts/site-build.sh \
  --snapshot "$WORK/visual-snapshot.tar.gz" \
  --out "$OUT"

echo "Visual-test site built into $OUT (build marker: $BUILD)"
