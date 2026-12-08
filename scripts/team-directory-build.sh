#!/bin/bash
# scripts/team-directory-build.sh — build the complete team directory
# fixture site (issue #406 / UX-05).
#
# Usage:
#   scripts/team-directory-build.sh [--out <dir>]
#
# The team directory search and filters (web/assets/js/team-directory.js)
# are tested and measured against every configured team, not a sample:
#   1. `huddlescope catalog build` (offline: no database, no network) turns
#      conf/leagues.yaml and conf/teams.yaml into one catalog per league;
#   2. the leagues case snapshot (web/fixtures/cases/leagues: NFL, CFL,
#      NCAA with FBS and FCS sections) gets every catalog team of those
#      leagues, placed by its catalog conference and division, and each
#      league's conferences from its catalog (a fixture team with the same
#      name as a catalog team stays as it is, so the fixture stories keep
#      their team);
#   3. Hugo renders it into the output (default dist/team-directory-site).
# tests/visual/team-directory.spec.mjs serves that output. No team, league
# or conference is named here; nothing under web/ is written.
#
# Environment: HUGO (default scripts/hugo.sh), HUDDLESCOPE (default
# dist/huddlescope; built with `make build` when missing).

set -euo pipefail

cd "$(dirname "$0")/.."
# shellcheck source=scripts/lib/site-workspace.sh
source scripts/lib/site-workspace.sh

OUT="dist/team-directory-site"
CASE="web/fixtures/cases/leagues"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --out) OUT="${2:-}"; shift 2 ;;
    -h|--help) sed -n '2,22p' "$0"; exit 0 ;;
    *) echo "ERROR: team-directory-build: unknown argument: $1" >&2; exit 1 ;;
  esac
done

HUGO="${HUGO:-scripts/hugo.sh}"
HUDDLESCOPE="${HUDDLESCOPE:-dist/huddlescope}"
if [[ ! -x "$HUDDLESCOPE" ]]; then
  make build > /dev/null
fi

WORK="$(mktemp -d "${TMPDIR:-/tmp}/huddlescope-team-directory.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT

"$HUDDLESCOPE" catalog build --out "$WORK/catalog" > /dev/null

# The leagues of the fixture with their own team list: those whose
# competitions entry has no child leagues.
leagues="$(jq -r '.competitions[] | select(.leagues == [.id]) | .id' "$CASE/homepage.json")"
catalogs=()
for league in $leagues; do
  [[ -f "$WORK/catalog/$league/teams.json" ]] || { echo "ERROR: no catalog for league $league" >&2; exit 1; }
  catalogs+=("$WORK/catalog/$league/teams.json")
done

WS="$WORK/site"
site_workspace_prepare web "$WS" > /dev/null
cp web/fixtures/feeds.json "$WS/data/feeds.json"
jq -s '
  .[0] as $home | .[1:] as $catalogs
  | ($home.teams | map(.name)) as $kept
  | ($catalogs | map(.teams[]) | map(select(.name as $n | $kept | index($n) | not))
      | map({slug, name, short_name: (.short_name // .name), abbreviation: (.abbreviation // ""),
             league} + (if .conference then {conference} else {} end)
             + (if .division then {divisionId: .division} else {} end))) as $added
  | ($catalogs | map({key: .league, value: (.competition.conferences // [])
      | map({id, name} + (if .short_name then {shortName: .short_name} else {} end)
             + (if .divisions then {divisions} else {} end))}) | from_entries) as $confs
  | $home
  | .teams = ($home.teams + $added)
  | .competitions |= map(
      if $confs[.id] != null then .conferences = $confs[.id] else . end
      | .id as $id | .leagues as $ls
      | .teams = ([$home.teams[], $added[]] | map(select(.league as $l | $ls | index($l))) | length))
' "$CASE/homepage.json" "${catalogs[@]}" > "$WS/data/homepage.json"

for id in $(jq -r '.stories[].id' "$CASE/homepage.json"); do
  [[ -f "web/fixtures/content/stories/$id.md" ]] && cp "web/fixtures/content/stories/$id.md" "$WS/content/stories/"
done
if [[ -d "$CASE/stories" ]]; then
  cp "$CASE/stories/"*.md "$WS/content/stories/"
fi

mkdir -p "$(dirname "$OUT")"
OUT_ABS="$(cd "$(dirname "$OUT")" && pwd)/$(basename "$OUT")"
"$HUGO" -s "$WS" --destination "$OUT_ABS" --cleanDestinationDir > /dev/null

echo "Team directory site built into $OUT ($(jq '.teams | length' "$WS/data/homepage.json") teams)"
