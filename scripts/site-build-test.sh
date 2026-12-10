#!/bin/bash
# scripts/site-build-test.sh — tests for the production build entry point
# scripts/site-build.sh (issue #251 / PUB-05).
#
# Offline and credential-free: it builds the committed v1 snapshot artifacts
# (web/fixtures/snapshots/, synthesized from the fixture corpus through the
# real ingest contract by internal/fixturegen, so every demo marker is
# rewritten at synthesis time) into a temporary directory. Since issue #459 /
# SNAP-10 nothing is packaged at test time: the artifacts are committed and
# validated by the same command production runs. Nothing under web/ is
# written; the script checks that at the end.
#
# Covers: no snapshot / missing / tampered / fixture data → clear failure and
# no output directory; a valid snapshot → clean build with one page per story
# and no fixture leakage, even when the Hugo source dir holds stale fixture
# data and an old build; consecutive builds → a story dropped from the next
# snapshot does not survive in the output; prepared image variants (issue
# #322) are served from the build, and only the snapshot's own variants.
#
# Environment: HUGO (default scripts/hugo.sh), HUDDLESCOPE (default
# dist/huddlescope; built with `make build` when missing).

set -euo pipefail

cd "$(dirname "$0")/.."
# shellcheck source=scripts/lib/site-workspace.sh
source scripts/lib/site-workspace.sh

export HUGO="${HUGO:-scripts/hugo.sh}"
export HUDDLESCOPE="${HUDDLESCOPE:-dist/huddlescope}"
if [[ ! -x "$HUDDLESCOPE" ]]; then
  make build >/dev/null
fi

WORK="$(mktemp -d "${TMPDIR:-/tmp}/huddlescope-site-build-test.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT
OUT="$WORK/public"
LOG="$WORK/build.log"
WEB_DIGEST_BEFORE="$(site_tree_digest web)"

pass() { echo "PASS: $*"; }
fail() {
  echo "FAIL: $*" >&2
  if [[ -f "$LOG" ]]; then
    echo "--- last build log ---" >&2
    tail -40 "$LOG" >&2
  fi
  exit 1
}

# The production build consumes the committed v1 artifacts. The demo-marker
# rewrite lives in the artifact contract now (internal/fixturegen synthesizes
# them; `snapshot validate` rejects any member carrying a marker), so the
# script no longer packages or rewrites fixture data at test time.
SNAP_A="web/fixtures/snapshots/main.tar.gz"
SNAP_B="web/fixtures/snapshots/main-missing-story.tar.gz"
SNAP_C="web/fixtures/snapshots/main-with-media.tar.gz"
DROPPED="synthetic-gamma-story"

expect_build_failure() {
  local label="$1" want_msg="$2"
  shift 2
  mkdir -p "$OUT"
  echo "stale" > "$OUT/index.html"
  if bash scripts/site-build.sh "$@" > "$LOG" 2>&1; then
    fail "$label: build must fail"
  fi
  grep -q -- "$want_msg" "$LOG" || fail "$label: expected error mentioning '$want_msg'"
  [[ ! -e "$OUT" ]] || fail "$label: a failed build must leave no output directory to upload"
  pass "$label"
}

# --- Snapshots -----------------------------------------------------------------
for artifact in "$SNAP_A" "$SNAP_B" "$SNAP_C"; do
  [[ -f "$artifact" ]] || fail "missing committed snapshot artifact $artifact"
done
# Issue #408: the source directory travels in the validated artifact.
if ! grep -qx 'sources.json' < <(tar -tzf "$SNAP_A"); then
  fail "snapshot A must carry sources.json"
fi
# The projection is read back from the artifact itself: the rendered page
# count and the story pages are the artifact's, never a fixture's.
"$HUDDLESCOPE" snapshot project "$SNAP_A" --data-dir "$WORK/a-data" > /dev/null ||
  fail "snapshot A must project"
A_PAGES=$(jq '.storyPages | length' "$WORK/a-data/homepage.json")

# Snapshot B: the next run dropped one story (state + page).
"$HUDDLESCOPE" snapshot project "$SNAP_B" --data-dir "$WORK/b-data" > /dev/null ||
  fail "snapshot B must project"
B_PAGES=$(jq '.storyPages | length' "$WORK/b-data/homepage.json")
[[ "$B_PAGES" == "$((A_PAGES - 1))" ]] || fail "snapshot B must carry one fewer story page than A"

