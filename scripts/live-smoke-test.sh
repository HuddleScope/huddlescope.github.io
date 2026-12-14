#!/bin/bash
# scripts/live-smoke-test.sh — offline tests for scripts/live-smoke.sh
# (issue #150 / BRAND-07).
#
# Serves the fixture build (scripts/visual-build.sh) locally and reproduces
# the release failures the public smoke check must catch: an old page served
# with new code (build marker mismatch or missing), a stale fingerprinted
# stylesheet reference, a stylesheet whose bytes no longer match its
# fingerprint/SRI hash, and a page without the approved header/hero. The
# matching release must pass. No network beyond 127.0.0.1.
#
# Environment: VISUAL_SITE_DIR (default dist/visual-site; built when missing).

set -euo pipefail

cd "$(dirname "$0")/.."

SITE="${VISUAL_SITE_DIR:-dist/visual-site}"
BUILD="visual-fixture"
if [[ ! -f "$SITE/index.html" ]]; then
  bash scripts/visual-build.sh --out "$SITE" --build "$BUILD" > /dev/null
fi
BUILD=$(grep -o '<meta name="huddlescope-build" content="[^"]*"' "$SITE/index.html" | sed 's/.*content="//; s/"$//')

WORK="$(mktemp -d "${TMPDIR:-/tmp}/huddlescope-live-smoke-test.XXXXXX")"
SERVER_PID=""
cleanup() {
  [[ -n "$SERVER_PID" ]] && kill "$SERVER_PID" 2>/dev/null || true
  rm -rf "$WORK"
}
trap cleanup EXIT

PORT=$((20000 + RANDOM % 20000))
cp -R "$SITE" "$WORK/site"
python3 -m http.server "$PORT" --bind 127.0.0.1 --directory "$WORK/site" > /dev/null 2>&1 &
SERVER_PID=$!
for _ in $(seq 1 50); do
  curl -fs -o /dev/null "http://127.0.0.1:$PORT/" && break
  sleep 0.1
done

URL="http://127.0.0.1:$PORT/"
smoke() { bash scripts/live-smoke.sh --url "$URL" --attempts 2 --initial-delay 0 "$@"; }
pass() { echo "PASS: $*"; }
fail() { echo "FAIL: $*" >&2; exit 1; }

# expect_fail LABEL MESSAGE: the smoke check must fail, mentioning MESSAGE.
expect_fail() {
  local out
  if out=$(smoke --build "$BUILD" 2>&1); then
    fail "$1: smoke check must fail"
  fi
  grep -qF -- "$2" <<<"$out" || fail "$1: expected '$2' in: $out"
  pass "$1"
}

restore() { rm -rf "$WORK/site" && cp -R "$SITE" "$WORK/site"; }
INDEX="$WORK/site/index.html"
CSS=$(cd "$WORK/site" && ls css/main.*.css)

out=$(smoke --build "$BUILD") || fail "matching release must pass: $out"
grep -q "serves build $BUILD" <<<"$out" || fail "matching release: unexpected output: $out"
pass "matching release passes"

# Old page, new code: the deploy finished but Pages still serves the
# previous release (different build marker).
out=$(smoke --build "0123456789abcdef0123456789abcdef01234567" 2>&1) && fail "build mismatch must fail"
grep -q "expected 0123456789abcdef" <<<"$out" || fail "build mismatch: unexpected output: $out"
pass "old page served for a new build fails"

# A page from before the build marker existed.
sed -i.bak '/name="huddlescope-build"/d' "$INDEX"
expect_fail "page without build marker" "no huddlescope-build marker"
restore

# Stale fingerprinted stylesheet: the page references CSS that is not served.
rm "$WORK/site/$CSS"
expect_fail "stale stylesheet reference" "is not served"
restore

# New CSS bytes under the old fingerprint/SRI (cached or half-updated asset).
echo "/* changed */" >> "$WORK/site/$CSS"
expect_fail "stylesheet bytes changed" "integrity hash"
restore

# Right build, but not the approved header/hero (e.g. the old homepage).
sed -i.bak 's/class="home-intro"/class="welcome"/' "$INDEX"
expect_fail "missing approved hero" "approved header/hero marker missing"
restore

