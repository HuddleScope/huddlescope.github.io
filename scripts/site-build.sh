#!/bin/bash
# scripts/site-build.sh — production Hugo build from a validated site snapshot
# (issue #251 / PUB-05).
#
# Usage:
#   scripts/site-build.sh --snapshot <snapshot.tar.gz> [--out <dir>] [--web-dir <dir>] [--games none|live|<path>]
#
# The only input data is one v1 JSON-only snapshot artifact (schema/snapshot/
# v1, issue #457 / SNAP-08) produced by `huddlescope export run
# --json-artifact`. Since issue #459 / SNAP-10 the Markdown-era site-snapshot
# archive (`export package` / `export restore`) is retired: there is one
# packaging contract, one validation path and one producer.
# The build:
#   1. requires --snapshot and fails if it is missing or does not pass
#      `snapshot validate` (schema, checksums, references, demo markers).
#      There is no fallback: never to web/fixtures, never to whatever is
#      already in web/data or web/content/stories;
#   2. re-projects the artifact into a fresh, throwaway copy of the Hugo
#      source (scripts/lib/site-workspace.sh) with `snapshot project`, so
#      data or pages from an older export or build cannot survive unless
#      they are in this artifact; the artifact's prepared image variants
#      (issue #322) go to static/media;
#   3. deletes the output directory and renders Hugo into it (clean build);
#   4. checks the rendered site: story cards and freshness match the snapshot
#      and no demo/fixture marker leaked (`publish verify-html`), one page per
#      snapshot story, and canonical URLs on the production base URL.
# On any failure the output directory is removed, so a partial or fixture
# build can never be uploaded as a Pages artifact.
#
# Environment:
#   HUGO         Hugo command (default: scripts/hugo.sh, the pinned version)
#   HUDDLESCOPE  huddlescope CLI (default: dist/huddlescope; `make build`)
#   SITE_BASE_URL  expected canonical base URL (default: https://huddlescope.github.io/)
#
# The scoreboard strip (issue #640 / HS-045) is opt-in display data:
#   --games none      (default) no games.json: league pages render no strip
#   --games live      fetch ESPN's unofficial API via `huddlescope games fetch`
#                     after the projection; any failure is a warning, the
#                     build proceeds without the strip (silent degradation)
#   --games <path>    copy a games.json fixture instead (fixture and visual
#                     builds: deterministic, offline)
# The strip never gates publication: production renders the snapshot only,
# and the strip is an addition to, not an input of, that contract.

set -euo pipefail

cd "$(dirname "$0")/.."
# shellcheck source=scripts/lib/site-workspace.sh
source scripts/lib/site-workspace.sh

SNAPSHOT=""
OUT="web/public"
WEB_DIR="web"
GAMES_MODE="none"
HUGO="${HUGO:-scripts/hugo.sh}"
HUDDLESCOPE="${HUDDLESCOPE:-dist/huddlescope}"
SITE_BASE_URL="${SITE_BASE_URL:-https://huddlescope.github.io/}"

usage() {
  echo "Usage: $0 --snapshot <site-snapshot.tar.gz> [--out <dir>] [--web-dir <dir>] [--games none|live|<path>]" >&2
}

die() {
  echo "ERROR: site-build: $*" >&2
  exit 1
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --snapshot) SNAPSHOT="${2:-}"; shift 2 ;;
    --out) OUT="${2:-}"; shift 2 ;;
    --web-dir) WEB_DIR="${2:-}"; shift 2 ;;
  --games) GAMES_MODE="${2:-}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) usage; die "unknown argument: $1" ;;
  esac
done

