#!/bin/bash
# scripts/homepage-baseline.sh — homepage page-weight and build-timing
# baseline for the homepage redesign (issue #558 / HS-RD-01).
#
# Builds the homepage from a fixture case (default: the reusable shell
# fixture web/fixtures/cases/homepage-shell, 24 stories) in a throwaway
# workspace and reports:
#   - buildSeconds: wall-clock seconds of RUNS clean Hugo builds (median in
#     medianBuildSeconds), same pinned Hugo as every other site script;
#   - pageWeight: the bytes the homepage actually pulls on first load —
#     index.html plus every fingerprinted .css/.js asset it references —
#     with the file count in pageRequests.
#
# The JSON report goes to stdout, or to --out <file>. Run it before and
# after a layout change and compare the two reports; the committed baseline
# for the redesign lives in web/fixtures/cases/homepage-shell/baseline.json.
#
# Usage: scripts/homepage-baseline.sh [--case CASE] [--runs N] [--out FILE]
# Environment: HUGO (default scripts/hugo.sh).

set -euo pipefail
# Numeric parsing (awk/jq medians, byte counts) must not depend on the
# caller's locale decimal separator.
export LC_ALL=C

cd "$(dirname "$0")/.."
REPO_ROOT="$(pwd)"
# shellcheck source=scripts/lib/site-workspace.sh
source scripts/lib/site-workspace.sh

CASE="homepage-shell"
RUNS=3
OUT=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --case) CASE="${2:-}"; shift 2 ;;
    --runs) RUNS="${2:-}"; shift 2 ;;
    --out) OUT="${2:-}"; shift 2 ;;
    -h|--help) sed -n '2,20p' "$0"; exit 0 ;;
    *) echo "ERROR: homepage-baseline: unknown argument: $1" >&2; exit 1 ;;
  esac
done

FIXTURE="$REPO_ROOT/web/fixtures/cases/$CASE/homepage.json"
[[ -f "$FIXTURE" ]] || { echo "ERROR: no fixture at $FIXTURE" >&2; exit 1; }

# Issue #616: `command` skips shell-function lookup, so a bare command name
# (HUGO=hugo) resolves through PATH instead of recursing into this wrapper.
HUGO="${HUGO:-scripts/hugo.sh}"
hugo() { command "$HUGO" "$@"; }
hugo version &> /dev/null || { echo "ERROR: cannot run Hugo ($HUGO)" >&2; exit 1; }

WORK="$(mktemp -d "${TMPDIR:-/tmp}/huddlescope-homepage-baseline.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT

site_workspace_prepare web "$WORK/web"
cp web/fixtures/feeds.json "$WORK/web/data/feeds.json"
cp web/fixtures/sources.json "$WORK/web/data/sources.json"
cp "$FIXTURE" "$WORK/web/data/homepage.json"

# Build timings: RUNS clean builds, each into its own destination.
timings=()
for i in $(seq 1 "$RUNS"); do
  start=$(python3 -c 'import time; print(time.time())')
  "$HUGO" -s "$WORK/web" --quiet --destination "$WORK/public-$i" --logLevel warn > /dev/null
  end=$(python3 -c 'import time; print(time.time())')
  timings+=("$(python3 -c "print(round($end - $start, 3))")")
done
PUBLIC="$WORK/public-$RUNS"

# Page weight: index.html plus the fingerprinted css/js assets it references.
index_bytes=$(wc -c < "$PUBLIC/index.html" | tr -d ' ')
total="$index_bytes"
requests=1
while IFS= read -r asset; do
  [[ -f "$PUBLIC/$asset" ]] || continue
  requests=$((requests + 1))
  total=$((total + $(wc -c < "$PUBLIC/$asset" | tr -d ' ')))
done < <(grep -oE '(href|src)="[^"]+\.(css|js)"' "$PUBLIC/index.html" \
  | sed -E 's/^(href|src)="//; s/"$//' | sort -u)

median=$(printf '%s\n' "${timings[@]}" | sort -n | awk '{a[NR]=$1} END {print (NR%2)? a[(NR+1)/2] : (a[NR/2]+a[NR/2+1])/2}')

report=$(jq -n \
  --arg fixture "web/fixtures/cases/$CASE" \
  --arg hugo "$("$HUGO" version | awk '{print $2}')" \
  --arg measuredAt "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  --argjson runs "$RUNS" \
  --argjson buildSeconds "$(printf '%s\n' "${timings[@]}" | jq -s .)" \
  --argjson medianBuildSeconds "$median" \
  --argjson indexHtmlBytes "$index_bytes" \
  --argjson pageWeightBytes "$total" \
  --argjson pageRequests "$requests" \
  '{fixture: $fixture, hugo: $hugo, measuredAt: $measuredAt,
    runs: $runs, buildSeconds: $buildSeconds, medianBuildSeconds: $medianBuildSeconds,
    indexHtmlBytes: $indexHtmlBytes, pageWeightBytes: $pageWeightBytes,
    pageRequests: $pageRequests}')

if [[ -n "$OUT" ]]; then
  printf '%s\n' "$report" > "$OUT"
  echo "wrote $OUT" >&2
fi
printf '%s\n' "$report"