# Snapshot C (issue #322): snapshot A whose first story has a prepared local
# image. The variant is the committed scripts/testdata fixture, stored under
# its content address.
VARIANT_SRC="scripts/testdata/variant-320x180.jpg"
VARIANT_NAME="$(shasum -a 256 "$VARIANT_SRC" | cut -c1-32).jpg"
if ! grep -qx "media/$VARIANT_NAME" < <(tar -tzf "$SNAP_C"); then
  fail "snapshot C must carry the variant at its content address media/$VARIANT_NAME"
fi

# An artifact referencing media but missing the media member is refused: the
# manifest whitelist is complete in both directions.
mkdir -p "$WORK/nomedia"
tar -C "$WORK/nomedia" -xzf "$SNAP_C"
rm "$WORK/nomedia/media/$VARIANT_NAME"
(cd "$WORK/nomedia" && find . -type f -print | sed 's|^\./||' | LC_ALL=C sort | tar -czf "$WORK/nomedia.tar.gz" -T -)
expect_build_failure "artifact without its media member" "missing from the archive" \
  --snapshot "$WORK/nomedia.tar.gz" --out "$OUT"
pass "an artifact referencing media must carry the media member"

# Tampered snapshot: artifact state changed after packaging (checksum mismatch).
mkdir -p "$WORK/tampered"
tar -C "$WORK/tampered" -xzf "$SNAP_A"
# Artifact members are read-only by contract; the tamper test rewrites one.
chmod u+w "$WORK/tampered/stories.json"
echo "tampered" >> "$WORK/tampered/stories.json"
(cd "$WORK/tampered" && find . -type f -print | sed 's|^\./||' | LC_ALL=C sort | tar -czf "$WORK/tampered.tar.gz" -T -)

# --- Failures: no fallback, no output ---------------------------------------------
expect_build_failure "no --snapshot" "--snapshot is required" --out "$OUT"
expect_build_failure "missing snapshot file" "snapshot archive not found" --snapshot "$WORK/nope.tar.gz" --out "$OUT"
expect_build_failure "tampered snapshot" "checksum mismatch" --snapshot "$WORK/tampered.tar.gz" --out "$OUT"
echo "not a tarball" > "$WORK/garbage.tar.gz"
expect_build_failure "corrupt snapshot" "failed validation" --snapshot "$WORK/garbage.tar.gz" --out "$OUT"

# --- Valid snapshot, stale source dir --------------------------------------------
# A Hugo source dir polluted by earlier runs: fixture data in data/, a stale
# build in public/. (Story pages are projection-driven since issue #456, so
# there are no Markdown pages to leave behind; site_workspace_prepare still
# removes any stray one.)
STALE_WEB="$WORK/stale-web"
cp -R web "$STALE_WEB"
mkdir -p "$STALE_WEB/data" "$STALE_WEB/content/stories" "$STALE_WEB/public/stories/stale-story"
cp web/fixtures/homepage.json web/fixtures/feeds.json web/fixtures/sources.json "$STALE_WEB/data/"
echo "<html>stale</html>" > "$STALE_WEB/public/stories/stale-story/index.html"

# Pre-existing output from an older build must be replaced, not merged.
mkdir -p "$OUT/stories/old-story"
echo "<html>old</html>" > "$OUT/stories/old-story/index.html"

if ! bash scripts/site-build.sh --snapshot "$SNAP_A" --out "$OUT" --web-dir "$STALE_WEB" > "$LOG" 2>&1; then
  fail "a valid snapshot must build"
fi
[[ -f "$OUT/index.html" ]] || fail "build must produce index.html"
[[ ! -e "$OUT/stories/old-story" ]] || fail "pages from an older build must not survive"
[[ ! -e "$OUT/stories/stale-story" ]] || fail "pages from the source dir's old build must not leak"
[[ "$(site_story_pages "$OUT")" == "$A_PAGES" ]] || fail "expected $A_PAGES story pages, got $(site_story_pages "$OUT")"
[[ -f "$OUT/stories/synthetic-alpha-story/index.html" ]] || fail "snapshot story page missing"
if grep -RIlE 'example\.com|seed-run-|top-free-agents-2024|pro-bowl-2025-format|preseason-week-1-overview' "$OUT" > /dev/null; then
  fail "fixture data leaked into the production build"
fi
grep -q 'https://synthetic-news.test/' "$OUT/index.html" || grep -q 'synthetic-alpha-story' "$OUT/index.html" ||
  fail "homepage must render the snapshot's stories"