# Issue #324: story photographs. The fixture home mixes photographs and
# text-only cards, and the matching release reports them.
out=$(smoke --build "$BUILD") || fail "photographs: matching release must pass: $out"
grep -q "story photograph(s)" <<<"$out" || fail "photographs: the summary must report them: $out"
# grep -m1 (not `| head -1`): head closes the pipe early and kills grep with
# SIGPIPE once the page lists enough images, which set -o pipefail turns into
# a script failure (issue #459: the registry-wide team list made these pages
# large enough to trip it).
PHOTO=$(grep -m1 -oE 'src="/media/[0-9a-f]{32}\.jpg"' "$INDEX" | sed 's/^src="//; s/"$//')
[[ -n "$PHOTO" ]] || fail "photographs: the fixture home must hold a served photograph"

# A photograph missing from the deployment (broken image).
rm "$WORK/site$PHOTO"
expect_fail "missing story photograph" "is not served"
restore

# An empty frame: the figure is rendered but its image is gone (inside the
# optional story link of issue #345, or directly in the figure).
perl -0pi -e 's/(<figure [^>]*data-story-media>\s*(?:<a [^>]*>)?)\s*<img [^>]*>/$1/' "$INDEX"
expect_fail "empty photograph frame" "broken frame"
restore

# A credit that no longer links to the original article over https.
perl -0pi -e 's/(<figcaption[^>]*>\s*<a href=")https:/$1http:/' "$INDEX"
expect_fail "insecure photograph credit" "original article over https"
restore

# A text-only homepage (zero coverage) is a valid release.
perl -0pi -e 's/<figure [^>]*data-story-media>.*?<\/figure>//gs' "$INDEX"
out=$(smoke --build "$BUILD") || fail "text-only release must pass: $out"
grep -q "no story photographs" <<<"$out" || fail "text-only release: unexpected output: $out"
pass "text-only release (zero photographs) passes"
restore
pass "story photographs: served, framed and credited"

# Issue #445 (RSS-OUT-05): the published homepage feed is part of the
# release smoke check — served, parseable, one channel, absolute link and
# unique item GUIDs.
out=$(smoke --build "$BUILD") || fail "feed: matching release must pass: $out"
grep -qE "[0-9]+ feed\(s\) with [0-9]+ item\(s\)" <<<"$out" || fail "feed: the summary must report the feeds and items: $out"
pass "published feed: served and parsed"

# Issue #481: representative scope feeds from the /rss/ directory are
# checked too — the fixture publishes league, conference, division and team
# feeds, and each one is fetched and parsed. Issue #506: the site publishes
# no person or topic feeds, so none is ever checked.
for kind in league conference division team; do
  grep -q "home .*$kind" <<<"$out" || fail "scope feeds: the $kind feed must be checked: $out"
done
for kind in person topic; do
  if grep -q "home .*$kind" <<<"$out"; then fail "scope feeds: no $kind feed is published (issue #506): $out"; fi
done
pass "scope feeds: one feed of each published scope kind checked"

# A truncated (half-deployed or corrupted) feed must fail the release.
head -c 300 "$WORK/site/index.xml" > "$WORK/site/index.xml.tmp"
mv "$WORK/site/index.xml.tmp" "$WORK/site/index.xml"
expect_fail "corrupt published feed" "does not parse as XML"
restore

# A deployment without the feed at all.
rm "$WORK/site/index.xml"
expect_fail "missing published feed" "is not served"
restore

# Duplicated item GUIDs (the same story published twice).
perl -0pi -e 's/(<item>.*?<\/item>)/$1$1/s' "$WORK/site/index.xml"
expect_fail "duplicated feed GUIDs" "GUIDs are missing or duplicated"
restore
pass "published feed: corruption, absence and duplicate GUIDs fail"

# A broken scope feed fails the release even when the homepage feed is fine:
# corrupt the first team feed the /rss/ directory lists.
team_feed=$(grep -m1 -oE 'class="rss-feed-link" href="[^"]*/teams/[^"]*index\.xml"' "$WORK/site/rss/index.html" | sed 's/.*href="\///; s/"$//')
[[ -n "$team_feed" && -f "$WORK/site/$team_feed" ]] || fail "scope feeds: the fixture /rss/ directory must list a team feed"
head -c 200 "$WORK/site/$team_feed" > "$WORK/site/$team_feed.tmp" && mv "$WORK/site/$team_feed.tmp" "$WORK/site/$team_feed"
expect_fail "corrupt scope feed" "/$team_feed does not parse as XML"
restore
rm "$WORK/site/$team_feed"
expect_fail "missing scope feed" "/$team_feed is not served"
restore
rm -rf "$WORK/site/rss"
expect_fail "missing RSS subscription directory" "/rss/ is not served"
restore
pass "scope feeds: corrupt or missing scope feeds and directory fail"

echo "All live-smoke tests passed"
