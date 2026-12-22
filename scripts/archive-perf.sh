#!/usr/bin/env bash
# ARCH-PERF: paired Hugo render benchmark for the date archive and the static
# search (issue #573).
#
# Historical record (issue #637 / HS-043): the monthly date archive this
# script measures was retired — /archive/ is now a redirect stub and no
# month pages exist. On the current tree the `archive` and `neither`
# variants render the redirect stubs (and the `strip` removals are no-ops)
# and the month scales no longer change the rendered surface; the paired
# comparisons only mean something against refs that predate the retirement.
#
# The archive and search rollout (#557) multiplied the Hugo render time of a
# production-sized snapshot. This script reproduces that comparison locally and
# keeps it reproducible: it renders one synthetic, production-sized projection
# against several Hugo source trees and reports the median of repeated runs, so
# a follow-up change is measured against the same baseline instead of against a
# CI log. docs/archive-render-regression.md records what it produced.
#
# What it measures
# ----------------
# For every (scale x tree x variant) cell it builds a throwaway Hugo workspace
# from a copy of web/ and reports:
#   wall   wall time of the Hugo process, seconds (median of the runs)
#   spread the min-max of those runs, so a noisy host is visible instead of
#          being averaged away
#   hugo   Hugo's own "Total in" (the number the CI logs quote), milliseconds
#   pages  Hugo's rendered page count
#   paged  Hugo's paginator page count (renders beyond page 1)
#   disk   the rendered site on disk, KiB (taken once per cell: the rendered
#          tree is a deterministic function of the input)
#   gzip   the rendered site, tarred and gzip -9 compressed, KiB (same)
# and prints the median of HSC_ARCHIVE_RUNS runs per cell (default 3; issue
# #573 asks for a median, which unlike a mean does not hide the variance of a
# shared runner). The trees are interleaved inside the run loop, so a machine
# that slows down while the benchmark runs slows every tree equally.
#
# Scales
# ------
# Positional arguments are `STORIES` or `STORIES:MONTHS`:
#   bash scripts/archive-perf.sh 1000 5000 11000      # 1k/5k/11k, one month
#   bash scripts/archive-perf.sh 11000:1 11000:2 11000:12
#       the same 11,000 stories concentrated in one month, two months or
#       twelve. Concentration is what matters for a month-keyed archive: the
#       pagination of the largest month grows with it.
# HSC_ARCHIVE_MONTHS sets the default month count (1).
#
# Trees (the paired comparison)
# -----------------------------
#   HSC_ARCHIVE_REF="e6bf360 2450364 -"
#       a space-separated list of git refs whose web/ tree is rendered instead
#       of the working tree; `-` (the default) is the working tree. The first
#       parent of the #557 merge and the merge itself are the two trees issue
#       #573 asks to compare.
#
# Variants (the feature matrix of the issue)
# ------------------------------------------
#   both     archive + search         the tree as it is
#   archive  archive only             no /search/index.json page
#   search   search only              no /archive/ tree at all
#   neither  archive and search off   the pre-#557 surface
# Every variant is the same tree with the other feature removed, so a pair
# differs in exactly one feature and pays the same cost for everything else
# (story pages, /stories/ pagination, league and team pages). A tree that
# predates #557 has neither feature, so it only has the `neither` surface.
#
# Usage
# -----
#   make site-archive-perf
#   bash scripts/archive-perf.sh
#   HSC_ARCHIVE_REF="e6bf360 2450364 -" HSC_ARCHIVE_RUNS=3 \
#     bash scripts/archive-perf.sh 11000:1 11000:2 11000:12
#   HSC_ARCHIVE_VARIANTS="both archive search neither" \
#     bash scripts/archive-perf.sh 1000 5000 11000
#
# No production payload is read or written: the projection is synthetic, built
# with jq from web/fixtures/homepage.json, and every build runs in a temporary
# directory. Nothing under web/ is touched.

set -euo pipefail
export LC_ALL=C
cd "$(dirname "$0")/.."
REPO_ROOT="$(pwd)"

SCALES=("$@")
if [ "${#SCALES[@]}" -eq 0 ]; then
  SCALES=(1000 5000 11000)
fi
DEFAULT_MONTHS="${HSC_ARCHIVE_MONTHS:-1}"
RUNS="${HSC_ARCHIVE_RUNS:-3}"
read -r -a REFS <<< "${HSC_ARCHIVE_REF:--}"
read -r -a VARIANTS <<< "${HSC_ARCHIVE_VARIANTS:-both archive search neither}"
HUGO="${HUGO:-scripts/hugo.sh}"

WORK_DIR="$(mktemp -d)"
cleanup() { rm -rf "$WORK_DIR" 2>/dev/null || true; }
trap cleanup EXIT

log() { echo "[$(date '+%H:%M:%S')] $*"; }
die() { echo "ERROR: archive-perf: $*" >&2; exit 1; }

command -v jq > /dev/null || die "jq is required"
command -v gzip > /dev/null || die "gzip is required"
command -v python3 > /dev/null || die "python3 is required"
$HUGO version > /dev/null 2>&1 || die "cannot run Hugo ($HUGO)"

