#!/bin/bash
# scripts/site-test.sh — HS-014: Bootstrap Hugo and responsive site design
# Verify: success, failure, idempotency of site build
#
# HS-056: the build-under-test runs against the committed sample data in
# web/fixtures (overlayed onto web/data + web/content/stories with an exact
# backup/restore, so the repository tree returns to its prior state).

set -euo pipefail

cd "$(dirname "$0")/.."

WEB_DIR="web"
BUILD_DIR="web/public"
DATA_DIR="web/data"
STORIES_DIR="web/content/stories"
FIXTURES_DIR="web/fixtures"
TEST_FIXTURES_DIR="web/.site-test-tmp"
LOG_FILE="web/site-test.log"

# apply_fixture_overlay backs up any pre-existing web/data/*.json and
# web/content/stories/*.md into the transient test dir, then copies the
# committed fixtures over them so every assertion below runs against the same
# deterministic sample data regardless of the state of web/data (e.g. an
# empty production data dir).
apply_fixture_overlay() {
  if ls "$DATA_DIR"/*.json >/dev/null 2>&1; then
    mkdir -p "$TEST_FIXTURES_DIR/backup/data"
    for f in "$DATA_DIR"/*.json; do
      if [ -f "$f" ]; then
        cp -p "$f" "$TEST_FIXTURES_DIR/backup/data/"
      fi
    done
  fi
  if ls "$STORIES_DIR"/*.md >/dev/null 2>&1; then
    mkdir -p "$TEST_FIXTURES_DIR/backup/stories"
    for f in "$STORIES_DIR"/*.md; do
      if [ -f "$f" ]; then
        cp -p "$f" "$TEST_FIXTURES_DIR/backup/stories/"
      fi
    done
  fi
  # web/data is untracked since #247, so a fresh checkout (CI) has no
  # web/data directory until something creates it.
  mkdir -p "$DATA_DIR" "$STORIES_DIR"
  cp "$FIXTURES_DIR/homepage.json" "$DATA_DIR/homepage.json"
  cp "$FIXTURES_DIR/feeds.json" "$DATA_DIR/feeds.json"
  cp "$FIXTURES_DIR/content/stories/"*.md "$STORIES_DIR/"
  touch "$TEST_FIXTURES_DIR/overlay-applied"
  log "Fixture overlay applied: $(ls "$FIXTURES_DIR/content/stories/"*.md | wc -l | tr -d ' ') story pages + homepage/feeds JSON"
}

# restore_fixture_overlay undoes exactly what apply_fixture_overlay changed:
# backed-up files are restored, and files the overlay added (absent before
# the test) are removed.
restore_fixture_overlay() {
  local f base
  # No marker means the overlay never ran: nothing to restore or remove.
  [ -f "$TEST_FIXTURES_DIR/overlay-applied" ] || return 0
  if [ -d "$TEST_FIXTURES_DIR/backup/data" ]; then
    for f in "$TEST_FIXTURES_DIR/backup/data/"*; do
      if [ -f "$f" ]; then
        cp -p "$f" "$DATA_DIR/"
      fi
    done
  fi
  for f in "$DATA_DIR"/*.json; do
    if [ -f "$f" ]; then
      base=$(basename "$f")
      if [ ! -f "$TEST_FIXTURES_DIR/backup/data/$base" ]; then
        rm -f "$DATA_DIR/$base"
      fi
    fi
  done
  if [ -d "$TEST_FIXTURES_DIR/backup/stories" ]; then
    for f in "$TEST_FIXTURES_DIR/backup/stories/"*; do
      if [ -f "$f" ]; then
        cp -p "$f" "$STORIES_DIR/"
      fi
    done
  fi
  for f in "$STORIES_DIR"/*.md; do
    if [ -f "$f" ]; then
      base=$(basename "$f")
      if [ ! -f "$TEST_FIXTURES_DIR/backup/stories/$base" ]; then
        rm -f "$STORIES_DIR/$base"
      fi
    fi
  done
}

cleanup() {
  restore_fixture_overlay || true
  # The test builds web/public from fixtures; remove the build it produced
  # so the repository tree (and any later production build) starts clean.
  rm -rf "$BUILD_DIR" 2>/dev/null || true
  rm -rf "$TEST_FIXTURES_DIR" 2>/dev/null || true
  rm -f "$LOG_FILE" 2>/dev/null || true
}
trap cleanup EXIT

log() {
  echo "[$(date '+%Y-%m-%d %H:%M:%S')] $*" | tee -a "$LOG_FILE"
}

# Hugo: the version pinned in tools/hugo/go.mod via scripts/hugo.sh (issue
# #289), so this script tests with the same Hugo locally and in CI. Set
# HUGO=hugo to use a system install instead.
HUGO="${HUGO:-scripts/hugo.sh}"
hugo() { "$HUGO" "$@"; }
if ! hugo version &> /dev/null; then
  echo "ERROR: cannot run Hugo ($HUGO)"
  exit 1
fi

log "=== Site build verification started ==="
log "Hugo version: $(hugo version)"

# =============================================================================
# 1. SUCCESS: Build should succeed with fixtures
# =============================================================================
log "TEST: success path"

# Create transient test dir
mkdir -p "$TEST_FIXTURES_DIR"

# Simple fixture: minimal valid content
echo "# Test story" > "$TEST_FIXTURES_DIR/test-story.md"

# HS-056: build against the committed sample data (deterministic, AC-4)
apply_fixture_overlay

# Build normally
# Hugo outputs to 'public/' relative to -s; web/public/ in our case
if ! hugo -s "$WEB_DIR" > "$LOG_FILE" 2>&1; then
  log "FAIL: hugo build failed"
  cat "$LOG_FILE"
  exit 1
fi

# Verify output structure
if [[ ! -f "$WEB_DIR/public/index.html" ]]; then
  log "FAIL: index.html not found"
  exit 1
fi

if [[ ! -d "$WEB_DIR/public/stories" ]]; then
  log "FAIL: stories/ directory not created"
  exit 1
fi

if [[ ! -d "$WEB_DIR/public/sources" ]]; then
  log "FAIL: sources/ directory not created"
  exit 1
fi

# Verify no external tracking scripts in built HTML
if grep -qE '(https?://.*\.js|analytics|gtag|google-analytics|facebook\.com/tr|pixel\.facebook)' "$WEB_DIR/public/index.html" 2>/dev/null; then
  log "FAIL: external tracking script found in index.html"
  grep -E '(https?://.*\.js|analytics|gtag|google-analytics|facebook\.com/tr|pixel\.facebook)' "$WEB_DIR/public/index.html" || true
  exit 1
fi

# Verify at least one story page exists
if [[ ! -f "$WEB_DIR/public/stories/index.html" ]]; then
  log "FAIL: stories/index.html not found"
  exit 1
fi

# HS-016: Verify multi-source story structure exists
if ! find "$WEB_DIR/public" -name "*multi-source*" -o -name "*top-free-agents*" | grep -q .; then
  log "FAIL: multi-source story page not found"
  exit 1
fi

log "PASS: HS-016 multi-source story structure (story page exists)"

# Issue #266 / NEWS-05: team pages driven by the snapshot team list
# (conf/teams.yaml in production; the fixture lists 49ers, cowboys, chiefs).
if [[ ! -f "$WEB_DIR/public/teams/index.html" ]] || ! grep -q 'class="teams-conference-name">AFC' "$WEB_DIR/public/teams/index.html"; then
  log "FAIL: teams/index.html missing or not grouped by conference"
  exit 1
fi
for team in 49ers cowboys chiefs; do
  if [[ ! -f "$WEB_DIR/public/teams/$team/index.html" ]] || [[ ! -f "$WEB_DIR/public/teams/$team/index.xml" ]]; then
    log "FAIL: team page or RSS feed missing for $team"
    exit 1
  fi
done
if ! grep -q 'class="team-mark"' "$WEB_DIR/public/teams/chiefs/index.html" || ! grep -q 'top-free-agents-2024' "$WEB_DIR/public/teams/chiefs/index.html"; then
  log "FAIL: chiefs team page must show its header and list its story"
  exit 1
fi
if ! grep -q 'No stories mention' "$WEB_DIR/public/teams/cowboys/index.html"; then
  log "FAIL: a team without stories must render the empty state"
  exit 1
fi
if ! grep -q 'href="/teams/chiefs/"' "$WEB_DIR/public/stories/top-free-agents-2024/index.html"; then
  log "FAIL: story page must link its team chip to the team page"
  exit 1
fi
if ! grep -q '/teams/chiefs/' "$WEB_DIR/public/sitemap.xml"; then
  log "FAIL: team pages must be in the sitemap"
  exit 1
fi
log "PASS: NEWS-05 team pages (index, per-team pages, RSS, empty state, chips, sitemap)"

# Issue #281: story detail pages are readable (no internal ID, no raw
# timestamps as text) and publisher names are shown as exported.
DETAIL="$WEB_DIR/public/stories/top-free-agents-2024/index.html"
if grep -q 'Multi-source story' "$DETAIL" || grep -q 'ID: top-free-agents' "$DETAIL"; then
  log "FAIL: story page must not show the internal story ID"
  exit 1
fi
if ! grep -q 'Reported by' "$DETAIL" || ! grep -q 'id="coverage-heading"' "$DETAIL"; then
  log "FAIL: story page must show the publisher count and the coverage list"
  exit 1
fi
if grep -qE '>[^<]*[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}' "$DETAIL"; then
  log "FAIL: story page shows a raw RFC3339 timestamp as text"
  exit 1
fi
if grep -rlq 'January 1, 0001' "$WEB_DIR/public" --include=index.html; then
  log "FAIL: a page shows a zero date (January 1, 0001)"
  exit 1
fi
if grep -q 'Nfl\.com' "$WEB_DIR/public/index.html"; then
  log "FAIL: publisher names must not be re-cased by the templates"
  exit 1
fi
log "PASS: #281 readable story pages (no internal ID, human dates, publisher names)"

# Issue #265 / NEWS-04 (+ #264): people and topic pages, tag cloud, chips.
for page in tags/index.html tags/free-agency/index.html people/index.html people/patrick-mahomes/index.html; do
  if [[ ! -f "$WEB_DIR/public/$page" ]]; then
    log "FAIL: $page missing"
    exit 1
  fi
done
if [[ -f "$WEB_DIR/public/people/patrick-mahomes/index.xml" ]]; then
  log "FAIL: person pages must be HTML only (no per-person RSS)"
  exit 1
fi
if ! grep -q 'class="tag-cloud"' "$WEB_DIR/public/index.html" || ! grep -q 'href="/tags/free-agency/"' "$WEB_DIR/public/index.html"; then
  log "FAIL: homepage must render the trending tag cloud"
  exit 1
fi
if ! grep -q 'class="tag-cloud"' "$WEB_DIR/public/tags/index.html"; then
  log "FAIL: /tags/ must render the tag cloud"
  exit 1
fi
if ! grep -q 'top-free-agents-2024' "$WEB_DIR/public/tags/free-agency/index.html" || ! grep -q 'top-free-agents-2024' "$WEB_DIR/public/people/patrick-mahomes/index.html"; then
  log "FAIL: topic and person pages must list their stories"
  exit 1
fi
if ! grep -q 'href="/people/patrick-mahomes/"' "$DETAIL" || ! grep -q 'href="/tags/free-agency/"' "$DETAIL"; then
  log "FAIL: story page must link its people and topics"
  exit 1
fi
log "PASS: NEWS-04 people/topic pages, tag cloud and chips"

# Verify at least one source page exists
if [[ ! -f "$WEB_DIR/public/sources/index.html" ]]; then
  log "FAIL: sources/index.html not found"
  exit 1
fi

log "PASS: success path"
log "  - index.html built"
log "  - stories/ directory present"
log "  - sources/ directory present"
log "  - no external tracking scripts"
log "  - story/source pages generated"

# =============================================================================
# 2. FAILURE: Missing directory should produce non-zero exit
# =============================================================================
log "TEST: failure path"

# Use a non-existent source directory
if hugo -s "$WEB_DIR/nonexistent" > /dev/null 2>&1; then
  log "FAIL: hugo should have failed with missing source"
  exit 1
fi

log "PASS: failure path (missing source directory rejected)"

# =============================================================================
# 3. IDEMPOTENCY: Build twice, outputs should be identical
# =============================================================================
log "TEST: idempotency"

# Clean build
rm -rf "$WEB_DIR/public"

# First build
hugo -s "$WEB_DIR" > /dev/null 2>&1
# Capture a checksum of a known file
FIRST_SUM=$(shasum "$WEB_DIR/public/index.html" | cut -d' ' -f1)

# Second build
rm -rf "$WEB_DIR/public"
hugo -s "$WEB_DIR" > /dev/null 2>&1
SECOND_SUM=$(shasum "$WEB_DIR/public/index.html" | cut -d' ' -f1)

if [[ "$FIRST_SUM" != "$SECOND_SUM" ]]; then
  log "FAIL: outputs differ between builds"
  log "  First:  $FIRST_SUM"
  log "  Second: $SECOND_SUM"
  exit 1
fi

log "PASS: idempotency path (outputs identical across builds)"

# =============================================================================

# =============================================================================
# HS-015: Homepage with grouped stories and source attribution
# =============================================================================

log "TEST: HS-015 homepage assertions"

# HS-015: Verify homepage contains featured section
if ! grep -q 'Featured story' "$WEB_DIR/public/index.html"; then
  log "FAIL: featured story section not found in homepage"
  exit 1
fi

# HS-015: Verify homepage contains ranked/latest sections
if ! grep -q 'Top ranked stories' "$WEB_DIR/public/index.html"; then
  log "FAIL: top ranked stories section not found in homepage"
  exit 1
fi

if ! grep -q 'Latest updates' "$WEB_DIR/public/index.html"; then
  log "FAIL: latest updates section not found in homepage"
  exit 1
fi

# HS-015: Verify timestamp and disclaimer
if ! grep -q 'Data as of' "$WEB_DIR/public/index.html"; then
  log "FAIL: timestamp metadata not found in homepage"
  exit 1
fi

if ! grep -q 'not a live or real-time' "$WEB_DIR/public/index.html"; then
  log "FAIL: real-time disclaimer not found in homepage"
  exit 1
fi

# HS-015: Verify publisher count and coverage list
# HS-067: only enforce when the snapshot contains multi-publisher stories;
# a live refresh where every story has a single publisher renders no such text.
MULTI_PUBLISHER_COUNT=$(jq '[.stories[] | select(.publishers | length > 1)] | length' \
  "$WEB_DIR/data/homepage.json" 2>/dev/null || echo 0)

if [[ "$MULTI_PUBLISHER_COUNT" -gt 0 ]]; then
  if ! grep -q 'Covered by' "$WEB_DIR/public/index.html"; then
    log "FAIL: publisher count text not found in homepage"
    exit 1
  fi

  if ! grep -q 'coverage' "$WEB_DIR/public/index.html"; then
    log "FAIL: coverage list not found in homepage"
    exit 1
  fi
else
  log "SKIP: no multi-publisher stories in snapshot; publisher count check not applicable"
fi

# HS-015: Verify evidence badge for stories visible on the homepage
# The homepage shows featured story + top 10 ranked + top 5 latest.
# Check evidence badges only for stories that are actually rendered.
VISIBLE_EVIDENCE_LEVELS=$(jq '[
  (.stories | sort_by(-.score) | .[0]),
  (.stories | sort_by(-.score) | .[1:10][]),
  (.stories | sort_by(-.lastPublishedAt) | .[1:5][])
] | map(.evidenceLevel) | unique[]' "$WEB_DIR/data/homepage.json" 2>/dev/null || echo "")
EVIDENCE_BADGES_FOUND=true
for level in $VISIBLE_EVIDENCE_LEVELS; do
  if [[ "$level" == "confirmed" ]]; then
    if ! grep -q 'story-evidence-confirmed' "$WEB_DIR/public/index.html"; then
      log "FAIL: confirmed evidence badge not rendered for visible stories"
      EVIDENCE_BADGES_FOUND=false
    fi
  elif [[ "$level" == "unverified" ]]; then
    if ! grep -q 'story-evidence-unverified' "$WEB_DIR/public/index.html"; then
      log "FAIL: unverified evidence badge not rendered for visible stories"
      EVIDENCE_BADGES_FOUND=false
    fi
  fi
done
if [ "$EVIDENCE_BADGES_FOUND" = true ]; then
  log "PASS: visible stories evidence badges present"
fi

# HS-015: Verify disclaimer for rumour/speculation is absent (all confirmed)
if grep -q 'Rumor/speculation' "$WEB_DIR/public/index.html"; then
  log "FAIL: Rumor/speculation disclaimer present but all stories are confirmed"
  exit 1
fi

# HS-015: Verify basic a11y: lang on html, skip link present
if ! grep -q 'lang="' "$WEB_DIR/public/index.html"; then
  log "FAIL: lang attribute not found in <html>"
  exit 1
fi

if ! grep -q 'Skip to main content' "$WEB_DIR/public/index.html"; then
  log "FAIL: skip link not found in homepage"
  exit 1
fi

# HS-015: Verify aria attributes on sections
if ! grep -q 'aria-labelledby' "$WEB_DIR/public/index.html"; then
  log "FAIL: aria-labelledby attributes not found in homepage"
  exit 1
fi

# HS-015: Verify featured story is top-scored (score sort F1 guard)
FEATURED_SCORE=$(grep -o 'class="story-score"[^>]*>[0-9.]*' "$WEB_DIR/public/index.html" | head -1 | sed 's/.*>//')
MAX_SCORE=$(grep -o 'class="story-score"[^>]*>[0-9.]*' "$WEB_DIR/public/index.html" | sed 's/.*>//g' | sort -n | tail -1)
if [ "$FEATURED_SCORE" != "$MAX_SCORE" ]; then
  log "FAIL: featured story score ($FEATURED_SCORE) != max score ($MAX_SCORE)"
  exit 1
fi

log "PASS: HS-015 homepage assertions (featured is top-scored)"

# Editorial layout regression checks: keep the homepage readable and semantic.
if ! grep -q '<main id="main-content" class="container"' "$WEB_DIR/public/index.html"; then
  log "FAIL: main content must use the centered reading container"
  exit 1
fi

if [[ "$(grep -o '<h1\b' "$WEB_DIR/public/index.html" | wc -l | tr -d ' ')" != "1" ]]; then
  log "FAIL: homepage should have one primary H1 heading"
  exit 1
fi

if ! grep -q 'class="home-news-layout"' "$WEB_DIR/public/index.html"; then
  log "FAIL: editorial homepage layout not rendered"
  exit 1
fi

if grep -q 'story-evidence-unknown' "$WEB_DIR/public/index.html"; then
  log "FAIL: unknown evidence badge creates noise in the news feed"
  exit 1
fi

log "PASS: editorial homepage layout regressions"

# Issue #267 / NEWS-06: configurable homepage, by-team section, deduplication
# and the paginated story archive. The default config renders featured +
# ranked capacity; a second build overrides the limits through config only
# (HUGO_PARAMS_* environment variables) and must change the homepage.
if ! grep -q 'data-home-cards="21"' "$WEB_DIR/public/index.html"; then
  log "FAIL: homepage must declare its configured card capacity (featured + ranked)"
  exit 1
fi
if ! grep -q 'href="/stories/">More stories' "$WEB_DIR/public/index.html"; then
  log "FAIL: homepage must link to the story archive"
  exit 1
fi
NEWS06_OUT="$TEST_FIXTURES_DIR/news06-public"
if ! HUGO_PARAMS_HOMEPAGE_RANKED=0 HUGO_PARAMS_ARCHIVE_PAGESIZE=1 hugo -s "$WEB_DIR" --destination "$(pwd)/$NEWS06_OUT" >> "$LOG_FILE" 2>&1; then
  log "FAIL: hugo build with homepage config overrides failed"
  exit 1
fi
NEWS06_INDEX="$NEWS06_OUT/index.html"
if ! grep -q 'data-home-cards="1"' "$NEWS06_INDEX" || [[ "$(grep -c '<article class="story-card' "$NEWS06_INDEX")" != "1" ]]; then
  log "FAIL: homepage limits must change through config only (ranked=0 → 1 card)"
  exit 1
fi
# Fixture: the featured story is the chiefs story, so the by-team section
# picks the next most recent team story (49ers) and latest gets the rest.
if ! grep -q 'class="team-headline-team" href="/teams/49ers/"' "$NEWS06_INDEX" || grep -q 'class="team-headline-team" href="/teams/chiefs/"' "$NEWS06_INDEX"; then
  log "FAIL: by-team section must show the latest unseen story per team"
  exit 1
fi
# No story URL may appear in two homepage sections.
section_urls() {
  sed -n "/$1/,/$2/p" "$NEWS06_INDEX" | grep -o 'href="https://[^"]*"' | sort -u
}
DUP_URLS=$({
  section_urls 'id="featured-heading"' 'id="teams-heading"'
  section_urls 'id="teams-heading"' 'id="latest-heading"'
  section_urls 'id="latest-heading"' 'class="sidebar-about"'
} | sort | uniq -d)
if [ -n "$DUP_URLS" ]; then
  log "FAIL: stories repeated across homepage sections: $DUP_URLS"
  exit 1
fi
if [[ ! -f "$NEWS06_OUT/stories/page/2/index.html" ]] || ! grep -q 'rel="next"' "$NEWS06_OUT/stories/index.html"; then
  log "FAIL: story archive must paginate under /stories/page/N/"
  exit 1
fi

log "PASS: NEWS-06 configurable homepage, team section, dedup and archive pagination"

# =============================================================================
# HS-023: Launch verification — accessibility, SEO, sitemap, cache, data
# =============================================================================

log "TEST: HS-023 launch verification"

# HS-023a: sitemap.xml emitted and contains home URL
if [[ ! -f "$WEB_DIR/public/sitemap.xml" ]]; then
  log "FAIL: sitemap.xml not found"
  exit 1
fi
if ! grep -q 'https://huddlescope.github.io/' "$WEB_DIR/public/sitemap.xml"; then
  log "FAIL: sitemap.xml does not contain home URL"
  exit 1
fi
log "PASS: sitemap.xml present and references home"

# HS-023b: robots.txt emitted and references sitemap
if [[ ! -f "$WEB_DIR/public/robots.txt" ]]; then
  log "FAIL: robots.txt not found"
  exit 1
fi
if ! grep -q 'Sitemap:' "$WEB_DIR/public/robots.txt"; then
  log "FAIL: robots.txt does not contain Sitemap directive"
  exit 1
fi
if ! grep -q 'https://huddlescope.github.io/sitemap.xml' "$WEB_DIR/public/robots.txt"; then
  log "FAIL: robots.txt does not reference sitemap.xml with full URL"
  exit 1
fi
log "PASS: robots.txt present and references sitemap"

# HS-023c: 404.html emitted
if [[ ! -f "$WEB_DIR/public/404.html" ]]; then
  log "FAIL: 404.html not found"
  exit 1
fi
log "PASS: 404.html emitted"

# HS-023d: Every HTML page has canonical, description, og:title
for htmlfile in "$WEB_DIR/public"/*.html "$WEB_DIR/public"/*/*.html; do
  [[ -f "$htmlfile" ]] || continue
  if ! grep -q 'rel="canonical"' "$htmlfile"; then
    log "FAIL: $htmlfile missing canonical link"
    exit 1
  fi
  if ! grep -q '<meta name="description"' "$htmlfile"; then
    log "FAIL: $htmlfile missing description meta"
    exit 1
  fi
  if ! grep -q '<meta property="og:title"' "$htmlfile"; then
    log "FAIL: $htmlfile missing og:title meta"
    exit 1
  fi
done
log "PASS: All HTML pages have canonical, description, og:title"

# HS-023e: Internal link scan — every internal href resolves to a file
# Skip script/style tags; resolve directory links to index.html
while IFS= read -r href; do
  [[ -z "$href" ]] && continue
  # Skip external links
  case "$href" in
    http://*|https://*|mailto:*|tel:*|//*) continue ;;
    \#*) continue ;;  # fragment only
    /*) href="${href#/}" ;;  # absolute path within site
  esac
  # Normalize directory → index.html
  target="$WEB_DIR/public/$href"
  if [[ -d "$target" ]]; then
    target="$target/index.html"
  else
    target="$target"
  fi
  # Allow hash-suffixed links to remain in site (anchor links on same page)
  if [[ "$href" == *"#"* ]]; then
    continue
  fi
  if [[ ! -f "$target" ]]; then
    log "FAIL: broken internal link $href (target $target missing)"
    exit 1
  fi
done < <(grep -oE 'href="[^"]*"' "$WEB_DIR/public/index.html" | sed 's/href="\(.*\)"/\1/' | grep -v '^https\?://' | grep -v '^//' | grep -v '^mailto:' | grep -v '^tel:')
log "PASS: No broken internal links on homepage"

# HS-023f: Homepage JSON validation
if ! python3 -c "import json; json.load(open('$WEB_DIR/public/../data/homepage.json'))" 2>/dev/null; then
  log "FAIL: homepage.json is not valid JSON"
  exit 1
fi
if ! jq -e '.version and .generatedAt and (.stories | length > 0)' "$WEB_DIR/public/../data/homepage.json" > /dev/null 2>&1; then
  log "FAIL: homepage.json missing required fields (version, generatedAt, stories)"
  exit 1
fi
# Verify story IDs unique
story_ids=$(jq -r '.stories[].id' "$WEB_DIR/public/../data/homepage.json" | sort)
unique_ids=$(echo "$story_ids" | uniq)
if [[ "$story_ids" != "$unique_ids" ]]; then
  log "FAIL: homepage.json has duplicate story IDs"
  exit 1
fi
log "PASS: homepage.json is valid with unique story IDs"

# HS-023g: Homepage story IDs match content pages (WARN if missing, don't fail)
content_pages=$(find "$WEB_DIR/content/stories" -type f -name '*.md' -exec basename {} .md \;)
json_ids=$(jq -r '.stories[].id' "$WEB_DIR/public/../data/homepage.json")
missing=0
for id in $json_ids; do
  if ! echo "$content_pages" | grep -q "^${id}$"; then
    log "WARN: homepage story ID '$id' has no matching content/stories/$id.md (production may emit fresh IDs)"
    missing=$((missing+1))
  fi
done
if [[ $missing -gt 0 ]]; then
  log "WARN: $missing homepage story IDs without content pages"
fi
log "PASS: story ID to content page check completed (warnings logged above if any)"

# HS-023h: Secret/private-data scan
# Exclude integrity hashes (sha256-...) and hugo cache identifiers
SECRETS_FOUND=$(grep -rnE '(ghp_[a-zA-Z0-9]{36}|gho_[a-zA-Z0-9]{36}|xoxb-[0-9]{12}-[0-9]{12}-[a-zA-Z0-9]{24}|TURSO_AUTH_TOKEN=.*[a-zA-Z0-9]{20,})' "$WEB_DIR/public" "$WEB_DIR/public/../data" 2>/dev/null || true)
if [[ -n "$SECRETS_FOUND" ]]; then
  log "FAIL: possible secret/private data found in web/public or web/data"
  echo "$SECRETS_FOUND"
  exit 1
fi
log "PASS: No obvious secrets/private data in published artifacts"

# HS-023i: Evidence badge assertions (data-driven, using only visible stories)
VISIBLE_EVIDENCE_LEVELS=$(jq '[
  (.stories | sort_by(-.score) | .[0]),
  (.stories | sort_by(-.score) | .[1:10][]),
  (.stories | sort_by(-.lastPublishedAt) | .[1:5][])
] | map(.evidenceLevel) | unique[]' "$WEB_DIR/public/../data/homepage.json" 2>/dev/null || echo "")
for level in $VISIBLE_EVIDENCE_LEVELS; do
  if [[ "$level" == "unverified" ]]; then
    if ! grep -q 'story-evidence-unverified' "$WEB_DIR/public/index.html"; then
      log "FAIL: unverified evidence badge not rendered for visible stories"
      exit 1
    fi
    if ! grep -q 'Rumor/speculation' "$WEB_DIR/public/index.html"; then
      log "FAIL: Rumor/speculation disclaimer missing for visible unverified stories"
      exit 1
    fi
    log "PASS: unverified evidence badge and disclaimer present"
  elif [[ "$level" == "confirmed" ]]; then
    if ! grep -q 'story-evidence-confirmed' "$WEB_DIR/public/index.html"; then
      log "FAIL: confirmed evidence badge not rendered for visible stories"
      exit 1
    fi
    log "PASS: confirmed evidence badge present"
  fi
done

# SUMMARY
# =============================================================================
log "PASS: HS-023 launch verification (sitemap, robots, 404, metadata, internal links, data, secrets, evidence badges)"

# =============================================================================
# SUMMARY
# =============================================================================
log "=== All site tests passed ==="
exit 0
