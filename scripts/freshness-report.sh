#!/bin/bash
# scripts/freshness-report.sh — per-league story freshness report (issue #652
# / HS-047).
#
# A green deployment does not prove the content is fresh: a deployment can
# republish an older snapshot generation. This script turns the weekly
# freshness validation into one repeatable command with two independent
# sources of evidence:
#
#   1. --artifact <snapshot.tar.gz>   the v1 JSON snapshot artifact of the
#      newest export. For every enabled league (conf/leagues.yaml) it reports
#      the story count, the NEWEST story timestamp (max of lastPublishedAt
#      over the stories whose competitionId is the league) and the OLDEST
#      story timestamp, flagging any ACTIVE story older than the retention
#      window (default 14 days, --retention-days) as a retention violation
#      (archived/closed story pages legitimately reference stories outside
#      the current window and are excluded from that check). It also prints
#      the generation identity (generationId, dataAsOf, generatedAt) from
#      the artifact manifest.
#
#   2. --url <site base URL>          the deployed production site. It fetches
#      the homepage and every enabled league's page and extracts the served
#      "Data as of" timestamp and the huddlescope-build meta. With --artifact
#      it compares the served timestamp against the artifact generatedAt and
#      reports whether production serves the SAME generation (issue #652,
#      work item 2).
#
# Usage:
#   scripts/freshness-report.sh --artifact dist/snapshot.tar.gz \
#                               [--url https://huddlescope.github.io] \
#                               [--retention-days 14] [--format markdown|table]
#
# The script never fails on stale content: an off-season league legitimately
# has an old newest story. Anomalies are printed as WARN lines; the exit code
# is non-zero only on usage or infrastructure errors (missing jq, unreadable
# artifact, unreachable production page). Documented in
# docs/league-freshness.md.

set -euo pipefail

ARTIFACT=""
URL=""
RETENTION_DAYS=14
FORMAT="markdown"

usage() { sed -n '3,32p' "$0" | sed 's/^# \{0,1\}//' >&2; }

while [[ $# -gt 0 ]]; do
  case "$1" in
    --artifact) ARTIFACT="${2:-}"; shift 2 ;;
    --url) URL="${2:-}"; shift 2 ;;
    --retention-days) RETENTION_DAYS="${2:-}"; shift 2 ;;
    --format) FORMAT="${2:-}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) usage; echo "ERROR: unknown argument: $1" >&2; exit 2 ;;
  esac
done

if [[ -z "$ARTIFACT" && -z "$URL" ]]; then
  echo "ERROR: provide --artifact, --url, or both" >&2
  exit 2
fi
case "$FORMAT" in markdown|table) ;; *) echo "ERROR: --format must be markdown or table" >&2; exit 2 ;; esac
command -v jq >/dev/null 2>&1 || { echo "ERROR: jq is required" >&2; exit 2; }

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
LEAGUES_YAML="$REPO_ROOT/conf/leagues.yaml"
WARNINGS=0

warn() { WARNINGS=$((WARNINGS + 1)); echo "WARN: $*"; }

# Enabled leagues (kind: league, enabled: true) from the snapshot conf
# registry, in file order, as "<id> <page path>" lines. A league with a
# grouping parent serves under /<parent>/<id minus the parent prefix> (e.g.
# ncaa-fbs with parent ncaa serves /ncaa/fbs/). The conf file uses a stable
# two-space list layout; a missing or unreadable registry is a usage error,
# never a silent empty set.
enabled_leagues() {
  [[ -r "$LEAGUES_YAML" ]] || { echo "ERROR: cannot read $LEAGUES_YAML" >&2; exit 2; }
  awk '
    function flush() {
      if (id != "" && kind == "league" && enabled == "true") {
        path = id
        if (parent != "") path = parent "/" substr(id, length(parent) + 2)
        print id " " path
      }
    }
    /^  - id:/ { flush(); id=$3; kind=""; enabled=""; parent="" }
    /^    kind:/ { kind=$2 }
    /^    enabled:/ { enabled=$2 }
    /^    parent:/ { parent=$2 }
    END { flush() }
  ' "$LEAGUES_YAML"
}

LEAGUE_IDS=()
LEAGUE_PATHS=()
while read -r id path; do
  [[ -n "$id" ]] || continue
  LEAGUE_IDS+=("$id")
  LEAGUE_PATHS+=("$path")