# ---------------------------------------------------------------------------
# The synthetic projection
# ---------------------------------------------------------------------------
# One story per entry of `storyPages`, spread evenly over the last MONTHS
# calendar months of the fixture's generation time. MONTHS=1 puts every story
# in a single month, the worst case for a month-keyed archive. Stories carry
# no team and no tag, so the team and topic pages stay at fixture size and the
# measurement isolates the archive and the search. The months are real
# calendar months counted back from the fixture's generatedAt, so the realised
# distribution is exactly MONTHS months whatever day of the month the fixture
# was generated on.
month_list() { # COUNT: "YYYY-MM" per line, newest first
  local count="$1" gy gm total i t
  gy=$(jq -r '.generatedAt[0:4]' "$REPO_ROOT/web/fixtures/homepage.json")
  gm=$((10#$(jq -r '.generatedAt[5:7]' "$REPO_ROOT/web/fixtures/homepage.json")))
  total=$((gy * 12 + gm - 1))
  for ((i = 0; i < count; i++)); do
    t=$((total - i))
    printf '%04d-%02d\n' "$((t / 12))" "$((t % 12 + 1))"
  done
}

generate_projection() { # OUT STORIES MONTHS
  local months_json
  months_json=$(month_list "$3" | jq -R -s 'split("\n") | map(select(length > 0))')
  jq --argjson n "$2" --argjson monthList "$months_json" '
    . as $b
    | (($n / ($monthList | length)) | floor | if . < 1 then 1 else . end) as $per
    | ([range(0; $n)] | map(
        . as $i
        | ($monthList[(($i * ($monthList | length) / $n) | floor)]) as $month
        | (1 + (($i * 7) % 28)) as $day
        | ($month + "-" + (if $day < 10 then "0" else "" end)
             + ($day | tostring) + "T12:00:00Z") as $last
        | ($month + "-" + (if $day < 10 then "0" else "" end)
             + ($day | tostring) + "T11:00:00Z") as $first
        | ("perf-" + ($i | tostring)) as $s
        | {
            storyId: $s, slug: $s,
            firstSeenAt: $first,
            title: ("Perf story " + ($i | tostring)),
            description: ("Perf story " + ($i | tostring) + " summary."),
            canonical: ("/stories/" + $s + "/"),
            teams: [], leagues: ["nfl"], people: [], tags: [],
            firstPublishedAt: $first, lastPublishedAt: $last,
            articles: [
              { sourceId: "espn", sourceName: "ESPN",
                url: ("https://espn.example.com/nfl/" + $s),
                title: ("ESPN coverage of " + $s), publishedAt: $last },
              { sourceId: "nfl-com", sourceName: "NFL.com",
                url: ("https://nfl.example.com/news/" + $s),
                title: ("NFL.com coverage of " + $s), publishedAt: $last }
            ],
            source: "multi", pageKey: $s
          }
      )) as $pages
    | .generatedAt = $b.generatedAt
    | .storyPages = $pages
    | .stories = ($pages | map({
        id: .storyId, title: .title, summary: .description,
        firstPublishedAt: .firstPublishedAt, lastPublishedAt: .lastPublishedAt,
        score: 50, evidenceLevel: "reported", evidenceLevelCSS: "reported",
        storyPath: .canonical,
        publishers: [
          { id: "espn-nfl", name: "ESPN", url: "https://espn.example.com/nfl/x" },
          { id: "nfl-com", name: "NFL.com", url: "https://nfl.example.com/news/x" }
        ],
        teams: [], leagues: ["nfl"]
      }))
  ' "$REPO_ROOT/web/fixtures/homepage.json" > "$1"
}

# ---------------------------------------------------------------------------
# Source trees and variants
# ---------------------------------------------------------------------------
# tree DEST REF: a throwaway copy of web/ — the working tree for `-`, or the
# tree of REF (git archive, so no worktree is added) otherwise.
tree() { # DEST REF
  local dest="$1" ref="$2"
  mkdir -p "$dest"
  if [ "$ref" = "-" ]; then
    tar -C "$REPO_ROOT/web" \
      --exclude=./public --exclude=./resources --exclude=./data \
      --exclude=./fixtures --exclude=./static/media --exclude=./.hugo_build.lock \
      -cf - . | tar -C "$dest" -xf -
  else
    git -C "$REPO_ROOT" archive "$ref" web | tar -x -C "$dest" --strip-components=1
  fi
  mkdir -p "$dest/data"
  cp "$REPO_ROOT/web/fixtures/feeds.json" "$dest/data/feeds.json"
  cp "$REPO_ROOT/web/fixtures/sources.json" "$dest/data/sources.json"
}

# strip VARIANT WS: remove one feature from a workspace copy. Only the pages
# and layouts of the removed feature go: the rest of the site, including the
# taxonomy and menu registrations, is identical in every variant.
strip() { # VARIANT WS
  case "$1" in
  both) ;;
  archive) rm -f "$2/content/search/_index.md" ;;
  search)
    rm -rf "$2/content/archive" "$2/layouts/archive" "$2/layouts/partials/archive"
    ;;
  neither)
    rm -f "$2/content/search/_index.md"
    rm -rf "$2/content/archive" "$2/layouts/archive" "$2/layouts/partials/archive"
    ;;
  *) die "unknown variant: $1" ;;
  esac
}