grep -q '<link rel="canonical" href="https://huddlescope.github.io/stories/synthetic-alpha-story/"' "$OUT/stories/synthetic-alpha-story/index.html" ||
  fail "story page must carry its production canonical URL"
grep -q 'href="https://www.espn.com/' "$OUT/stories/synthetic-alpha-story/index.html" ||
  fail "story page must link its sources"
# The stale source dir itself is left as it was (the build used a copy).
[[ -f "$STALE_WEB/public/stories/stale-story/index.html" ]] || fail "site-build must not modify the --web-dir tree"
pass "valid snapshot: clean build, one page per story, sources and canonical URLs, no fixture leakage"

# --- Prepared image variants (issue #322) -------------------------------------------
# A stale variant left in the source tree's static/media never ships: only
# the snapshot's own variants reach the build.
mkdir -p "$STALE_WEB/static/media"
cp "$VARIANT_SRC" "$STALE_WEB/static/media/$(printf 'f%.0s' {1..32}).jpg"
bash scripts/site-build.sh --snapshot "$SNAP_C" --out "$OUT" --web-dir "$STALE_WEB" > "$LOG" 2>&1 ||
  fail "snapshot C (with media) must build"
cmp -s "$VARIANT_SRC" "$OUT/media/$VARIANT_NAME" || fail "the snapshot's variant must be served at /media/$VARIANT_NAME"
[[ "$(find "$OUT/media" -type f | wc -l | tr -d ' ')" == "1" ]] || fail "only the snapshot's variants may be published"
bash scripts/site-build.sh --snapshot "$SNAP_A" --out "$OUT" --web-dir "$STALE_WEB" > "$LOG" 2>&1 ||
  fail "snapshot A must rebuild"
[[ ! -e "$OUT/media" ]] || fail "variants of an earlier snapshot must not survive a rebuild"
pass "prepared variants: served from the snapshot only, removed with it"

# --- Consecutive builds ----------------------------------------------------------
FIRST_SUM=$(shasum -a 256 "$OUT/index.html" | cut -d' ' -f1)
bash scripts/site-build.sh --snapshot "$SNAP_A" --out "$OUT" > "$LOG" 2>&1 || fail "rebuild of snapshot A must succeed"
[[ "$(shasum -a 256 "$OUT/index.html" | cut -d' ' -f1)" == "$FIRST_SUM" ]] || fail "rebuilding the same snapshot must be reproducible"

bash scripts/site-build.sh --snapshot "$SNAP_B" --out "$OUT" > "$LOG" 2>&1 || fail "snapshot B must build"
[[ ! -e "$OUT/stories/$DROPPED" ]] || fail "a story dropped from the next snapshot must not survive"
[[ "$(site_story_pages "$OUT")" == "$((A_PAGES - 1))" ]] || fail "snapshot B must render $((A_PAGES - 1)) story pages"
# Issue #445 (RSS-OUT-05): consecutive builds leave no stale RSS content —
# the dropped story's GUID disappears from every published feed, and the
# remaining feeds still validate against the new snapshot's HTML coverage.
bash scripts/site-build.sh --snapshot "$SNAP_A" --out "$OUT" > "$LOG" 2>&1 ||
  fail "snapshot A must rebuild for the feed baseline"
if find "$OUT" -name index.xml -exec grep -l "$DROPPED" {} + | grep -q .; then
  : # expected: snapshot A still publishes the story
else
  fail "snapshot A feeds must carry the story before it is dropped"
fi
bash scripts/site-build.sh --snapshot "$SNAP_B" --out "$OUT" > "$LOG" 2>&1 ||
  fail "snapshot B must rebuild for the feed check"
if find "$OUT" -name index.xml -exec grep -l "$DROPPED" {} + | grep -q .; then
  fail "a story dropped from the next snapshot must not survive in any feed"
fi
python3 scripts/rss-validate.py check "$OUT" > /dev/null || fail "the rebuilt feeds must parse"
python3 scripts/rss-validate.py membership "$OUT" > /dev/null ||
  fail "the rebuilt feeds must match the HTML coverage"
pass "consecutive builds: reproducible, dropped story removed from pages and feeds"

# --- Repository untouched ----------------------------------------------------------
[[ "$(site_tree_digest web)" == "$WEB_DIGEST_BEFORE" ]] || fail "site-build modified files under web/"
pass "web/ unchanged"

echo "=== All site-build tests passed ==="