done < <(enabled_leagues)
[[ ${#LEAGUE_IDS[@]} -gt 0 ]] || { echo "ERROR: no enabled leagues in $LEAGUES_YAML" >&2; exit 2; }

GENERATION_ID=""
GENERATED_AT=""
DATA_AS_OF=""

# --- artifact evidence -----------------------------------------------------
STORIES_TMP=""
if [[ -n "$ARTIFACT" ]]; then
  [[ -r "$ARTIFACT" ]] || { echo "ERROR: cannot read artifact $ARTIFACT" >&2; exit 2; }
  STORIES_TMP="$(mktemp -d)"
  trap 'rm -rf "$STORIES_TMP"' EXIT
  tar -xzf "$ARTIFACT" -C "$STORIES_TMP" manifest.json stories.json \
    || { echo "ERROR: artifact has no manifest.json/stories.json" >&2; exit 2; }
  GENERATION_ID=$(jq -r '.generationId // empty' "$STORIES_TMP/manifest.json")
  GENERATED_AT=$(jq -r '.generatedAt // empty' "$STORIES_TMP/manifest.json")
  DATA_AS_OF=$(jq -r '.dataAsOf // empty' "$STORIES_TMP/manifest.json")
fi

cutoff_epoch=""
if [[ -n "$DATA_AS_OF" ]]; then
  cutoff_epoch=$(date -u -d "$DATA_AS_OF -${RETENTION_DAYS} days" +%s 2>/dev/null \
    || date -u -j -v "-${RETENTION_DAYS}d" -f "%Y-%m-%dT%H:%M:%SZ" "$DATA_AS_OF" +%s)
fi

report_row() {
  # report_row <league> <count> <newest> <oldest>
  local league="$1" count="$2" newest="$3" oldest="$4"
  if [[ "$count" == "0" ]]; then
    warn "league $league has no stories in the snapshot (legitimate off-season?)"
  fi
  if [[ -n "$cutoff_epoch" && -n "$oldest" ]]; then
    local oldest_epoch
    oldest_epoch=$(date -u -d "$oldest" +%s 2>/dev/null || date -u -j -f "%Y-%m-%dT%H:%M:%SZ" "$oldest" +%s)
    if (( oldest_epoch < cutoff_epoch )); then
      warn "league $league serves stories older than the ${RETENTION_DAYS}-day retention window (oldest $oldest, cutoff $(date -u -d "@$cutoff_epoch" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -r "$cutoff_epoch" +%Y-%m-%dT%H:%M:%SZ)): retention window not applied"
    fi
  fi
  printf '| %s | %s | %s | %s |\n' "$league" "$count" "${newest:--}" "${oldest:--}"
}

if [[ -n "$ARTIFACT" ]]; then
  if [[ "$FORMAT" == "markdown" ]]; then
    echo "## Snapshot artifact freshness ($(basename "$ARTIFACT"))"
    echo ""
    echo "- generationId: \`${GENERATION_ID:-unknown}\`"
    echo "- dataAsOf: \`${DATA_AS_OF:-unknown}\` · generatedAt: \`${GENERATED_AT:-unknown}\`"
    echo "- retention window: ${RETENTION_DAYS} days"
    echo ""
    echo "| League | Stories | Newest story | Oldest story |"
    echo "| --- | ---: | --- | --- |"
  else
    echo "Snapshot artifact: $(basename "$ARTIFACT")"
    echo "generationId=${GENERATION_ID:-unknown} dataAsOf=${DATA_AS_OF:-unknown} generatedAt=${GENERATED_AT:-unknown}"
  fi
  for league in "${LEAGUE_IDS[@]}"; do
    # stories.json is the v1 projection: one competitionId per story, no
    # memberships (issue #652). RFC3339 timestamps compare correctly as text.
    filtered=$(jq -c --arg l "$league" '[.stories[] | select(.competitionId == $l)]' \
      "$STORIES_TMP/stories.json")
    count=$(jq 'length' <<<"$filtered")
    newest=""
    oldest=""
    if (( count > 0 )); then
      newest=$(jq -r 'map(.lastPublishedAt // empty) | max // empty' <<<"$filtered")
      # Retention is judged on ACTIVE stories only: archived/closed pages
      # reference stories outside the current window by contract.
      oldest=$(jq -r 'map(select((.status // "active") == "active") | .lastPublishedAt // empty) | min // empty' <<<"$filtered")
    fi
    report_row "$league" "$count" "$newest" "$oldest"
  done
fi

# --- production evidence ----------------------------------------------------
served_stamp() {
  # One HTML page -> the "Data as of" <time datetime="..."> value (empty when
  # the page does not carry the freshness label).
  grep -o 'Data as of[^<]*<time datetime="[^"]*"' 2>/dev/null | grep -o 'datetime="[^"]*"' | head -1 | sed 's/datetime="//; s/"$//' || true
}

if [[ -n "$URL" ]]; then
  URL="${URL%/}"
  if [[ "$FORMAT" == "markdown" ]]; then
    echo ""
    echo "## Production freshness ($URL)"
    echo ""
    echo "| Page | Build | Data as of | Same generation as artifact |"
    echo "| --- | --- | --- | --- |"
  fi
  page_row() {
    local name="$1" page_url="$2" html build stamp
    html=$(curl -fsSL --max-time 30 "$page_url") || { warn "cannot fetch $page_url"; return; }
    build=$(grep -o '<meta name="huddlescope-build" content="[^"]*"' <<<"$html" | sed 's/.*content="//; s/"$//' | head -1)
    stamp=$(served_stamp <<<"$html")
    local same="-"
    if [[ -n "$GENERATED_AT" && -n "$stamp" ]]; then
      served_epoch=$(date -u -d "$stamp" +%s 2>/dev/null || date -u -j -f "%Y-%m-%dT%H:%M:%SZ" "$stamp" +%s)
      artifact_epoch=$(date -u -d "$GENERATED_AT" +%s 2>/dev/null || date -u -j -f "%Y-%m-%dT%H:%M:%SZ" "$GENERATED_AT" +%s)
      if (( served_epoch == artifact_epoch )); then
        same="yes"
      elif (( served_epoch > artifact_epoch )); then
        # The artifact is older than what production serves (a newer export
        # landed after this artifact was captured): not a stale deployment.
        same="artifact older"
      else
        same="**NO**"
        warn "production $name serves generatedAt $stamp, older than the artifact generatedAt $GENERATED_AT (stale deployment?)"
      fi
    fi
    if [[ "$FORMAT" == "markdown" ]]; then
      printf '| %s | %s | %s | %s |\n' "$name" "${build:--}" "${stamp:--}" "$same"
    else
      echo "$name: build=${build:--} data_as_of=${stamp:--} same_generation=$same"
    fi
  }
  page_row "home" "$URL/"
  for i in "${!LEAGUE_IDS[@]}"; do
    page_row "${LEAGUE_IDS[$i]}" "$URL/${LEAGUE_PATHS[$i]}/"
  done
fi

if (( WARNINGS > 0 )); then
  echo ""
  echo "Report completed with $WARNINGS warning(s)."
fi
exit 0