median() { sort -n | awk '{a[NR]=$1} END {if (NR) print (NR%2)?a[(NR+1)/2]:(a[NR/2]+a[NR/2+1])/2}'; }
stat_line() { awk -v label="$2" 'index($0, label) { print $NF; exit }' "$1"; }
ref_label() { [ "$1" = "-" ] && echo "working tree" || echo "$1"; }

METRICS="wall hugo pages paged disk gzip"

# ---------------------------------------------------------------------------
log "archive-perf: $($HUGO version | head -1)"
log "runs=$RUNS variants=${VARIANTS[*]} trees:$(for r in "${REFS[@]}"; do printf ' %s' "$r"; done)"
printf '\n%-7s %-6s %-12s %-8s %8s %13s %9s %7s %7s %9s %9s\n' \
  stories months tree variant wall_s wall_spread hugo_ms pages paged disk_kiB gzip_kiB

for scale in "${SCALES[@]}"; do
  n="${scale%%:*}"
  months="$DEFAULT_MONTHS"
  case "$scale" in *:*) months="${scale##*:}" ;; esac
  DATA="$WORK_DIR/homepage-$n-$months.json"
  generate_projection "$DATA" "$n" "$months"
  USED_MONTHS=$(jq -r '[.storyPages[].lastPublishedAt[0:7]] | unique | length' "$DATA")
  LARGEST=$(jq -r '[.storyPages[].lastPublishedAt[0:7]] | group_by(.) | map(length) | max' "$DATA")
  log "scale $n stories over $USED_MONTHS month(s), largest month $LARGEST"
  for variant in "${VARIANTS[@]}"; do
    # One sample file per metric and tree. The run loop is the outer one, so
    # every tree is sampled at every point of the run and a machine that drifts
    # while the benchmark runs drifts for all of them alike.
    ri=0
    for ref in "${REFS[@]}"; do
      for metric in $METRICS; do : > "$WORK_DIR/s-$variant-$ri-$metric"; done
      ri=$((ri + 1))
    done
    for run in $(seq "$RUNS"); do
      ri=0
      for ref in "${REFS[@]}"; do
        WS="$WORK_DIR/ws"
        OUT="$WORK_DIR/out"
        rm -rf "$WS" "$OUT"
        tree "$WS" "$ref"
        strip "$variant" "$WS"
        cp "$DATA" "$WS/data/homepage.json"
        t0=$(python3 -c 'import time; print(time.time())')
        if ! $HUGO -s "$WS" --destination "$OUT" > "$WORK_DIR/build.log" 2>&1; then
          cat "$WORK_DIR/build.log" >&2
          die "the $variant variant of $(ref_label "$ref") failed at $n stories"
        fi
        t1=$(python3 -c 'import time; print(time.time())')
        S="$WORK_DIR/s-$variant-$ri"
        awk -v a="$t0" -v b="$t1" 'BEGIN { printf "%.2f\n", b - a }' >> "$S-wall"
        awk '/Total in/ { print $3; exit }' "$WORK_DIR/build.log" >> "$S-hugo"
        stat_line "$WORK_DIR/build.log" "Pages " >> "$S-pages"
        stat_line "$WORK_DIR/build.log" "Paginator pages" >> "$S-paged"
        # The rendered tree is a deterministic function of the input, so the
        # artifact accounting is taken once per cell: tarring and gzip -9 of a
        # production-sized site is heavy enough to skew the next timed build.
        if [ "$run" = "$RUNS" ]; then
          du -sk "$OUT" | awk '{print $1}' >> "$S-disk"
          tar -C "$OUT" -cf - . | gzip -9 | wc -c | awk '{ printf "%d\n", $1 / 1024 }' >> "$S-gzip"
        fi
        ri=$((ri + 1))
      done
    done
    rm -rf "$WORK_DIR/ws" "$WORK_DIR/out"
    ri=0
    for ref in "${REFS[@]}"; do
      S="$WORK_DIR/s-$variant-$ri"
      printf '%-7s %-6s %-12s %-8s %8s %13s %9s %7s %7s %9s %9s\n' \
        "$n" "$USED_MONTHS" "$(ref_label "$ref")" "$variant" \
        "$(median < "$S-wall")" \
        "$(sort -n "$S-wall" | awk '{a[NR]=$1} END {printf "%s-%s", a[1], a[NR]}')" \
        "$(median < "$S-hugo")" \
        "$(median < "$S-pages")" "$(median < "$S-paged")" \
        "$(median < "$S-disk")" "$(median < "$S-gzip")"
      rm -f "$WORK_DIR/s-$variant-$ri-"*
      ri=$((ri + 1))
    done
  done
done

log "done"