[[ -n "$OUT" ]] || die "--out must not be empty"
[[ -d "$WEB_DIR" ]] || die "Hugo source directory not found: $WEB_DIR"
OUT_ABS="$(mkdir -p "$(dirname "$OUT")" && cd "$(dirname "$OUT")" && pwd)/$(basename "$OUT")"
WEB_ABS="$(cd "$WEB_DIR" && pwd)"
# The output directory is deleted before the build and on failure: refuse
# anything that is (or contains) the repository or the Hugo source.
case "$(pwd)/" in
  "$OUT_ABS"/*) die "refusing to use $OUT as the output directory (contains the repository)" ;;
esac
case "$WEB_ABS/" in
  "$OUT_ABS"/*) die "refusing to use $OUT as the output directory (contains the Hugo source)" ;;
esac

# From here on, any failure removes the output directory, so neither a
# partial build nor an older one can be uploaded as the Pages artifact.
WORK="$(mktemp -d "${TMPDIR:-/tmp}/huddlescope-site-build.XXXXXX")"
built=false
cleanup() {
  rm -rf "$WORK"
  if [[ "$built" != true ]]; then
    rm -rf "$OUT_ABS"
  fi
}
trap cleanup EXIT

if [[ -z "$SNAPSHOT" ]]; then
  usage
  die "--snapshot is required: the production build only renders a validated JSON snapshot artifact (no fixture or workspace fallback)"
fi
[[ -f "$SNAPSHOT" ]] || die "snapshot archive not found: $SNAPSHOT"
[[ -x "$HUDDLESCOPE" ]] || die "huddlescope CLI not found at $HUDDLESCOPE (run make build or set HUDDLESCOPE)"

# 1. Validate (hard failure before anything is written).
echo "Validating snapshot $SNAPSHOT..."
if ! "$HUDDLESCOPE" snapshot validate "$SNAPSHOT"; then
  die "snapshot $SNAPSHOT failed validation; refusing to build"
fi

# 2. Fresh workspace with only this snapshot's data and story pages.
WS="$WORK/web"
site_workspace_prepare "$WEB_DIR" "$WS"
# Issue #458 / SNAP-09: the snapshot pipeline generates no Markdown. Story
# pages come from the JSON content adapters, so the projection must not add
# (or remove) any Markdown file in the workspace content tree: the .md set is
# exactly the static set the site revision carries.
MD_BEFORE=$(cd "$WS" && find content -name '*.md' -type f 2>/dev/null | sort)
# Read-only consumer path (issue #457 / SNAP-08): re-project the committed
# state into the site data files and place the content-addressed media.
"$HUDDLESCOPE" snapshot project "$SNAPSHOT" --data-dir "$WS/data" --media-dir "$WS/static/media"
[[ -f "$WS/data/homepage.json" ]] || die "projected snapshot has no data/homepage.json"

# Scoreboard strip (issue #640 / HS-045): optional display data placed
# AFTER the projection, never part of it. "live" fetches ESPN's unofficial
# API and degrades silently (warning only); a fixture path is copied as-is
# so fixture and visual builds stay deterministic and offline.
case "$GAMES_MODE" in
  none)
    ;;
  live)
    if ! "$HUDDLESCOPE" games fetch --data-dir "$WS/data"; then
      echo "WARN: games fetch failed; league pages render without the scoreboard strip" >&2
    fi
    ;;
  *)
    [[ -f "$GAMES_MODE" ]] || die "--games path not found: $GAMES_MODE"
    cp "$GAMES_MODE" "$WS/data/games.json"
    ;;
esac

# Issue #163 / HS-PORT-07 (AC-9): the Heartbeat health workflow HTTP-fetches
# the deployed site's data/heartbeat.json to measure publication freshness.
# Hugo's dataDir feeds templates only and never reaches the Pages artifact,
# so the operational data contract files are also placed under static/ to be
# published as data/*.json.
mkdir -p "$WS/static/data"
for site_data in heartbeat.json feeds.json sources.json; do
  [[ -f "$WS/data/$site_data" ]] || die "projected snapshot has no data/$site_data"
  cp "$WS/data/$site_data" "$WS/static/data/$site_data"
done

MD_AFTER=$(cd "$WS" && find content -name '*.md' -type f 2>/dev/null | sort)
if [[ "$MD_BEFORE" != "$MD_AFTER" ]]; then
  die "the snapshot projection changed the Markdown content set (the pipeline must generate no Markdown, issue #458)"
fi

# 3. Clean build into the output directory.
rm -rf "$OUT_ABS"
echo "Hugo version: $("$HUGO" version | head -1)"
"$HUGO" -s "$WS" --destination "$OUT_ABS" --cleanDestinationDir

# 4. Rendered-site checks.
[[ -f "$OUT_ABS/index.html" ]] || die "Hugo produced no index.html"
# The publication-freshness check depends on the deployed heartbeat: fail the
# build rather than ship a site the Heartbeat health workflow cannot probe.
[[ -f "$OUT_ABS/data/heartbeat.json" ]] || die "rendered site has no data/heartbeat.json"

"$HUDDLESCOPE" publish verify-html --public "$OUT_ABS" --candidate "$WS/data/homepage.json" ||
  die "rendered site does not match the snapshot (publish verify-html)"

# One rendered page per snapshot story page (stale or missing pages fail).
# Story pages travel with homepage.json (issue #456): the count is the
# projection length, not Markdown files on disk.
want_pages=$(jq '.storyPages | length' "$WS/data/homepage.json" 2>/dev/null || echo 0)
got_pages=$(site_story_pages "$OUT_ABS")
if [[ "$got_pages" != "$want_pages" ]]; then
  die "rendered $got_pages story pages, snapshot has $want_pages"
fi

# Canonical URLs: every page declares one, on the production base URL.
while IFS= read -r page; do
  canonical=$(grep -o '<link rel="canonical" href="[^"]*"' "$page" | head -1 | sed 's/.*href="//; s/"$//')
  if [[ -z "$canonical" ]]; then
    die "${page#"$OUT_ABS"/} has no canonical link"
  fi
  if [[ "$canonical" != "$SITE_BASE_URL"* ]]; then
    die "${page#"$OUT_ABS"/} canonical $canonical is not under $SITE_BASE_URL"
  fi
done < <(find "$OUT_ABS" -name index.html -type f)

built=true
echo "Production site built from $SNAPSHOT into $OUT ($want_pages story pages)"
