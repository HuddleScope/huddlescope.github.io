#!/bin/bash
# scripts/site-build-test.sh — tests for the production build entry point
# scripts/site-build.sh (issue #251 / PUB-05).
#
# Offline and credential-free: it packages synthetic snapshots (the committed
# fixtures with every demo marker rewritten to a "synthetic" name, so they
# pass `export validate`) into a temporary directory and builds them there.
# Nothing under web/ is written; the script checks that at the end.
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

# synthetic_data DIR: the fixture data and story pages with every demo marker
# replaced by a synthetic name. If a new marker is added to
# snapshot.DemoMarkers without a rewrite here, packaging fails loudly.
synthetic_data() {
  local dir="$1" f base
  local rewrite='s/example\.com/synthetic-news.test/g; s/seed-run-/synthetic-run-/g; s/top-free-agents-2024/synthetic-alpha-story/g; s/pro-bowl-2025-format/synthetic-beta-story/g; s/preseason-week-1-overview/synthetic-gamma-story/g'
  mkdir -p "$dir/data" "$dir/stories"
  sed -e "$rewrite" web/fixtures/homepage.json > "$dir/data/homepage.json"
  sed -e "$rewrite" web/fixtures/feeds.json > "$dir/data/feeds.json"
  sed -e "$rewrite" web/fixtures/sources.json > "$dir/data/sources.json"
  for f in web/fixtures/content/stories/*.md; do
    base="$(basename "$f" | sed -e "$rewrite")"
    sed -e "$rewrite" "$f" > "$dir/stories/$base"
  done
}

# package DIR OUT_PREFIX: package DIR/data + DIR/stories into OUT_PREFIX.tar.gz.
package() {
  "$HUDDLESCOPE" export package --data-dir "$1/data" --content-dir "$1/stories" \
    --out "$2" --source-commit synthetic --output json > /dev/null
}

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
synthetic_data "$WORK/snap-a"
package "$WORK/snap-a" "$WORK/snap-a" || fail "synthetic snapshot A must package"
# Issue #408: the source directory travels in the validated snapshot.
tar -tzf "$WORK/snap-a.tar.gz" | grep -qx 'data/sources.json' || fail "snapshot A must carry data/sources.json"
A_PAGES=$(find "$WORK/snap-a/stories" -name '*.md' | wc -l | tr -d ' ')

# Snapshot B: the next run dropped one story (data + page).
synthetic_data "$WORK/snap-b"
DROPPED="synthetic-gamma-story"
# The story leaves its league sections too, and each competition's story
# count follows its section (issue #313), or the snapshot is invalid.
jq --arg id "$DROPPED" '
  .stories |= map(select(.id != $id))
  | if .leagues then .leagues |= map(.stories |= map(select(. != $id))) else . end
  | . as $s
  | if .competitions then .competitions |= map(. as $c | .stories = ([$s.leagues[]? | select(.id == $c.id) | .stories | length] | add // 0)) else . end
' "$WORK/snap-b/data/homepage.json" > "$WORK/snap-b/hp.json"
mv "$WORK/snap-b/hp.json" "$WORK/snap-b/data/homepage.json"
rm "$WORK/snap-b/stories/$DROPPED.md"
package "$WORK/snap-b" "$WORK/snap-b" || fail "synthetic snapshot B must package"

# Snapshot C (issue #322): snapshot A whose first story has a prepared local
# image. The variant is the committed scripts/testdata fixture, stored under
# its content address.
synthetic_data "$WORK/snap-c"
VARIANT_SRC="scripts/testdata/variant-320x180.jpg"
VARIANT_NAME="$(shasum -a 256 "$VARIANT_SRC" | cut -c1-32).jpg"
VARIANT_BYTES=$(wc -c < "$VARIANT_SRC" | tr -d ' ')
mkdir -p "$WORK/snap-c/media"
cp "$VARIANT_SRC" "$WORK/snap-c/media/$VARIANT_NAME"
jq --arg path "media/$VARIANT_NAME" --argjson bytes "$VARIANT_BYTES" '
  .stories[0].image = {
    url: "https://img.synthetic-news.test/photo.jpg", width: 1600, height: 900,
    attribution: "Photo: Synthetic News", transformations: ["resize"],
    sourceId: .stories[0].publishers[0].id, sourceName: .stories[0].publishers[0].name,
    articleUrl: .stories[0].publishers[0].url, provenance: "media_content",
    delivery: "local",
    variants: [{path: $path, width: 320, height: 180, bytes: $bytes, mimeType: "image/jpeg"}]
  }' "$WORK/snap-c/data/homepage.json" > "$WORK/snap-c/hp.json"
mv "$WORK/snap-c/hp.json" "$WORK/snap-c/data/homepage.json"
if package "$WORK/snap-c" "$WORK/snap-c-nomedia" 2> "$LOG"; then
  fail "a snapshot referencing media must not package without its media directory"
fi
"$HUDDLESCOPE" export package --data-dir "$WORK/snap-c/data" --content-dir "$WORK/snap-c/stories" \
  --media-dir "$WORK/snap-c/media" --out "$WORK/snap-c" --source-commit synthetic --output json > /dev/null ||
  fail "synthetic snapshot C (with media) must package"
pass "snapshot with prepared media packages only with its variants"

# The fixtures themselves can never become a production snapshot.
mkdir -p "$WORK/fixture/data" "$WORK/fixture/stories"
cp web/fixtures/homepage.json web/fixtures/feeds.json web/fixtures/sources.json "$WORK/fixture/data/"
cp web/fixtures/content/stories/*.md "$WORK/fixture/stories/"
if package "$WORK/fixture" "$WORK/fixture-snap" 2> "$LOG"; then
  fail "fixture data must not package as a production snapshot"
fi
pass "fixture data is rejected by export package (demo markers)"

# Tampered snapshot: a story page changed after packaging (checksum mismatch).
mkdir -p "$WORK/tampered"
tar -C "$WORK/tampered" -xzf "$WORK/snap-a.tar.gz"
echo "tampered" >> "$WORK/tampered/content/stories/synthetic-alpha-story.md"
(cd "$WORK/tampered" && find manifest.json data content -type f | LC_ALL=C sort | tar -czf "$WORK/tampered.tar.gz" -T -)

# --- Failures: no fallback, no output ---------------------------------------------
expect_build_failure "no --snapshot" "--snapshot is required" --out "$OUT"
expect_build_failure "missing snapshot file" "snapshot archive not found" --snapshot "$WORK/nope.tar.gz" --out "$OUT"
expect_build_failure "tampered snapshot" "checksum mismatch" --snapshot "$WORK/tampered.tar.gz" --out "$OUT"
echo "not a tarball" > "$WORK/garbage.tar.gz"
expect_build_failure "corrupt snapshot" "failed validation" --snapshot "$WORK/garbage.tar.gz" --out "$OUT"

# --- Valid snapshot, stale source dir --------------------------------------------
# A Hugo source dir polluted by earlier runs: fixture data in data/, fixture
# and stale story pages in content/stories/, and an old build in public/.
STALE_WEB="$WORK/stale-web"
cp -R web "$STALE_WEB"
mkdir -p "$STALE_WEB/data" "$STALE_WEB/content/stories" "$STALE_WEB/public/stories/stale-story"
cp web/fixtures/homepage.json web/fixtures/feeds.json web/fixtures/sources.json "$STALE_WEB/data/"
cp web/fixtures/content/stories/*.md "$STALE_WEB/content/stories/"
echo "<html>stale</html>" > "$STALE_WEB/public/stories/stale-story/index.html"

# Pre-existing output from an older build must be replaced, not merged.
mkdir -p "$OUT/stories/old-story"
echo "<html>old</html>" > "$OUT/stories/old-story/index.html"

if ! bash scripts/site-build.sh --snapshot "$WORK/snap-a.tar.gz" --out "$OUT" --web-dir "$STALE_WEB" > "$LOG" 2>&1; then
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
bash scripts/site-build.sh --snapshot "$WORK/snap-c.tar.gz" --out "$OUT" --web-dir "$STALE_WEB" > "$LOG" 2>&1 ||
  fail "snapshot C (with media) must build"
cmp -s "$VARIANT_SRC" "$OUT/media/$VARIANT_NAME" || fail "the snapshot's variant must be served at /media/$VARIANT_NAME"
[[ "$(find "$OUT/media" -type f | wc -l | tr -d ' ')" == "1" ]] || fail "only the snapshot's variants may be published"
bash scripts/site-build.sh --snapshot "$WORK/snap-a.tar.gz" --out "$OUT" --web-dir "$STALE_WEB" > "$LOG" 2>&1 ||
  fail "snapshot A must rebuild"
[[ ! -e "$OUT/media" ]] || fail "variants of an earlier snapshot must not survive a rebuild"
pass "prepared variants: served from the snapshot only, removed with it"

# --- Consecutive builds ----------------------------------------------------------
FIRST_SUM=$(shasum -a 256 "$OUT/index.html" | cut -d' ' -f1)
bash scripts/site-build.sh --snapshot "$WORK/snap-a.tar.gz" --out "$OUT" > "$LOG" 2>&1 || fail "rebuild of snapshot A must succeed"
[[ "$(shasum -a 256 "$OUT/index.html" | cut -d' ' -f1)" == "$FIRST_SUM" ]] || fail "rebuilding the same snapshot must be reproducible"

bash scripts/site-build.sh --snapshot "$WORK/snap-b.tar.gz" --out "$OUT" > "$LOG" 2>&1 || fail "snapshot B must build"
[[ ! -e "$OUT/stories/$DROPPED" ]] || fail "a story dropped from the next snapshot must not survive"
[[ "$(site_story_pages "$OUT")" == "$((A_PAGES - 1))" ]] || fail "snapshot B must render $((A_PAGES - 1)) story pages"
# Issue #445 (RSS-OUT-05): consecutive builds leave no stale RSS content —
# the dropped story's GUID disappears from every published feed, and the
# remaining feeds still validate against the new snapshot's HTML coverage.
bash scripts/site-build.sh --snapshot "$WORK/snap-a.tar.gz" --out "$OUT" > "$LOG" 2>&1 ||
  fail "snapshot A must rebuild for the feed baseline"
if find "$OUT" -name index.xml -exec grep -l "$DROPPED" {} + | grep -q .; then
  : # expected: snapshot A still publishes the story
else
  fail "snapshot A feeds must carry the story before it is dropped"
fi
bash scripts/site-build.sh --snapshot "$WORK/snap-b.tar.gz" --out "$OUT" > "$LOG" 2>&1 ||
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
