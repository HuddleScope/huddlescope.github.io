#!/bin/bash
# scripts/site-test.sh — HS-014: Bootstrap Hugo and responsive site design
# Verify: success, failure, idempotency of site build
#
# HS-056 / issue #251 (PUB-05): the build-under-test runs against the
# committed sample data in web/fixtures, inside a throwaway copy of the Hugo
# source in a temporary directory. The script never writes web/data,
# web/content/stories, web/public or any other path in the repository, needs
# no credentials and no network, and asserts at the end that web/ is
# byte-for-byte unchanged.

set -euo pipefail

cd "$(dirname "$0")/.."
REPO_ROOT="$(pwd)"
# shellcheck source=scripts/lib/site-workspace.sh
source scripts/lib/site-workspace.sh

SRC_WEB_DIR="web"
FIXTURES_DIR="$REPO_ROOT/web/fixtures"
WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/huddlescope-site-test.XXXXXX")"
WEB_DIR="$WORK_DIR/web"
TEST_FIXTURES_DIR="$WORK_DIR/tmp"
LOG_FILE="$WORK_DIR/site-test.log"
mkdir -p "$TEST_FIXTURES_DIR"

# Digest of the repository's Hugo tree before the test (checked at the end).
WEB_DIGEST_BEFORE="$(site_tree_digest "$SRC_WEB_DIR")"

# fixture_workspace DEST [CASE] builds a fixture workspace in DEST: a clean
# copy of the Hugo source plus the committed fixture data. Story pages travel
# with homepage.json as the `storyPages` projection (issue #456): the stories
# content adapter renders them, so there is no Markdown to copy. Without CASE
# it is the full sample (web/fixtures/homepage.json); with CASE it uses
# web/fixtures/cases/CASE/homepage.json.
fixture_workspace() {
  local dest="$1" case_name="${2:-}"
  site_workspace_prepare "$SRC_WEB_DIR" "$dest"
  cp "$FIXTURES_DIR/feeds.json" "$dest/data/feeds.json"
  cp "$FIXTURES_DIR/sources.json" "$dest/data/sources.json"
  if [[ -z "$case_name" ]]; then
    cp "$FIXTURES_DIR/homepage.json" "$dest/data/homepage.json"
  else
    cp "$FIXTURES_DIR/cases/$case_name/homepage.json" "$dest/data/homepage.json"
  fi
  # Scoreboard strip fixture (issue #640 / HS-045): deterministic, offline.
  # The full sample carries the shared fixture; a named case carries one only
  # when it ships its own games.json, so the other cases keep rendering no
  # strip (their expectations are about stories, not the strip).
  if [[ -n "$case_name" ]]; then
    if [[ -f "$FIXTURES_DIR/cases/$case_name/games.json" ]]; then
      cp "$FIXTURES_DIR/cases/$case_name/games.json" "$dest/data/games.json"
    fi
  elif [[ -f "$FIXTURES_DIR/games.json" ]]; then
    cp "$FIXTURES_DIR/games.json" "$dest/data/games.json"
  fi
  return 0
}

cleanup() {
  rm -rf "$WORK_DIR" 2>/dev/null || true
}
trap cleanup EXIT

log() {
  echo "[$(date '+%Y-%m-%d %H:%M:%S')] $*" | tee -a "$LOG_FILE"
}

# Hugo: the version pinned in tools/hugo/go.mod via scripts/hugo.sh (issue
# #289), so this script tests with the same Hugo locally and in CI. Set
# HUGO=hugo to use a system install instead. Issue #616: `command` skips
# shell-function lookup, so a bare command name (HUGO=hugo) resolves through
# PATH instead of recursing into this wrapper function (segfault).
HUGO="${HUGO:-scripts/hugo.sh}"
hugo() { command "$HUGO" "$@"; }
if ! hugo version &> /dev/null; then
  echo "ERROR: cannot run Hugo ($HUGO)"
  exit 1
fi

# Issue #624 (HS-040): the fixture stories are pinned to 2023/24, so the
# production two-tier defaults would render all of them as light stubs and
# the story-detail contracts below require the full layout. The whole suite
# runs with the rollback switch off; the HS-040 section re-enables the
# production defaults in its own builds.
export HUGO_PARAMS_STORIESTWOTIER="${HUGO_PARAMS_STORIESTWOTIER:-false}"

log "=== Site build verification started ==="
log "Hugo version: $(hugo version)"

# Issue #145 (BRAND-02): the stylesheet stays one consolidated, tokenised
# design system (no duplicate selectors, no hard-coded colours outside the
# tokens, no !important overrides, no partial dark mode, no remote assets).
log "TEST: design system stylesheet"
if ! bash scripts/css-check.sh "$SRC_WEB_DIR/assets/css/main.css" >> "$LOG_FILE" 2>&1; then
  log "FAIL: web/assets/css/main.css violates the design system rules (see scripts/css-check.sh)"
  bash scripts/css-check.sh "$SRC_WEB_DIR/assets/css/main.css" || true
  exit 1
fi
log "PASS: stylesheet uses the design tokens without competing overrides"

# =============================================================================
# 1. SUCCESS: Build should succeed with fixtures
# =============================================================================
log "TEST: success path"

# HS-056: build against the committed sample data (deterministic, AC-4) in
# the temporary workspace; Hugo writes to $WEB_DIR/public inside it.
fixture_workspace "$WEB_DIR"
log "Fixture workspace ready: $(jq '.storyPages | length' "$WEB_DIR/data/homepage.json") story pages + homepage/feeds JSON in $WEB_DIR"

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
# (conf/teams/ in production; the fixture lists 49ers, cowboys, chiefs).
# Issue #313: the fixture carries league data, so every team page lives in
# its league section (/nfl/teams/<slug>/) and the all-football index groups
# the teams by league, then by the conferences of conf/leagues.yaml.
if [[ ! -f "$WEB_DIR/public/teams/index.html" ]] || ! grep -q 'class="teams-conference-name"><a href="/nfl/conferences/afc/">American Football Conference' "$WEB_DIR/public/teams/index.html"; then
  log "FAIL: teams/index.html missing or not grouped by league and conference"
  exit 1
fi
for team in 49ers cowboys chiefs; do
  if [[ ! -f "$WEB_DIR/public/nfl/teams/$team/index.html" ]] || [[ ! -f "$WEB_DIR/public/nfl/teams/$team/index.xml" ]]; then
    log "FAIL: team page or RSS feed missing for $team"
    exit 1
  fi
  if [[ -e "$WEB_DIR/public/teams/$team/index.html" ]]; then
    log "FAIL: team $team must only be published inside its league section"
    exit 1
  fi
done
if ! grep -q 'class="team-mark"' "$WEB_DIR/public/nfl/teams/chiefs/index.html" || ! grep -q 'top-free-agents-2024' "$WEB_DIR/public/nfl/teams/chiefs/index.html"; then
  log "FAIL: chiefs team page must show its header and list its story"
  exit 1
fi
if ! grep -q 'No stories mention' "$WEB_DIR/public/nfl/teams/cowboys/index.html"; then
  log "FAIL: a team without stories must render the empty state"
  exit 1
fi
if ! grep -q 'href="/nfl/teams/chiefs/"' "$WEB_DIR/public/stories/top-free-agents-2024/index.html"; then
  log "FAIL: story page must link its team chip to the team page"
  exit 1
fi
if ! grep -q '/nfl/teams/chiefs/' "$WEB_DIR/public/sitemap.xml"; then
  log "FAIL: team pages must be in the sitemap"
  exit 1
fi
log "PASS: NEWS-05 team pages (index, per-team pages, RSS, empty state, chips, sitemap)"

# Issue #31 / HS-031: team pages rank the team's active stories by score,
# then list the rest of its coverage newest first without repeating them; a
# story naming two teams is on both pages but stored once; every team page
# has its own description. cases/teams: chiefs has four stories (scores 95,
# 80, 70, 50; the 80 one is shared with the 49ers), cowboys none.
hs031_fail() { log "FAIL: HS-031: $*"; exit 1; }
log "TEST: HS-031 team pages (ranked stories, recent coverage, shared stories, metadata)"
TEAMS_WS="$WORK_DIR/case-teams"
fixture_workspace "$TEAMS_WS" teams
TEAMS_OUT="$WORK_DIR/case-teams-out"
if ! HUGO_PARAMS_TEAMPAGE_RANKED=2 HUGO_PARAMS_TEAMPAGE_PAGESIZE=1 hugo -s "$TEAMS_WS" --destination "$TEAMS_OUT" >> "$LOG_FILE" 2>&1; then
  hs031_fail "the teams snapshot must build"
fi
CHIEFS="$TEAMS_OUT/teams/chiefs/index.html"
CHIEFS_P2="$TEAMS_OUT/teams/chiefs/page/2/index.html"
RANKED="$(tr '\n' ' ' < "$CHIEFS" | sed 's/<h3 class="story-title/\n<h3 class="story-title/g' | sed -n '/id="team-ranked-heading"/,$p' | grep -oE '^<h3 class="story-title[^>]*>[[:space:]]*<a href="/stories/[^"]+/"' | grep -oE '/stories/[^"]+/' | tr '\n' ' ')"
[[ "$RANKED" == "/stories/teams-case-chiefs-top/ /stories/teams-case-shared-trade/ " ]] || hs031_fail "ranked block must list the team's top stories by score (got '$RANKED')"
grep -q '<h2 id="team-ranked-heading">Top Chiefs stories</h2>' "$CHIEFS" || hs031_fail "ranked block needs a labelled heading"
grep -q '<h2 id="team-recent-heading">More Chiefs coverage</h2>' "$CHIEFS" || hs031_fail "recent coverage needs a labelled heading"
# Recent: the other two stories, newest first, one per page (pagesize=1).
grep -q '<h2 class="story-title"><a href="/stories/teams-case-chiefs-newest/">' "$CHIEFS" || hs031_fail "recent coverage page 1 must show the newest unranked story"
[[ -f "$CHIEFS_P2" ]] || hs031_fail "recent coverage must paginate"
grep -q '<h2 class="story-title"><a href="/stories/teams-case-chiefs-middle/">' "$CHIEFS_P2" || hs031_fail "recent coverage page 2 must show the next unranked story"
[[ ! -e "$TEAMS_OUT/teams/chiefs/page/3/index.html" ]] || hs031_fail "ranked stories must not be repeated in the paginated coverage"
grep -q 'Page 1 of 2' "$CHIEFS" || hs031_fail "pager must count only the unranked stories"
if grep -q 'id="team-ranked-heading"' "$CHIEFS_P2"; then hs031_fail "the ranked block belongs on the first page only"; fi
for page in "$CHIEFS" "$CHIEFS_P2"; do
  if grep -q '<h2 class="story-title"><a href="/stories/teams-case-chiefs-top/">\|<h2 class="story-title"><a href="/stories/teams-case-shared-trade/">' "$page"; then
    hs031_fail "a ranked story must not appear again in recent coverage ($page)"
  fi
done
# Shared story: on both team pages and both team feeds, stored once.
grep -q 'href="/stories/teams-case-shared-trade/"' "$TEAMS_OUT/teams/49ers/index.html" || hs031_fail "a two-team story must be on the second team's page"
for team in chiefs 49ers; do
  grep -q '/stories/teams-case-shared-trade/' "$TEAMS_OUT/teams/$team/index.xml" || hs031_fail "a two-team story must be in the $team feed"
done
[[ "$(find "$TEAMS_OUT" -path '*teams-case-shared-trade*' -name index.html | wc -l | tr -d ' ')" == "1" ]] || hs031_fail "a two-team story must be rendered once, at its story page"
# Teams without stories keep the empty state; ranked=0 hides the block.
grep -q 'No stories mention the Cowboys' "$TEAMS_OUT/teams/cowboys/index.html" || hs031_fail "a team without stories must render the empty state"
TEAMS_NORANK="$WORK_DIR/case-teams-norank"
HUGO_PARAMS_TEAMPAGE_RANKED=0 hugo -s "$TEAMS_WS" --destination "$TEAMS_NORANK" >> "$LOG_FILE" 2>&1 || hs031_fail "the teams snapshot must build with ranked=0"
if grep -q 'id="team-ranked-heading"' "$TEAMS_NORANK/teams/chiefs/index.html"; then hs031_fail "ranked=0 must hide the ranked block"; fi
grep -q '<h2 id="team-recent-heading">Recent Chiefs coverage</h2>' "$TEAMS_NORANK/teams/chiefs/index.html" || hs031_fail "without ranking the coverage heading must read 'Recent'"
[[ "$(grep -c '<h2 class="story-title">' "$TEAMS_NORANK/teams/chiefs/index.html")" == "4" ]] || hs031_fail "without ranking every team story is in recent coverage"
# Metadata: a stable canonical URL and a team-specific description.
grep -q '<link rel="canonical" href="https://huddlescope.github.io/teams/chiefs/">' "$CHIEFS" || hs031_fail "team page needs a canonical URL"
for tag in '<meta name="description" content="Kansas City Chiefs (AFC West) news on HuddleScope' \
  '<meta property="og:description" content="Kansas City Chiefs (AFC West) news on HuddleScope' \
  '<meta property="og:title" content="Kansas City Chiefs · HuddleScope">'; do
  grep -qF "$tag" "$CHIEFS" || hs031_fail "team page metadata missing: $tag"
done
grep -qF '<meta name="description" content="Football news by team' "$TEAMS_OUT/teams/index.html" || hs031_fail "the teams index needs its own description"
log "PASS: HS-031 team pages (ranked stories, deduplicated paginated coverage, shared stories, metadata)"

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
# Issue #506: people and topic term pages publish no RSS feed (the site
# feeds are the general, league, conference/division and team feeds only).
for feed in people/patrick-mahomes/index.xml tags/free-agency/index.xml; do
  if [[ -e "$WEB_DIR/public/$feed" ]]; then
    log "FAIL: person/topic RSS feed $feed must not exist (issue #506)"
    exit 1
  fi
done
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

# Issue #441 (RSS-OUT-01): the shared canonical story RSS 2.0 contract.
# Feeds list only eligible canonical story pages with stable GUIDs, first
# publication dates, publisher attribution and the snapshot lastBuildDate.
# Issue #442 (RSS-OUT-02) narrowed the routes: only coverage scopes carry a
# feed; directory and taxonomy pages have none at all (asserted below).
rss441_fail() { log "FAIL: RSS-OUT-01: $*"; exit 1; }
log "TEST: RSS-OUT-01 canonical story RSS feeds"
for feed in index.xml nfl/index.xml nfl/teams/chiefs/index.xml; do
  [[ -f "$WEB_DIR/public/$feed" ]] || rss441_fail "missing feed $feed"
  grep -q '<rss version="2.0"' "$WEB_DIR/public/$feed" || rss441_fail "$feed is not RSS 2.0"
  grep -q '</rss>' "$WEB_DIR/public/$feed" || rss441_fail "$feed is truncated"
  grep -q 'rel="self" type="application/rss+xml"' "$WEB_DIR/public/$feed" || rss441_fail "$feed lacks the atom:link self URL"
  if grep -q '<generator>Hugo</generator>' "$WEB_DIR/public/$feed"; then rss441_fail "$feed must not fall back to the internal Hugo template"; fi
done

# Every item is a story (issue #511): its link is the HuddleScope story
# page for stories with two or more publishers and the representative
# original article for single-publisher stories — never an
# About/source/status page, and never a standalone article item.
rss441_item_links() { awk '/<item>/{i=1} /<\/item>/{i=0} i' "$1" | grep -o '<link>[^<]*</link>'; }
rest=$(rss441_item_links "$WEB_DIR/public/index.xml" | grep -v '^<link>https://huddlescope\.github\.io/stories/[a-z0-9-]*/</link>$' || true)
bad=""
while IFS= read -r line; do
  [[ -z "$line" ]] && continue
  if [[ ! "$line" =~ ^\<link\>https?:// ]] || [[ "$line" == *huddlescope.github.io* ]]; then bad="$bad$line "; fi
done <<< "$rest"
[[ -z "$bad" ]] || rss441_fail "index.xml has non-story items: $bad"
# Every eligible story is present, by its stable GUID (the link of a
# single-publisher story is an article URL, so the GUID is the identity).
for story in top-free-agents-2024 pro-bowl-2025-format preseason-week-1-overview 2023-draft-mock; do
  grep -q "<guid isPermaLink=\"false\">$story</guid>" "$WEB_DIR/public/index.xml" || rss441_fail "index.xml is missing the $story story"
done
# Multi-publisher stories link the story page; single-publisher stories
# (the legacy single-source pages here) link their original article
# directly, and never their story page.
for story in top-free-agents-2024 2023-draft-mock; do
  grep -q "<link>https://huddlescope.github.io/stories/$story/</link>" "$WEB_DIR/public/index.xml" || rss441_fail "index.xml must link the multi-publisher $story story page"
done
grep -q '<link>https://www.wbns.com/sports/pro-bowl-format-changes</link>' "$WEB_DIR/public/index.xml" || rss441_fail "the single-publisher pro-bowl-2025-format must link its original article"
grep -q '<link>https://www.espn.com/nfl/story/_/id/40000002</link>' "$WEB_DIR/public/index.xml" || rss441_fail "the single-publisher preseason-week-1-overview must link its original article"
if grep -q '<link>https://huddlescope.github.io/stories/pro-bowl-2025-format/</link>' "$WEB_DIR/public/index.xml"; then rss441_fail "the single-publisher pro-bowl-2025-format must not link its story page"; fi
if grep -q '<link>https://huddlescope.github.io/stories/preseason-week-1-overview/</link>' "$WEB_DIR/public/index.xml"; then rss441_fail "the single-publisher preseason-week-1-overview must not link its story page"; fi

# The configured RSS limit bounds every feed (web/hugo.toml: services.rss.limit = 50).
for feed in index.xml nfl/index.xml; do
  count=$(grep -c '<item>' "$WEB_DIR/public/$feed" || true)
  (( count <= 50 )) || rss441_fail "$feed exceeds the configured RSS limit ($count items)"
done

# Stable GUIDs from the durable story identity, identical across scopes,
# never a URL, rank, timestamp or publisher URL.
for feed in index.xml nfl/index.xml nfl/teams/chiefs/index.xml; do
  grep -q '<guid isPermaLink="false">top-free-agents-2024</guid>' "$WEB_DIR/public/$feed" || rss441_fail "$feed must carry the stable story GUID for top-free-agents-2024"
done
if grep -q '<guid>http' "$WEB_DIR/public/index.xml"; then rss441_fail "GUIDs must not be URLs"; fi

# RFC 822-compatible UTC dates: the item pubDate is the first valid
# publication (top-free-agents-2024: first 2024-03-10, not its 03-15 update)
# and the channel lastBuildDate is the snapshot time, not the wall clock.
grep -q '<pubDate>[A-Z][a-z][a-z], [0-9][0-9] [A-Z][a-z][a-z] [0-9]\{4\} [0-9][0-9]:[0-9][0-9]:[0-9][0-9] +0000</pubDate>' "$WEB_DIR/public/index.xml" || rss441_fail "pubDate is not RFC 822 UTC"
rss441_top=$(awk '/<item>/{i=1} /<\/item>/{i=0} i' "$WEB_DIR/public/index.xml" | awk '/<guid isPermaLink="false">top-free-agents-2024<\/guid>/{f=1} f && /<pubDate>/{print; exit}')
[[ "$rss441_top" == *"Sun, 10 Mar 2024 10:00:00 +0000"* ]] || rss441_fail "pubDate must be the first publication, not the last update ($rss441_top)"
grep -q '<lastBuildDate>Fri, 13 Nov 2026 10:00:00 +0000</lastBuildDate>' "$WEB_DIR/public/index.xml" || rss441_fail "lastBuildDate must be the snapshot generatedAt"

# Newest first by last publication, deterministic order (located by GUID:
# the two legacy stories below link their articles, not story pages).
pre=$(grep -n '<guid isPermaLink="false">preseason-week-1-overview</guid>' "$WEB_DIR/public/index.xml" | head -1 | cut -d: -f1)
pb=$(grep -n '<guid isPermaLink="false">pro-bowl-2025-format</guid>' "$WEB_DIR/public/index.xml" | head -1 | cut -d: -f1)
(( pre < pb )) || rss441_fail "items must sort newest first"

# Short descriptions with original publisher attribution and links; never
# article bodies (the internal template embedded full page content).
grep -q 'Coverage by &lt;a href=&#34;https://www\.espn\.com' "$WEB_DIR/public/index.xml" || rss441_fail "index.xml descriptions must link the original publishers"
if grep -q 'Story Timeline\|This page aggregates' "$WEB_DIR/public/index.xml"; then rss441_fail "index.xml must not reproduce article bodies"; fi

# Directory-only pages are not coverage scopes and carry no feed at all
# (issue #442 / RSS-OUT-02; before that they were zero-item feeds), and the
# story archives have none either (issue #506: /stories/ repeated the site
# feed and <league>/stories/ the league feed).
for feed in people/index.xml teams/index.xml tags/index.xml sources/index.xml nfl/teams/index.xml nfl/conferences/index.xml \
            stories/index.xml nfl/stories/index.xml; do
  [[ ! -e "$WEB_DIR/public/$feed" ]] || rss441_fail "feed $feed must not exist (RSS-OUT-02, issue #506)"
done
log "PASS: RSS-OUT-01 canonical story RSS feeds (scope, publisher-aware item links, GUIDs, dates, attribution, limits, directory feeds removed)"

# Issue #442 (RSS-OUT-02): scoped feeds for competitions, conferences and
# divisions. cases/rss ships NFL (AFC East/West, NFC North), CFL (East with
# a team, West without), the NCAA grouping over rendered FBS (SEC) and FCS
# (Big Sky + a same-named "East Division" conference with a team but no
# story) plus suppressed children (D-III under NCAA, UFL) that must create
# no output. Stories: one cross-subdivision story (FBS+FCS), a Bills story
# (AFC East), a cross-division trade (AFC East + AFC West) and two stories
# of suppressed competitions.
rss442_fail() { log "FAIL: RSS-OUT-02: $*"; exit 1; }
log "TEST: RSS-OUT-02 scoped competition/conference/division feeds"
RSS_WS="$WORK_DIR/case-rss"
fixture_workspace "$RSS_WS" rss
RSS_OUT="$RSS_WS/public"
hugo -s "$RSS_WS" >> "$LOG_FILE" 2>&1 || rss442_fail "the rss snapshot must build"

rss442_guids() { grep -o '<guid isPermaLink="false">[^<]*' "$1" | sed 's/.*>//' | sort; }
rss442_has() { rss442_guids "$1" | grep -qx "$2" || rss442_fail "the $3 feed is missing $2"; }
rss442_lacks() { rss442_guids "$1" | grep -qx "$2" && rss442_fail "the $3 feed must not carry $2" || true; }
rss442_count() { rss442_guids "$1" | grep -cx "$2" || true; }

# Every rendered competition overview publishes a valid feed, and so does
# every conference page. The story archives do not (issue #506).
for feed in nfl/index.xml cfl/index.xml ncaa/index.xml ncaa/fbs/index.xml ncaa/fcs/index.xml \
            nfl/conferences/afc/index.xml nfl/conferences/nfc/index.xml \
            ncaa/fbs/conferences/sec/index.xml ncaa/fcs/conferences/big-sky/index.xml; do
  [[ -f "$RSS_OUT/$feed" ]] || rss442_fail "missing scope feed $feed"
  grep -q '<rss version="2.0"' "$RSS_OUT/$feed" || rss442_fail "$feed is not RSS 2.0"
  grep -q '</rss>' "$RSS_OUT/$feed" || rss442_fail "$feed is truncated"
done

# Directory-only pages, story archives (issue #506) and suppressed
# competitions create no output at all.
for feed in teams/index.xml people/index.xml tags/index.xml sources/index.xml \
            stories/index.xml nfl/stories/index.xml cfl/stories/index.xml ncaa/stories/index.xml \
            ncaa/fbs/stories/index.xml ncaa/fcs/stories/index.xml \
            nfl/teams/index.xml nfl/conferences/index.xml cfl/teams/index.xml \
            nfl/conferences/afc/divisions/afc-north/index.xml nfl/conferences/afc/divisions/afc-south/index.xml \
            nfl/conferences/nfc/divisions/nfc-east/index.xml nfl/conferences/nfc/divisions/nfc-south/index.xml \
            nfl/conferences/nfc/divisions/nfc-west/index.xml; do
  [[ ! -e "$RSS_OUT/$feed" ]] || rss442_fail "feed $feed must not exist (not a visible scope)"
done
[[ ! -e "$RSS_OUT/ncaa/iii" ]] || rss442_fail "a suppressed child competition must not be published"
[[ ! -e "$RSS_OUT/ufl" ]] || rss442_fail "a disabled competition must not be published"

# The parent grouping feed is the union of its rendered children, each
# story once; stories of suppressed children never leak in.
rss442_has "$RSS_OUT/ncaa/index.xml" league-case-alabama-coach ncaa
rss442_has "$RSS_OUT/ncaa/index.xml" rss-case-cross-subdivision ncaa
[[ "$(rss442_count "$RSS_OUT/ncaa/index.xml" rss-case-cross-subdivision)" == "1" ]] || rss442_fail "a cross-subdivision story must appear once in the NCAA feed"
rss442_lacks "$RSS_OUT/ncaa/index.xml" rss-case-suppressed-iii ncaa
rss442_lacks "$RSS_OUT/ncaa/index.xml" rss-case-suppressed-ufl ncaa
[[ "$(rss442_count "$RSS_OUT/index.xml" rss-case-suppressed-iii)" == "1" ]] || rss442_fail "a suppressed-competition story stays in the global feed"
# FBS and FCS stay separated: the FBS-only story is not in the FCS feed.
rss442_has "$RSS_OUT/ncaa/fbs/index.xml" league-case-alabama-coach ncaa/fbs
rss442_lacks "$RSS_OUT/ncaa/fcs/index.xml" league-case-alabama-coach ncaa/fcs
rss442_has "$RSS_OUT/ncaa/fcs/index.xml" rss-case-cross-subdivision ncaa/fcs

# League feeds scope exactly: a cross-league story is in each league once,
# an NFC story never reaches the AFC feed.
rss442_has "$RSS_OUT/nfl/index.xml" rss-case-bills-extension nfl
rss442_has "$RSS_OUT/nfl/index.xml" league-case-lions-signing nfl
rss442_has "$RSS_OUT/cfl/index.xml" league-case-lions-signing cfl
rss442_lacks "$RSS_OUT/nfl/conferences/afc/index.xml" league-case-lions-signing nfl/afc
rss442_has "$RSS_OUT/nfl/conferences/afc/index.xml" rss-case-afc-cross-division nfl/afc
rss442_has "$RSS_OUT/nfl/conferences/nfc/index.xml" league-case-lions-signing nfl/nfc

# Division feeds exist only for catalog divisions with teams in the
# directory, carry exactly their division's stories once, and link the
# channel to the real conference directory anchor (no HTML page exists).
for feed in nfl/conferences/afc/divisions/afc-east/index.xml nfl/conferences/afc/divisions/afc-west/index.xml nfl/conferences/nfc/divisions/nfc-north/index.xml; do
  [[ -f "$RSS_OUT/$feed" ]] || rss442_fail "missing division feed $feed"
  grep -q '<rss version="2.0"' "$RSS_OUT/$feed" || rss442_fail "$feed is not RSS 2.0"
done
[[ ! -e "$RSS_OUT/nfl/conferences/afc/divisions/afc-east/index.html" ]] || rss442_fail "a division feed must not create an HTML page"
rss442_has "$RSS_OUT/nfl/conferences/afc/divisions/afc-east/index.xml" rss-case-bills-extension afc-east
rss442_has "$RSS_OUT/nfl/conferences/afc/divisions/afc-east/index.xml" rss-case-afc-cross-division afc-east
rss442_has "$RSS_OUT/nfl/conferences/afc/divisions/afc-west/index.xml" league-case-chiefs-extension afc-west
[[ "$(rss442_count "$RSS_OUT/nfl/conferences/afc/divisions/afc-east/index.xml" rss-case-afc-cross-division)" == "1" ]] || rss442_fail "a cross-division story must appear once per division feed"
rss442_lacks "$RSS_OUT/nfl/conferences/afc/divisions/afc-east/index.xml" league-case-chiefs-extension afc-east
grep -q '<link>https://huddlescope.github.io/nfl/conferences/afc/#nfl-afc-east</link>' "$RSS_OUT/nfl/conferences/afc/divisions/afc-east/index.xml" || rss442_fail "the division feed must link the conference directory anchor"

# Empty enabled coverage scopes are valid empty feeds: a conference without
# teams (CFL West) and a same-named conference whose team has no story
# (FCS "East Division" — never the CFL East stories).
for feed in cfl/conferences/west/index.xml ncaa/fcs/conferences/east/index.xml; do
  [[ -f "$RSS_OUT/$feed" ]] || rss442_fail "missing empty-scope feed $feed"
  count=$(grep -c '<item>' "$RSS_OUT/$feed" || true)
  [[ $count -eq 0 ]] || rss442_fail "$feed must be a valid empty feed ($count items)"
done
rss442_has "$RSS_OUT/cfl/conferences/east/index.xml" league-case-grey-cup cfl/east

# A story outside the HTML top-ranked block is still eligible by recency,
# and the configured limit applies after selection: 15 extra NFL stories
# push the field past the ranked block (featured 1 + ranked 12).
RSS_RANK_WS="$WORK_DIR/case-rss-rank"
rm -rf "$RSS_RANK_WS"; cp -R "$RSS_WS" "$RSS_RANK_WS"; rm -rf "$RSS_RANK_WS/public" "$RSS_RANK_WS/resources"
for i in $(seq 1 15); do
  id="rss-rank-$(printf '%02d' "$i")"
  pub="2024-03-14T$(printf '%02d' "$((23 - i))"):00:00Z"
  jq --arg id "$id" --arg t "Ranked eligibility story $i" --arg pub "$pub" '
    .stories += [{id: $id, title: $t, summary: $t, firstPublishedAt: $pub, lastPublishedAt: $pub,
                 score: (60 - ($id | ltrimstr("rss-rank-") | tonumber)), evidenceLevel: 3, evidenceLevelCSS: "confirmed",
                 publishers: [{id: "example", name: "Example", url: ("https://example.com/" + $id)}],
                 teams: ["chiefs"], storyPath: ("/stories/" + $id + "/"), leagues: ["nfl"]}] |
    .storyPages += [{storyId: $id, slug: $id, title: $t, description: $t,
                    canonical: ("/stories/" + $id + "/"), evidence: "confirmed",
                    teams: ["chiefs"], leagues: ["nfl"],
                    firstPublishedAt: $pub, lastPublishedAt: $pub, firstSeenAt: $pub,
                    articles: [{sourceId: "example", sourceName: "Example", url: ("https://example.com/" + $id), title: $t, publishedAt: $pub}]}] |
    (.leagues[] | select(.id == "nfl") | .stories) += [$id]' "$RSS_RANK_WS/data/homepage.json" > "$RSS_RANK_WS/data/tmp.json" && mv "$RSS_RANK_WS/data/tmp.json" "$RSS_RANK_WS/data/homepage.json"
done
hugo -s "$RSS_RANK_WS" >> "$LOG_FILE" 2>&1 || rss442_fail "the ranked-eligibility snapshot must build"
items=$(grep -c '<item>' "$RSS_RANK_WS/public/nfl/index.xml" || true)
[[ $items -eq 19 ]] || rss442_fail "the NFL feed must carry all 19 eligible stories, not only the ranked block ($items items)"
rss442_has "$RSS_RANK_WS/public/nfl/index.xml" rss-rank-15 nfl

RSS_LIM_WS="$WORK_DIR/case-rss-limit"
rm -rf "$RSS_LIM_WS"; cp -R "$RSS_RANK_WS" "$RSS_LIM_WS"; rm -rf "$RSS_LIM_WS/public" "$RSS_LIM_WS/resources"
sed 's/limit = 50/limit = 3/' "$RSS_WS/hugo.toml" > "$RSS_LIM_WS/hugo.toml"
hugo -s "$RSS_LIM_WS" >> "$LOG_FILE" 2>&1 || rss442_fail "the RSS-limit snapshot must build"
items=$(grep -c '<item>' "$RSS_LIM_WS/public/nfl/index.xml" || true)
[[ $items -eq 3 ]] || rss442_fail "services.rss.limit must bound the feed after selection ($items items)"
rss442_has "$RSS_LIM_WS/public/nfl/index.xml" league-case-chiefs-extension nfl
rss442_lacks "$RSS_LIM_WS/public/nfl/index.xml" rss-rank-15 nfl
log "PASS: RSS-OUT-02 scoped competition/conference/division feeds (routes, parent union, scoping, division anchors, empty scopes, limit)"

# Issue #443 (RSS-OUT-03): team RSS stays aligned with the HTML team pages
# (multileague leakage). Issue #506: person and topic term pages publish no
# feed at all — listed in the snapshot indexes or not, with stories or
# without. cases/rss additionally ships a story-less person and tag, a team
# of a disabled competition (no page, no feed), and the block below builds
# a story of an entity that is absent from the snapshot indexes.
rss443_fail() { log "FAIL: RSS-OUT-03: $*"; exit 1; }
log "TEST: RSS-OUT-03 team alignment, no person/topic feeds"

# Team feeds keep the HTML league scoping, including its deliberate legacy
# fallback: the two same-named Lions (BC in the CFL, Detroit in the NFL)
# never see each other's league-only stories, and a shared two-league
# story sits in each team feed exactly once.
[[ -f "$RSS_OUT/cfl/teams/bc-lions/index.xml" ]] || rss443_fail "missing BC Lions feed"
[[ -f "$RSS_OUT/nfl/teams/detroit-lions/index.xml" ]] || rss443_fail "missing Detroit Lions feed"
rss442_has "$RSS_OUT/cfl/teams/bc-lions/index.xml" league-case-lions-signing cfl/bc-lions
rss442_has "$RSS_OUT/cfl/teams/bc-lions/index.xml" league-case-grey-cup cfl/bc-lions
rss442_lacks "$RSS_OUT/cfl/teams/bc-lions/index.xml" league-case-chiefs-extension cfl/bc-lions
rss442_has "$RSS_OUT/nfl/teams/detroit-lions/index.xml" league-case-lions-signing nfl/detroit-lions
rss442_lacks "$RSS_OUT/nfl/teams/detroit-lions/index.xml" league-case-grey-cup nfl/detroit-lions
[[ "$(rss442_count "$RSS_OUT/cfl/teams/bc-lions/index.xml" league-case-lions-signing)" == "1" ]] || rss443_fail "a two-league story must appear once in the BC Lions feed"
[[ "$(rss442_count "$RSS_OUT/nfl/teams/detroit-lions/index.xml" league-case-lions-signing)" == "1" ]] || rss443_fail "a two-league story must appear once in the Detroit Lions feed"
# The legacy single-league snapshot (cases/teams) still publishes team
# feeds at /teams/<slug>/ with the same GUID contract (asserted in HS-031
# above); the shared story is in both feeds, stored once.

# Canonical GUIDs match across team and league feeds: the same story
# carries the same stable GUID everywhere it appears.
for feed in nfl/index.xml cfl/index.xml nfl/teams/detroit-lions/index.xml \
            cfl/teams/bc-lions/index.xml; do
  grep -q '<guid isPermaLink="false">league-case-lions-signing</guid>' "$RSS_OUT/$feed" || rss443_fail "$feed must carry the canonical story GUID for league-case-lions-signing"
done

# Person and topic term pages (with stories or without) render as HTML
# but publish no feed and advertise none (issue #506).
for term in people/kane-wommack tags/coaching-changes tags/contracts \
            people/retired-coach-no-stories tags/no-current-stories; do
  [[ -f "$RSS_OUT/$term/index.html" ]] || rss443_fail "missing term page $term"
  [[ ! -e "$RSS_OUT/$term/index.xml" ]] || rss443_fail "$term must not publish a feed (issue #506)"
  if grep -q 'application/rss+xml' "$RSS_OUT/$term/index.html"; then rss443_fail "$term must not advertise or link a feed (issue #506)"; fi
done
if find "$RSS_OUT/people" "$RSS_OUT/tags" -name index.xml | grep -q .; then
  rss443_fail "no person or topic feed may be published (issue #506)"
fi

# Negative scope: a team of a disabled competition (no section) has no
# page and no feed anywhere, and an entity that is only recognised inside
# a story but absent from the snapshot indexes never gets a feed.
if find "$RSS_OUT" -path '*sample-iii-team*' | grep -q .; then
  rss443_fail "a team of a disabled competition must not be published (page or feed)"
fi
RSS443_WS="$WORK_DIR/case-rss-unlisted"
rm -rf "$RSS443_WS"; cp -R "$RSS_WS" "$RSS443_WS"; rm -rf "$RSS443_WS/public" "$RSS443_WS/resources"
jq '
  .storyPages += [{storyId: "rss443-unlisted", slug: "rss443-unlisted",
                  title: "An unlisted entity surfaces in a story",
                  description: "The story names an entity the snapshot indexes do not list.",
                  canonical: "/stories/rss443-unlisted/", evidence: "confirmed",
                  people: ["unlisted-person"], tags: ["unlisted-topic"],
                  firstPublishedAt: "2024-03-13T08:00:00Z", lastPublishedAt: "2024-03-13T08:00:00Z",
                  firstSeenAt: "2024-03-13T08:00:00Z",
                  articles: [{sourceId: "example", sourceName: "Example", url: "https://example.com/rss443-unlisted", title: "An unlisted entity surfaces in a story", publishedAt: "2024-03-13T08:00:00Z"}]}]
' "$RSS443_WS/data/homepage.json" > "$RSS443_WS/data/tmp.json" && mv "$RSS443_WS/data/tmp.json" "$RSS443_WS/data/homepage.json"
hugo -s "$RSS443_WS" >> "$LOG_FILE" 2>&1 || rss443_fail "the unlisted-entity snapshot must build"
[[ ! -e "$RSS443_WS/public/people/unlisted-person/index.xml" ]] || rss443_fail "an unrecognised person term must never get a feed"
[[ ! -e "$RSS443_WS/public/tags/unlisted-topic/index.xml" ]] || rss443_fail "an unrecognised topic term must never get a feed"
# Nor do the main-sample entities.
for feed in people/patrick-mahomes/index.xml tags/free-agency/index.xml; do
  [[ ! -e "$WEB_DIR/public/$feed" ]] || rss443_fail "$feed must not exist (issue #506)"
done
log "PASS: RSS-OUT-03 team RSS alignment (multileague leakage, GUIDs) and no person/topic feeds (issue #506)"

# Issue #444 (RSS-OUT-04): RSS autodiscovery, the /rss/ subscription
# directory and the reusable coverage-page RSS links. Checked against the
# rss-case build (RSS_OUT) already produced above: every displayed feed
# link resolves to a real file, every page advertises at most one alternate
# tag and that tag is an absolute canonical URL, and the directory covers
# every supported rendered scope without entries for suppressed
# competitions, plain directories or single stories.
rss444_fail() { log "FAIL: RSS-OUT-04: $*"; exit 1; }
log "TEST: RSS-OUT-04 discovery, subscription directory and coverage-page links"
[[ -f "$RSS_OUT/rss/index.html" ]] || rss444_fail "the subscription directory must exist at /rss/"
[[ ! -e "$RSS_OUT/rss/index.xml" ]] || rss444_fail "the directory page is not a coverage scope: it must not publish a feed"
# Site-wide scan: feed links resolve, alternate tags are singular, absolute
# and point at an existing feed.
feed_link_count=0
while IFS= read -r page; do
  rel="${page#"$RSS_OUT"/}"
  alternates=$(grep -c '<link rel="alternate" type="application/rss+xml"' "$page" || true)
  (( alternates <= 1 )) || rss444_fail "$rel advertises $alternates alternate feed tags"
  if (( alternates == 1 )); then
    href=$(grep -o '<link rel="alternate" type="application/rss+xml"[^>]*>' "$page" | grep -o 'href="[^"]*"' | sed 's/href="//; s/"$//')
    case "$href" in
      https://huddlescope.github.io/*) ;;
      *) rss444_fail "$rel advertises a non-canonical alternate tag ($href)" ;;
    esac
    [[ -f "$RSS_OUT/${href#https://huddlescope.github.io/}" ]] || rss444_fail "$rel advertises a missing feed ($href)"
  fi
  while IFS= read -r href; do
    [[ -f "$RSS_OUT/${href#/}" ]] || rss444_fail "$rel offers a link to a missing feed ($href)"
    feed_link_count=$((feed_link_count + 1))
  done < <(grep -o 'class="rss-feed-link" href="[^"]*"' "$page" | sed 's/.*href="//; s/"$//' | sort -u)
done < <(find "$RSS_OUT" -name index.html)
(( feed_link_count > 0 )) || rss444_fail "no coverage page offers an RSS link"
# Pages without a feed of their own advertise nothing and offer no link,
# including the story archives, people and topics (issue #506).
for page in stories/league-case-chiefs-extension/index.html \
  teams/index.html people/index.html tags/index.html sources/index.html rss/index.html \
  stories/index.html nfl/stories/index.html people/kane-wommack/index.html tags/contracts/index.html; do
  [[ -f "$RSS_OUT/$page" ]] || rss444_fail "the directory test fixture must build $page"
  count=$(grep -c '<link rel="alternate" type="application/rss+xml"' "$RSS_OUT/$page" || true)
  (( count == 0 )) || rss444_fail "$page must not advertise a feed"
done
for page in stories/league-case-chiefs-extension/index.html stories/index.html nfl/stories/index.html \
  people/kane-wommack/index.html tags/contracts/index.html; do
  count=$(grep -c 'class="rss-feed-link"' "$RSS_OUT/$page" || true)
  (( count == 0 )) || rss444_fail "$page must not offer an RSS link"
done
# The directory covers every supported rendered scope of the rss case: the
# site, leagues, conferences, divisions and teams (issue #506).
DIR="$RSS_OUT/rss/index.html"
for feed in index.xml nfl/index.xml \
  cfl/index.xml ncaa/index.xml ncaa/fbs/index.xml ncaa/fcs/index.xml \
  cfl/conferences/east/index.xml ncaa/fbs/conferences/sec/index.xml \
  nfl/conferences/afc/divisions/afc-east/index.xml nfl/conferences/afc/divisions/afc-west/index.xml \
  nfl/teams/chiefs/index.xml cfl/teams/bc-lions/index.xml ncaa/fcs/teams/montana/index.xml; do
  [[ -f "$RSS_OUT/$feed" ]] || rss444_fail "the directory test fixture must publish $feed"
  grep -q "class=\"rss-feed-link\" href=\"/$feed\"" "$DIR" || rss444_fail "the directory must offer the $feed feed"
done
# Suppressed competitions and plain directories never enter the directory.
if grep -q 'ufl\|ncaa-iii' "$DIR"; then rss444_fail "the directory must not list suppressed competitions"; fi
for directory_feed in teams/index.xml people/index.xml tags/index.xml conferences/index.xml \
  stories/index.xml nfl/stories/index.xml cfl/stories/index.xml people/kane-wommack/index.xml tags/contracts/index.xml; do
  if grep -q "href=\"/$directory_feed\"" "$DIR"; then rss444_fail "the directory must not advertise $directory_feed"; fi
  [[ ! -e "$RSS_OUT/$directory_feed" ]] || rss444_fail "$directory_feed must not exist"
done
# Only the supported scope groups are listed (issue #506).
for heading in People Topics; do
  if grep -q "<h2>$heading</h2>" "$DIR"; then rss444_fail "the directory must not list a $heading group (issue #506)"; fi
done
# The instructions: a reader, the default limit, the credit contract and the
# difference from /sources/ and /status/feeds/; no external dependency.
grep -q 'feed reader' "$DIR" || rss444_fail "the directory must explain how to add a feed to a reader"
grep -q '50 most recent' "$DIR" || rss444_fail "the directory must state the default entry limit"
grep -q 'href="/sources/"' "$DIR" || rss444_fail "the directory must point at the original publisher feeds (/sources/)"
grep -q 'href="/status/feeds/"' "$DIR" || rss444_fail "the directory must point at the ingestion health page (/status/feeds/)"
if grep -qE '<script[^>]+src="https?://' "$DIR"; then rss444_fail "the directory must not load an external dependency"; fi
# The copy-URL action is progressive enhancement: the buttons exist on the
# directory (hidden without the script) and the script loads nowhere else.
grep -q 'data-rss-copy="/nfl/index.xml" hidden' "$DIR" || rss444_fail "directory rows must carry the copy-URL action"
if grep -q 'rss-copy' "$WEB_DIR/public/index.html"; then rss444_fail "the copy script must load only on the directory"; fi
# Coverage pages offer the shared link, including the division feeds next to
# the {league}-{division} anchors they target (issue #442), and the footer
# links the directory.
grep -q 'class="rss-feed-link" href="/index.xml"' "$WEB_DIR/public/index.html" || rss444_fail "the homepage must offer its feed"
grep -q 'class="rss-feed-link" href="/nfl/conferences/afc/divisions/afc-east/index.xml"' "$RSS_OUT/nfl/conferences/afc/index.html" || rss444_fail "the conference page must offer its division feeds"
grep -q 'href="/rss/"' "$WEB_DIR/public/index.html" || rss444_fail "the footer must link the subscription directory"
# Base path: the alternate tag stays absolute and the links carry the base.
RSS_SUB="$WORK_DIR/case-rss-subpath"
if ! hugo -s "$RSS_WS" --baseURL "https://example.org/hs/" --destination "$RSS_SUB" >> "$LOG_FILE" 2>&1; then
  rss444_fail "the rss snapshot must build under a base path"
fi
grep -q '<link rel="alternate" type="application/rss+xml" title="HuddleScope" href="https://example.org/hs/index.xml">' "$RSS_SUB/index.html" || rss444_fail "the alternate tag must be an absolute canonical URL under a base path"
grep -q 'class="rss-feed-link" href="/hs/index.xml"' "$RSS_SUB/rss/index.html" || rss444_fail "directory feed links must carry the base path"
if grep -q 'class="rss-feed-link" href="/index.xml"' "$RSS_SUB/rss/index.html"; then rss444_fail "a directory feed link ignores the base path"; fi
log "PASS: RSS-OUT-04 discovery (absolute alternates, no duplicates or directory tags), subscription directory (scope coverage, no dead links, instructions) and coverage-page links"

# Issue #511: one item per story, and the item link is the story identity
# in URL form. A story with a single public publisher links the
# representative (earliest) original article directly — even when that
# outlet has several articles; a story with two or more publishers links
# the HuddleScope story page with the full Coverage. The GUID never
# depends on the link, so an outlet joining or leaving a story changes the
# link but not the identity. The rss-links fixture carries the cases: two
# articles from one outlet, duplicate article URLs, a two-publisher story,
# a legacy single-source page, a story whose articles carry no public
# http(s) URL, and one story identity split over two pages.
rss511_fail() { log "FAIL: #511: $*"; exit 1; }
log "TEST: #511 one item per story and publisher-aware item links"
RSS511_WS="$WORK_DIR/case-rss-links"
fixture_workspace "$RSS511_WS" rss-links
rm -rf "$RSS511_WS/public" "$RSS511_WS/resources"
if ! hugo -s "$RSS511_WS" >> "$LOG_FILE" 2>&1; then
  rss511_fail "the rss-links snapshot must build"
fi
if ! python3 scripts/rss-validate.py check "$RSS511_WS/public" >> "$LOG_FILE" 2>&1; then
  rss511_fail "the rss-links feeds must parse and satisfy the RSS contract"
fi
rss511_items() { awk '/<item>/{i=1} /<\/item>/{i=0} i' "$1"; }
rss511_guids() { rss511_items "$1" | grep -o '<guid isPermaLink="false">[^<]*</guid>' | sed 's/<[^>]*>//g'; }
rss511_item_for() { # feed, story id -> the whole item block carrying that GUID
  awk -v id="$2" '
    /<item>/ { block = ""; inblock = 1 }
    inblock { block = block $0 "\n" }
    /<\/item>/ {
      inblock = 0
      if (index(block, "<guid isPermaLink=\"false\">" id "</guid>")) printf "%s", block
    }' "$1"
}
rss511_field() { # feed, story id, element -> that element's text in the item
  rss511_item_for "$1" "$2" | grep -o "<$3>[^<]*</$3>" | head -1 | sed 's/<[^>]*>//g'
}
rss511_expect_link() { # feed, story id, expected link
  local got
  got=$(rss511_field "$1" "$2" link)
  [[ "$got" == "$3" ]] || rss511_fail "$2 must link '$3', got '$got'"
}

# The global feed is the five eligible stories, newest first, once each:
# the duplicated identity is a single item and the story without a public
# article is not a feed item at all.
got=$(rss511_guids "$RSS511_WS/public/index.xml" | tr '\n' ' ')
[[ "$got" == "rss-links-shared rss-links-two-pubs rss-links-solo rss-links-dupe rss-links-legacy " ]] \
  || rss511_fail "the global feed must carry the five eligible stories newest first, got: $got"
if rss511_guids "$RSS511_WS/public/index.xml" | grep -q "rss-links-nopublic"; then
  rss511_fail "a story without a public article must not be a feed item"
fi
# The deduplicated identity carries the last projection entry.
[[ "$(rss511_field "$RSS511_WS/public/index.xml" rss-links-shared title)" == "Shared story (later page)" ]] \
  || rss511_fail "the shared identity must carry the last projection entry"

# Item links: a single-publisher story links its representative original
# article (the earliest of the outlet's articles) directly, a
# two-publisher story links the HuddleScope story page, and the legacy
# single-source page links its source URL.
rss511_expect_link "$RSS511_WS/public/index.xml" rss-links-solo "https://example.com/rss-links/solo-early"
rss511_expect_link "$RSS511_WS/public/index.xml" rss-links-dupe "https://example.com/rss-links/dupe"
rss511_expect_link "$RSS511_WS/public/index.xml" rss-links-two-pubs "https://huddlescope.github.io/stories/rss-links-two-pubs/"
rss511_expect_link "$RSS511_WS/public/index.xml" rss-links-legacy "https://legacy.example.com/rss-links-legacy"
rss511_expect_link "$RSS511_WS/public/index.xml" rss-links-shared "https://example.com/rss-links/shared-b"

# Scoped feeds inherit the same rules: the league feed carries the four
# eligible league stories, the team and division feeds the stories of
# their teams — the duplicated identity is one item in every feed that
# carries it, with the same publisher-aware link.
got=$(rss511_guids "$RSS511_WS/public/nfl/index.xml" | tr '\n' ' ')
[[ "$got" == "rss-links-shared rss-links-two-pubs rss-links-solo rss-links-dupe " ]] \
  || rss511_fail "the NFL feed must carry the four eligible league stories, got: $got"
got=$(rss511_guids "$RSS511_WS/public/nfl/teams/chiefs/index.xml" | tr '\n' ' ')
[[ "$got" == "rss-links-shared rss-links-solo rss-links-dupe " ]] \
  || rss511_fail "the Chiefs feed must carry its three stories, got: $got"
got=$(rss511_guids "$RSS511_WS/public/nfl/teams/buffalo-bills/index.xml" | tr '\n' ' ')
[[ "$got" == "rss-links-two-pubs " ]] \
  || rss511_fail "the Bills feed must carry its one story, got: $got"
got=$(rss511_guids "$RSS511_WS/public/nfl/conferences/afc/divisions/afc-west/index.xml" | tr '\n' ' ')
[[ "$got" == "rss-links-shared rss-links-solo rss-links-dupe " ]] \
  || rss511_fail "the AFC West feed must carry its three stories, got: $got"
got=$(rss511_guids "$RSS511_WS/public/nfl/conferences/afc/divisions/afc-east/index.xml" | tr '\n' ' ')
[[ "$got" == "rss-links-two-pubs " ]] \
  || rss511_fail "the AFC East feed must carry its one story, got: $got"
rss511_expect_link "$RSS511_WS/public/nfl/index.xml" rss-links-solo "https://example.com/rss-links/solo-early"
rss511_expect_link "$RSS511_WS/public/nfl/teams/chiefs/index.xml" rss-links-shared "https://example.com/rss-links/shared-b"

# One publisher becoming two: the GUID and the pubDate never change and the
# story stays one item — only the link switches to the story page.
rss511_two="$WORK_DIR/case-rss-links-two-pubs"
rm -rf "$rss511_two"; cp -R "$RSS511_WS" "$rss511_two"
rm -rf "$rss511_two/public" "$rss511_two/resources"
jq '.storyPages |= map(if .slug == "rss-links-solo" then
       .articles += [{"sourceId": "outlet-b", "sourceName": "Outlet B",
                      "url": "https://example.com/rss-links/solo-second",
                      "title": "Another outlet reports the signing",
                      "publishedAt": "2024-03-15T11:00:00Z"}]
     else . end) |
     .stories |= map(if .id == "rss-links-solo" then
       .publishers += [{"id": "outlet-b", "name": "Outlet B",
                        "url": "https://example.com/rss-links/solo-second"}]
     else . end)' "$RSS511_WS/data/homepage.json" > "$rss511_two/data/homepage.json"
if ! hugo -s "$rss511_two" >> "$LOG_FILE" 2>&1; then
  rss511_fail "the two-publisher transition must build"
fi
n=$(rss511_guids "$rss511_two/public/index.xml" | grep -c '^rss-links-solo$')
[[ "$n" == 1 ]] || rss511_fail "the story must stay one item when a publisher joins (found $n)"
[[ "$(rss511_field "$rss511_two/public/index.xml" rss-links-solo pubDate)" == "Fri, 15 Mar 2024 10:00:00 +0000" ]] \
  || rss511_fail "the pubDate must not change when a publisher joins"
rss511_expect_link "$rss511_two/public/index.xml" rss-links-solo "https://huddlescope.github.io/stories/rss-links-solo/"

# The item cap applies after the dedup: with a cap of two the duplicated
# identity's losing page never consumes a slot.
rss511_capped="$WORK_DIR/case-rss-links-capped"
rm -rf "$rss511_capped"; cp -R "$RSS511_WS" "$rss511_capped"
rm -rf "$rss511_capped/public" "$rss511_capped/resources"
sed -E 's/^( +)limit = 50$/\1limit = 2/' "$rss511_capped/hugo.toml" > "$rss511_capped/hugo.toml.new"
mv "$rss511_capped/hugo.toml.new" "$rss511_capped/hugo.toml"
if ! hugo -s "$rss511_capped" >> "$LOG_FILE" 2>&1; then
  rss511_fail "the capped rss-links build must build"
fi
got=$(rss511_guids "$rss511_capped/public/index.xml" | tr '\n' ' ')
[[ "$got" == "rss-links-shared rss-links-two-pubs " ]] \
  || rss511_fail "the cap must apply after the dedup, got: $got"
if ! python3 scripts/rss-validate.py check "$rss511_capped/public" >> "$LOG_FILE" 2>&1; then
  rss511_fail "the capped feed must satisfy the RSS contract"
fi
log "PASS: #511 one item per story, publisher-aware item links (direct article vs story page), GUID stable across publisher changes, dedup before the cap"

# Issue #445 (RSS-OUT-05): validate the published RSS with a real XML parser
# instead of grep. scripts/rss-validate.py checks the RSS 2.0 structure, the
# self URL, RFC 822 dates, the item cap, unique non-URL GUIDs, item links
# (issue #511: story pages that resolve to rendered pages, original articles
# for single-publisher stories), UTF-8 and — against the rendered HTML
# itself, joined on the stable GUID — that every feed matches its scope's
# eligible coverage set.
# The negative fixtures below prove the validator actually fails on broken
# output, and the variant snapshot covers malicious characters, duplicate
# titles, future-dated and ancient stories and an over-limit universe.
rss445_fail() { log "FAIL: RSS-OUT-05: $*"; exit 1; }
log "TEST: RSS-OUT-05 parsed-XML validation, coverage agreement, negative fixtures and publication report"
RSS_VALIDATE=(python3 scripts/rss-validate.py)
# check + membership against both fixture snapshots and the subpath build;
# membership compares feeds to the rendered HTML (canonical base only).
"${RSS_VALIDATE[@]}" check "$RSS_OUT" >> "$LOG_FILE" 2>&1 || rss445_fail "the rss snapshot feeds must parse and satisfy the RSS contract"
"${RSS_VALIDATE[@]}" membership "$RSS_OUT" >> "$LOG_FILE" 2>&1 || rss445_fail "the rss snapshot feeds must match the HTML coverage"
"${RSS_VALIDATE[@]}" check "$WEB_DIR/public" >> "$LOG_FILE" 2>&1 || rss445_fail "the main fixture feeds must parse and satisfy the RSS contract"
"${RSS_VALIDATE[@]}" membership "$WEB_DIR/public" >> "$LOG_FILE" 2>&1 || rss445_fail "the main fixture feeds must match the HTML coverage"
"${RSS_VALIDATE[@]}" check "$RSS_SUB" >> "$LOG_FILE" 2>&1 || rss445_fail "the subpath build feeds must parse and resolve their links"

# Negative fixtures: each corrupted feed must fail the parser checks (never
# grep), and the corruption must be the one reported.
rss445_neg_dir="$WORK_DIR/rss-negative"
rm -rf "$rss445_neg_dir"; cp -R "$RSS_OUT" "$rss445_neg_dir"
neg_feed="$rss445_neg_dir/nfl/index.xml"
cp "$neg_feed" "$rss445_neg_dir/original.xml"
rss445_expect_fail() { # description, feed, expected message fragment
  local desc="$1" feed="$2" needle="$3" out
  if "${RSS_VALIDATE[@]}" check "$rss445_neg_dir" >> "$LOG_FILE" 2>&1; then
    rss445_fail "the validator must reject: $desc"
  fi
  out=$(python3 scripts/rss-validate.py check "$rss445_neg_dir" 2>&1 || true)
  grep -q "$needle" <<< "$out" \
    || rss445_fail "the validator must report '$needle' for: $desc"
  cp "$rss445_neg_dir/original.xml" "$neg_feed"
}
rss445_mutate() { python3 - "$1" "$2" <<'PYEOF'
import re, sys
orig = open(sys.argv[1] + "/original.xml").read()
out = sys.argv[1] + "/nfl/index.xml"
m = sys.argv[2]
if m == "truncated":
    open(out, "w").write(orig[:400])
elif m == "bad-date":
    open(out, "w").write(re.sub(r"<lastBuildDate>[^<]*</lastBuildDate>", "<lastBuildDate>not a date</lastBuildDate>", orig, count=1))
elif m == "dup-guid":
    g = re.search(r"<guid[^>]*>([^<]+)</guid>", orig).group(1)
    open(out, "w").write(orig.replace("</guid>", f'</guid><guid isPermaLink="false">{g}</guid>', 1))
elif m == "url-guid":
    open(out, "w").write(re.sub(r"<guid[^>]*>[^<]*</guid>", '<guid isPermaLink="true">https://example.com/x</guid>', orig, count=1))
elif m == "relative-link":
    open(out, "w").write(re.sub(r"<link>https://[^<]*/stories/[^<]*</link>", "<link>/stories/x/</link>", orig, count=1))
elif m == "dead-link":
    open(out, "w").write(re.sub(r"<link>https://[^<]*/stories/[^<]*</link>", "<link>https://huddlescope.github.io/stories/does-not-exist/</link>", orig, count=1))
elif m == "non-utf8":
    open(out, "ab").write(b"\xff\xfe")
elif m == "no-title":
    open(out, "w").write(re.sub(r"<title>[^<]*</title>", "", orig, count=1))
else:
    sys.exit(1)
PYEOF
}
rss445_mutate "$rss445_neg_dir" truncated
rss445_expect_fail "malformed XML" "$neg_feed" "malformed XML"
rss445_mutate "$rss445_neg_dir" bad-date
rss445_expect_fail "a non-RFC 822 lastBuildDate" "$neg_feed" "not RFC 822"
rss445_mutate "$rss445_neg_dir" dup-guid
rss445_expect_fail "a duplicated GUID" "$neg_feed" "guid"
rss445_mutate "$rss445_neg_dir" url-guid
rss445_expect_fail "a URL GUID" "$neg_feed" "must not be a URL"
rss445_mutate "$rss445_neg_dir" relative-link
rss445_expect_fail "a relative item link" "$neg_feed" "item link is not an absolute URL"
rss445_mutate "$rss445_neg_dir" dead-link
rss445_expect_fail "an item link that resolves to no page" "$neg_feed" "does not resolve"
rss445_mutate "$rss445_neg_dir" non-utf8
rss445_expect_fail "non-UTF-8 bytes" "$neg_feed" "UTF-8"
rss445_mutate "$rss445_neg_dir" no-title
rss445_expect_fail "a missing channel title" "$neg_feed" "title"
# The configured item cap is enforced, not assumed.
if "${RSS_VALIDATE[@]}" check "$rss445_neg_dir" --limit 2 >> "$LOG_FILE" 2>&1; then
  rss445_fail "the validator must enforce the item cap"
fi
out=$(python3 scripts/rss-validate.py check "$rss445_neg_dir" --limit 2 2>&1 || true)
grep -q "exceed the limit" <<< "$out" \
  || rss445_fail "the validator must report the item cap violation"

# Variant snapshot: an over-limit universe plus the awkward stories. Six
# hand-written edge cases and 51 cap stories keep every scope feed under the
# limit except the global ones, so the capped-feed path (coverage subset +
# withheld items last) and the exact-match path are both exercised.
RSS_VAR="$WORK_DIR/case-rss-variant"
rm -rf "$RSS_VAR"; cp -R "$RSS_WS" "$RSS_VAR"; rm -rf "$RSS_VAR/public" "$RSS_VAR/resources"
rss445_story() { # slug title leagues first last teams people tags
  jq --arg id "$1" --arg t "$2" --argjson leagues "$3" --arg first "$4" --arg last "$5" \
     --argjson teams "$6" --argjson people "$7" --argjson tags "$8" '
    .storyPages += [{storyId: $id, slug: $id, title: $t, description: $t,
                    canonical: ("/stories/" + $id + "/"), evidence: "confirmed",
                    leagues: $leagues, teams: $teams, people: $people, tags: $tags,
                    firstPublishedAt: $first, lastPublishedAt: $last, firstSeenAt: $first,
                    articles: [{sourceId: "example", sourceName: "Example",
                                url: ("https://example.com/" + $id), title: $t, publishedAt: $first}]}]
  ' "$RSS_VAR/data/homepage.json" > "$RSS_VAR/data/tmp.json" && mv "$RSS_VAR/data/tmp.json" "$RSS_VAR/data/homepage.json"
}
rss445_story rss-case-evil-chars 'Evil <b>tags</b> & \"quotes\" ]]> tail caf\u00e9' '["nfl"]' "2024-03-15T06:00:00Z" "2024-03-15T06:30:00Z" '["chiefs"]' '["kane-wommack"]' '["contracts"]'
rss445_story rss-case-dupe-alpha 'Identical duplicate title' '["nfl"]' "2024-03-15T05:00:00Z" "2024-03-15T05:00:00Z" '["chiefs"]' '[]' '[]'
rss445_story rss-case-dupe-beta 'Identical duplicate title' '["nfl"]' "2024-03-15T04:00:00Z" "2024-03-15T04:30:00Z" '["buffalo-bills"]' '[]' '[]'
rss445_story rss-case-future-dated 'Future dated story' '["nfl"]' "2035-01-01T00:00:00Z" "2035-01-01T00:00:00Z" '["chiefs"]' '[]' '[]'
rss445_story rss-case-old-timer 'Ancient but valid coverage' '["cfl"]' "2015-01-01T00:00:00Z" "2015-01-02T00:00:00Z" '["bc-lions"]' '[]' '[]'
rss445_story rss-case-multi-league 'Cross league story' '["nfl","cfl"]' "2024-03-15T03:00:00Z" "2024-03-15T03:30:00Z" '["chiefs","bc-lions"]' '[]' '[]'
for i in $(seq 1 51); do
  n=$(printf "%02d" "$i")
  stamp=$(printf "2024-03-%02dT%02d:00:00Z" "$(( 10 + (62 - i) / 24 ))" "$(( (62 - i) % 24 ))")
  rss445_story "rss-case-cap-$n" "Cap story $n" '["nfl"]' "$stamp" "$stamp" '["chiefs"]' '[]' '[]'
done
hugo -s "$RSS_VAR" >> "$LOG_FILE" 2>&1 || rss445_fail "the rss variant snapshot must build"
RSS_VAR_OUT="$RSS_VAR/public"
"${RSS_VALIDATE[@]}" check "$RSS_VAR_OUT" >> "$LOG_FILE" 2>&1 || rss445_fail "the variant feeds must parse (escaped entities, UTF-8, GUID identity)"
"${RSS_VALIDATE[@]}" membership "$RSS_VAR_OUT" >> "$LOG_FILE" 2>&1 || rss445_fail "the variant feeds must match the HTML coverage (cap truncation, withheld future stamps)"
# The cap is exact: the global feeds carry exactly 50 items and drop the
# oldest stories of the over-limit universe.
[[ "$(rss442_count "$RSS_VAR_OUT/index.xml" rss-case-cap-51)" == "0" ]] \
  || rss445_fail "the global feed must cap at 50 items and drop the oldest story"
[[ "$(grep -c "<item>" "$RSS_VAR_OUT/index.xml")" == "50" ]] \
  || rss445_fail "the global feed must carry exactly the configured limit"
# Identity is title-independent: both same-titled stories publish once each,
# and the evil-character story parses with its entities escaped.
[[ "$(rss442_count "$RSS_VAR_OUT/index.xml" rss-case-dupe-alpha)" == "1" \
  && "$(rss442_count "$RSS_VAR_OUT/index.xml" rss-case-dupe-beta)" == "1" ]] \
  || rss445_fail "same-titled stories must keep distinct GUIDs"
grep -q "&lt;b&gt;" "$RSS_VAR_OUT/index.xml" || rss445_fail "the malicious-character title must be XML-escaped"
# A future-dated story is withheld from the feed ordering, never fabricated:
# if it appears it must carry no pubDate. An ancient story stays visible.
python3 - "$RSS_VAR_OUT" <<'PYEOF' || rss445_fail "the future-dated story must never carry a fabricated pubDate"
import sys, xml.etree.ElementTree as ET
ch = ET.parse(sys.argv[1] + "/index.xml").getroot().find("channel")
for item in ch.findall("item"):
    if item.findtext("guid") == "rss-case-future-dated":
        pub = item.find("pubDate")
        sys.exit(1 if pub is not None and (pub.text or "").strip() else 0)
sys.exit(0)
PYEOF
rss442_has "$RSS_VAR_OUT/cfl/index.xml" rss-case-old-timer cfl
# Consecutive builds publish byte-identical feeds (stable GUIDs, deterministic
# ordering): rebuilding the same inputs must not churn the public output.
RSS_VAR2="$WORK_DIR/case-rss-variant-rebuild"
hugo -s "$RSS_VAR" -d "$RSS_VAR2" >> "$LOG_FILE" 2>&1 || rss445_fail "the rss variant snapshot must rebuild"
diff -r "$RSS_VAR_OUT" "$RSS_VAR2" >> "$LOG_FILE" 2>&1 \
  || rss445_fail "consecutive builds must publish byte-identical feeds"

# Publication performance baseline (documented in docs/rss-publication.md):
# the fixture budgets catch accidental feed explosions; the real-site
# baseline is re-measured with `scripts/rss-validate.py report public/`.
RSS_REPORT=$("${RSS_VALIDATE[@]}" report "$RSS_OUT")
[[ "$(jq -r '.max_bytes' <<< "$RSS_REPORT")" -le "${RSS445_MAX_BYTES:-65536}" ]] \
  || rss445_fail "a single fixture feed exceeds the publication budget (RSS445_MAX_BYTES)"
[[ "$(jq -r '.total_bytes' <<< "$RSS_REPORT")" -le "${RSS445_TOTAL_BYTES:-1048576}" ]] \
  || rss445_fail "the fixture feeds exceed the total publication budget (RSS445_TOTAL_BYTES)"
log "PASS: RSS-OUT-05 parsed-XML validation (structure, self URL, dates, cap, GUIDs, links, UTF-8), feed/HTML coverage agreement, negative fixtures, deterministic publication and the performance report"

# Issue #481: RSS generation must not repeat whole-universe work per feed.
# The tiny fixtures above hide O(feeds × stories) template work (RSS-OUT-01
# took the production build from under 2 to over 30 minutes), so this
# builds a scaled snapshot — RSS481_STORIES stories spread over team and
# league feeds and RSS481_PEOPLE person pages (HTML only: no person or topic
# feeds since issue #506) — and checks the work done, not just the output:
#   - rss/item.html (each story's identity, dates and sort key) runs exactly
#     once per eligible story per build: it is only called while building
#     the shared, partialCached rss/index.html, so any per-feed rebuild or
#     cache eviction of that index multiplies the count;
#   - the build stays within RSS481_MAX_SECONDS (default 30s: about 3s
#     locally, while the RSS-OUT-01 templates take over 30s at this size);
#   - the scaled feeds still parse and match their HTML coverage.
rss481_fail() { log "FAIL: #481 RSS build scale: $*"; exit 1; }
log "TEST: #481 RSS generation scales with stories and feeds (no per-feed universe scans)"
RSS_SCALE="$WORK_DIR/case-rss-scale"
rm -rf "$RSS_SCALE"; cp -R "$RSS_WS" "$RSS_SCALE"; rm -rf "$RSS_SCALE/public" "$RSS_SCALE/resources"
RSS481_STORIES="${RSS481_STORIES:-1500}"
RSS481_PEOPLE="${RSS481_PEOPLE:-300}"
python3 - "$RSS_SCALE" "$RSS481_STORIES" "$RSS481_PEOPLE" <<'PYEOF' || rss481_fail "cannot generate the scaled snapshot"
import json, sys
ws, n, people = sys.argv[1], int(sys.argv[2]), int(sys.argv[3])
hp_path = ws + "/data/homepage.json"
hp = json.load(open(hp_path))
hp["people"] = hp.get("people", []) + [
    {"slug": f"scale-person-{p:04d}", "name": f"Scale Person {p:04d}"} for p in range(people)]
json.dump(hp, open(hp_path, "w"))
teams = ["chiefs", "buffalo-bills", "bc-lions"]
for i in range(n):
    slug = f"rss-scale-{i:05d}"
    league = '"cfl"' if teams[i % 3] == "bc-lions" else '"nfl"'
    stamp = f"2024-02-{1 + i % 28:02d}T{i % 24:02d}:{i % 60:02d}:00Z"
    with open(f"{ws}/content/stories/{slug}.md", "w") as f:
        f.write(f'''+++
title = "Scale story {i:05d}"
description = "Scale story {i:05d}"
source = "multi"
storyID = "{slug}"
slug = "{slug}"
leagues = [{league}]
firstPublished = "{stamp}"
lastPublished = "{stamp}"
firstSeen = "{stamp}"
evidence = "confirmed"
teams = ["{teams[i % 3]}"]
people = ["scale-person-{i % people:04d}", "scale-person-{(i * 7 + 3) % people:04d}"]
tags = ["contracts"]

[[articles]]
  source = "Example"
  sourceURL = "https://example.com/{slug}"
  title = "Scale story {i:05d}"
  published = "{stamp}"
+++
''')
PYEOF
rss481_start=$(date +%s)
hugo -s "$RSS_SCALE" --templateMetrics > "$WORK_DIR/rss-scale-metrics.txt" 2>&1 \
  || { cat "$WORK_DIR/rss-scale-metrics.txt" >> "$LOG_FILE"; rss481_fail "the scaled snapshot must build"; }
rss481_secs=$(( $(date +%s) - rss481_start ))
cat "$WORK_DIR/rss-scale-metrics.txt" >> "$LOG_FILE"
# Issue #456: the stories section also carries content-adapter pages (the
# snapshot's storyPages projection), which have no Markdown file, so the
# eligible universe is the Markdown stories plus the adapter pages.
rss481_md=$(grep -l '^slug = ' "$RSS_SCALE/content/stories/"*.md | wc -l | tr -d ' ')
rss481_adapter=$(jq '[.storyPages[].slug] | unique | length' "$RSS_SCALE/data/homepage.json")
rss481_eligible=$((rss481_md + rss481_adapter))
rss481_items=$(awk '$NF == "_partials/rss/item.html" { print $(NF-1) }' "$WORK_DIR/rss-scale-metrics.txt")
rss481_feeds=$(find "$RSS_SCALE/public" -name index.xml | wc -l | tr -d ' ')
log "#481 scale build: ${rss481_eligible} stories, ${rss481_feeds} feeds, ${rss481_secs}s, rss/item.html executions: ${rss481_items:-none}"
for feed in index.xml nfl/index.xml nfl/teams/chiefs/index.xml cfl/teams/bc-lions/index.xml; do
  [[ -f "$RSS_SCALE/public/$feed" ]] || rss481_fail "the scaled build must publish $feed"
done
if find "$RSS_SCALE/public/people" "$RSS_SCALE/public/tags" -name index.xml | grep -q .; then
  rss481_fail "the scaled build must publish no person or topic feed (issue #506)"
fi
[[ "$rss481_items" == "$rss481_eligible" ]] \
  || rss481_fail "rss/item.html ran ${rss481_items:-0} times for $rss481_eligible stories: the shared RSS index is rebuilt per feed or evicted"
[[ "$rss481_secs" -le "${RSS481_MAX_SECONDS:-30}" ]] \
  || rss481_fail "the scaled build took ${rss481_secs}s (budget RSS481_MAX_SECONDS=${RSS481_MAX_SECONDS:-30})"
"${RSS_VALIDATE[@]}" check "$RSS_SCALE/public" >> "$LOG_FILE" 2>&1 || rss481_fail "the scaled feeds must parse and satisfy the RSS contract"
"${RSS_VALIDATE[@]}" membership "$RSS_SCALE/public" >> "$LOG_FILE" 2>&1 || rss481_fail "the scaled feeds must match the HTML coverage"
log "PASS: #481 RSS generation scales (one item record per story, ${rss481_feeds} feeds in ${rss481_secs}s, scaled feeds valid and in HTML parity)"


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

# HS-015: Verify the homepage opens on the top-story rotator (issue #562,
# selection updated by #593): the TOP STORY label leads the page. The
# navigation controls only render on multi-slide rotators; this single-
# league sample has one slide, and the HS-RD-15 block asserts the controls
# on the four-slide visual fixture.
if ! grep -q 'data-featured-rotator' "$WEB_DIR/public/index.html" || ! grep -q '>Top story</span>' "$WEB_DIR/public/index.html"; then
  log "FAIL: top-story rotator not found in homepage"
  exit 1
fi

# HS-015: Verify homepage contains ranked/latest sections. Issue #562: the
# top-story rotator holds the league leads, and the ranked feed renders the
# stories beyond its slides (the HS-RD-05 and HS-RD-15 blocks assert the
# exclusions explicitly).
if ! grep -q 'Top ranked stories' "$WEB_DIR/public/index.html" && ! grep -q 'data-featured-rotator' "$WEB_DIR/public/index.html"; then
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

# Issue #343 (EVID-04): reported and corroborated stories carry their own
# quiet note (the shared evidence-badge partial), never the rumor badge.
for level in $(jq -r '[
  (.stories | sort_by(-.score) | .[0:10][]),
  (.stories | sort_by(-.lastPublishedAt) | .[1:5][])
] | map(.evidenceLevelCSS // empty) | unique[]' "$WEB_DIR/data/homepage.json"); do
  case "$level" in
    reported|corroborated)
      if ! grep -q "story-evidence-$level" "$WEB_DIR/public/index.html"; then
        log "FAIL: $level evidence note not rendered on the homepage"
        exit 1
      fi
      ;;
  esac
done
if grep -rqE '&lt;(span|p) data-evidence|story-evidence-[a-z]+&#34;' "$WEB_DIR/public" --include=index.html; then
  log "FAIL: an evidence badge is rendered as escaped text instead of markup"
  exit 1
fi
log "PASS: reported/corroborated evidence notes rendered"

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
FEATURED_SCORE=$(grep -o 'class="story-score" data-score="[0-9.]*"' "$WEB_DIR/public/index.html" | head -1 | sed 's/.*data-score="//; s/"$//')
MAX_SCORE=$(grep -o 'class="story-score" data-score="[0-9.]*"' "$WEB_DIR/public/index.html" | sed 's/.*data-score="//; s/"$//' | sort -n | tail -1)
if [ -z "$FEATURED_SCORE" ]; then
  log "FAIL: story cards must carry their relevance score (data-score)"
  exit 1
fi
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
if ! grep -q 'data-home-cards="24"' "$WEB_DIR/public/index.html"; then
  log "FAIL: homepage must declare its configured card capacity (featured + ranked)"
  exit 1
fi
if ! grep -q 'href="/stories/">More stories' "$WEB_DIR/public/index.html"; then
  log "FAIL: homepage must link to the story archive"
  exit 1
fi
NEWS06_OUT="$TEST_FIXTURES_DIR/news06-public"
# latestmin=0 turns off the latest reservation (issue #132) so the by-team
# section, not latest, gets the unseen stories of this small sample. Issue
# #562: the default featured count is 4, which on this 3-story sample would
# leave the small sections nothing to pick, so featured=1 keeps the NEWS-06
# contract under test (featured excluded, by-team picks the next team).
if ! HUGO_PARAMS_HOMEPAGE_FEATURED=1 HUGO_PARAMS_HOMEPAGE_RANKED=0 HUGO_PARAMS_HOMEPAGE_LATESTMIN=0 HUGO_PARAMS_ARCHIVE_PAGESIZE=1 hugo -s "$WEB_DIR" --destination "$NEWS06_OUT" >> "$LOG_FILE" 2>&1; then
  log "FAIL: hugo build with homepage config overrides failed"
  exit 1
fi
NEWS06_INDEX="$NEWS06_OUT/index.html"
if ! grep -q 'data-home-cards="1"' "$NEWS06_INDEX" || [[ "$(grep -c '<article class="story-card' "$NEWS06_INDEX")" != "1" ]]; then
  log "FAIL: homepage limits must change through config only (ranked=0 → 1 card)"
  exit 1
fi
# Fixture: with featured=1 ranked=0 the featured story is the chiefs story,
# so the by-team section picks the next most recent team story (49ers) and
# latest gets the rest.
if ! grep -q 'class="team-headline-team" href="/nfl/teams/49ers/"' "$NEWS06_INDEX" || grep -q 'class="team-headline-team" href="/nfl/teams/chiefs/"' "$NEWS06_INDEX"; then
  log "FAIL: by-team section must show the latest unseen story per team"
  exit 1
fi
# No story URL may appear in two homepage sections. The Trending now panel
# is excluded from this union on purpose (issue #563): it may repeat a feed
# headline by design; its own no-repeat rules are asserted in the HS-RD-06
# block (never the rotator's stories, never the Latest panel while
# alternatives exist, no repeats within the list).
section_urls() {
  sed -n "/$1/,/$2/p" "$NEWS06_INDEX" | grep -o 'href="https://[^"]*"' | sort -u
}
DUP_URLS=$({
  section_urls 'data-featured-rotator' 'id="teams-heading"'
  section_urls 'id="teams-heading"' 'id="trending-heading"'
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

# Issue #132 / UI-03: latest updates are deduplicated against featured,
# ranked and by-team stories. With default limits (4 featured, 20 ranked,
# 8 teams, 15 latest, latestmin 5):
#   large   (40 stories): >= 5 latest items, no URL repeated across sections;
#   partial (24 stories): every story is in featured or ranked, so latest
#                         falls back to the newest non-featured stories;
#   small   (the 3-story sample): every story is a rotator slide, so there
#                         is nothing left for latest (issue #562: the lead
#                         never repeats beside the top of the page);
#   empty:  no latest list at all (checked with the PUB-05 empty case).
log "TEST: UI-03 latest updates deduplication"
latest_items() {
  sed -n '/id="latest-heading"/,/class="sidebar-about"/p' "$1" | grep -c 'class="latest-item"' || true
}
latest_dup_urls() {
  {
    sed -n '/data-featured-rotator/,/id="teams-heading"/p' "$1" | grep -o 'href="https://[^"]*"' | sort -u
    sed -n '/id="teams-heading"/,/id="trending-heading"/p' "$1" | grep -o 'href="https://[^"]*"' | sort -u
    sed -n '/id="latest-heading"/,/class="sidebar-about"/p' "$1" | grep -o 'href="https://[^"]*"' | sort -u
  } | sort | uniq -d
}
latest_case() {
  local n="$1" ws="$WORK_DIR/case-latest-$1"
  site_workspace_prepare "$SRC_WEB_DIR" "$ws" > /dev/null
  cp "$FIXTURES_DIR/feeds.json" "$ws/data/feeds.json"
  cp "$FIXTURES_DIR/sources.json" "$ws/data/sources.json"
  jq --argjson n "$n" -f "$FIXTURES_DIR/cases/latest.jq" "$FIXTURES_DIR/homepage.json" > "$ws/data/homepage.json"
  if ! hugo -s "$ws" >> "$LOG_FILE" 2>&1; then
    log "FAIL: hugo build of the $n-story latest fixture failed"
    exit 1
  fi
  echo "$ws/public/index.html"
}
LARGE_INDEX="$(latest_case 40)"
if [[ "$(latest_items "$LARGE_INDEX")" -lt 5 ]]; then
  log "FAIL: large snapshot must show at least five latest items (got $(latest_items "$LARGE_INDEX"))"
  exit 1
fi
if [[ -n "$(latest_dup_urls "$LARGE_INDEX")" ]] || grep -q 'data-latest-fallback' "$LARGE_INDEX"; then
  log "FAIL: large snapshot latest updates must not repeat featured, ranked or team stories"
  exit 1
fi
# Issue #563: with 40 stories there are always non-Latest alternatives, so
# Trending now must fill all five slots without repeating a Latest headline.
RD06_LARGE_TREND=$(sed -n '/id="trending-heading"/,/id="latest-heading"/p' "$LARGE_INDEX" | grep -c 'class="trending-item"' || true)
if [[ "$RD06_LARGE_TREND" != "5" ]]; then
  log "FAIL: large snapshot must fill five Trending now slots (got $RD06_LARGE_TREND)"
  exit 1
fi
RD06_LARGE_DUP=$({
  sed -n '/id="trending-heading"/,/id="latest-heading"/p' "$LARGE_INDEX" | grep -o 'href="https://[^"]*"' | sort -u
  sed -n '/id="latest-heading"/,/class="sidebar-about"/p' "$LARGE_INDEX" | grep -o 'href="https://[^"]*"' | sort -u
} | uniq -d)
if [[ -n "$RD06_LARGE_DUP" ]]; then
  log "FAIL: Trending now must not repeat Latest headlines while alternatives exist: $RD06_LARGE_DUP"
  exit 1
fi
PARTIAL_INDEX="$(latest_case 24)"
# Issue #562: featured + ranked cover all 24 stories, so latest falls back
# to the newest non-featured stories (the fallback may repeat the ranked
# feed — that is its documented small-feed behaviour — but never the
# rotator's stories, and the lead never repeats beside the top of the page).
if [[ "$(latest_items "$PARTIAL_INDEX")" != "5" ]] || ! grep -q 'data-latest-fallback' "$PARTIAL_INDEX" || sed -n '/id="latest-heading"/,/class="sidebar-about"/p' "$PARTIAL_INDEX" | grep -q '>Demo latest headline 1</a>'; then
  log "FAIL: partial snapshot latest must fall back to the newest non-featured stories, never repeating the lead"
  exit 1
fi
SMALL_INDEX="$WEB_DIR/public/index.html"
# Issue #593: a single-league sample puts exactly one story on the
# rotator; the rest return to the ranked feed, so Latest uses its
# documented small-feed fallback (it may repeat the ranked feed) and
# never repeats the lead beside the top of the page.
SMALL_LEAD=$(jq -r '(.stories | sort_by(-.score) | .[0].title)' "$WEB_DIR/data/homepage.json")
if [[ "$(latest_items "$SMALL_INDEX")" -gt 5 ]] || ! grep -q 'data-latest-fallback' "$SMALL_INDEX" || sed -n '/id="latest-heading"/,/class="sidebar-about"/p' "$SMALL_INDEX" | grep -q ">$SMALL_LEAD</a>"; then
  log "FAIL: small snapshot latest must use the documented fallback and never repeat the lead"
  exit 1
fi
log "PASS: UI-03 latest updates deduplication (large, partial, small)"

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

# Issue #146 (BRAND-03): branded site shell on every rendered page (alias
# redirect stubs excluded): one <head>, the logo linking home, the primary
# navigation, the footer, and a page title as the only H1.
shell_pages=0
while IFS= read -r htmlfile; do
  grep -q 'http-equiv="refresh"' "$htmlfile" && continue
  shell_pages=$((shell_pages+1))
  if [[ "$(grep -o '<head>' "$htmlfile" | wc -l | tr -d ' ')" != "1" ]]; then
    log "FAIL: $htmlfile must have exactly one <head> (no nested head partial)"
    exit 1
  fi
  if ! grep -q '<a class="site-brand" href="/" aria-label="HuddleScope home">' "$htmlfile" \
    || ! grep -q '<img src="/branding/huddlescope-logo-horizontal-reversed.svg" alt="HuddleScope"' "$htmlfile"; then
    log "FAIL: $htmlfile must show the HuddleScope logo linking home"
    exit 1
  fi
  if ! grep -q '<nav class="site-nav" aria-label="Primary navigation">' "$htmlfile" \
    || ! grep -q '<footer class="site-footer">' "$htmlfile" \
    || ! grep -q 'not affiliated with' "$htmlfile"; then
    log "FAIL: $htmlfile must render the primary navigation and the independence footer"
    exit 1
  fi
  if ! grep -q 'rel="icon" href="/favicon.svg"' "$htmlfile"; then
    log "FAIL: $htmlfile must link the HuddleScope favicon"
    exit 1
  fi
  if [[ "$(grep -o '<h1\b' "$htmlfile" | wc -l | tr -d ' ')" -gt 1 ]]; then
    log "FAIL: $htmlfile has more than one H1 (the brand link must not be a heading)"
    exit 1
  fi
done < <(find "$WEB_DIR/public" -name '*.html')
if [[ "$shell_pages" -eq 0 ]]; then
  log "FAIL: no rendered pages found for the site shell checks"
  exit 1
fi

# Active navigation: the current page gets aria-current="page", the section
# of a detail page gets aria-current="true", and Home never matches inner
# pages. Issue #559 (HS-RD-02): Status moved out of the masthead into the
# footer, which marks it the same way.
SHELL_STORY="$(grep -l 'class="content-title"' "$WEB_DIR"/public/stories/*/index.html | head -1)"
# Issue #313: with league sections, Home reads "All football" and a page
# inside a league section marks that league's entry.
if ! grep -q '<a href="/" aria-current="page">All football</a>' "$WEB_DIR/public/index.html" \
  || ! grep -q '<a href="/status/feeds/" aria-current="page">Feed status</a>' "$WEB_DIR/public/status/feeds/index.html" \
  || ! grep -q '<a href="/stories/" aria-current="true">Stories</a>' "$SHELL_STORY" \
  || ! grep -q '<a href="/nfl/" aria-current="page">NFL</a>' "$WEB_DIR/public/nfl/index.html" \
  || ! grep -q '<a href="/nfl/" aria-current="true">NFL</a>' "$WEB_DIR/public/nfl/teams/chiefs/index.html" \
  || grep -q '<a href="/" aria-current' "$SHELL_STORY"; then
  log "FAIL: primary navigation must mark the current page and section with aria-current"
  exit 1
fi

# Page titles: inner pages are "<page> · HuddleScope"; the build marker
# (BRAND-00) is emitted only when HUGO_PARAMS_BUILD is set.
if ! grep -q '<title>[^<]* · HuddleScope</title>' "$SHELL_STORY"; then
  log "FAIL: story pages must carry their own title in <title>"
  exit 1
fi
if grep -q 'name="huddlescope-build"' "$WEB_DIR/public/index.html"; then
  log "FAIL: the build marker must not be emitted without HUGO_PARAMS_BUILD"
  exit 1
fi
SHELL_BUILD_OUT="$WORK_DIR/shell-build-marker"
if ! HUGO_PARAMS_BUILD=0123abcd hugo -s "$WEB_DIR" --destination "$SHELL_BUILD_OUT" >> "$LOG_FILE" 2>&1 \
  || ! grep -q '<meta name="huddlescope-build" content="0123abcd">' "$SHELL_BUILD_OUT/index.html"; then
  log "FAIL: HUGO_PARAMS_BUILD must render the huddlescope-build meta tag"
  exit 1
fi
log "PASS: BRAND-03 site shell (single head, logo home link, nav aria-current, footer, favicon, titles, build marker) on $shell_pages pages"

# Issue #559 (HS-RD-02): the masthead keeps Home, the enabled leagues and
# Teams; Stories, Topics, Sources and RSS live in the Explore
# disclosure (hidden button and plain inline list without JavaScript);
# Search is a real link to the archive that carries the search form; About
# and Feed status are footer-only. All server-rendered.
rd02_fail() { log "FAIL: HS-RD-02: $*"; exit 1; }
log "TEST: HS-RD-02 masthead (primary nav, Explore menu, Search control, footer-only About/Status)"
HOME_HTML="$WEB_DIR/public/index.html"
grep -q '<ul class="nav-list nav-primary">' "$HOME_HTML" || rd02_fail "the primary links must be their own list"
grep -q '<a href="/teams/">Teams</a>' "$HOME_HTML" || rd02_fail "Teams must be a primary link"
grep -q '<button class="nav-explore-toggle" type="button" data-explore-toggle hidden aria-haspopup="true" aria-expanded="false" aria-controls="explore-menu">Explore</button>' "$HOME_HTML" || rd02_fail "the Explore toggle must render hidden until its script runs"
for entry in '<a href="/stories/">Stories</a>' '<a href="/tags/">Topics</a>' '<a href="/sources/">Sources</a>' '<a href="/rss/">RSS</a>'; do
  grep -q "$entry" "$HOME_HTML" || rd02_fail "the Explore menu must offer $entry"
done
if grep -q '<a href="/archive/">' "$HOME_HTML"; then
  rd02_fail "the navigation must not link the retired monthly date archive (issue #637)"
fi
grep -q '<a class="nav-action" href="/stories/" data-search-open aria-label="Search teams and stories">Search</a>' "$HOME_HTML" || rd02_fail "the masthead must carry the Search control"
if tr -d '\n' < "$HOME_HTML" | grep -o '<nav class="site-nav".*</nav>' | sed 's#</nav>.*##' | grep -q '/about/\|/status/feeds/'; then
  rd02_fail "About and Feed status must not be masthead links (the footer carries them)"
fi
grep -q '<a href="/about/" aria-current="page">About HuddleScope</a>' "$WEB_DIR/public/about/index.html" || rd02_fail "the footer must mark About current on /about/"
grep -q '<a href="/status/feeds/" aria-current="page">Feed status</a>' "$WEB_DIR/public/status/feeds/index.html" || rd02_fail "the footer must mark Feed status current on /status/feeds/"
if grep -q 'js/explore' "$HOME_HTML" && ! grep -qE '<script src="[^"]*explore[^"]*" integrity="sha[0-9]+-[^"]+" defer>' "$HOME_HTML"; then
  rd02_fail "the Explore script must load fingerprinted with an integrity hash"
fi
log "PASS: HS-RD-02 masthead (primary nav, Explore menu, Search control, footer-only About/Status)"

# HS-023e / issue #149 (BRAND-06): internal link scan on every rendered page.
# Each internal href (absolute or relative to its page) must resolve to a
# built file; a fragment must name an id on the target page. Empty hrefs
# are broken links too.
# check_internal_links ROOT fails the test when a rendered page under ROOT
# links to a missing page or anchor (sets $link_checks).
check_internal_links() {
  local root="$1" htmlfile page_dir href fragment target
  link_checks=0
  while IFS= read -r htmlfile; do
    page_dir="$(dirname "$htmlfile")"
    while IFS= read -r href; do
      link_checks=$((link_checks+1))
      if [[ -z "$href" ]]; then
        log "FAIL: empty href in ${htmlfile#"$root/"}"
        exit 1
      fi
      case "$href" in
        http://*|https://*|mailto:*|tel:*|//*) continue ;;
      esac
      fragment=""
      if [[ "$href" == *"#"* ]]; then
        fragment="${href#*#}"
        href="${href%%#*}"
      fi
      case "$href" in
        "") target="$htmlfile" ;;
        /*) target="$root/${href#/}" ;;
        *) target="$page_dir/$href" ;;
      esac
      [[ -d "$target" ]] && target="${target%/}/index.html"
      if [[ ! -f "$target" ]]; then
        log "FAIL: broken internal link $href in ${htmlfile#"$root/"} (target $target missing)"
        exit 1
      fi
      if [[ -n "$fragment" ]] && ! grep -q "id=\"$fragment\"" "$target"; then
        log "FAIL: link to missing anchor #$fragment in ${htmlfile#"$root/"}"
        exit 1
      fi
    done < <(grep -oE '<a [^>]*href="[^"]*"' "$htmlfile" | sed -E 's/.*href="([^"]*)"/\1/')
  done < <(find "$root" -name '*.html')
}
check_internal_links "$WEB_DIR/public"
log "PASS: No broken internal links or anchors on any page ($link_checks links checked)"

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

# HS-023g: Homepage stories match the storyPages projection (WARN if missing,
# don't fail). Since issue #456 the pages are rendered from homepage.json
# itself; the check confirms every storyPath-resolved slug has a projection
# entry (production may emit fresh IDs without a page).
json_ids=$(jq -r '.stories[] | (.storyPath // "" | ltrimstr("/stories/") | rtrimstr("/")) as $slug | if $slug != "" then $slug else .id end' "$WEB_DIR/public/../data/homepage.json")
missing=0
for id in $json_ids; do
  if ! jq -e --arg id "$id" '[.storyPages[]? | select(.slug == $id)] | length > 0' "$WEB_DIR/public/../data/homepage.json" > /dev/null; then
    log "WARN: homepage story '$id' has no storyPages entry (production may emit fresh IDs)"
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

# =============================================================================
# Issue #251 / PUB-05: edge-case fixtures, each in its own workspace
# =============================================================================
log "TEST: PUB-05 edge-case fixtures (empty, single story, malformed, cards)"

# Empty snapshot: the site still builds, shows the freshness note and no
# story cards or story pages.
EMPTY_WS="$WORK_DIR/case-empty"
fixture_workspace "$EMPTY_WS" empty
if ! hugo -s "$EMPTY_WS" >> "$LOG_FILE" 2>&1; then
  log "FAIL: an empty snapshot must still build"
  exit 1
fi
if [[ "$(grep -c '<article class="story-card' "$EMPTY_WS/public/index.html" || true)" != "0" ]]; then
  log "FAIL: an empty snapshot must render no story cards"
  exit 1
fi
if ! grep -q 'Data as of' "$EMPTY_WS/public/index.html"; then
  log "FAIL: an empty snapshot must still render the freshness note"
  exit 1
fi
if [[ "$(site_story_pages "$EMPTY_WS/public")" != "0" ]]; then
  log "FAIL: an empty snapshot must render no story pages"
  exit 1
fi
if grep -q 'class="latest-item"' "$EMPTY_WS/public/index.html"; then
  log "FAIL: an empty snapshot must render no latest updates"
  exit 1
fi
log "PASS: empty snapshot builds with no story cards or pages"

# Single story: exactly one card and one story page.
SINGLE_WS="$WORK_DIR/case-single-story"
fixture_workspace "$SINGLE_WS" single-story
if ! hugo -s "$SINGLE_WS" >> "$LOG_FILE" 2>&1; then
  log "FAIL: a single-story snapshot must build"
  exit 1
fi
if [[ "$(grep -c '<article class="story-card' "$SINGLE_WS/public/index.html")" != "1" ]]; then
  log "FAIL: a single-story snapshot must render exactly one story card"
  exit 1
fi
if [[ "$(site_story_pages "$SINGLE_WS/public")" != "1" ]]; then
  log "FAIL: a single-story snapshot must render exactly one story page"
  exit 1
fi
log "PASS: single-story snapshot renders one card and one story page"

# Multi-story (the full sample, built above): one page per storyPages entry.
if [[ "$(site_story_pages "$WEB_DIR/public")" != "$(jq '.storyPages | length' "$WEB_DIR/data/homepage.json")" ]]; then
  log "FAIL: multi-story sample must render one page per fixture story page"
  exit 1
fi
log "PASS: multi-story sample renders one page per story"

# Malformed homepage.json: Hugo must reject the data, not render a site.
MALFORMED_WS="$WORK_DIR/case-malformed"
fixture_workspace "$MALFORMED_WS" malformed
if hugo -s "$MALFORMED_WS" >> "$LOG_FILE" 2>&1; then
  log "FAIL: a malformed homepage.json must fail the build"
  exit 1
fi
log "PASS: malformed homepage.json fails the build"

# Issue #148 (BRAND-05): readable, editorial card metadata. The cards case
# covers multiple publishers, a very long headline/URL/publisher name, a
# summary equal to the headline, an empty summary, no publishers and an
# unverified claim from an unnamed publisher.
CARDS_WS="$WORK_DIR/case-cards"
fixture_workspace "$CARDS_WS" cards
if ! hugo -s "$CARDS_WS" >> "$LOG_FILE" 2>&1; then
  log "FAIL: the card edge-case snapshot must build"
  exit 1
fi
CARDS="$CARDS_WS/public/index.html"
card_fail() { log "FAIL: cards: $*"; exit 1; }
[[ "$(grep -c '<article class="story-card' "$CARDS")" == "6" ]] || card_fail "every story must render one card"
grep -q '<p class="story-publishers-count">Covered by 6 sources</p>' "$CARDS" || card_fail "multi-publisher card must say 'Covered by 6 sources'"
[[ "$(sed -n '/Covered by 6 sources/,/<\/ul>/p' "$CARDS" | grep -c 'class="story-coverage-item"')" == "4" ]] || card_fail "multi-publisher card must show four compact publisher tags"
grep -q '+2 more' "$CARDS" || card_fail "extra publishers must collapse into '+2 more'"
grep -q '>Las Vegas Raiders</a>' "$CARDS" || card_fail "publisher label must be the exported name"
if grep -qE '>[^<]*official-[a-z]+' "$CARDS"; then card_fail "a raw official-* feed slug is visible"; fi
# Issue #560 (HS-RD-03): the visible text is a build-time relative age
# against the snapshot's generatedAt; the exact instant stays machine-
# readable in datetime and the absolute time in the title.
grep -q '<time class="story-date" datetime="2026-11-18T23:00:00Z" title="Published Nov 18, 2026 · 23:00 UTC">9 h ago</time>' "$CARDS" || card_fail "dates must read a relative age with an exact datetime and absolute title"
if grep -qE '>[^<]*[0-9]{4}-[0-9]{2}-[0-9]{2}[T ][0-9]{2}:[0-9]{2}' "$CARDS"; then card_fail "a raw timestamp is shown as text"; fi
grep -q 'data-score="91.46" title="HuddleScope relevance score, 0–100">Relevance 91</span>' "$CARDS" || card_fail "score must be a rounded, quiet 'Relevance N' hint"
if grep -qE 'class="story-score"[^>]*>[^<]*[0-9]\.[0-9]' "$CARDS"; then card_fail "score must not show decimals"; fi
if grep -qiE 'story-evidence-unknown|>unknown<' "$CARDS"; then card_fail "unknown evidence must not render a badge"; fi
grep -q 'class="story-card story-card-unverified"' "$CARDS" || card_fail "unverified card must be marked cautionary"
grep -q 'story-evidence-unverified">Unverified' "$CARDS" || card_fail "unverified badge missing"
grep -q 'Rumor/speculation' "$CARDS" || card_fail "unverified disclaimer missing"
grep -q '>Original source</a>' "$CARDS" || card_fail "a publisher without a name must read 'Original source'"
# Count inside the card column only: the small-feed latest fallback (issue
# #132) lists the same headline again in the sidebar newswire. The feed
# column carries the stable data-feed-container hook (issue #558). The
# bookmark toggles (issue #567) carry the headline as a data-story-title
# attribute; the count is about visible text, so strip the attributes.
[[ "$(sed -n '/data-feed-container/,/class="home-sidebar"/p' "$CARDS" | sed 's/data-story-title="[^"]*"//g' | grep -c 'Chiefs activate veteran tackle from injured reserve')" == "1" ]] || card_fail "a summary equal to the headline must not be repeated"
# Issue #562: the rotator slides carry featured-summary excerpts, the
# ranked cards story-summary ones; between the two, every story with a
# distinct, non-empty summary renders exactly one.
[[ "$(grep -cE 'class="(story|featured)-summary"' "$CARDS")" == "4" ]] || card_fail "empty summaries must render no summary paragraph"
sed -n '/Cowboys open the 21-day practice window/,/<\/article>/p' "$CARDS" > "$WORK_DIR/card-no-publishers.html"
if grep -q '<a href=""' "$CARDS" || grep -q 'class="story-source"' "$WORK_DIR/card-no-publishers.html"; then
  card_fail "a story without publishers must render no empty link or source block"
fi
grep -q 'Supercalifragilisticexpialidociousquarterback' "$CARDS" || card_fail "long headline missing"
# Issue #29: ranking trend badges. Each worded badge says how far the story
# moved and against how many earlier updates; an unknown trend value or a
# story without a trend renders nothing.
grep -q 'class="story-trend story-trend-rising" data-trend="rising" title="Up 4 places in the ranking, compared with 5 earlier updates"><span aria-hidden="true">▲</span> Rising</span>' "$CARDS" || card_fail "rising trend badge missing"
grep -q 'title="Down 1 place in the ranking, compared with 3 earlier updates"><span aria-hidden="true">▼</span> Falling</span>' "$CARDS" || card_fail "falling trend badge missing"
grep -q 'title="Holding its place in the ranking, compared with 6 earlier updates"><span aria-hidden="true">▬</span> Stable</span>' "$CARDS" || card_fail "stable trend badge missing"
[[ "$(grep -c 'class="story-trend ' "$CARDS")" == "3" ]] || card_fail "only stories with a known trend get a badge"
if grep -qi 'soaring' "$CARDS"; then card_fail "an unknown trend value must render nothing"; fi
log "PASS: BRAND-05 readable cards (publisher labels, coverage tags, dates, quiet score, trends, evidence, empty and long fields)"

# Issue #323 (BRAND-11): optional article photography. The main sample has no
# images: no figure, no image element and no media marker on any page (no
# placeholders, logos or empty frames). The images workspace adds a local
# image (prepared variants) to a ranked story, a remote image to another, and
# an image without a delivery mode (never shown, older snapshots) to the
# top-scored story, which must stay featured, text only, without an eager
# image.
for page in "$WEB_DIR/public/index.html" "$WEB_DIR/public/stories/index.html" "$WEB_DIR/public/stories/preseason-week-1-overview/index.html"; do
  if grep -qE 'data-story-media|data-has-media|<img [^>]*(story|media)' "$page"; then
    log "FAIL: images: a page without story images renders a media element ($page)"
    exit 1
  fi
done
IMG_WS="$WORK_DIR/case-images"
fixture_workspace "$IMG_WS"
IMG_V1='{"path":"media/0123456789abcdef0123456789abcdef.jpg","width":320,"height":180,"bytes":9000,"mimeType":"image/jpeg"}'
IMG_V2='{"path":"media/fedcba9876543210fedcba9876543210.jpg","width":640,"height":360,"bytes":21000,"mimeType":"image/jpeg"}'
jq --argjson v1 "$IMG_V1" --argjson v2 "$IMG_V2" '
  def img($d): {url: "https://images.espn.test/photo/\(.id).jpg", attribution: "Photo: ESPN", sourceId: "espn-nfl", sourceName: "ESPN",
    articleUrl: .publishers[0].url, provenance: "media_content"} + $d;
  .stories |= map(
    if .id == "top-free-agents-2024" then .image = img({})
    elif .id == "preseason-week-1-overview" then .image = img({delivery: "local", credit: "Jane Doe", transformations: ["resize"], variants: [$v1, $v2]})
    elif .id == "pro-bowl-2025-format" then .image = img({delivery: "remote", width: 1200, height: 675})
    else . end)
  | . as $after
  | .storyPages |= map(. as $p
      | (($after.stories | map(select(.id == $p.slug)) | .[0].image)) as $img
      | if $img then .image = $img else . end)' "$FIXTURES_DIR/homepage.json" > "$IMG_WS/data/homepage.json"
if ! hugo -s "$IMG_WS" >> "$LOG_FILE" 2>&1; then
  log "FAIL: the images snapshot must build"
  exit 1
fi
IMG_HOME="$IMG_WS/public/index.html"
img_fail() { log "FAIL: images: $*"; exit 1; }
tr '\n' ' ' < "$IMG_HOME" | sed 's/<article /\n<article /g; s/<\/article>/<\/article>\n/g' > "$WORK_DIR/image-cards.html"
# The lead slide (issue #562: the rotator's first slide is the featured
# story); since issue #593 the single-league sample keeps one slide, so
# the image-bearing stories sit on ranked-feed cards.
FEATURED_CARD="$(grep '^<article class="story-card featured-split' "$WORK_DIR/image-cards.html" | head -1)"
LOCAL_CARD="$(grep '^<article ' "$WORK_DIR/image-cards.html" | grep 'NFL preseason Week 1 outlook' || true)"
REMOTE_CARD="$(grep '^<article ' "$WORK_DIR/image-cards.html" | grep 'Pro Bowl Game 2025 format' || true)"
echo "$FEATURED_CARD" | grep -q 'Top free agents 2024' || img_fail "image availability must not change the featured (top-scored) story"
if echo "$FEATURED_CARD" | grep -qE 'data-has-media|<figure|<img'; then img_fail "an image without delivery must never be shown"; fi
if grep -q 'images.espn.test/photo/top-free-agents' "$IMG_HOME"; then img_fail "an undeliverable image URL leaked into the page"; fi
echo "$LOCAL_CARD" | grep -q 'data-has-media' || img_fail "a card with a local image must be marked data-has-media"
echo "$LOCAL_CARD" | grep -q 'src="/media/0123456789abcdef0123456789abcdef.jpg" srcset="/media/0123456789abcdef0123456789abcdef.jpg 320w, /media/fedcba9876543210fedcba9876543210.jpg 640w" sizes="(min-width: 40rem) 8rem, 6rem"' || img_fail "a feed card must use its variants with the thumbnail srcset and sizes"
echo "$LOCAL_CARD" | grep -q 'width="320" height="180"' || img_fail "the thumbnail image must declare its size"
if echo "$LOCAL_CARD" | grep -q 'images.espn.test'; then img_fail "a local image must never show the publisher URL"; fi
echo "$LOCAL_CARD" | grep -q 'alt="" decoding="async" loading="lazy"' || img_fail "a card thumbnail must be lazy with empty alt (no invented description)"
echo "$LOCAL_CARD" | grep -q '<a href="https://www.espn.com/nfl/story/_/id/40000002" rel="noopener nofollow">Photo: ESPN' || img_fail "the credit must link to the image's article"
echo "$LOCAL_CARD" | grep -q '<span>Jane Doe</span>' || img_fail "the photographer credit must be shown"
echo "$REMOTE_CARD" | grep -q 'src="https://images.espn.test/photo/pro-bowl-2025-format.jpg" width="1200" height="675"' || img_fail "a remote image must embed the publisher URL with its size"
if echo "$REMOTE_CARD" | grep -q 'srcset'; then img_fail "a remote image has no prepared variants"; fi
if grep -q 'loading="eager"' "$IMG_HOME"; then img_fail "only the lead image may load eagerly (the lead has none here)"; fi
if sed -n '/class="home-sidebar"/,$p' "$IMG_HOME" | grep -q 'data-story-media'; then img_fail "latest updates stay text only"; fi
[[ "$(grep -c '<article class="story-card' "$IMG_HOME")" == "3" ]] || img_fail "every story must still render one card"
grep -q '<script src="/js/media\.[^"]*\.js" integrity="sha256-' "$IMG_HOME" || img_fail "the image fallback script must be fingerprinted with integrity"
IMG_STORY="$IMG_WS/public/stories/preseason-week-1-overview/index.html"
grep -q 'class="story-media story-media-detail"' "$IMG_STORY" || img_fail "the story page must show its image"
# The story page lead is the delivered image's first variant at least 640 px
# wide (partials/story-media.html): the page and the card now share the one
# image object from homepage.json (issue #456), so the lead is the 640 px
# variant of the same two-variant image the thumbnail starts from.
tr '\n' ' ' < "$IMG_STORY" | grep -q 'width="640" height="360" *alt="" decoding="async" loading="eager"' || img_fail "the story page image is its lead image (eager)"
grep -q 'src="/media/0123456789abcdef0123456789abcdef.jpg"' "$IMG_WS/public/stories/index.html" || img_fail "archive cards must show the thumbnail"
# Featured story with an eligible image: the split slide, the only eager image.
jq '
  .stories |= map(if .id == "top-free-agents-2024" then .image.delivery = "remote" else . end)
  | .storyPages |= map(if .slug == "top-free-agents-2024" then .image.delivery = "remote" else . end)
' "$IMG_WS/data/homepage.json" > "$IMG_WS/data/homepage.tmp" && mv "$IMG_WS/data/homepage.tmp" "$IMG_WS/data/homepage.json"
rm -rf "$IMG_WS/public"
hugo -s "$IMG_WS" >> "$LOG_FILE" 2>&1 || img_fail "the featured-image snapshot must build"
grep -q 'class="story-media story-media-split"' "$IMG_HOME" || img_fail "a featured image must render as the split slide image"
[[ "$(grep -c 'loading="eager"' "$IMG_HOME")" == "1" ]] || img_fail "exactly the lead image loads eagerly"
log "PASS: BRAND-11 optional photography (no-image pages, local/remote/undeliverable images, ranking unchanged, credits, loading)"

# Issue #324 (BRAND-12): regression fixtures for the image rollout.
#  - all-image: every story has a deliverable image; one card per story, the
#    order is unchanged and only the lead (featured) image is eager;
#  - invalid/revoked: images a template must never show (plain http, a
#    javascript: URL, local delivery without variants, an unknown delivery
#    value, delivery none after a revoked permission) render as text-only
#    cards with no media marker, no empty frame and no leaked URL.
# card_order PAGE: the homepage cards' headline links, in page order (the
# rotator slides carry featured-title headlines, the feed story-title ones).
card_order() { tr '\n' ' ' < "$1" | grep -oE 'class="(story-title|featured-title)[^"]*">[[:space:]]*<a href="[^"]*"' | sed 's/.*href="//; s/"$//' || true; }
ORDER_TEXT="$(card_order "$WEB_DIR/public/index.html")"
[[ -n "$ORDER_TEXT" ]] || img_fail "cannot read the homepage card order"
ALL_WS="$WORK_DIR/case-all-images"
fixture_workspace "$ALL_WS"
jq '.stories |= map(.image = {url: "https://images.espn.test/photo/\(.id).jpg", width: 1200, height: 675, attribution: "Photo: ESPN",
    sourceId: "espn-nfl", sourceName: "ESPN", articleUrl: .publishers[0].url, provenance: "media_content", delivery: "remote"})' \
  "$FIXTURES_DIR/homepage.json" > "$ALL_WS/data/homepage.json"
hugo -s "$ALL_WS" >> "$LOG_FILE" 2>&1 || img_fail "the all-image snapshot must build"
ALL_HOME="$ALL_WS/public/index.html"
CARDS_N="$(grep -c '<article class="story-card' "$ALL_HOME")"
[[ "$CARDS_N" == "$(grep -c '<article class="story-card[^>]* data-has-media' "$ALL_HOME")" ]] || img_fail "all-image: every card must carry its image"
[[ "$(grep -c 'loading="eager"' "$ALL_HOME")" == "1" ]] || img_fail "all-image: only the lead image may load eagerly"
[[ "$(card_order "$ALL_HOME")" == "$ORDER_TEXT" ]] || img_fail "all-image: images must not change the story order"
BAD_WS="$WORK_DIR/case-invalid-images"
fixture_workspace "$BAD_WS"
jq '
  def img($d): {url: "https://images.espn.test/photo/\(.id).jpg", attribution: "Photo: ESPN", sourceId: "espn-nfl", sourceName: "ESPN",
    articleUrl: .publishers[0].url, provenance: "media_content"} + $d;
  .stories |= map(
    if .id == "top-free-agents-2024" then .image = img({delivery: "remote", url: "http://images.espn.test/insecure.jpg"})
    elif .id == "preseason-week-1-overview" then .image = img({delivery: "local", variants: []})
    elif .id == "pro-bowl-2025-format" then .image = img({delivery: "proxy"})
    else .image = img({delivery: "none"}) end)
  | .stories[0].image.url = "javascript:alert(1)"' "$FIXTURES_DIR/homepage.json" > "$BAD_WS/data/homepage.json"
hugo -s "$BAD_WS" >> "$LOG_FILE" 2>&1 || img_fail "invalid images must never break the build"
BAD_HOME="$BAD_WS/public/index.html"
if grep -qE 'data-story-media|data-has-media|<figure|images\.espn\.test|javascript:alert' "$BAD_HOME"; then
  img_fail "an invalid, revoked or legacy image must render nothing"
fi
[[ "$(grep -c '<article class="story-card' "$BAD_HOME")" == "$CARDS_N" ]] || img_fail "invalid images must not drop any story"
[[ "$(card_order "$BAD_HOME")" == "$ORDER_TEXT" ]] || img_fail "invalid images must not change the story order"
log "PASS: BRAND-12 image regressions (all-image, invalid/revoked/legacy images render as text, order unchanged)"

# Issue #345 (HOME-LINK-01): a story with two or more distinct publishers
# links to its story page from every homepage section; a single publisher
# (even with several entries) links straight to the article. The links case
# (web/fixtures/cases/links) covers 0/1/2/5 publishers, duplicate and
# unsafe publisher entries, group IDs that differ from the page slug, a
# missing story page (falls back to the article) and a legacy snapshot
# without storyPath. Built at the root and under a base path; every
# internal story link must resolve to a rendered page.
link_fail() { log "FAIL: HOME-LINK-01: $*"; exit 1; }
# story_links PAGE: "title<TAB>href" of every homepage headline link.
headline_href() { # PAGE TITLE -> the href of the headline link with that text
  tr '\n' ' ' < "$1" | grep -oE "<a [^>]*href=\"[^\"]*\"[^>]*>$2</a>" | head -1 | sed 's/.*href="//; s/".*//'
}
# check_story_links PAGE PUBLIC BASE: every href="BASEstories/<slug>/" on
# PAGE has a rendered PUBLIC/stories/<slug>/index.html.
check_story_links() {
  local page="$1" pub="$2" base="$3" href slug
  while IFS= read -r href; do
    slug="${href#"${base}stories/"}"; slug="${slug%/}"
    [[ -z "$slug" || "$slug" == page/* ]] && continue
    [[ -f "$pub/stories/$slug/index.html" ]] || link_fail "$href on $(basename "$(dirname "$page")")/index.html has no rendered page"
  done < <(grep -oE "href=\"${base}stories/[^\"]*\"" "$page" | sed 's/^href="//; s/"$//' | sort -u)
}
LINKS_WS="$WORK_DIR/case-links"
fixture_workspace "$LINKS_WS" links
if ! hugo -s "$LINKS_WS" > "$WORK_DIR/links-build.log" 2>&1; then
  cat "$WORK_DIR/links-build.log" >> "$LOG_FILE"
  link_fail "the links snapshot must build"
fi
cat "$WORK_DIR/links-build.log" >> "$LOG_FILE"
LINKS="$LINKS_WS/public/index.html"
links_expect() { # TITLE WANT-HREF [SECTION-HTML]
  local got
  got="$(headline_href "${3:-$LINKS}" "$1")"
  [[ "$got" == "$2" ]] || link_fail "'$1' must link to $2 (got '${got:-no link}')"
}
# Featured + ranked cards (default limits put every story in them).
links_expect 'Five outlets track the free agent market' '/stories/top-free-agents-2024/'
links_expect 'Two outlets report the Pro Bowl format change' '/stories/pro-bowl-2025-format/'
links_expect 'One outlet files two preseason entries' 'https://espn.example.com/nfl/preseason-1'
links_expect 'A single outlet breaks a coaching hire' 'https://cbs.example.com/nfl/coaching-hire'
links_expect 'Two outlets cover a story whose page is missing' 'https://nfl.example.com/news/missing-page'
links_expect 'A legacy snapshot story without a storyPath' '/stories/2023-draft-mock/'
links_expect 'Two entries but only one safe publisher link' 'https://pft.example.com/unsafe-sibling'
tr '\n' ' ' < "$LINKS" | grep -qE '<h3 class="story-title">[[:space:]]*A story whose publishers have no link[[:space:]]*</h3>' || link_fail "a story without a valid publisher URL must render an unlinked headline"
grep -q 'story 58c2e7f1a3b9d046: 2 publishers but no story page' "$WORK_DIR/links-build.log" || link_fail "a missing story page must be reported by the build"
# Internal links carry no external rel; publisher chips stay external.
if grep -qE 'href="/stories/[^"]*" rel=' "$LINKS"; then link_fail "an internal story link carries external link attributes"; fi
grep -q '<li class="story-coverage-item"><a href="https://espn.example.com/nfl/fa-tracker" rel="noopener nofollow">ESPN</a></li>' "$LINKS" || link_fail "publisher chips must keep opening the original article"
# Coverage affordance: "+N more" with more than four publishers, else the
# count; both open the story page. Single-publisher duplicates count once.
grep -q '<a href="/stories/top-free-agents-2024/">+1 more<span class="visually-hidden">: see all 5 sources</span></a>' "$LINKS" || link_fail "'+1 more' must open the canonical story page"
grep -q '<p class="story-publishers-count">Covered by 5 sources</p>' "$LINKS" || link_fail "with '+N more' the count stays plain text (one coverage link per card)"
grep -q '<p class="story-publishers-count"><a href="/stories/pro-bowl-2025-format/">Covered by 2 sources<span class="visually-hidden">: see all coverage</span></a></p>' "$LINKS" || link_fail "the coverage count must open the story page"
grep -q '<p class="story-publishers-count">Covered by 2 sources</p>' "$LINKS" || link_fail "without a story page the coverage count must not be a link"
tr '\n' ' ' < "$LINKS" | sed 's/<article /\n<article /g; s/<\/article>/<\/article>\n/g' > "$WORK_DIR/links-cards.html"
DUP_CARD="$(grep '^<article ' "$WORK_DIR/links-cards.html" | grep 'One outlet files two preseason entries' || true)"
[[ -n "$DUP_CARD" ]] || link_fail "the duplicate-publisher card is missing"
if echo "$DUP_CARD" | grep -qE 'Covered by|class="story-coverage"'; then
  link_fail "duplicate entries of one publisher must not count as two sources"
fi
echo "$DUP_CARD" | grep -q '<p class="story-source-single">From <a href="https://espn.example.com/nfl/preseason-1" rel="noopener nofollow">ESPN</a></p>' || link_fail "a single publisher with duplicate entries must read 'From ESPN'"
# No nested anchors, no empty links, no full-card click handlers.
if tr '\n' ' ' < "$LINKS" | grep -qE '<a [^>]*>([^<]|<(span|img)[^>]*>|</span>)*<a '; then link_fail "nested anchors"; fi
if grep -q '<a href=""' "$LINKS" || grep -qE '<article[^>]* onclick=' "$LINKS"; then link_fail "an empty link or a card click handler was rendered"; fi
check_story_links "$LINKS" "$LINKS_WS/public" "/"
# By team and Latest updates: featured=1 (issue #562: the rotator takes the
# top of the ranking) and ranked=0 leave the lead story alone on top; the
# by-team section picks the next stories. latestmin=0 lets the team section
# pick first.
LINKS_SEC="$WORK_DIR/case-links-sections"
if ! HUGO_PARAMS_HOMEPAGE_FEATURED=1 HUGO_PARAMS_HOMEPAGE_RANKED=0 HUGO_PARAMS_HOMEPAGE_LATESTMIN=0 hugo -s "$LINKS_WS" --destination "$LINKS_SEC" >> "$LOG_FILE" 2>&1; then
  link_fail "the links snapshot must build with section overrides"
fi
TEAMS_HTML="$WORK_DIR/links-teams.html"; LATEST_HTML="$WORK_DIR/links-latest.html"
sed -n '/id="teams-heading"/,/id="latest-heading"/p' "$LINKS_SEC/index.html" > "$TEAMS_HTML"
sed -n '/id="latest-heading"/,/class="sidebar-about"/p' "$LINKS_SEC/index.html" > "$LATEST_HTML"
grep -q '<a class="team-headline-title" href="/stories/pro-bowl-2025-format/">Two outlets report the Pro Bowl format change</a>' "$TEAMS_HTML" || link_fail "a multi-publisher By team headline must open the story page"
grep -q '<a class="team-headline-title" href="https://espn.example.com/nfl/preseason-1" rel="noopener nofollow">One outlet files two preseason entries</a>' "$TEAMS_HTML" || link_fail "a single-publisher By team headline must open the article"
grep -q 'class="team-headline-team" href="/teams/49ers/"' "$TEAMS_HTML" || link_fail "team navigation must stay separate"
links_expect 'A legacy snapshot story without a storyPath' '/stories/2023-draft-mock/' "$LATEST_HTML"
links_expect 'A single outlet breaks a coaching hire' 'https://cbs.example.com/nfl/coaching-hire' "$LATEST_HTML"
links_expect 'Two outlets cover a story whose page is missing' 'https://nfl.example.com/news/missing-page' "$LATEST_HTML"
check_story_links "$LINKS_SEC/index.html" "$LINKS_SEC" "/"
# Base path: RelPermalink carries it, and the links still resolve.
LINKS_SUB="$WORK_DIR/case-links-subpath"
if ! hugo -s "$LINKS_WS" --baseURL "https://example.org/hs/" --destination "$LINKS_SUB" >> "$LOG_FILE" 2>&1; then
  link_fail "the links snapshot must build under a base path"
fi
links_expect 'Five outlets track the free agent market' '/hs/stories/top-free-agents-2024/' "$LINKS_SUB/index.html"
links_expect 'A legacy snapshot story without a storyPath' '/hs/stories/2023-draft-mock/' "$LINKS_SUB/index.html"
if grep -qE 'href="/stories/[a-z0-9-]+/"' "$LINKS_SUB/index.html"; then link_fail "a story link ignores the base path"; fi
check_story_links "$LINKS_SUB/index.html" "$LINKS_SUB" "/hs/"
# The full sample and the single-story case: canonical slug == old ID, and
# the four-publisher story now opens its page.
links_expect 'Top free agents 2024: Complete player movement tracker' '/stories/top-free-agents-2024/' "$WEB_DIR/public/index.html"
check_story_links "$WEB_DIR/public/index.html" "$WEB_DIR/public" "/"
# Photos follow the headline (images case above): the featured
# multi-publisher hero opens the story page, a single-publisher thumbnail
# the article; both stay out of the tab order and the accessibility tree.
grep -q '<a class="story-media-link" href="/stories/top-free-agents-2024/" tabindex="-1" aria-hidden="true" aria-label="Top free agents 2024: Complete player movement tracker"><img' "$IMG_HOME" || link_fail "a multi-publisher photo must link to the story page"
grep -q '<a class="story-media-link" href="https://www.wbns.com/sports/pro-bowl-format-changes" tabindex="-1" aria-hidden="true" aria-label="Pro Bowl Game 2025 format changes" rel="noopener nofollow"><img' "$IMG_HOME" || link_fail "a single-publisher photo must link to the article"
log "PASS: HOME-LINK-01 multi-publisher stories open their story page (cards, by team, latest, coverage links, fallbacks, base path)"

# Issue #510 (UX): the original article link directly below the story
# headline. The source-link case (web/fixtures/cases/source-link) ships a
# single-publisher story with two articles from it and a three-publisher
# story. The link must sit between the H1 and the meta line, open the
# representative (earliest) article — never a publisher directory — and a
# multi-publisher story must also offer a "View all N sources" anchor to
# the Coverage list, which keeps every article link, including several
# articles from one publisher.
s510_fail() { log "FAIL: issue #510: $*"; exit 1; }
# pos510 FILE PATTERN: byte offset of the first match, empty when absent.
pos510() { grep -bo -- "$2" "$1" | head -1 | cut -d: -f1; }
S510_WS="$WORK_DIR/case-source-link"
fixture_workspace "$S510_WS" source-link
if ! hugo -s "$S510_WS" > "$WORK_DIR/source-link-build.log" 2>&1; then
  cat "$WORK_DIR/source-link-build.log" >> "$LOG_FILE"
  s510_fail "the source-link snapshot must build"
fi

# Single publisher with two articles: one Source link to the earliest
# article, no "View all" anchor, both articles stay in Coverage.
S510_SINGLE="$S510_WS/public/stories/miami-dolphins-week-13/index.html"
[[ -f "$S510_SINGLE" ]] || s510_fail "the single-publisher story page is missing"
S510_H1="$(pos510 "$S510_SINGLE" 'id="story-heading"')"
S510_SRC="$(pos510 "$S510_SINGLE" 'class="story-source-link"')"
S510_META="$(pos510 "$S510_SINGLE" 'class="story-detail-meta"')"
[[ -n "$S510_H1" && -n "$S510_SRC" && -n "$S510_META" ]] || s510_fail "single-publisher page needs the H1, the source link and the meta line"
(( S510_H1 < S510_SRC && S510_SRC < S510_META )) || s510_fail "the source link must sit between the H1 and the meta line"
grep -q 'class="story-source-link" href="https://www.phinsider.example.com/dolphins-week-13-five-things"' "$S510_SINGLE" || s510_fail "the source link must open the earliest article"
grep -q 'Source · The Phinsider' "$S510_SINGLE" || s510_fail "the source link must name the publisher"
if grep -q 'class="story-source-all"' "$S510_SINGLE"; then s510_fail "a single publisher must not show the View all anchor"; fi
S510_COV="$(grep -c 'class="coverage-headline"' "$S510_SINGLE")"
[[ "$S510_COV" == 2 ]] || s510_fail "Coverage must keep both articles from the publisher (found $S510_COV)"

# Three publishers: the representative (earliest) article plus the
# "View all 3 sources" anchor to the Coverage heading.
S510_MULTI="$S510_WS/public/stories/three-outlets-trade-window/index.html"
[[ -f "$S510_MULTI" ]] || s510_fail "the multi-publisher story page is missing"
S510_H1="$(pos510 "$S510_MULTI" 'id="story-heading"')"
S510_SRC="$(pos510 "$S510_MULTI" 'class="story-source-link"')"
S510_META="$(pos510 "$S510_MULTI" 'class="story-detail-meta"')"
[[ -n "$S510_H1" && -n "$S510_SRC" && -n "$S510_META" ]] || s510_fail "multi-publisher page needs the H1, the source link and the meta line"
(( S510_H1 < S510_SRC && S510_SRC < S510_META )) || s510_fail "the source link must sit between the H1 and the meta line"
grep -q 'class="story-source-link" href="https://www.theathletic.example.com/trade-window"' "$S510_MULTI" || s510_fail "the source link must open the representative (earliest) article"
grep -q 'class="story-source-all" href="#coverage-heading">View all 3 sources</a>' "$S510_MULTI" || s510_fail "the multi-publisher page needs the View all 3 sources anchor"
S510_COV="$(grep -c 'class="coverage-headline"' "$S510_MULTI")"
[[ "$S510_COV" == 3 ]] || s510_fail "Coverage must keep all three article links (found $S510_COV)"

# The full sample: the legacy single-source page and the four-publisher
# page render the link below the headline too.
S510_LEGACY="$WEB_DIR/public/stories/pro-bowl-2025-format/index.html"
grep -q 'class="story-source-link" href="https://www.wbns.com/sports/pro-bowl-format-changes"' "$S510_LEGACY" || s510_fail "the legacy single-source page must link its article"
S510_FOUR="$WEB_DIR/public/stories/top-free-agents-2024/index.html"
grep -q 'class="story-source-link" href="https://www.espn.com/nfl/story/_/id/40000001"' "$S510_FOUR" || s510_fail "the four-publisher page must link its earliest article"
grep -q 'class="story-source-all" href="#coverage-heading">View all 4 sources</a>' "$S510_FOUR" || s510_fail "the four-publisher page needs the View all 4 sources anchor"

# The destination is always the article, never the publisher directory: no
# source link may point at a bare host root.
for S510_PAGE in "$S510_SINGLE" "$S510_MULTI" "$S510_LEGACY" "$S510_FOUR"; do
  if grep -o 'class="story-source-link" href="[^"]*"' "$S510_PAGE" | grep -qE 'href="https://[^/"]+/"?"'; then
    s510_fail "the source link points at a publisher directory, not an article ($S510_PAGE)"
  fi
done

# Issue #569 (HS-RD-12): coverage is grouped by publisher. A publisher
# with more than one article is listed once, with its real article links
# inside it in chronological order; every other publisher keeps the flat
# one-link markup. Nothing here is simulated: each link is a real article
# URL from the snapshot.
log "TEST: issue #569 coverage grouped by publisher (grouped, flat, order)"
s569_fail() { log "FAIL: coverage grouping (#569): $*"; exit 1; }
S569_SINGLE="$S510_WS/public/stories/miami-dolphins-week-13/index.html"
S569_MULTI="$S510_WS/public/stories/three-outlets-trade-window/index.html"
[[ -f "$S569_SINGLE" && -f "$S569_MULTI" ]] || s569_fail "the source-link story pages are missing"
# One publisher, two articles: one grouped item, one publisher label, two
# article links in chronological order.
grep -q '<li class="coverage-item coverage-item-grouped">' "$S569_SINGLE" || s569_fail "the two-article publisher must render one grouped coverage item"
[[ "$(grep -c 'class="coverage-publisher"' "$S569_SINGLE")" == "1" ]] || s569_fail "the publisher must be named exactly once"
[[ "$(grep -c 'class="coverage-article"' "$S569_SINGLE")" == "2" ]] || s569_fail "both articles must stay inside the grouped item"
grep -q '<ul class="coverage-articles">' "$S569_SINGLE" || s569_fail "the grouped item must carry an article list"
S569_ORDER="$(grep -o 'class="coverage-headline" href="[^"]*"' "$S569_SINGLE" | grep -o 'https://[^"]*' | tr '\n' ' ')"
[[ "$S569_ORDER" == "https://www.phinsider.example.com/dolphins-week-13-five-things https://www.phinsider.example.com/dolphins-week-13-five-things-update " ]] || s569_fail "grouped articles must stay chronological (got: $S569_ORDER)"
# Distinct publishers: every item stays flat and ungrouped, in reporting
# order, with one link each.
if grep -q 'coverage-item-grouped\|coverage-articles' "$S510_MULTI"; then
  s569_fail "single-article publishers must keep the flat markup"
fi
[[ "$(grep -c '<li class="coverage-item">' "$S510_MULTI")" == "3" ]] || s569_fail "each publisher must render its own coverage item"
S569_PUBS="$(grep -o '<span class="coverage-publisher">[^<]*</span>' "$S510_MULTI" | sed 's/<[^>]*>//g' | tr '\n' ' ')"
[[ "$S569_PUBS" == "The Athletic ESPN NFL.com " ]] || s569_fail "publishers must appear once each, in reporting order (got: $S569_PUBS)"
# The grouped page keeps every real destination: the article URLs, never
# a simulated or publisher-directory link.
for S569_URL in "https://www.phinsider.example.com/dolphins-week-13-five-things" "https://www.phinsider.example.com/dolphins-week-13-five-things-update"; do
  grep -q "class=\"coverage-headline\" href=\"$S569_URL\"" "$S569_SINGLE" || s569_fail "the grouped coverage must link the real article ($S569_URL)"
done
log "PASS: issue #569 coverage grouped by publisher (grouped, flat, order)"

log "PASS: issue #510 source link below the headline (single publisher with two articles, multi publisher, legacy page, article destinations)"

# Issue #512 (UX): a short attributed excerpt on story pages. The excerpt
# is the publisher's own feed description (RSS/Atom), sanitized and
# truncated at a word boundary at build time, shown once below the source
# link and before Coverage: the representative article's excerpt wins, the
# next eligible article provides it in the deterministic (chronological)
# order with its own attribution, and a story without any usable
# description renders no section at all (no empty section).
s512_fail() { log "FAIL: issue #512: $*"; exit 1; }
# pos512 FILE PATTERN: byte offset of the first match, empty when absent.
pos512() { grep -bo -- "$2" "$1" | head -1 | cut -d: -f1; }
PUB512="$WEB_DIR/public"

# The representative article carries the excerpt: it sits below the source
# line and before the Coverage section, attributed to its publisher, and a
# page with four articles shows exactly one excerpt.
S512_FOUR="$PUB512/stories/top-free-agents-2024/index.html"
[[ -f "$S512_FOUR" ]] || s512_fail "the four-publisher story page is missing"
S512_SRC="$(pos512 "$S512_FOUR" 'class="story-source-line"')"
S512_EX="$(pos512 "$S512_FOUR" 'class="story-excerpt"')"
S512_COV="$(pos512 "$S512_FOUR" '<h2 id="coverage-heading">')"
[[ -n "$S512_SRC" && -n "$S512_EX" && -n "$S512_COV" ]] || s512_fail "four-publisher page needs the source line, the excerpt and Coverage"
(( S512_SRC < S512_EX && S512_EX < S512_COV )) || s512_fail "the excerpt must sit below the source link and before Coverage"
grep -q 'class="story-excerpt">Kansas City agreed a five-year deal' "$S512_FOUR" || s512_fail "the representative article's excerpt must render"
grep -q 'class="story-excerpt-source">— ESPN</span>' "$S512_FOUR" || s512_fail "the excerpt must be attributed to its publisher"
[[ "$(grep -o 'class="story-excerpt"' "$S512_FOUR" | wc -l | tr -d ' ')" == "1" ]] || s512_fail "the page must show exactly one excerpt"

# Fallback: the representative (ESPN) carries no excerpt; the next eligible
# article provides it in the deterministic order, with its own attribution
# — and only that one.
S512_MOCK="$PUB512/stories/2023-draft-mock/index.html"
[[ -f "$S512_MOCK" ]] || s512_fail "the archived draft-mock story page is missing"
grep -q 'class="story-excerpt">NBC' "$S512_MOCK" || s512_fail "the fallback excerpt must come from the next eligible article"
grep -q 'class="story-excerpt-source">— NBC Sports</span>' "$S512_MOCK" || s512_fail "the fallback excerpt must carry its own publisher attribution"
if grep -q 'big board has the edge rusher' "$S512_MOCK"; then s512_fail "only the first eligible article's excerpt may render"; fi

# No usable description: no section at all (no empty section). The legacy
# single-source page and the single-article legacy page are the cases.
for S512_PAGE in "$PUB512/stories/pro-bowl-2025-format/index.html" "$PUB512/stories/preseason-week-1-overview/index.html"; do
  if grep -q 'story-excerpt' "$S512_PAGE"; then s512_fail "$S512_PAGE must not render an excerpt section"; fi
done

# Missing-field compatibility: a snapshot whose articles carry no excerpt
# key at all renders no excerpt section anywhere (the key is optional).
S512_WS="$WORK_DIR/case-no-excerpt"
fixture_workspace "$S512_WS"
# The excerpt key is optional: legacy pages carry no articles at all, hence
# the []? guards.
if ! jq 'del(.storyPages[].articles[]?.excerpt)' "$S512_WS/data/homepage.json" > "$S512_WS/data/homepage.json.tmp" \
  || ! mv "$S512_WS/data/homepage.json.tmp" "$S512_WS/data/homepage.json"; then
  s512_fail "the no-excerpt fixture rewrite failed"
fi
if ! hugo -s "$S512_WS" > "$WORK_DIR/no-excerpt-build.log" 2>&1; then
  cat "$WORK_DIR/no-excerpt-build.log" >> "$LOG_FILE"
  s512_fail "the no-excerpt snapshot must build"
fi
if grep -rq 'story-excerpt' "$S512_WS/public/stories/"; then s512_fail "a snapshot without excerpts must render no excerpt section"; fi

log "PASS: issue #512 attributed excerpt on story pages (representative article, deterministic fallback with its own attribution, no empty section, missing-field compatibility)"

# Issue #560 (HS-RD-03): the shared story card. One partial renders every
# listing card — homepage, league and team lists, story archive — in the
# fixed order: approved thumbnail, league badges, team links, relative
# time, headline, attributed excerpt, publisher and coverage count. Every
# card carries the hidden bookmark slot #567 fills for Saved stories.
rd03_fail() { log "FAIL: story card (#560): $*"; exit 1; }
RD03_HOME="$WEB_DIR/public/index.html"
RD03_ARCHIVE="$WEB_DIR/public/stories/index.html"
RD03_TEAM="$WEB_DIR/public/nfl/teams/chiefs/index.html"
for page in "$RD03_HOME" "$RD03_ARCHIVE" "$RD03_TEAM"; do
  cards=$(grep -c '<article class="story-card' "$page")
  slots=$(grep -c 'data-story-bookmark hidden' "$page")
  [[ "$cards" != "0" && "$slots" == "$cards" ]] || rd03_fail "$page: every card must carry the hidden bookmark slot"
done
# The card order holds even where elements are missing: the markers that
# do appear must appear in this sequence inside every card.
python3 - "$RD03_HOME" "$RD03_ARCHIVE" "$RD03_TEAM" <<'PY' || rd03_fail "card element order"
import re, sys
ORDER = ["story-media", "story-overline", "team-chips", "story-when",
         "story-header", "story-summary", "story-source", "story-meta"]
for path in sys.argv[1:]:
    html = re.sub(r"\s+", " ", open(path, encoding="utf-8").read())
    for card in re.findall(r"<article class=\"story-card.*?</article>", html):
        marks = sorted((card.find(marker), marker) for marker in ORDER if marker in card)
        if [m for _, m in marks] != [m for _, m in sorted(marks)]:
            sys.exit(f"{path}: card markers out of order: {[m for _, m in marks]}")
PY
# The relative time is machine-readable and carries the absolute time in
# its title; the visible text is the build-time relative age.
if ! grep -q '<time class="story-date" datetime="20[0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9]Z" title="Published [^"]*">' "$RD03_HOME"; then
  rd03_fail "card dates must keep an exact datetime and an absolute title"
fi
# One publisher opens the original article directly, two open the story
# page; source and team links stay plain, keyboard reachable anchors and
# no card nests one anchor inside another.
if grep -q '<a[^>]*>[^<]*<a ' "$RD03_HOME"; then
  rd03_fail "a card must never nest one link inside another"
fi

# Issue #561 (HS-RD-04): List/Grid/Compact view modes for the ranked feed.
# The selector and the Explore "Use automatic layout" item render hidden
# (the view-mode script reveals them); the automatic defaults live in CSS
# so they apply without JavaScript.
rd04_fail() { log "FAIL: view modes (#561): $*"; exit 1; }
RD04_LEAGUE="$WEB_DIR/public/nfl/index.html"
# Issue #562: the 3-story sample now fits entirely in the rotator, leaving
# the ranked feed empty; the view-mode checks run on a featured=1 build
# where the feed keeps stories.
RD04_WS="$WORK_DIR/case-view-modes"
fixture_workspace "$RD04_WS"
if ! HUGO_PARAMS_HOMEPAGE_FEATURED=1 hugo -s "$RD04_WS" >> "$LOG_FILE" 2>&1; then
  rd04_fail "the view-mode build must succeed"
fi
RD04_HOME="$WORK_DIR/case-view-modes/public/index.html"
grep -q '<div class="view-selector" data-view-selector hidden>' "$RD04_HOME" || rd04_fail "the view selector must render hidden until its script reveals it"
for mode in list grid compact; do
  grep -q "data-view-mode-button=\"$mode\" aria-pressed=\"false\"" "$RD04_HOME" || rd04_fail "the $mode button must render with its pressed state off"
done
grep -q '<li class="nav-item nav-item-view" data-view-auto-item hidden><button class="nav-view-auto" type="button" data-view-auto aria-pressed="false">Use automatic layout</button></li>' "$RD04_HOME" || rd04_fail "Explore must offer 'Use automatic layout', hidden until its script reveals it"
grep -qE 'src="/js/prefs\.min\.[a-f0-9]+\.js" integrity=' "$RD04_HOME" || rd04_fail "the shared preference helper must load fingerprinted with integrity"
grep -qE 'src="/js/views\.min\.[a-f0-9]+\.js" integrity=' "$RD04_HOME" || rd04_fail "the view-mode script must load fingerprinted with integrity"
RD04_CSS=$(grep -oE 'href="/css/[^"]+\.css"' "$RD04_HOME" | head -1 | sed 's/^href="//; s/"$//')
[[ -n "$RD04_CSS" && -f "$WEB_DIR/public/$RD04_CSS" ]] || rd04_fail "the stylesheet must be linked"
for rule in '46\.25rem' '67\.5rem' 'max-width: 17rem' 'data-view-mode="compact"' 'data-view-mode="grid"'; do
  grep -q "$rule" "$WEB_DIR/public/$RD04_CSS" || rd04_fail "the stylesheet must carry the view-mode rules ($rule)"
done
if grep -q 'data-view-selector' "$RD04_LEAGUE"; then
  rd04_fail "the view selector belongs to the homepage feed only"
fi

# Issue #562 (HS-RD-05): the homepage opens on the split top-story rotator
# instead of a slogan and stacked highlight cards. Since issue #593
# (HS-RD-15) the rotator holds one story per enabled league in canonical
# NFL, NCAA, CFL, UFL order (the selection contract lives in the HS-RD-15
# block below); its stories stay out of the feed and the sidebar. Zero
# candidates render no rotator; one slide renders a single split card
# without navigation controls.
rd05_fail() { log "FAIL: top-story rotator (#562): $*"; exit 1; }
RD05_HOME="$WEB_DIR/public/index.html"
if grep -q 'Around the game\|FOOTBALL NEWS · ONE DESTINATION' "$RD05_HOME"; then
  rd05_fail "the slogan and eyebrow must give way to the rotator"
fi
grep -q '<h1 class="home-title" id="home-heading">Top stories</h1>' "$RD05_HOME" || rd05_fail "the page must open on a visible, singular 'Top stories' H1"
grep -q '<section class="featured-story" data-featured-rotator aria-labelledby="home-heading">' "$RD05_HOME" || rd05_fail "the rotator section is missing"
RD05_SLIDES=$(grep -c 'data-featured-slide data-evidence' "$RD05_HOME")
# The sample fixture is single-league (every story carries only "nfl"), so
# the rotator holds exactly one slide: one story per league, and a missing
# league is never backfilled from another (issue #593). The per-league
# contract is exercised on the multi-league visual fixture below.
RD05_LEAGUES=$(jq -r '[.stories[] | select((.leagues // []) | length > 0) | .leagues[]] | unique | length' "$WEB_DIR/data/homepage.json")
[[ "$RD05_SLIDES" == "$RD05_LEAGUES" && "$RD05_SLIDES" -le 4 ]] || rd05_fail "the rotator must hold one story per league, at most four (got $RD05_SLIDES slides for $RD05_LEAGUES distinct leagues)"
RD05_LABELS=$(grep -o '>Top story</span>' "$RD05_HOME" | wc -l | tr -d ' ')
[[ "$RD05_LABELS" == "$RD05_SLIDES" ]] || rd05_fail "every slide must carry the TOP STORY label"
# The navigation controls, the position readout and the Pause/Play toggle
# belong to multi-slide rotators; their server-rendered contract is
# asserted on the four-slide visual fixture in the HS-RD-15 block below.
if grep -q 'data-featured-controls' "$RD05_HOME"; then
  rd05_fail "a single-league fixture must not offer rotator navigation"
fi
grep -qE 'src="/js/featured\.min\.[a-f0-9]+\.js" integrity=' "$RD05_HOME" || rd05_fail "the rotator script must load fingerprinted with integrity"
RD05_JS=$(ls "$WEB_DIR"/public/js/featured.min.*.js | head -1)
grep -Eq '5e3|5000' "$RD05_JS" || rd05_fail "the rotator script must carry the five-second interval"
if grep -q 'setInterval\|fetch(\|XMLHttpRequest' "$RD05_JS"; then
  rd05_fail "the rotator script must not poll or fetch"
fi
# The lead story stays out of everything below the rotator (feed, sidebar,
# by-team); a story that loses the lead returns to the feed in rank order.
RD05_LEAD=$(jq -r '(.stories | sort_by(-.score) | .[0].title)' "$WEB_DIR/data/homepage.json")
if sed '/<section class="featured-story"/,/<\/section>/d' "$RD05_HOME" | grep -q "$RD05_LEAD"; then
  rd05_fail "the current lead must not repeat outside the rotator"
fi
# Only the lead slide's photograph may load eagerly.
RD05_EAGER=$(grep -c 'loading="eager"' "$RD05_HOME" || true)
[[ "$RD05_EAGER" -le 1 ]] || rd05_fail "only the lead image may load eagerly (got $RD05_EAGER eager images)"
RD05_CSS=$(grep -oE 'href="/css/[^"]+\.css"' "$RD05_HOME" | head -1 | sed 's/^href="//; s/"$//')
for rule in '52%' '44\.9375rem' 'clamp(1\.6875rem'; do
  grep -q "$rule" "$WEB_DIR/public/$RD05_CSS" || rd05_fail "the stylesheet must carry the split rules ($rule)"
done
# One candidate: a single split card and no navigation controls.
[[ "$(grep -c 'data-featured-slide data-evidence' "$SINGLE_WS/public/index.html")" == "1" ]] || rd05_fail "a single candidate must render one slide"
if grep -q 'data-featured-controls' "$SINGLE_WS/public/index.html"; then
  rd05_fail "a single candidate must not offer navigation"
fi
# Zero candidates: no rotator at all.
if grep -q 'data-featured-rotator' "$EMPTY_WS/public/index.html"; then
  rd05_fail "an empty snapshot must not render a rotator"
fi
# The configured featured count drives the rotator: featured=1 puts the
# lead alone on top and the next story back into the ranked feed.
RD05_ONE_OUT="$TEST_FIXTURES_DIR/rd05-one-public"
if ! HUGO_PARAMS_HOMEPAGE_FEATURED=1 hugo -s "$WEB_DIR" --destination "$RD05_ONE_OUT" >> "$LOG_FILE" 2>&1; then
  rd05_fail "the featured=1 build must succeed"
fi
[[ "$(grep -c 'data-featured-slide data-evidence' "$RD05_ONE_OUT/index.html")" == "1" ]] || rd05_fail "featured=1 must render one slide"
if grep -q 'data-featured-controls' "$RD05_ONE_OUT/index.html"; then
  rd05_fail "featured=1 must not offer navigation"
fi
RD05_SECOND=$(jq -r '(.stories | sort_by(-.score) | .[1].title)' "$WEB_DIR/data/homepage.json")
# Process substitution, not a pipe: grep -q exits on the first match and
# would SIGPIPE sed, which pipefail (set -euo pipefail) would report as a
# failure even though the check passed — a coin-flip flake on large pages.
if ! grep -q "$RD05_SECOND" <(sed '/<section class="featured-story"/,/<\/section>/d' "$RD05_ONE_OUT/index.html"); then
  rd05_fail "the previous lead must return to the ranked feed"
fi
log "PASS: top-story rotator (split card, league selection, exclusions, zero/one candidates)"

# Issue #593 (HS-RD-15): the rotator holds one story per enabled league in
# canonical NFL, NCAA, CFL, UFL order, up to four slides, rotating every
# five seconds. The browser behaviour (the timer, hover/offscreen/hidden-
# tab/keyboard-focus suspension, reduced motion) is covered by
# tests/visual/featured.spec.mjs and tests/js/featured.test.mjs; here the
# selection contract on the multi-league visual fixture: capacity, the
# canonical order, cross-listed stories, missing and disabled leagues,
# stable ranking ties, and the server-rendered contract (controls hidden,
# no live region — an automatic advance must never announce — one eager
# image, no repeated story ID).
rd15_fail() { log "FAIL: league rotator selection (#593): $*"; exit 1; }
RD15_FIXTURE="$REPO_ROOT/web/fixtures/visual/data/homepage.json"
[[ -f "$RD15_FIXTURE" ]] || { log "FAIL: missing visual fixture $RD15_FIXTURE"; exit 1; }

# rd15_case NAME JQ_FILTER CAPACITY builds a fixture workspace with the
# visual homepage.json run through the jq filter and a featured capacity,
# then leaves the built homepage in $RD15_HOME.
rd15_case() {
  local name="$1" filter="$2" capacity="$3"
  local ws="$WORK_DIR/case-rd15-$name"
  site_workspace_prepare "$SRC_WEB_DIR" "$ws" > /dev/null
  if ! jq "$filter" "$RD15_FIXTURE" > "$ws/data/homepage.json" 2>> "$LOG_FILE"; then
    rd15_fail "the $name fixture mutation must be valid jq"
  fi
  if ! HUGO_PARAMS_HOMEPAGE_FEATURED="$capacity" hugo -s "$ws" >> "$LOG_FILE" 2>&1; then
    rd15_fail "the $name build must succeed"
  fi
  RD15_HOME="$ws/public/index.html"
}
# The slide order and IDs, in DOM order.
rd15_order() { grep -o 'data-featured-league="[^"]*"' "$RD15_HOME" | sed 's/.*="//; s/"$//' | paste -sd' ' -; }
rd15_slide_ids() { grep -o '<article[^>]*data-featured-slide[^>]*>' "$RD15_HOME" | grep -o 'data-story="[^"]*"' | sed 's/data-story="//; s/"$//' | paste -sd' ' -; }

# Baseline: the visual fixture carries one enabled story per league, so the
# rotator fills all four slides in the canonical order.
rd15_case baseline '.' 4
RD15_SLIDES=$(grep -c 'data-featured-slide data-evidence' "$RD15_HOME")
[[ "$RD15_SLIDES" == "4" ]] || rd15_fail "the visual fixture must fill all four league slides (got $RD15_SLIDES)"
RD15_ORDER=$(rd15_order)
[[ "$RD15_ORDER" == "nfl ncaa cfl ufl" ]] || rd15_fail "the slides must run in the canonical league order (got: $RD15_ORDER)"
RD15_BASE_IDS=$(rd15_slide_ids)
grep -q '<div class="featured-controls" data-featured-controls hidden>' "$RD15_HOME" || rd15_fail "the navigation controls must render hidden until the script reveals them"
grep -q '<span data-featured-position>1 / 4</span>' "$RD15_HOME" || rd15_fail "the position readout must start at 1 / 4"
if sed -n '/data-featured-controls/,/data-featured-slides/p' "$RD15_HOME" | grep -q 'role="status"\|aria-live'; then
  rd15_fail "an automatic advance must never announce: the rotator controls carry no live region"
fi
grep -q 'data-featured-toggle aria-label="Pause top story rotation"' "$RD15_HOME" || rd15_fail "the rotator needs a keyboard-accessible Pause/Play control"
grep -q 'data-featured-prev aria-label="Previous top story"' "$RD15_HOME" || rd15_fail "the previous control needs a label"
grep -q 'data-featured-next aria-label="Next top story"' "$RD15_HOME" || rd15_fail "the next control needs a label"
RD15_DUP=$(rd15_slide_ids | tr ' ' '\n' | sort | uniq -d | wc -l | tr -d ' ')
[[ "$RD15_DUP" == "0" ]] || rd15_fail "a story ID must never repeat across slides"
RD15_EAGER=$(grep -c 'loading="eager"' "$RD15_HOME" || true)
[[ "$RD15_EAGER" -le 1 ]] || rd15_fail "only the lead image may load eagerly (got $RD15_EAGER eager images)"

# Capacity: the configured featured count still drives the rotator, one
# slide per league in canonical order; zero renders no rotator at all.
rd15_case cap-one '.' 1
[[ "$(grep -c 'data-featured-slide data-evidence' "$RD15_HOME")" == "1" && "$(rd15_order)" == "nfl" ]] || rd15_fail "featured=1 must hold the leading league's story alone"
if grep -q 'data-featured-controls' "$RD15_HOME"; then
  rd15_fail "featured=1 must not offer navigation"
fi
rd15_case cap-two '.' 2
[[ "$(rd15_order)" == "nfl ncaa" ]] || rd15_fail "featured=2 must hold NFL and NCAA, in order"
grep -q '<span data-featured-position>1 / 2</span>' "$RD15_HOME" || rd15_fail "featured=2 must show the 1 / 2 position"
rd15_case cap-zero '.' 0
if grep -q 'data-featured-rotator' "$RD15_HOME"; then
  rd15_fail "featured=0 must not render a rotator"
fi

# A missing league is never backfilled: dropping the CFL story leaves three
# slides (NFL, NCAA, UFL) and the remaining league leads unchanged.
rd15_case no-cfl-story '.stories |= map(select(.id != "visual-cfl-travel"))' 4
RD15_ORDER=$(rd15_order)
[[ "$RD15_ORDER" == "nfl ncaa ufl" ]] || rd15_fail "a missing league must not be backfilled (got: $RD15_ORDER)"
RD15_IDS=$(rd15_slide_ids)
RD15_EXPECTED=$(echo "$RD15_BASE_IDS" | cut -d' ' -f1,2,4)
[[ "$RD15_IDS" == "$RD15_EXPECTED" ]] || rd15_fail "the remaining league leads must not change when a league goes missing (got $RD15_IDS, expected $RD15_EXPECTED)"

# A disabled league is treated like a missing one.
rd15_case disabled-cfl '(.competitions |= map(if .id == "cfl" then .active = false else . end))' 4
RD15_ORDER=$(rd15_order)
[[ "$RD15_ORDER" == "nfl ncaa ufl" ]] || rd15_fail "a disabled league must not take a slide (got: $RD15_ORDER)"

# Cross-listed stories fill an uncovered league: with the CFL story gone,
# the runner-up NFL story cross-listed into CFL takes the CFL slide.
RD15_SECOND_NFL=$(jq -r '(.stories | sort_by(-.score, .id) | map(select(.leagues == ["nfl"])) | .[1].id)' "$RD15_FIXTURE")
rd15_case cross-listed \
  "(.stories | sort_by(-.score, .id) | map(select(.leagues == [\"nfl\"])) | .[1].id) as \$second | (.stories |= map(if .id == \$second then .leagues = [\"nfl\", \"cfl\"] else . end)) | (.stories |= map(select(.id != \"visual-cfl-travel\")))" \
  4
RD15_ORDER=$(rd15_order)
[[ "$RD15_ORDER" == "nfl ncaa cfl ufl" ]] || rd15_fail "a cross-listed story must fill the uncovered league (got: $RD15_ORDER)"
RD15_CFL_ID=$(rd15_slide_ids | cut -d' ' -f3)
[[ "$RD15_CFL_ID" == "$RD15_SECOND_NFL" ]] || rd15_fail "the cross-listed runner-up must take the CFL slide (got $RD15_CFL_ID, expected $RD15_SECOND_NFL)"

# Stable ties: two NFL stories on the same score resolve by story ID, so
# the lower ID holds the slide — deterministically, snapshot after snapshot.
RD15_TIE_WIN=$(jq -r '[.stories | sort_by(-.score, .id) | map(select(.leagues == ["nfl"])) | .[0:2][].id] | min' "$RD15_FIXTURE")
rd15_case tie-break '(.stories | sort_by(-.score, .id) | map(select(.leagues == ["nfl"]))) as $nfl | (.stories |= map(if .id == $nfl[1].id then .score = $nfl[0].score else . end))' 4
RD15_NFL_ID=$(rd15_slide_ids | cut -d' ' -f1)
[[ "$RD15_NFL_ID" == "$RD15_TIE_WIN" ]] || rd15_fail "a scoring tie must resolve by story ID (got $RD15_NFL_ID, expected $RD15_TIE_WIN)"

log "PASS: league rotator selection (capacity, order, cross-listing, missing/disabled leagues, ties, no live region)"

# Issue #563 (HS-RD-06): Trending now and Latest updates share one sidebar
# panel behind two tabs. Trending ranks by a documented, deterministic
# recent-coverage measure (fresh within 72h of generatedAt first, then
# distinct-publisher count descending, then recency, then story ID); it
# never repeats the rotator's stories, keeps league and team context, caps
# at [params.homepage].trending, and a My teams panel stays reserved below.
rd06_fail() { log "FAIL: trending/latest sidebar (#563): $*"; exit 1; }
RD06_HOME="$WEB_DIR/public/index.html"
grep -q '<div class="sidebar-tabs" data-sidebar-tabs hidden role="group" aria-label="Sidebar section">' "$RD06_HOME" || rd06_fail "the tab strip must render hidden until the script reveals it"
grep -q 'data-sidebar-tab="trending" aria-pressed="true"' "$RD06_HOME" || rd06_fail "Trending now must be the default pressed tab"
grep -q 'data-sidebar-tab="latest" aria-pressed="false"' "$RD06_HOME" || rd06_fail "Latest updates must render as the second tab"
grep -q 'data-sidebar-tab-panel="trending"' "$RD06_HOME" || rd06_fail "the Trending panel is missing"
grep -q 'data-sidebar-tab-panel="latest"' "$RD06_HOME" || rd06_fail "the Latest panel is missing"
grep -q '<div class="sidebar-panel" data-my-teams-panel data-teams-base="/teams/" data-following-base="/following/" hidden>' "$RD06_HOME" || rd06_fail "the My teams panel must stay reserved (hidden) below the tabs with base-path-aware section links"
grep -qE 'src="/js/sidebar-tabs\.min\.[a-f0-9]+\.js" integrity=' "$RD06_HOME" || rd06_fail "the sidebar-tab script must load fingerprinted with integrity"
RD06_JS=$(ls "$WEB_DIR"/public/js/sidebar-tabs.min.*.js | head -1)
if grep -q 'setInterval\|fetch(\|XMLHttpRequest' "$RD06_JS"; then
  rd06_fail "the sidebar tabs must not fetch anything"
fi
# Issue #593: the single-league sample keeps one rotator slide; the two
# stories beyond it are the Trending candidates, so the list renders and
# never repeats the rotator's stories.
RD06_LEAD=$(jq -r '(.stories | sort_by(-.score) | .[0].title)' "$WEB_DIR/data/homepage.json")
grep -q 'class="trending-list"' "$RD06_HOME" || rd06_fail "stories beyond the rotator must fill the Trending list"
if sed -n '/id="trending-heading"/,/id="latest-heading"/p' "$RD06_HOME" | grep -q ">$RD06_LEAD</a>"; then
  rd06_fail "Trending now must not repeat the rotator's lead"
fi

# Ordering: fresh stories first, then distinct-publisher coverage, then
# recency with a stable ID tie-break; old and missing dates rank last and
# a story reusing an already-listed article URL is deduplicated away.
RD06_WS="$WORK_DIR/case-trending"
site_workspace_prepare "$SRC_WEB_DIR" "$RD06_WS" > /dev/null
cp "$FIXTURES_DIR/feeds.json" "$RD06_WS/data/feeds.json"
cp "$FIXTURES_DIR/sources.json" "$RD06_WS/data/sources.json"
cat > "$TEST_FIXTURES_DIR/rd06.jq" <<'EOF'
.stories[0] as $base
| def pub($id; $name): { id: $id, name: $name, url: ("https://" + $id + ".test/nfl/story") };
  (.stories = [
    ($base * { id: "rd06-lead", title: "Rd06 lead story", score: 99, storyPath: "/stories/rd06-lead/",
               lastPublishedAt: "2026-11-13T09:00:00Z", firstPublishedAt: "2026-11-13T09:00:00Z",
               publishers: [$base.publishers[0]] }),
    ($base * { id: "rd06-fresh-high", title: "Rd06 fresh high coverage", score: 90, storyPath: "/stories/rd06-fresh-high/",
               lastPublishedAt: "2026-11-13T07:00:00Z", firstPublishedAt: "2026-11-13T07:00:00Z", teams: ["chiefs"],
               publishers: [pub("rd06-pub1"; "Pub 1"), pub("rd06-pub2"; "Pub 2"), pub("rd06-pub3"; "Pub 3")] }),
    ($base * { id: "rd06-fresh-low", title: "Rd06 fresh low coverage", score: 80, storyPath: "/stories/rd06-fresh-low/",
               lastPublishedAt: "2026-11-13T08:00:00Z", firstPublishedAt: "2026-11-13T08:00:00Z",
               publishers: [pub("rd06-pub9"; "Pub 9")] }),
    ($base * { id: "rd06-dup-url", title: "Rd06 duplicate article URL", score: 85, storyPath: "/stories/rd06-dup-url/",
               lastPublishedAt: "2026-11-13T06:00:00Z", firstPublishedAt: "2026-11-13T06:00:00Z",
               publishers: [pub("rd06-pub1"; "Pub 1")] }),
    ($base * { id: "rd06-old-high", title: "Rd06 old high coverage", score: 70, storyPath: "/stories/rd06-old-high/",
               lastPublishedAt: "2026-11-03T10:00:00Z", firstPublishedAt: "2026-11-03T10:00:00Z",
               publishers: [pub("rd06-pub4"; "Pub 4"), pub("rd06-pub5"; "Pub 5")] }),
    ($base * { id: "rd06-missing-date", title: "Rd06 missing date", score: 60, storyPath: "/stories/rd06-missing-date/",
               lastPublishedAt: "", firstPublishedAt: "",
               publishers: [pub("rd06-pub6"; "Pub 6")] })
  ])
EOF
if ! jq -f "$TEST_FIXTURES_DIR/rd06.jq" "$FIXTURES_DIR/homepage.json" > "$RD06_WS/data/homepage.json"; then
  rd06_fail "the rd06 fixture could not be generated"
fi
RD06_OUT="$TEST_FIXTURES_DIR/rd06-public"
# featured=1 keeps the ordering candidates out of the rotator.
if ! HUGO_PARAMS_HOMEPAGE_FEATURED=1 hugo -s "$RD06_WS" --destination "$RD06_OUT" >> "$LOG_FILE" 2>&1; then
  rd06_fail "the trending ordering fixture must build (disabled leagues included)"
fi
RD06_TREND=$(sed -n '/id="trending-heading"/,/id="latest-heading"/p' "$RD06_OUT/index.html" | grep -o 'trending-item" data-story="[^"]*"' | sed 's/.*data-story="//; s/"$//')
if [[ "$RD06_TREND" != $'rd06-fresh-high\nrd06-fresh-low\nrd06-old-high\nrd06-missing-date' ]]; then
  rd06_fail "trending order must be fresh-first, then coverage, then recency/ID; old and missing dates last, duplicate URL deduplicated (got: $(echo "$RD06_TREND" | tr '\n' ' '))"
fi
RD06_TREND_HTML=$(sed -n '/id="trending-heading"/,/id="latest-heading"/p' "$RD06_OUT/index.html")
if grep -q 'rd06-lead' <<< "$RD06_TREND_HTML"; then
  rd06_fail "the active lead must stay out of Trending now"
fi
grep -q '>NFL</span>' <<< "$RD06_TREND_HTML" || rd06_fail "trending items must keep their league context"
grep -q 'href="/nfl/teams/chiefs/"' <<< "$RD06_TREND_HTML" || rd06_fail "trending items must keep their team context"
grep -q '>3 outlets</span>' <<< "$RD06_TREND_HTML" || rd06_fail "trending items must show the distinct-publisher count"
grep -q '>1 outlet</span>' <<< "$RD06_TREND_HTML" || rd06_fail "the singular outlet count must read correctly"
# Latest keeps its own contract next to Trending: league context too.
sed -n '/id="latest-heading"/,/class="sidebar-about"/p' "$RD06_OUT/index.html" | grep -q '>NFL</span>' || rd06_fail "latest items must keep their league context"
# Determinism: the same snapshot built twice (identical timestamps) must
# produce a byte-identical homepage.
RD06_AGAIN="$TEST_FIXTURES_DIR/rd06-again"
if ! HUGO_PARAMS_HOMEPAGE_FEATURED=1 hugo -s "$RD06_WS" --destination "$RD06_AGAIN" >> "$LOG_FILE" 2>&1; then
  rd06_fail "the repeat build must succeed"
fi
if ! cmp -s "$RD06_OUT/index.html" "$RD06_AGAIN/index.html"; then
  rd06_fail "two builds of an identical snapshot must produce identical homepages"
fi
# The configured cap drives the list: trending=2 shows two numbered items.
RD06_TWO="$TEST_FIXTURES_DIR/rd06-two"
if ! HUGO_PARAMS_HOMEPAGE_FEATURED=1 HUGO_PARAMS_HOMEPAGE_TRENDING=2 hugo -s "$RD06_WS" --destination "$RD06_TWO" >> "$LOG_FILE" 2>&1; then
  rd06_fail "the trending=2 build must succeed"
fi
[[ "$(sed -n '/id="trending-heading"/,/id="latest-heading"/p' "$RD06_TWO/index.html" | grep -c 'class="trending-item"' || true)" == "2" ]] || rd06_fail "trending=2 must cap the list at two items"
log "PASS: trending/latest sidebar (tabs, recent-coverage order, dedup, empty state, determinism)"

# Issue #149 (BRAND-06): archive, story detail, sources, feed status and
# About share the design system: breadcrumbs, one readable column, labelled
# statuses and an accessible status table. Checked on the full sample build.
b6_fail() { log "FAIL: BRAND-06: $*"; exit 1; }
PUB="$WEB_DIR/public"
for page in stories/index.html stories/top-free-agents-2024/index.html sources/index.html \
  status/feeds/index.html about/index.html nfl/teams/chiefs/index.html nfl/index.html nfl/stories/index.html nfl/teams/index.html tags/index.html; do
  grep -q '<nav class="breadcrumbs" aria-label="Breadcrumb">' "$PUB/$page" || b6_fail "$page must have breadcrumbs"
  grep -q '<li><a href="/">Home</a></li>' "$PUB/$page" || b6_fail "$page breadcrumbs must start at Home"
  [[ "$(grep -o '<h1\b' "$PUB/$page" | wc -l | tr -d ' ')" == "1" ]] || b6_fail "$page must have exactly one H1"
done
if grep -q 'class="breadcrumbs"' "$PUB/index.html"; then b6_fail "the homepage must not show breadcrumbs"; fi
# /status/ has no page, so the dashboard's trail is Home > Feed status.
if [[ -e "$PUB/status/index.html" ]] || grep -q 'href="/status/"' "$PUB/status/feeds/index.html"; then
  b6_fail "/status/ must not be rendered or linked"
fi

# Archive: two-column card grid, each card linking to its story page; a
# single-source card's headline opens the original article directly
# (issue #560 / HS-RD-03, keeping the #510-#513 link rule).
grep -q '<div class="list-grid">' "$PUB/stories/index.html" || b6_fail "archive must use the card grid"
grep -q '<h2 class="story-title"><a href="/stories/top-free-agents-2024/">' "$PUB/stories/index.html" || b6_fail "archive card must link to the grouped story page"
grep -q '<h2 class="story-title"><a href="https://www.espn.com/nfl/story/_/id/40000002" rel="noopener nofollow">' "$PUB/stories/index.html" || b6_fail "single-source card's headline must open the original article"

# Story detail: one measured column, coverage links out, no article text.
for page in stories/top-free-agents-2024/index.html stories/preseason-week-1-overview/index.html; do
  grep -q '<article class="content-single story-detail"' "$PUB/$page" || b6_fail "$page must use the single-column story layout"
  grep -q 'class="coverage-headline" href="https://' "$PUB/$page" || b6_fail "$page must link to the original reporting"
  if grep -q 'Reporting Sources\|View original article' "$PUB/$page"; then b6_fail "$page must not render the Markdown body"; fi
  if grep -qE '>[^<]*[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}' "$PUB/$page"; then b6_fail "$page shows a raw timestamp"; fi
done
grep -qE '^\.content-single \{' "$WEB_DIR/assets/css/main.css" || b6_fail "detail pages must cap their width"
measure="$(sed -nE 's/^ *--hs-measure: ([0-9]+)ch;/\1/p' "$WEB_DIR/assets/css/main.css")"
[[ -n "$measure" && "$measure" -ge 68 && "$measure" -le 75 ]] || b6_fail "reading measure must be 68-75ch (is '${measure}ch')"

# Sources: publisher names, feed and health links, paused feeds worded
# (the directory itself is checked in the UX-08 section below).
grep -q '<h3 class="source-name">ESPN</h3>' "$PUB/sources/index.html" || b6_fail "sources must show publisher names"
grep -q 'href="https://www.espn.com/nfl/rss" rel="noopener nofollow">RSS feed' "$PUB/sources/index.html" || b6_fail "sources must link the official feed"
grep -q 'href="/status/feeds/#feed-espn-nfl">Healthy' "$PUB/sources/index.html" || b6_fail "sources must link each feed's health"
grep -q 'href="/status/feeds/#feed-test-disabled">Paused' "$PUB/sources/index.html" || b6_fail "disabled feeds must be listed as paused"

# Feed status: real table semantics, labelled filters, worded statuses.
STATUS="$PUB/status/feeds/index.html"
grep -q '<caption id="feed-table-caption">' "$STATUS" || b6_fail "status table needs a caption"
grep -q '<th scope="col">Status</th>' "$STATUS" || b6_fail "status table needs column headers"
grep -q '<th scope="row" class="feed-name">' "$STATUS" || b6_fail "each feed row needs a row header"
grep -q 'class="dashboard-table-container" role="region" aria-labelledby="feed-table-caption" tabindex="0"' "$STATUS" || b6_fail "the scrolling table must be a focusable, labelled region"
for id in search-input status-filter category-filter; do
  grep -q "<label for=\"$id\">" "$STATUS" || b6_fail "filter #$id needs a visible label"
done
grep -q '<script>' "$STATUS" || b6_fail "the filter script must be rendered (baseof needs the scripts block)"
grep -q 'id="feed-filters" role="search" aria-label="Filter feeds" hidden' "$STATUS" || b6_fail "filters must stay hidden until the script runs"
if grep -q 'class="status-pill status-"' "$STATUS"; then b6_fail "a status pill has no status"; fi
grep -q '<span class="status-pill status-no-updates">No updates</span>' "$STATUS" || b6_fail "snake_case statusCSS must become a kebab-case class and a readable label"
grep -q '<span class="status-pill status-not-checked">Not checked</span>' "$STATUS" || b6_fail "a status without statusCSS must fall back to status"
if ! grep -q 'data-stale="true"' "$STATUS" || ! grep -q '<span class="status-pill status-stale">Stale</span>' "$STATUS"; then b6_fail "stale feeds must say 'Stale' in text"; fi
grep -q 'id="feed-espn-nfl"' "$STATUS" || b6_fail "feed rows need ids for links from /sources/"
# Issue #27: the diagnosis keeps a source outage apart from lack of news.
grep -q '<span class="status-pill status-failed">Backing off</span>' "$STATUS" || b6_fail "a feed backing off must say so in text"
grep -q '<span class="status-pill status-no-updates">Quiet (no news)</span>' "$STATUS" || b6_fail "a reachable feed without news must read as quiet, not as an outage"
grep -q '25% failed of last 12' "$STATUS" || b6_fail "the diagnosis must show the recent failure rate"
if grep -qE '>[^<]*[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}' "$STATUS"; then b6_fail "status shows a raw timestamp"; fi
if grep -qi 'real-time' "$STATUS"; then b6_fail "status must not claim to be real-time"; fi

# About: how HuddleScope works and its independence.
ABOUT="$PUB/about/index.html"
for phrase in 'RSS' 'relevance score' '30 minutes' 'links directly to the' 'opens its HuddleScope story page' 'not affiliated with'; do
  sed -n '/<article/,/<\/article>/p' "$ABOUT" | tr '\n' ' ' | grep -q "$phrase" || b6_fail "About must explain: $phrase"
done
if grep -q 'Read original article' "$ABOUT"; then b6_fail "About must not render story-only links"; fi
log "PASS: BRAND-06 branded archive, story detail, sources, feed status and About"

# =============================================================================
# Issue #313 / ML-08: league sections in one static site
# =============================================================================
# cases/leagues: NFL, CFL, NCAA (FBS + FCS). One NFL story (Chiefs), one CFL
# story (BC Lions), one FBS story (Alabama) and one cross-league story (the
# Detroit Lions sign a BC Lions receiver: leagues cfl + nfl). FCS has a team
# (Montana) but no story and is off-season. Two teams share the short name
# "Lions".
ml08_fail() { log "FAIL: ML-08: $*"; exit 1; }
log "TEST: ML-08 league sections (routes, scoped teams, no out-of-league cards, cross-league story, states)"
ML_WS="$WORK_DIR/case-leagues"
fixture_workspace "$ML_WS" leagues
ML_OUT="$ML_WS/public"
hugo -s "$ML_WS" >> "$LOG_FILE" 2>&1 || ml08_fail "the leagues snapshot must build"
ML_HOME="$ML_WS/data/homepage.json"

# One build creates every section, its stories/teams pages and the
# conference pages of leagues that have conferences.
for page in nfl cfl ncaa ncaa/fbs ncaa/fcs nfl/stories cfl/stories ncaa/stories ncaa/fbs/stories \
  nfl/teams cfl/teams ncaa/teams ncaa/fbs/teams ncaa/fcs/teams \
  nfl/conferences nfl/conferences/afc nfl/conferences/nfc ncaa/fbs/conferences/sec ncaa/fcs/conferences/big-sky \
  nfl/teams/chiefs nfl/teams/detroit-lions cfl/teams/bc-lions ncaa/fbs/teams/alabama ncaa/fcs/teams/montana; do
  [[ -f "$ML_OUT/$page/index.html" ]] || ml08_fail "$page/ must be built"
done
[[ ! -e "$ML_OUT/teams/chiefs/index.html" ]] || ml08_fail "a team page must only exist inside its league section"
[[ -f "$ML_OUT/nfl/teams/detroit-lions/index.xml" ]] || ml08_fail "a scoped team page keeps its RSS feed"

# No out-of-league cards: every story card of a section page (and of the
# section's team and conference pages) is a story of that section.
section_cards() { grep -o 'data-story="[^"]*"' "$1" | sed 's/data-story="//; s/"$//' | sort -u; }
section_ids() { jq -r --arg id "$1" '.leagues[] | select(.id == $id) | .stories[]' "$ML_HOME" | sort -u; }
for sec in nfl cfl ncaa ncaa-fbs; do
  dir="$(jq -r --arg id "$sec" '.competitions[] | select(.id == $id) | .path' "$ML_HOME")"
  extra="$(comm -23 <(section_cards "$ML_OUT${dir}index.html") <(section_ids "$sec"))"
  [[ -z "$extra" ]] || ml08_fail "$dir lists out-of-league stories: $extra"
  [[ -n "$(section_cards "$ML_OUT${dir}index.html")" ]] || ml08_fail "$dir must list its stories"
done
if grep -q 'league-case-grey-cup\|league-case-alabama-coach' "$ML_OUT/nfl/index.html" "$ML_OUT/nfl/teams/chiefs/index.html" "$ML_OUT/nfl/teams/detroit-lions/index.html"; then
  ml08_fail "NFL pages must not show CFL-only or college stories"
fi
if grep -q 'league-case-chiefs-extension' "$ML_OUT/cfl/index.html" "$ML_OUT/cfl/teams/bc-lions/index.html" "$ML_OUT/cfl/stories/index.html"; then
  ml08_fail "CFL pages must not show NFL-only stories"
fi
grep -q 'league-case-alabama-coach' "$ML_OUT/ncaa/fbs/conferences/sec/index.html" || ml08_fail "the SEC page must list its team's story"
if grep -q 'data-story="league-case-chiefs-extension"' "$ML_OUT/nfl/conferences/nfc/index.html"; then
  ml08_fail "a conference page must not list another conference's story"
fi

# A cross-league story is rendered once and linked from every section.
[[ "$(find "$ML_OUT" -path '*league-case-lions-signing*' -name index.html | wc -l | tr -d ' ')" == "1" ]] || ml08_fail "the cross-league story must have exactly one page"
for page in index.html nfl/index.html cfl/index.html nfl/teams/detroit-lions/index.html cfl/teams/bc-lions/index.html nfl/stories/index.html cfl/stories/index.html; do
  grep -q 'href="/stories/league-case-lions-signing/"' "$ML_OUT/$page" || ml08_fail "$page must link the cross-league story page"
done
ML_STORY="$ML_OUT/stories/league-case-lions-signing/index.html"
grep -q '<a class="league-label" href="/cfl/" title="Canadian Football League">CFL</a>' "$ML_STORY" || ml08_fail "the story page must label and link the CFL"
grep -q '<a class="league-label" href="/nfl/" title="National Football League">NFL</a>' "$ML_STORY" || ml08_fail "the story page must label and link the NFL"
grep -q 'href="/nfl/teams/detroit-lions/" title="Detroit Lions">Detroit Lions</a>' "$ML_STORY" || ml08_fail "teams sharing a short name must show their full names"
grep -q 'href="/cfl/teams/bc-lions/" title="BC Lions">BC Lions</a>' "$ML_STORY" || ml08_fail "teams sharing a short name must show their full names"

# Navigation: top-level sections in the primary navigation (NCAA, not its
# subdivisions), sub-sections in the section navigation, scoped breadcrumbs.
ML_NAV="$(tr -d '\n' < "$ML_OUT/index.html" | grep -o '<nav class="site-nav".*</nav>' | sed 's#</nav>.*##')"
for entry in '<a href="/" aria-current="page">All football</a>' '<a href="/nfl/">NFL</a>' '<a href="/cfl/">CFL</a>' '<a href="/ncaa/">NCAA</a>'; do
  [[ "$ML_NAV" == *"$entry"* ]] || ml08_fail "primary navigation must include $entry"
done
[[ "$ML_NAV" != *'href="/ncaa/fbs/"'* ]] || ml08_fail "subdivisions belong to the NCAA section navigation, not the primary one"
grep -q '<a href="/ncaa/fbs/">FBS</a>' "$ML_OUT/ncaa/index.html" || ml08_fail "the NCAA section must link FBS"
grep -q '<a href="/ncaa/fcs/">FCS</a>' "$ML_OUT/ncaa/index.html" || ml08_fail "the NCAA section must link FCS"
grep -q '<a href="/ncaa/fbs/" aria-current="page">Overview</a>' "$ML_OUT/ncaa/fbs/index.html" || ml08_fail "the section navigation must mark the current page"
tr -d '\n' < "$ML_OUT/ncaa/fbs/teams/alabama/index.html" | grep -q '<li><a href="/">Home</a></li>[[:space:]]*<li><a href="/ncaa/">NCAA</a></li>[[:space:]]*<li><a href="/ncaa/fbs/">FBS</a></li>[[:space:]]*<li><a href="/ncaa/fbs/teams/">Teams</a></li>[[:space:]]*<li class="breadcrumbs-name" aria-current="page">Alabama</li>' \
  || ml08_fail "a team page's breadcrumbs must follow its league section"

# The all-football index groups teams by league; labels come from data.
for heading in 'National Football League' 'Canadian Football League' 'NCAA Division I Football'; do
  grep -q "$heading" "$ML_OUT/teams/index.html" || ml08_fail "the teams index must have a $heading block"
done
grep -q 'href="/ncaa/fbs/conferences/sec/">Southeastern Conference' "$ML_OUT/teams/index.html" || ml08_fail "college teams must be grouped by conference"

# States: an off-season league explains itself, and so do quiet, paused and
# stale ones (derived variants of the same snapshot).
grep -q 'data-league-state="off-season"' "$ML_OUT/ncaa/fcs/index.html" && grep -q 'Off-season.' "$ML_OUT/ncaa/fcs/index.html" || ml08_fail "an off-season league must say so"
grep -q 'data-league="ncaa" data-league-state="active"' "$ML_OUT/index.html" || ml08_fail "the homepage overview must show one NCAA entry"
[[ "$(grep -c 'class="league-overview-item"' "$ML_OUT/index.html")" == "3" ]] || ml08_fail "the homepage overview must list exactly the top-level sections (NFL, CFL, NCAA)"
if grep -q 'data-league="ncaa-fbs"\|data-league="ncaa-fcs"' "$ML_OUT/index.html"; then ml08_fail "subdivisions must not have homepage overview entries"; fi
ml08_variant() { # NAME JQ: build a variant of the case with the homepage changed by JQ
  local ws="$WORK_DIR/case-leagues-$1"
  fixture_workspace "$ws" leagues
  jq "$2" "$ML_HOME" > "$ws/data/homepage.json"
  hugo -s "$ws" >> "$LOG_FILE" 2>&1 || ml08_fail "the $1 variant must build"
  echo "$ws/public"
}
QUIET="$(ml08_variant quiet '(.competitions[] | select(.id == "ncaa-fcs")) |= (.inSeason = true | .state = "quiet")')"
grep -q 'data-league-state="quiet"' "$QUIET/ncaa/fcs/index.html" && grep -q 'Quiet right now.' "$QUIET/ncaa/fcs/index.html" || ml08_fail "a quiet league must say so"
PAUSED="$(ml08_variant paused '(.competitions[] | select(.id == "cfl")) |= (.active = false | .state = "disabled")')"
grep -q 'Coverage paused.' "$PAUSED/cfl/index.html" || ml08_fail "a paused league with stories keeps its section and says so"
GONE="$(ml08_variant gone '(.competitions[] | select(.id == "ncaa-fcs")) |= (.active = false | .state = "disabled" | .section = false)')"
[[ ! -e "$GONE/ncaa/fcs/index.html" && ! -e "$GONE/ncaa/fcs/teams/montana/index.html" ]] || ml08_fail "a switched-off league without stories gets no section and no team pages"
check_internal_links "$GONE"

# Issue #394 (ML-16): the homepage overview has one entry per top-level
# section (the primary navigation's hierarchy): one NCAA entry linking to
# /ncaa/ with the parent's exported count and state, never FBS or FCS.
ml16_fail() { log "FAIL: ML-16: $*"; exit 1; }
overview() { tr -d '\n' < "$1/index.html" | grep -o '<ul class="league-overview-list">.*' | sed 's#</ul>.*##'; }
overview_ids() { overview "$1" | grep -o 'data-league="[^"]*"' | sed 's/data-league="//; s/"$//' | paste -sd, -; }
overview_entry() { # PUBLIC ID: the entry of ID, whitespace squeezed
  overview "$1" | grep -o "<li class=\"league-overview-item\" data-league=\"$2\"[^>]*>.*" | sed 's#</li>.*##' | tr -s ' '
}
expect_entry() { # PUBLIC ID STATE STORIES META
  local e; e="$(overview_entry "$1" "$2")"
  [[ "$e" == *"data-league-state=\"$3\" data-league-stories=\"$4\""* ]] || ml16_fail "$2 overview entry must be $3 with $4 stories: $e"
  [[ "$e" == *'class="league-overview-link" href="'"$(jq -r --arg id "$2" '.competitions[] | select(.id == $id) | .path' "$ML_HOME")"'"'* ]] || ml16_fail "$2 overview entry must link its section: $e"
  [[ "$e" == *"<span class=\"league-overview-meta\">$5</span>"* ]] || ml16_fail "$2 overview entry must read '$5': $e"
}
[[ "$(overview_ids "$ML_OUT")" == "nfl,cfl,ncaa" ]] || ml16_fail "the overview must list NFL, CFL, NCAA once each, got $(overview_ids "$ML_OUT")"
expect_entry "$ML_OUT" ncaa active 1 '1 story'
expect_entry "$ML_OUT" nfl active 2 '2 stories'
[[ "$(overview_ids "$GONE")" == "nfl,cfl,ncaa" ]] || ml16_fail "a switched-off subdivision must not change the overview"
expect_entry "$GONE" ncaa active 1 '1 story'
# A story in both subdivisions: FBS and FCS list it, NCAA counts it once.
DUP="$(ml08_variant dup '(.stories[] | select(.id == "league-case-alabama-coach") | .leagues) = ["ncaa-fbs", "ncaa-fcs"]
  | .leagues += [{"id": "ncaa-fcs", "stories": ["league-case-alabama-coach"], "latest": []}]
  | (.competitions[] | select(.id == "ncaa-fcs")) |= (.state = "active" | .stories = 1)')"
[[ "$(overview_ids "$DUP")" == "nfl,cfl,ncaa" ]] || ml16_fail "a cross-division story must not add subdivision entries"
expect_entry "$DUP" ncaa active 1 '1 story'
grep -q 'data-story="league-case-alabama-coach"' "$DUP/ncaa/fcs/index.html" || ml16_fail "FCS must still list its story"
# Both subdivisions without stories: the parent explains its state.
no_college='.leagues |= map(select(.id != "ncaa" and .id != "ncaa-fbs"))
  | (.competitions[] | select(.id == "ncaa-fbs" or .id == "ncaa")) |= (.stories = 0)'
OFF="$(ml08_variant off-season "$no_college"' | (.competitions[] | select(.id | startswith("ncaa"))) |= (.inSeason = false | .state = "off-season")')"
expect_entry "$OFF" ncaa off-season 0 'Off-season'
QUIET2="$(ml08_variant both-quiet "$no_college"' | (.competitions[] | select(.id | startswith("ncaa"))) |= (.inSeason = true | .state = "quiet")')"
expect_entry "$QUIET2" ncaa quiet 0 'Quiet right now'
for out in "$OFF" "$QUIET2"; do
  for page in ncaa ncaa/fbs ncaa/fcs; do [[ -f "$out/$page/index.html" ]] || ml16_fail "$page/ must stay reachable"; done
done
# A new top-level league registered for display appears without a template
# change, in the overview and the primary navigation.
NEW="$(ml08_variant new-league '.competitions += [{"id": "ufl", "name": "United Football League", "shortName": "UFL", "kind": "league",
  "path": "/ufl/", "section": true, "leagues": ["ufl"], "active": true, "inSeason": true, "state": "quiet", "stories": 0, "teams": 0}]')"
[[ "$(overview_ids "$NEW")" == "nfl,cfl,ncaa,ufl" ]] || ml16_fail "a new top-level league must join the overview, got $(overview_ids "$NEW")"
UFL_ENTRY="$(overview_entry "$NEW" ufl)"
[[ "$UFL_ENTRY" == *'data-league-state="quiet" data-league-stories="0"'* && "$UFL_ENTRY" == *'href="/ufl/"'* && "$UFL_ENTRY" == *'Quiet right now'* ]] \
  || ml16_fail "the UFL entry must link /ufl/ and say it is quiet: $UFL_ENTRY"
grep -q '<a href="/ufl/">UFL</a>' "$NEW/index.html" || ml16_fail "the primary navigation must list a new top-level league"
check_internal_links "$NEW"
# A snapshot without competitions index (legacy single-league mode) keeps the
# generic homepage: no overview, no league entries.
LEGACY="$(ml08_variant legacy 'del(.competitions, .leagues)')"
if grep -q 'league-overview' "$LEGACY/index.html"; then ml16_fail "a snapshot without competitions must render no league overview"; fi
# Issue #562: the generic homepage opens on the Top stories rotator (the
# old league-named intro sentence is gone); the rotator stays the proof
# that the ordinary homepage renders without the competitions index.
grep -q 'data-featured-rotator' "$LEGACY/index.html" || ml16_fail "a snapshot without competitions must keep the generic Top stories homepage"
for out in "$ML_OUT" "$DUP" "$OFF" "$QUIET2"; do check_internal_links "$out"; done
log "PASS: ML-16 homepage overview shows one entry per top-level section"
ML_STALE="$WORK_DIR/case-leagues-stale"
HUGO_PARAMS_LEAGUE_STALEHOURS=1 hugo -s "$ML_WS" --destination "$ML_STALE" >> "$LOG_FILE" 2>&1 || ml08_fail "the stale variant must build"
grep -q 'data-league-state="stale"' "$ML_STALE/ncaa/fbs/index.html" || ml08_fail "a section without a recent article must say so"
if grep -q 'data-league-state="stale"' "$ML_OUT/ncaa/fbs/index.html"; then ml08_fail "a fresh section must not be marked stale"; fi

check_internal_links "$ML_OUT"
log "PASS: ML-08 league sections ($link_checks internal links checked in the leagues build)"

# =============================================================================
# Issue #403 / UX-02: conference directories as conference cards
# =============================================================================
# One card component for every league: names, short labels, divisions and
# counts come from the competitions index and the snapshot teams.
ux02_fail() { log "FAIL: UX-02: $*"; exit 1; }
log "TEST: UX-02 conference cards (counts, division links, accents, empty and long conferences)"
card() { # PUBLIC PAGE CONF: the card of CONF on PAGE, one line, spaces squeezed
  tr -d '\n' < "$1/$2/index.html" | grep -o "<li class=\"conference-card [^\"]*\" data-conference=\"$3\".*" | sed 's#</article>.*##' | tr -s ' '
}
NFL_CONFS="$ML_OUT/nfl/conferences/index.html"
[[ "$(grep -c '<li class="conference-card ' "$NFL_CONFS")" == "2" ]] || ux02_fail "the NFL directory must render two conference cards"
if grep -q 'teams-link' "$NFL_CONFS"; then ux02_fail "the directory must not reuse team rows"; fi
AFC="$(card "$ML_OUT" nfl/conferences afc)"
[[ "$AFC" == *'conference-card-red'* && "$AFC" == *'<p class="conference-card-label">AFC</p>'* ]] || ux02_fail "the AFC card needs its label and red accent: $AFC"
[[ "$AFC" == *'<a href="/nfl/conferences/afc/">American Football Conference</a>'* ]] || ux02_fail "the AFC card must link its conference page: $AFC"
[[ "$AFC" == *'<span>1 team</span><span>4 divisions</span>'* ]] || ux02_fail "the AFC card must count its teams and divisions: $AFC"
[[ "$AFC" == *'<a href="/nfl/conferences/afc/#nfl-afc-west">AFC West</a>'* ]] || ux02_fail "a division with teams must link its anchor: $AFC"
[[ "$AFC" == *'<li><span>AFC East</span></li>'* ]] || ux02_fail "a division without teams is plain text (no dead anchor): $AFC"
NFC="$(card "$ML_OUT" nfl/conferences nfc)"
[[ "$NFC" == *'conference-card-blue'* && "$NFC" == *'<p class="conference-card-label">NFC</p>'* ]] || ux02_fail "the NFC card needs its label and blue accent: $NFC"
# No nested interactive elements: a card's links never contain another link.
if tr -d '\n' < "$NFL_CONFS" | grep -qE '<a [^>]*>[^<]*(<[^/a][^>]*>[^<]*)*<a '; then ux02_fail "a card must not nest links"; fi
SEC="$(card "$ML_OUT" ncaa/fbs/conferences sec)"
[[ "$SEC" == *'conference-card-neutral'* && "$SEC" == *'<span>1 team</span></p>'* ]] || ux02_fail "a college conference uses the same card, neutral, without divisions: $SEC"
[[ "$SEC" != *'conference-card-label'* && "$SEC" != *'conference-card-divisions'* ]] || ux02_fail "a conference without short label or divisions renders neither: $SEC"
# A full NFL (four teams per division): every division links its anchor,
# and every anchor exists on the conference page.
FULL="$(ml08_variant full-nfl '.teams += [.competitions[] | select(.id == "nfl") | .conferences[] | .id as $conf | .divisions[] | .id as $div
  | range(4) | {slug: "\($div)-team-\(.)", name: "\($div) team \(.)", shortName: "T\(.)", abbreviation: "T\(.)", league: "nfl", conference: $conf, divisionId: $div, stories: 0}]
  | .teams |= map(select(.slug != "chiefs" and .slug != "detroit-lions"))')"
for conf in afc nfc; do
  c="$(card "$FULL" nfl/conferences "$conf")"
  [[ "$c" == *'<span>16 teams</span><span>4 divisions</span>'* ]] || ux02_fail "a full $conf card must count 16 teams and 4 divisions: $c"
  [[ "$(grep -o "href=\"/nfl/conferences/$conf/#nfl-$conf-[a-z]*\"" <<< "$c" | sort -u | wc -l | tr -d ' ')" == "4" ]] || ux02_fail "a full $conf card must link its four divisions: $c"
done
check_internal_links "$FULL"
# An empty conference with a long name, and a league with many conferences:
# readable cards, no fake teams, no dead links.
LONG_NAME="The Extraordinarily Long Intercollegiate Athletic Football Conference of the Northern Plains"
MANY="$(ml08_variant many-conferences '(.competitions[] | select(.id == "ncaa-fbs") | .conferences) += [
  {"id": "long", "name": "'"$LONG_NAME"'", "shortName": "ELIAFCNP"},
  {"id": "acc", "name": "Atlantic Coast Conference"}, {"id": "big-ten", "name": "Big Ten Conference"}]')"
[[ "$(grep -c '<li class="conference-card ' "$MANY/ncaa/fbs/conferences/index.html")" == "4" ]] || ux02_fail "every configured conference gets a card"
LONG="$(card "$MANY" ncaa/fbs/conferences long)"
[[ "$LONG" == *"<a href=\"/ncaa/fbs/conferences/long/\">$LONG_NAME</a>"* && "$LONG" == *'<span>0 teams</span>'* && "$LONG" == *'No teams configured yet.'* ]] \
  || ux02_fail "an empty conference with a long name must still read clearly: $LONG"
check_internal_links "$MANY"
grep -q '^\.conference-cards {' "$SRC_WEB_DIR/assets/css/main.css" || ux02_fail "the conference card styles must exist"
log "PASS: UX-02 conference cards"

# =============================================================================
# Issue #404 / UX-03: conference detail pages and division team grids
# =============================================================================
ux03_fail() { log "FAIL: UX-03: $*"; exit 1; }
log "TEST: UX-03 conference pages (header, division grid, anchors, separate news, no divisions, empty, long names)"
block() { tr -d '\n' < "$1" | grep -o "<section class=\"page-block $2.*" | sed 's#</section> *<section class="page-block.*##; s#<div class="page-block no-content.*##' | tr -s ' '; }
for conf in afc nfc; do
  page="$FULL/nfl/conferences/$conf/index.html"
  head="$(tr -d '\n' < "$page" | grep -o '<header class="page-header conference-header">.*</header>' | sed 's#</header>.*#</header>#' | tr -s ' ')"
  [[ "$head" == *'<span>16 teams</span><span>4 divisions</span><span>0 current stories</span>'* ]] || ux03_fail "the $conf header must count its teams, divisions and stories: $head"
  [[ "$head" == *'National Football League'* && "$head" == *'<a href="/nfl/conferences/">All NFL conferences</a>'* ]] || ux03_fail "the $conf header needs its league context and a link back to the conferences: $head"
  dir="$(block "$page" page-directory)"
  [[ "$dir" == *'<h2 id="conference-teams-heading">Teams by division</h2>'* ]] || ux03_fail "the $conf directory is headed by its divisions, not the conference again: $dir"
  [[ "$dir" == *'<div class="teams-divisions" data-divisions="4">'* ]] || ux03_fail "the $conf directory must be one grid of four divisions"
  for div in east north south west; do
    n="$(grep -o "<section class=\"teams-division\" id=\"nfl-$conf-$div\".*" <<< "$dir" | sed 's#</section>.*##' | grep -o 'class="teams-link"' | wc -l | tr -d ' ')"
    [[ "$n" == "4" ]] || ux03_fail "$conf $div must list its four teams (got $n)"
  done
  [[ "$(grep -o 'class="teams-link" href="[^"]*"' <<< "$dir" | sort | uniq -d)" == "" && "$(grep -o 'class="teams-link"' <<< "$dir" | wc -l | tr -d ' ')" == "16" ]] || ux03_fail "the $conf directory must list 16 distinct teams"
  [[ -z "$(grep -o ' id="[^"]*"' "$page" | sort | uniq -d)" ]] || ux03_fail "the $conf page has duplicate IDs"
  # Every division anchor of the UX-02 card resolves on this page.
  for a in $(grep -o "href=\"/nfl/conferences/$conf/#[^\"]*\"" "$FULL/nfl/conferences/index.html" | sed 's/.*#//; s/"$//'); do
    grep -q " id=\"$a\"" "$page" || ux03_fail "the card anchor #$a has no target on the $conf page"
  done
  grep -q 'class="page-block no-content"' "$page" && ! grep -q 'class="story-card' "$page" || ux03_fail "a conference without stories shows the empty state, never fake cards"
done
# News is its own block after the directory, with only the conference's stories.
AFC_PAGE="$ML_OUT/nfl/conferences/afc/index.html"
news="$(block "$AFC_PAGE" ranked-stories)"
[[ "$news" == *'<h2 id="conference-stories-heading">Top AFC stories</h2>'* && "$news" == *'data-story="league-case-chiefs-extension"'* ]] || ux03_fail "the AFC news block must list its ranked stories: $news"
[[ "$(block "$AFC_PAGE" page-directory)" != *'story-card'* ]] || ux03_fail "stories must not sit inside the team directory"
# A conference without divisions: one undivided team grid, headed "Teams".
SEC_PAGE="$ML_OUT/ncaa/fbs/conferences/sec/index.html"
sec="$(block "$SEC_PAGE" page-directory)"
[[ "$sec" == *'<h2 id="conference-teams-heading">Teams</h2>'* && "$sec" == *'teams-undivided'* && "$sec" != *'teams-division-name'* ]] || ux03_fail "a conference without divisions lists its teams in one grid: $sec"
grep -q '<a href="/ncaa/fbs/conferences/">All FBS conferences</a>' "$SEC_PAGE" || ux03_fail "a college conference links back to its conferences"
# Teams outside the conference's divisions follow as "Other teams".
OTHER="$(ml08_variant other-teams '.teams |= map(if .slug == "chiefs" then .divisionId = "unknown" else . end)
  | .teams += [{slug: "east-team", name: "East Team", shortName: "East", abbreviation: "EST", league: "nfl", conference: "afc", divisionId: "afc-east", stories: 0}]')"
grep -q '<h3 class="teams-division-name" id="nfl-afc-other-name">Other teams</h3>' "$OTHER/nfl/conferences/afc/index.html" || ux03_fail "a team without a known division is listed as Other teams"
# An empty conference with a long name renders its header and the empty state.
LONG_PAGE="$MANY/ncaa/fbs/conferences/long/index.html"
grep -q "<h1 class=\"content-title\" id=\"conference-heading\">$LONG_NAME</h1>" "$LONG_PAGE" && grep -q '<span>0 teams</span>' "$LONG_PAGE" || ux03_fail "an empty conference with a long name keeps its header"
! grep -q 'page-directory' "$LONG_PAGE" && grep -q 'class="page-block no-content"' "$LONG_PAGE" || ux03_fail "an empty conference has no directory and shows the empty state"
grep -q '^\.conference-directory \.teams-divisions {' "$SRC_WEB_DIR/assets/css/main.css" || ux03_fail "the division grid styles must exist"
log "PASS: UX-03 conference pages"

# =============================================================================
# Issue #405 / UX-04: separate FBS and FCS team and conference directories
# =============================================================================
ux04_fail() { log "FAIL: UX-04: $*"; exit 1; }
log "TEST: UX-04 NCAA directories (FBS/FCS sections, independents, no mixing, jump links, empty and paused children)"
# PAGE CHILD: the section of CHILD on PAGE, one line, spaces squeezed.
subdivision() { tr -d '\n' < "$1" | grep -o "<section class=\"teams-subdivision\" id=\"$2\".*" | sed 's#</section> *<section class="teams-subdivision".*##' | tr -s ' '; }
# Both subdivisions have independents: a shared conference ID and a similar
# name must never pull a team into the other subdivision.
IND="$(ml08_variant independents '(.competitions[] | select(.id == "ncaa-fbs") | .conferences) += [{"id": "independent", "name": "FBS Independents"}]
  | (.competitions[] | select(.id == "ncaa-fcs") | .conferences) += [{"id": "independent", "name": "FCS Independents"}]
  | .teams += [{slug: "notre-dame", name: "Notre Dame Fighting Irish", short_name: "Notre Dame", abbreviation: "ND", league: "ncaa-fbs", conference: "independent"},
              {slug: "tarleton", name: "Tarleton State Texans", short_name: "Tarleton", abbreviation: "TAR", league: "ncaa-fcs", conference: "independent"}]')"
NCAA_TEAMS="$IND/ncaa/teams/index.html"
[[ "$(grep -o '<section class="teams-subdivision" id="[^"]*"' "$NCAA_TEAMS" | sed 's/.*id="//; s/"$//' | tr '\n' ' ')" == "ncaa-fbs-teams ncaa-fcs-teams " ]] \
  || ux04_fail "/ncaa/teams/ must have an FBS then an FCS section"
FBS="$(subdivision "$NCAA_TEAMS" ncaa-fbs-teams)"
FCS="$(subdivision "$NCAA_TEAMS" ncaa-fcs-teams)"
[[ "$FBS" == *'<h2 class="teams-subdivision-name" id="ncaa-fbs-teams-name"><span class="teams-subdivision-label">FBS</span> <span class="teams-subdivision-full">NCAA Division I Football Bowl Subdivision</span></h2>'* ]] \
  || ux04_fail "the FBS section needs its label and expanded name as its heading: $FBS"
[[ "$FBS" == *'<span>2 teams</span><a href="/ncaa/fbs/teams/">All FBS teams</a>'* && "$FCS" == *'<span>2 teams</span><a href="/ncaa/fcs/teams/">All FCS teams</a>'* ]] \
  || ux04_fail "each subdivision must count its teams and link its own directory"
[[ "$FBS" == *'<h3 class="teams-conference-name"><a href="/ncaa/fbs/conferences/independent/">FBS Independents</a></h3>'* && "$FCS" == *'<h3 class="teams-conference-name"><a href="/ncaa/fcs/conferences/independent/">FCS Independents</a></h3>'* ]] \
  || ux04_fail "each subdivision lists its own independents one level below its heading"
for t in alabama notre-dame; do [[ "$FBS" == *"href=\"/ncaa/fbs/teams/$t/\""* && "$FCS" != *"/teams/$t/"* ]] || ux04_fail "$t must be listed in FBS only"; done
for t in montana tarleton; do [[ "$FCS" == *"href=\"/ncaa/fcs/teams/$t/\""* && "$FBS" != *"/teams/$t/"* ]] || ux04_fail "$t must be listed in FCS only"; done
[[ "$(grep -o 'class="teams-link" href="[^"]*"' "$NCAA_TEAMS" | sort | uniq -d)" == "" && "$(grep -c 'class="teams-link"' "$NCAA_TEAMS")" == "4" ]] \
  || ux04_fail "every NCAA team must appear exactly once"
[[ -z "$(grep -o ' id="[^"]*"' "$NCAA_TEAMS" | sort | uniq -d)" ]] || ux04_fail "/ncaa/teams/ has duplicate IDs"
# Jump links: plain anchors to the directory and each subdivision section.
JUMP="$(tr -d '\n' < "$NCAA_TEAMS" | grep -o '<nav class="subdivision-nav".*' | sed 's#</nav>.*##' | tr -s ' ')"
[[ "$JUMP" == *'<a href="#teams-directory">All teams</a>'*'<a href="#ncaa-fbs-teams" title="NCAA Division I Football Bowl Subdivision">FBS</a>'*'<a href="#ncaa-fcs-teams" title="NCAA Division I Football Championship Subdivision">FCS</a>'* ]] \
  || ux04_fail "/ncaa/teams/ needs All teams / FBS / FCS links: $JUMP"
for a in $(grep -o 'href="#[^"]*"' <<< "$JUMP" | sed 's/href="#//; s/"$//'); do grep -q " id=\"$a\"" "$NCAA_TEAMS" || ux04_fail "the jump link #$a has no target"; done
# The all-football index nests the same hierarchy under its NCAA heading.
[[ "$(tr -d '\n' < "$IND/teams/index.html" | grep -o '<h[2-4] class="teams-[a-z]*-name"[^>]*>' | sed -n '/teams-ncaa-heading/,$p' | grep -o '<h[2-4] class="teams-[a-z]*-name"' | sed 's/ class="teams-/:/; s/-name"//' | tr '\n' ' ')" \
  == '<h2:league <h3:subdivision <h4:conference <h4:conference <h3:subdivision <h4:conference <h4:conference ' ]] || ux04_fail "/teams/ must nest NCAA > subdivision > conference headings"
# Leagues without child leagues keep their directory unchanged.
for page in nfl/teams cfl/teams ncaa/fbs/teams ncaa/fcs/teams nfl/conferences ncaa/fbs/conferences; do
  if grep -q 'teams-subdivision\|subdivision-nav' "$IND/$page/index.html"; then ux04_fail "$page/ must not render subdivision sections"; fi
done
grep -q 'href="/ncaa/fcs/teams/tarleton/"' "$IND/ncaa/fcs/teams/index.html" && ! grep -q 'notre-dame' "$IND/ncaa/fcs/teams/index.html" || ux04_fail "the FCS directory lists only FCS teams"
# The NCAA conference directory: the same two sections of conference cards,
# whose links stay under each subdivision.
NCAA_CONFS="$IND/ncaa/conferences/index.html"
[[ "$(grep -o '<section class="teams-subdivision" id="[^"]*"' "$NCAA_CONFS" | sed 's/.*id="//; s/"$//' | tr '\n' ' ')" == "ncaa-fbs-conferences ncaa-fcs-conferences " ]] \
  || ux04_fail "/ncaa/conferences/ must have an FBS then an FCS section"
FBS_C="$(subdivision "$NCAA_CONFS" ncaa-fbs-conferences)"
FCS_C="$(subdivision "$NCAA_CONFS" ncaa-fcs-conferences)"
[[ "$FBS_C" == *'<span>2 conferences</span><a href="/ncaa/fbs/conferences/">All FBS conferences</a>'* && "$FBS_C" == *'<h3 class="conference-card-name" id="conference-card-ncaa-fbs-independent"><a href="/ncaa/fbs/conferences/independent/">FBS Independents</a></h3>'* ]] \
  || ux04_fail "the FBS conferences section must count and link its own conferences: $FBS_C"
[[ "$FCS_C" == *'href="/ncaa/fcs/conferences/independent/">FCS Independents</a>'* && "$FCS_C" != *'/ncaa/fbs/'* && "$FBS_C" != *'/ncaa/fcs/'* ]] \
  || ux04_fail "conference cards must not mix subdivisions"
grep -q '<a href="/ncaa/conferences/">Conferences</a>' "$IND/ncaa/index.html" || ux04_fail "the NCAA section must link its conference directory"
[[ "$(tr -d '\n' < "$IND/index.html" | grep -o '<nav class="site-nav".*</nav>' | sed 's#</nav>.*##')" == "$ML_NAV" ]] || ux04_fail "the primary navigation must stay one NCAA entry, unchanged"
check_internal_links "$IND"
# A child without teams, or switched off without a section, says so.
NOFCS="$(ml08_variant no-fcs-teams '.teams |= map(select(.slug != "montana"))')"
[[ "$(subdivision "$NOFCS/ncaa/teams/index.html" ncaa-fcs-teams)" == *'<span>0 teams</span>'*'No FCS teams are configured yet.'* ]] || ux04_fail "an FCS without teams must say so"
PAUSED="$GONE/ncaa/teams/index.html"
[[ "$(subdivision "$PAUSED" ncaa-fcs-teams)" == *'data-league-state="disabled">FCS coverage is paused'* ]] || ux04_fail "a switched-off FCS must say its coverage is paused"
[[ "$(subdivision "$PAUSED" ncaa-fbs-teams)" == *'href="/ncaa/fbs/teams/alabama/"'* ]] || ux04_fail "FBS must stay listed when FCS is switched off"
if grep -q 'ncaa-fcs' "$GONE/ncaa/conferences/index.html"; then ux04_fail "a switched-off FCS has no conference section"; fi
check_internal_links "$GONE"
grep -q '^\.teams-subdivision-header {' "$SRC_WEB_DIR/assets/css/main.css" || ux04_fail "the subdivision styles must exist"
log "PASS: UX-04 NCAA directories"

# =============================================================================
# Issue #406 / UX-05: team directory search and filters
# =============================================================================
# The markup contract of web/assets/js/team-directory.js on the rendered
# directories. Its pure helpers (normalization, matching, filter
# combinations) run under `node --test`; the browser behaviour on the
# complete directory is tests/visual/team-directory.spec.mjs.
ux05_fail() { log "FAIL: UX-05: $*"; exit 1; }
log "TEST: UX-05 team directory search and filters (hidden controls, stable filter IDs, entries, local script)"
command -v node > /dev/null || ux05_fail "node is required for the team directory unit tests"
# Files, not the directory: Node before 22 does not expand a directory
# argument of --test.
if ! node --test "$REPO_ROOT"/tests/js/*.test.mjs > "$WORK_DIR/ux05-node.log" 2>&1; then
  cat "$WORK_DIR/ux05-node.log" >&2
  ux05_fail "tests/js unit tests failed (node $(node --version))"
fi
cat "$WORK_DIR/ux05-node.log" >> "$LOG_FILE"
# FORM: the team filter form of a page, one line, spaces squeezed.
team_form() { tr -d '\n' < "$1" | grep -o '<form class="team-filter".*</form>' | sed 's#</form>.*#</form>#' | tr -s ' '; }
NCAA_FORM="$(team_form "$NCAA_TEAMS")"
[[ "$NCAA_FORM" == *'<form class="team-filter" data-team-filter role="search" aria-label="Search and filter teams" hidden>'* ]] \
  || ux05_fail "the controls must be a labelled search form, hidden until the script runs: $NCAA_FORM"
# Every control has a label pointing at it.
for id in $(grep -o ' id="teams-filter-[a-z]*"' <<< "$NCAA_FORM" | sed 's/ id="//; s/"$//'); do
  [[ "$NCAA_FORM" == *"<label for=\"$id\">"* ]] || ux05_fail "control $id has no label"
done
[[ "$NCAA_FORM" == *'<label for="teams-filter-search">Search teams</label>'*'<label for="teams-filter-league">Subdivision</label>'*'<label for="teams-filter-conference">Conference</label>'*'<button class="team-filter-reset" type="reset">Clear</button>'*'data-team-filter-count role="status"'* ]] \
  || ux05_fail "/ncaa/teams/ needs search, subdivision, conference, clear and a live count: $NCAA_FORM"
# Stable IDs: subdivisions by league ID, conferences scoped by league, so the
# two independents never share a value.
[[ "$NCAA_FORM" == *'<option value="ncaa-fbs" data-leagues="ncaa-fbs"'*'>FBS</option>'*'<option value="ncaa-fcs" data-leagues="ncaa-fcs"'*'>FCS</option>'* ]] \
  || ux05_fail "the subdivision options must use league IDs in registry order"
[[ "$NCAA_FORM" == *'<optgroup label="FBS" data-league="ncaa-fbs">'*'<option value="ncaa-fbs/independent" data-league="ncaa-fbs">FBS Independents</option>'*'</optgroup>'*'<optgroup label="FCS" data-league="ncaa-fcs">'*'<option value="ncaa-fcs/independent" data-league="ncaa-fcs">FCS Independents</option>'* ]] \
  || ux05_fail "conference options must be grouped and scoped by subdivision: $NCAA_FORM"
[[ "$(grep -o '<option value="[^"][^"]*"' <<< "$NCAA_FORM" | sort | uniq -d)" == "" ]] || ux05_fail "filter option values must be unique"
# Entries: every team keeps its link and carries its terms, league and
# league-scoped conference; each subdivision's teams are of that league.
[[ "$(grep -c '<li data-team ' "$NCAA_TEAMS")" == "$(grep -c 'class="teams-link"' "$NCAA_TEAMS")" ]] || ux05_fail "every listed team must be a filterable entry"
grep -q '<li data-team data-terms="Notre Dame Fighting Irish|ND|Notre Dame" data-league="ncaa-fbs" data-conference="ncaa-fbs/independent">' "$NCAA_TEAMS" \
  || ux05_fail "an entry must carry its name, abbreviation, short name, league and scoped conference"
[[ "$FBS" != *'data-league="ncaa-fcs"'* && "$FCS" != *'data-league="ncaa-fbs"'* ]] || ux05_fail "a subdivision section must only hold its own teams"
[[ "$(tr -d '\n' < "$NCAA_TEAMS" | grep -o '<section class="teams-subdivision" id="[^"]*" [^>]*data-team-group' | wc -l | tr -d ' ')" == "2" ]] \
  || ux05_fail "subdivision sections must be filterable groups"
grep -q '<div class="teams-conference" id="ncaa-fcs-independent" data-team-group>' "$NCAA_TEAMS" || ux05_fail "conference blocks must be filterable groups"
# Single-league directories only offer the filters that choose something.
NFL_FORM="$(team_form "$IND/nfl/teams/index.html")"
[[ "$NFL_FORM" != *'data-team-filter-league'* && "$NFL_FORM" == *'<option value="nfl/afc" data-league="nfl">American Football Conference (AFC)</option>'* ]] \
  || ux05_fail "/nfl/teams/ offers conferences but no league choice: $NFL_FORM"
CFL_FORM="$(team_form "$IND/cfl/teams/index.html")"
[[ -n "$CFL_FORM" && "$CFL_FORM" != *'<select'* ]] || ux05_fail "/cfl/teams/ (no conferences with teams) offers the search only"
ALL_FORM="$(team_form "$IND/teams/index.html")"
[[ "$ALL_FORM" == *'<option value="">All leagues</option>'*'<option value="nfl" data-leagues="nfl">NFL</option>'*'<option value="cfl" data-leagues="cfl">CFL</option>'*'<option value="ncaa" data-leagues="ncaa-fbs ncaa-fcs">NCAA</option>'*'>NCAA FBS</option>'*'>NCAA FCS</option>'* ]] \
  || ux05_fail "/teams/ must filter by league, with NCAA and each subdivision: $ALL_FORM"
grep -q '<div class="teams-directory" id="teams-directory" data-team-directory>' "$IND/teams/index.html" || ux05_fail "/teams/ needs one filterable directory"
# Single-league (no competitions) snapshots keep a searchable directory.
LEGACY_FORM="$(team_form "$TEAMS_OUT/teams/index.html")"
[[ -n "$LEGACY_FORM" && "$LEGACY_FORM" != *'<select'* ]] || ux05_fail "a single-league /teams/ offers the search only"
grep -q '<li data-team data-terms="Kansas City Chiefs|KC|Chiefs">' "$TEAMS_OUT/teams/index.html" || ux05_fail "single-league entries carry their terms"
# The script: local, minified, fingerprinted with integrity, only on the
# directories, with no network access or HTML injection.
for page in "$IND/teams/index.html" "$NCAA_TEAMS" "$IND/nfl/teams/index.html" "$TEAMS_OUT/teams/index.html"; do
  grep -q '<script src="/js/team-directory\.min\.[0-9a-f]*\.js" integrity="sha256-[^"]*" defer></script>' "$page" || ux05_fail "$page must load the fingerprinted team directory script"
done
for page in "$IND/index.html" "$IND/nfl/index.html" "$IND/ncaa/fbs/conferences/independent/index.html"; do
  if grep -q 'team-directory' "$page"; then ux05_fail "$page must not load the team directory script"; fi
done
if grep -nE 'https?:|fetch\(|XMLHttpRequest|sendBeacon|innerHTML|insertAdjacentHTML|localStorage|document\.cookie' "$SRC_WEB_DIR/assets/js/team-directory.js"; then
  ux05_fail "the team directory script must not use the network, storage or HTML injection"
fi
grep -q '^\[data-team-directory\] \[hidden\]\[hidden\] {' "$SRC_WEB_DIR/assets/css/main.css" || ux05_fail "filtered entries must be hidden whatever their display rule"
check_internal_links "$IND"
log "PASS: UX-05 team directory search and filters"

# =============================================================================
# Issue #564 / HS-RD-07: searchable directory with aliases
# =============================================================================
# The directory search index must include the conf/teams/ aliases: the
# snapshot team entries carry them as a sorted, deduplicated `aliases` list
# (Go: domain.sortedAliases, the snapshotcontract Team), and team-list.html
# appends them to data-terms after the name, abbreviation and short name.
# Browsers test the search behaviour and the no-JS list in
# tests/visual/team-directory.spec.mjs; here the rendered index contract.
rd07_fail() { log "FAIL: HS-RD-07: $*"; exit 1; }
log "TEST: HS-RD-07 team directory alias terms"
RD07_WS="$WORK_DIR/case-rd07"
fixture_workspace "$RD07_WS" teams
jq '.teams |= map(if .slug == "chiefs" then . + {aliases: ["kc", "kansascity"]} else . end)' \
  "$RD07_WS/data/homepage.json" > "$RD07_WS/data/homepage.json.tmp" \
  && mv "$RD07_WS/data/homepage.json.tmp" "$RD07_WS/data/homepage.json" \
  || rd07_fail "the alias fixture must be written"
RD07_OUT="$WORK_DIR/case-rd07-out"
if ! hugo -s "$RD07_WS" --destination "$RD07_OUT" >> "$LOG_FILE" 2>&1; then
  rd07_fail "the aliased directory snapshot must build"
fi
grep -q '<li data-team data-terms="Kansas City Chiefs|KC|Chiefs|kc|kansascity"' "$RD07_OUT/teams/index.html" \
  || rd07_fail "the entry must append the snapshot aliases to its searchable terms"
grep -q '<li data-team data-terms="Dallas Cowboys|DAL|Cowboys"' "$RD07_OUT/teams/index.html" \
  || rd07_fail "a team without aliases must keep its name, abbreviation and short name only"
# The alias terms are inert markup: the entry link, league and count are
# unchanged, so the directory works without the script.
grep -q '<a class="teams-link" href="/teams/chiefs/">' "$RD07_OUT/teams/index.html" \
  || rd07_fail "the aliased entry must keep its canonical team link"
check_internal_links "$RD07_OUT"
log "PASS: HS-RD-07 team directory alias terms"

# =============================================================================
# Issue #565 / HS-RD-08: global search over teams and stories
# =============================================================================
# The global search dialog (web/layouts/partials/search-dialog.html,
# web/assets/js/global-search.js) reads the same public index as the
# archive search, extended with teams (n/u/a/al/l) and story league and
# source chips (lg/src). Browsers test the dialog behaviour (Cmd/Ctrl+K,
# grouping, keyboard navigation, hostile text) in
# tests/visual/global-search.spec.mjs and tests/js/global-search.test.mjs;
# here the rendered index and script contract.
rd08_fail() { log "FAIL: HS-RD-08: $*"; exit 1; }
log "TEST: HS-RD-08 global search index and dialog"
RD08_WS="$WORK_DIR/case-rd08"
fixture_workspace "$RD08_WS" leagues
RD08_OUT="$WORK_DIR/case-rd08-out"
if ! hugo -s "$RD08_WS" --destination "$RD08_OUT" >> "$LOG_FILE" 2>&1; then
  rd08_fail "the global search snapshot must build"
fi
RD08_INDEX="$RD08_OUT/search/index.json"
[[ -f "$RD08_INDEX" ]] || rd08_fail "the site must publish /search/index.json"
# Counts and caps: the index reports its own sizes and never exceeds the
# configured bounds ([params.search] maxEntries / maxTeams).
jq -e '(.count == (.entries | length)) and (.teamCount == (.teams | length))
       and (.count <= .maxEntries) and (.teamCount <= .maxTeams)' "$RD08_INDEX" > /dev/null \
  || rd08_fail "the index counts must match its arrays and respect the caps"
# Story entries keep the archive contract (t/s/m) and add the dialog chips
# (at publication time, lg league, src publisher) and the snapshot story
# ID (i) that issue #567 bookmarks resolve against. Every key is one of the
# seven public fields — no article body, no publisher URLs, no internal IDs.
jq -e '(([.entries[] | keys] | add | unique) - ["t","s","m","at","lg","src","i"] | length) == 0' "$RD08_INDEX" > /dev/null \
  || rd08_fail "story entries must carry only the public fields t, s, m, at, lg, src, i"
# Team entries: name and canonical URL are required; abbreviation, aliases
# and league label are optional but when present must be text.
jq -e 'all(.teams[]; (.n | type == "string") and (.u | type == "string" and startswith("/"))
         and ((.a? // "x") | type == "string") and ((.al? // ["x"]) | type == "array")
         and ((.l? // "x") | type == "string"))' "$RD08_INDEX" > /dev/null \
  || rd08_fail "team entries must carry a name, a site-rooted URL and text-only optional fields"
# The dialog resolves the ambiguous "Miami" case client-side; the index
# must at least keep every team's own canonical URL unique per slug.
jq -e '[.teams[].u] | length == (unique | length)' "$RD08_INDEX" > /dev/null \
  || rd08_fail "two teams must not share one URL"
# Public data only: no demo markers, no absolute URLs, no secrets.
if grep -qE 'example\.com|seed-run-|summary|token|password|https?://' "$RD08_INDEX"; then
  rd08_fail "the index must carry public fields only (no bodies, URLs or markers)"
fi
# Bounded download: the fixture index stays far below any realistic limit.
RD08_SIZE=$(wc -c < "$RD08_INDEX" | tr -d ' ')
[[ "$RD08_SIZE" -lt 65536 ]] || rd08_fail "the fixture index is $RD08_SIZE bytes (must stay under 64 KiB)"
# The dialog renders hidden on every page and the script is fingerprinted.
for page in "$RD08_OUT/index.html" "$RD08_OUT/stories/index.html" "$RD08_OUT/teams/index.html"; do
  grep -q '<div class="search-dialog" data-search-dialog data-search-index="/search/index.json" data-stories-base="/stories/" hidden>' "$page" \
    || rd08_fail "$page must render the search dialog hidden"
  grep -qE '<script src="/js/global-search\.min\.[0-9a-f]+\.js" integrity="sha256-[^"]+" defer></script>' "$page" \
    || rd08_fail "$page must load the fingerprinted global search script"
done
# The Search control stays a plain link (no-JS fallback to the archive) and
# the dialog script never touches storage, cookies or HTML injection.
grep -q '<a class="nav-action" href="/stories/" data-search-open aria-label="Search teams and stories">Search</a>' "$RD08_OUT/index.html" \
  || rd08_fail "the masthead Search control must keep its archive href and the dialog hook"
if grep -nE 'innerHTML|insertAdjacentHTML|document\.write|localStorage|sessionStorage|document\.cookie|https?://' "$SRC_WEB_DIR/assets/js/global-search.js"; then
  rd08_fail "the global search script must not use HTML injection, storage or absolute URLs"
fi
check_internal_links "$RD08_OUT"
log "PASS: HS-RD-08 global search index and dialog"

# =============================================================================
# Issue #566 / HS-RD-09: Following and My teams with local preferences
# =============================================================================
# The follow stars (web/layouts/partials/follow-star.html) and the merged
# feed (web/layouts/following/, web/assets/js/following.js) store the
# followed team slugs on the device through assets/js/prefs.js — no
# account, no server writes. The feed reads the bounded public index
# /following/index.json (story i/s/t/at/lg/ts plus team s/n/l), fetched on
# first use only. Browsers test the behaviour (stars, the sidebar panel,
# deduplication, the league filter, blocked storage) in
# tests/visual/following.spec.mjs and tests/js/following.test.mjs; here
# the rendered index and markup contract.
rd09_fail() { log "FAIL: HS-RD-09: $*"; exit 1; }
log "TEST: HS-RD-09 following feed index and markup"
RD09_WS="$WORK_DIR/case-rd09"
fixture_workspace "$RD09_WS" leagues
RD09_OUT="$WORK_DIR/case-rd09-out"
if ! hugo -s "$RD09_WS" --destination "$RD09_OUT" >> "$LOG_FILE" 2>&1; then
  rd09_fail "the following snapshot must build"
fi
RD09_INDEX="$RD09_OUT/following/index.json"
[[ -f "$RD09_INDEX" ]] || rd09_fail "the site must publish /following/index.json"
# Counts and caps: the index reports its own sizes and never exceeds the
# configured bounds ([params.following] maxStories / maxTeams).
jq -e '(.count == (.stories | length)) and (.teamCount == (.teams | length))
       and (.count <= .maxStories) and (.teamCount <= .maxTeams)' "$RD09_INDEX" > /dev/null \
  || rd09_fail "the index counts must match its arrays and respect the caps"
# Story entries carry the merge contract only: story ID (the dedup key),
# slug, title, time, league, team slugs and the compact image projection
# (issue #636, "im" — the HS-042 block below pins its shape) — never an
# article body.
jq -e '(([.stories[] | keys] | add | unique) - ["i","s","t","at","lg","ts","im"] | length) == 0' "$RD09_INDEX" > /dev/null \
  || rd09_fail "story entries must carry only the public fields i, s, t, at, lg, ts, im"
jq -e '[.stories[].i] | length == (unique | length)' "$RD09_INDEX" > /dev/null \
  || rd09_fail "story IDs must be unique (the client deduplicates by them)"
# Team entries: slug and name required, league label optional.
jq -e 'all(.teams[]; (.s | type == "string") and (.n | type == "string") and ((.l? // "x") | type == "string"))' "$RD09_INDEX" > /dev/null \
  || rd09_fail "team entries must carry a slug, a name and an optional league label"
jq -e '[.teams[].s] | length == (unique | length)' "$RD09_INDEX" > /dev/null \
  || rd09_fail "two teams must not share one slug (the stored preference keys on it)"
# Public data only: no demo markers, no absolute URLs, no secrets. The one
# sanctioned absolute URL is a remote story image (issue #636): the
# projection's own "u" field, validated in the HS-042 block.
if jq 'del(.stories[].im?)' "$RD09_INDEX" | grep -qE 'example\.com|seed-run-|summary|token|password|https?://'; then
  rd09_fail "the index must carry public fields only (no bodies, URLs or markers)"
fi
RD09_SIZE=$(wc -c < "$RD09_INDEX" | tr -d ' ')
[[ "$RD09_SIZE" -lt 65536 ]] || rd09_fail "the fixture index is $RD09_SIZE bytes (must stay under 64 KiB)"
# The feed page renders its shell and the server-side empty state; the
# index URL is absolute on the page so the client fetches exactly one file.
grep -q 'data-following-page' "$RD09_OUT/following/index.html" \
  || rd09_fail "the feed page must render the following page shell"
grep -q 'data-following-index="/following/index.json"' "$RD09_OUT/following/index.html" \
  || rd09_fail "the feed page must point at the published index"
grep -q 'You are not following any teams yet.' "$RD09_OUT/following/index.html" \
  || rd09_fail "the feed page must render the empty state server-side"
grep -q '<div class="following-controls" data-following-controls hidden>' "$RD09_OUT/following/index.html" \
  || rd09_fail "the feed controls must render hidden until teams are followed"
grep -q '"u"' "$RD09_INDEX" \
  || rd09_fail "team entries must carry the team page URL for the feed's story-card chips (issue #606)"
grep -q '<div class="section-heading">' "$RD09_OUT/following/index.html" \
  && grep -q 'data-view-selector' "$RD09_OUT/following/index.html" \
  || rd09_fail "the feed page must offer the List/Grid/Compact selector (issue #606)"
grep -qE '<script src="/js/story-cards\.min\.[0-9a-f]+\.js" integrity="sha256-[^"]+" defer></script>' "$RD09_OUT/following/index.html" \
  || rd09_fail "the feed page must load the fingerprinted story-card builder"
if grep -q 'story-cards' "$RD09_OUT/teams/index.html"; then
  rd09_fail "the story-card builder belongs to the client-rendered listings only (issue #606)"
fi
# The stars render hidden on the team page and every directory entry, and
# the script is fingerprinted on every page that can show one.
for page in "$RD09_OUT/index.html" "$RD09_OUT/following/index.html" "$RD09_OUT/nfl/teams/detroit-lions/index.html" "$RD09_OUT/teams/index.html"; do
  grep -qE '<script src="/js/following\.min\.[0-9a-f]+\.js" integrity="sha256-[^"]+" defer></script>' "$page" \
    || rd09_fail "$page must load the fingerprinted following script"
done
grep -q '<button type="button" class="follow-star" data-follow-star' "$RD09_OUT/nfl/teams/detroit-lions/index.html" \
  || rd09_fail "the team page must render the follow star"
grep -q 'aria-pressed="false" hidden' "$RD09_OUT/nfl/teams/detroit-lions/index.html" \
  || rd09_fail "the follow star must render hidden with aria-pressed false"
RD09_STARS=$(grep -c 'class="follow-star" data-follow-star' "$RD09_OUT/teams/index.html" | tr -d ' ')
[[ "$RD09_STARS" -ge 5 ]] || rd09_fail "the team directory must carry a star per entry (got $RD09_STARS)"
# The masthead carries Following (server-rendered; the Explore disclosure
# is its narrow-screen home) and the sidebar keeps the reserved panel.
grep -q '<a href="/following/">Following</a>' "$RD09_OUT/index.html" \
  || rd09_fail "the masthead must link Following server-rendered"
grep -q '<div class="sidebar-panel" data-my-teams-panel data-teams-base="/teams/" data-following-base="/following/" hidden>' "$RD09_OUT/index.html" \
  || rd09_fail "the homepage must keep the My teams panel reserved (hidden) with base-path-aware section links"
# The script stores through the shared preference helper only: no direct
# storage APIs, no HTML injection, no cookies, no absolute URLs.
if grep -nE 'innerHTML|insertAdjacentHTML|document\.write|localStorage|sessionStorage|document\.cookie|https?://' "$SRC_WEB_DIR/assets/js/following.js"; then
  rd09_fail "the following script must not use HTML injection, direct storage or absolute URLs"
fi
grep -q 'HSPrefs' "$SRC_WEB_DIR/assets/js/following.js" \
  || rd09_fail "the following script must store through the shared preference helper"
check_internal_links "$RD09_OUT"
log "PASS: HS-RD-09 following feed index and markup"

# =============================================================================
# Issue #636 / HS-042: story images on the /following/ feed
# =============================================================================
# The feed index carries a compact image projection ("im") per story so the
# client-rendered cards (web/assets/js/story-cards.js) show the same
# photographs as the home listing, under the rules of docs/image-policy.md:
# delivery local emits only the site-served variants (path and pixel sizes),
# delivery remote the publisher's own https url, and an absent or unusable
# delivery emits nothing — never a placeholder. Browsers test the rendering
# (thumbnail markup, the three view modes, the failed-image fallback) in
# tests/visual/following.spec.mjs; here the projection contract on the
# following-images fixture, which carries one story per delivery case.
hs042_fail() { log "FAIL: HS-042: $*"; exit 1; }
log "TEST: HS-042 following feed image projection"
HS042_WS="$WORK_DIR/case-hs042"
fixture_workspace "$HS042_WS" following-images
HS042_OUT="$WORK_DIR/case-hs042-out"
if ! hugo -s "$HS042_WS" --destination "$HS042_OUT" >> "$LOG_FILE" 2>&1; then
  hs042_fail "the following-images snapshot must build"
fi
HS042_INDEX="$HS042_OUT/following/index.json"
[[ -f "$HS042_INDEX" ]] || hs042_fail "the site must publish /following/index.json"
# The eligible stories carry the projection ... local first: every variant
# as the site-relative path and pixel sizes, and only the fields the card
# thumbnail renders (no license, provenance or byte counts).
jq -e '(.stories[] | select(.s == "top-free-agents-2024") | .im) as $im
       | ($im.d == "local") and ($im.v | length == 3)
         and all($im.v[]; (.p | startswith("/media/")) and (.w > 0) and (.h > 0))
         and ($im | keys | sort == ["a","au","c","cr","d","sn","v"])' "$HS042_INDEX" > /dev/null \
  || hs042_fail "the local-delivery story must project d=local with the site-served variants and the thumb credit fields only"
jq -e '(.stories[] | select(.s == "top-free-agents-2024") | .im.v | .[0]) | (.w == 320 and .h == 180)' "$HS042_INDEX" > /dev/null \
  || hs042_fail "the local variants must stay smallest first (the thumb starts from the smallest)"
# ... and remote: the publisher's own https url with its pixel size.
jq -e '(.stories[] | select(.s == "pro-bowl-2025-format") | .im) as $im
       | ($im.d == "remote") and ($im.u | startswith("https://"))
         and ($im.w == 1200) and ($im.h == 800)
         and ($im | keys | sort == ["a","au","d","h","sn","u","w"])' "$HS042_INDEX" > /dev/null \
  || hs042_fail "the remote-delivery story must project d=remote with the publisher's https url"
# The ineligible stories carry no im at all: no declared delivery (older
# than #322) and local without variants must never render an image.
jq -e '[.stories[] | select(.s == "preseason-week-1-overview" or .s == "2023-draft-mock") | has("im")] | all(not)' "$HS042_INDEX" > /dev/null \
  || hs042_fail "stories without a displayable image must carry no im (never a placeholder)"
# Every projection obeys the delivery contract.
jq -e 'all(.stories[] | .im? // empty;
       (.d == "local" and (.v | length > 0) and (has("u") | not))
       or (.d == "remote" and (.u | startswith("https://")) and (has("v") | not)))' "$HS042_INDEX" > /dev/null \
  || hs042_fail "every im must obey the delivery contract (local variants only / remote https url only)"
# The failed-image fallback needs assets/js/media.js on the page: it removes
# a photograph that cannot load and drops the card's data-has-media marker.
grep -qE '<script src="/js/media\.min\.[0-9a-f]+\.js" integrity="sha256-[^"]+" defer></script>' "$HS042_OUT/following/index.html" \
  || hs042_fail "the feed page must load the fingerprinted media script (issue #636)"
check_internal_links "$HS042_OUT"
log "PASS: HS-042 following feed image projection"

# =============================================================================
# Issue #638 / HS-044: story images on the /saved/ page
# =============================================================================
# The saved listing shows the home-listing photographs WITHOUT growing the
# shared search index: the global search dialog fetches /search/index.json
# on every page, so its entries stay image-free, and assets/js/saved.js
# resolves each saved story's own shell page (/stories/<slug>/) instead —
# bounded, one request per saved ID per session — and assets/js/story-
# cards.js reads the story-media figure the shell already renders back
# into an image projection (docs/image-policy.md eligibility is the shell's
# own decision; a light stub, issue #624, simply has no figure and the
# card stays text-only). The decision (and the rejected alternative: a
# compact media map for the newest N search-index entries) is recorded in
# web/README-site.md. Browsers test the rendering (thumbnail markup, the
# three view modes, the late attach, the failed-shell and failed-image
# fallbacks) in tests/visual/saved.spec.mjs; here the index invariant and
# the scripts the image path needs.
hs044_fail() { log "FAIL: HS-044: $*"; exit 1; }
log "TEST: HS-044 saved page images keep the search index image-free"
HS044_WS="$WORK_DIR/case-hs044"
fixture_workspace "$HS044_WS" following-images
HS044_OUT="$WORK_DIR/case-hs044-out"
if ! hugo -s "$HS044_WS" --destination "$HS044_OUT" >> "$LOG_FILE" 2>&1; then
  hs044_fail "the following-images snapshot must build"
fi
HS044_INDEX="$HS044_OUT/search/index.json"
[[ -f "$HS044_INDEX" ]] || hs044_fail "the site must publish /search/index.json"
# The fixture's image-carrying stories are indexed exactly like every
# other story: the pinned public fields only, never the image projection
# or any image data (the HS-042 block pins "im" on the following index;
# the shared index must never grow one).
jq -e 'all(.entries[]; (keys - ["t","s","m","i","at","lg","src"]) | length == 0)' "$HS044_INDEX" > /dev/null \
  || hs044_fail "search index entries must never carry image data (issue #638)"
jq -e 'all(.entries[]; has("im") or has("img") or has("image") | not)' "$HS044_INDEX" > /dev/null \
  || hs044_fail "search index entries must never carry image data (issue #638)"
# Every story the saved page can resolve has its shell page to fetch: the
# image-carrying fixture stories keep their canonical /stories/<slug>/ URLs
# (stub or full tier — the client reads whatever figure the shell renders).
for slug in top-free-agents-2024 pro-bowl-2025-format; do
  [[ -f "$HS044_OUT/stories/$slug/index.html" ]] \
    || hs044_fail "the story shell /stories/$slug/ must exist for the saved page to fetch"
done
# The saved page loads the fingerprinted scripts of the image path: the
# card builder (the media step and the figure read-back) and the media
# script (a failed remote photograph drops its figure and reflows the
# card to text, exactly as everywhere else on the site).
grep -q 'data-saved-page' "$HS044_OUT/saved/index.html" \
  || hs044_fail "the saved page must render the saved page shell"
grep -qE '<script src="/js/story-cards\.min\.[0-9a-f]+\.js" integrity="sha256-[^"]+" defer></script>' "$HS044_OUT/saved/index.html" \
  || hs044_fail "the saved page must load the fingerprinted story-card builder"
grep -qE '<script src="/js/media\.min\.[0-9a-f]+\.js" integrity="sha256-[^"]+" defer></script>' "$HS044_OUT/saved/index.html" \
  || hs044_fail "the saved page must load the fingerprinted media script (issue #638)"
# The shell fetch is a progressive enhancement only: without it, and
# without DOMParser, the cards render text-only (the guards in
# assets/js/saved.js); the scripts keep the injection and secret hygiene
# of every client script.
if grep -nE 'innerHTML|insertAdjacentHTML|document\.write|document\.cookie' "$SRC_WEB_DIR/assets/js/saved.js"; then
  hs044_fail "the saved script must not use HTML injection or cookies"
fi
if grep -nE 'innerHTML|insertAdjacentHTML|document\.write|document\.cookie' "$SRC_WEB_DIR/assets/js/story-cards.js"; then
  hs044_fail "the story-card builder must not use HTML injection or cookies"
fi
grep -q 'DOMParser' "$SRC_WEB_DIR/assets/js/saved.js" \
  || hs044_fail "the saved script must parse the story shell with DOMParser (issue #638)"
check_internal_links "$HS044_OUT"
log "PASS: HS-044 saved page images keep the search index image-free"

# =============================================================================
# Issue #567 / HS-RD-10: Saved stories and local reading history
# =============================================================================
# The bookmark toggles (web/layouts/partials/bookmark-toggle.html) and the
# Saved page (web/layouts/saved/, web/assets/js/saved.js) store the story
# IDs and the bounded reading history on the device through
# assets/js/prefs.js — no account, no server writes, never an article body.
# The Saved page resolves its IDs against the public search index (the "i"
# story ID field), fetched on first use only. Browsers test the behaviour
# (toggles, sync across references, expiry reporting, read marks, blocked
# storage) in tests/visual/saved.spec.mjs and tests/js/saved.test.mjs; here
# the rendered markup contract.
rd10_fail() { log "FAIL: HS-RD-10: $*"; exit 1; }
log "TEST: HS-RD-10 saved bookmarks and reading history"
RD10_WS="$WORK_DIR/case-rd10"
fixture_workspace "$RD10_WS" leagues
RD10_OUT="$WORK_DIR/case-rd10-out"
if ! hugo -s "$RD10_WS" --destination "$RD10_OUT" >> "$LOG_FILE" 2>&1; then
  rd10_fail "the saved snapshot must build"
fi
# The Saved page renders its shell and the server-side empty state; the
# index URL is absolute on the page so the client fetches exactly one file.
grep -q 'data-saved-page' "$RD10_OUT/saved/index.html" \
  || rd10_fail "the saved page must render the saved page shell"
grep -q 'data-saved-index="/search/index.json"' "$RD10_OUT/saved/index.html" \
  || rd10_fail "the saved page must point at the published search index"
grep -q 'You have not saved any stories yet.' "$RD10_OUT/saved/index.html" \
  || rd10_fail "the saved page must render the empty state server-side"
grep -q '<div class="story-grid saved-list" data-saved-list' "$RD10_OUT/saved/index.html" \
  || rd10_fail "the saved page must reserve the saved card grid"
grep -q 'data-view-selector' "$RD10_OUT/saved/index.html" \
  || rd10_fail "the saved page must offer the List/Grid/Compact selector (issue #606)"
grep -qE '<script src="/js/story-cards\.min\.[0-9a-f]+\.js" integrity="sha256-[^"]+" defer></script>' "$RD10_OUT/saved/index.html" \
  || rd10_fail "the saved page must load the fingerprinted story-card builder"
# Every story card with a stable ID carries a bookmark toggle inside the
# card slot, rendered hidden; pages without story IDs carry no control.
RD10_SLOTS=$(grep -c 'data-story-bookmark' "$RD10_OUT/index.html" | tr -d ' ')
RD10_TOGGLES=$(grep -c 'data-bookmark' "$RD10_OUT/index.html" | tr -d ' ')
[[ "$RD10_SLOTS" -ge 4 ]] || rd10_fail "the homepage must fill the bookmark slots (got $RD10_SLOTS)"
[[ "$RD10_TOGGLES" -ge "$RD10_SLOTS" ]] || rd10_fail "every bookmark slot must carry a toggle"
grep -q '<div class="story-bookmark" data-story-bookmark hidden><button type="button" class="bookmark-toggle" data-bookmark' "$RD10_OUT/index.html" \
  || rd10_fail "the bookmark toggle must render hidden inside the card slot"
if grep -q 'data-bookmark' "$RD10_OUT/teams/index.html"; then
  rd10_fail "pages without story IDs must not render bookmark controls"
fi
# The story detail page carries the stable ID and one toggle; the
# snapshot search index exposes the same IDs so the client can resolve them.
RD10_STORY="$RD10_OUT/stories/league-case-chiefs-extension/index.html"
[[ -f "$RD10_STORY" ]] || rd10_fail "the fixture story page must exist"
grep -q 'data-story-page="league-case-chiefs-extension"' "$RD10_STORY" \
  || rd10_fail "the story detail page must carry its stable story ID"
grep -q 'story-detail-bookmark' "$RD10_STORY" \
  || rd10_fail "the story detail page must carry a bookmark toggle"
jq -e 'all(.entries[]; select(has("i")) | (.i | type == "string" and . != ""))' "$RD08_INDEX" > /dev/null \
  || rd10_fail "the search index story IDs must be non-empty strings"
jq -e '[.entries[] | select(has("i")) | .i] | length == (unique | length)' "$RD08_INDEX" > /dev/null \
  || rd10_fail "search index story IDs must be unique (the client deduplicates by them)"
# The masthead carries the Saved entry (server-rendered; the count badge
# renders hidden at zero) and the script is fingerprinted on every page.
for page in "$RD10_OUT/index.html" "$RD10_OUT/saved/index.html" "$RD10_STORY" "$RD10_OUT/stories/index.html"; do
  grep -qE '<script src="/js/saved\.min\.[0-9a-f]+\.js" integrity="sha256-[^"]+" defer></script>' "$page" \
    || rd10_fail "$page must load the fingerprinted saved script"
done
grep -q '<span class="nav-saved-count" data-saved-count hidden></span>' "$RD10_OUT/index.html" \
  || rd10_fail "the masthead must keep the saved count reserved (hidden at zero)"
grep -q 'href="/saved/">Saved</a>' "$RD10_OUT/index.html" \
  || rd10_fail "the masthead must link Saved server-rendered"
# The script stores through the shared preference helper only: no direct
# storage APIs, no HTML injection, no cookies, no absolute URLs.
if grep -nE 'innerHTML|insertAdjacentHTML|document\.write|localStorage|sessionStorage|document\.cookie|https?://' "$SRC_WEB_DIR/assets/js/saved.js"; then
  rd10_fail "the saved script must not use HTML injection, direct storage or absolute URLs"
fi
grep -q 'HSPrefs' "$SRC_WEB_DIR/assets/js/saved.js" \
  || rd10_fail "the saved script must store through the shared preference helper"
# Issue #670 (HS-069): the saved page explains the coverage window next to
# the list, and the script records the expired set the masthead badge
# subtracts on every page (honest counts, no index fetch just for a badge).
grep -q 'data-saved-window' "$RD10_OUT/saved/index.html" \
  || rd10_fail "the saved page must carry the coverage-window note (issue #670)"
grep -q 'HuddleScope keeps roughly the last 7 days of coverage' "$RD10_OUT/saved/index.html" \
  || rd10_fail "the coverage-window note must name the window (issue #670)"
grep -q "saved-expired" "$SRC_WEB_DIR/assets/js/saved.js" \
  || rd10_fail "the saved script must record the expired set for the badge (issue #670)"
grep -q 'viewableCount' "$SRC_WEB_DIR/assets/js/saved.js" \
  || rd10_fail "the masthead badge must subtract the expired set (issue #670)"
# Issue #671 (HS-070): the bounded local snapshot — a third prefs scope
# holding a strict text+figure projection of each bookmarked story's
# shell, capped per story and in total with oldest-first eviction.
grep -q 'saved-copies' "$SRC_WEB_DIR/assets/js/saved.js" \
  || rd10_fail "the saved script must store the bounded local snapshot (issue #671)"
grep -q 'COPY_BODY_MAX' "$SRC_WEB_DIR/assets/js/saved.js" \
  || rd10_fail "the snapshot body must be capped (issue #671)"
grep -q 'huddlescope:saved-copies:v1' "$SRC_WEB_DIR/README-site.md" \
  || rd10_fail "the saved-stories decision must record the snapshot scope (issue #671)"
check_internal_links "$RD10_OUT"
log "PASS: HS-RD-10 saved bookmarks and reading history"

# =============================================================================
# Issue #568 / HS-RD-11: mobile bottom bar and Load more
# =============================================================================
# The bottom bar (web/layouts/partials/bottom-bar.html) is server-rendered
# on every page: Home, Search, Following, Teams with SVG icons and
# server-computed aria-current, plus a More item that renders hidden until
# assets/js/bottom-bar.js reveals it. The bar is shown by CSS at 700px and
# below with safe-area padding; the masthead keeps every destination
# reachable without JavaScript. assets/js/load-more.js upgrades paginated
# HTML with a Load more button and history-backed restoration. Browsers
# test the behaviour (widths, rotation, no-JS, the sheet, dialog stacking,
# appended pages, Back/Forward) in tests/visual/bottom-bar.spec.mjs and
# tests/visual/load-more.spec.mjs; here the rendered markup contract.
rd11_fail() { log "FAIL: HS-RD-11: $*"; exit 1; }
log "TEST: HS-RD-11 mobile bottom bar and Load more"
for page in "$RD10_OUT/index.html" "$RD10_OUT/saved/index.html" "$RD10_STORY" "$RD10_OUT/stories/index.html" "$RD10_OUT/following/index.html"; do
  grep -q '<nav class="bottom-bar" aria-label="Quick navigation" data-bottom-bar>' "$page" \
    || rd11_fail "$page must render the bottom bar server-side"
  [[ "$(grep -o 'data-bottom-bar-link' "$page" | wc -l | tr -d ' ')" == "4" ]] \
    || rd11_fail "$page must carry the four bottom bar links"
  grep -q 'data-bottom-bar-link data-search-open' "$page" \
    || rd11_fail "$page bottom bar Search must link the archive and upgrade to the dialog"
  grep -q '<li class="bottom-bar-item bottom-bar-item-more" data-bottom-bar-more-item hidden>' "$page" \
    || rd11_fail "$page More item must render hidden (no dead control without JavaScript)"
  grep -q 'id="bottom-bar-sheet" data-bottom-bar-sheet hidden' "$page" \
    || rd11_fail "$page must reserve the More sheet"
  grep -qE '<script src="/js/bottom-bar\.min\.[0-9a-f]+\.js" integrity="sha256-[^"]+" defer></script>' "$page" \
    || rd11_fail "$page must load the fingerprinted bottom bar script"
  grep -qE '<script src="/js/load-more\.min\.[0-9a-f]+\.js" integrity="sha256-[^"]+" defer></script>' "$page" \
    || rd11_fail "$page must load the fingerprinted load more script"
done
# The sheet lists the remaining destinations but not Following (its own
# tab already sits in the bar). Issue #625: the bar renders as one line,
# so the sheet slice starts at the sheet list and runs to the end.
RD11_SHEET="$(grep -o 'bottom-bar-sheet-list.*' "$RD10_OUT/index.html")"
for href in '/stories/' '/saved/' '/sources/' '/rss/'; do
  grep -q "href=\"$href\"" <<< "$RD11_SHEET" \
    || rd11_fail "the More sheet must keep $href reachable"
done
[[ "$(grep -c 'href="/following/"' <<< "$RD11_SHEET")" == "0" ]] \
  || rd11_fail "the More sheet must not repeat Following"
# The bar is a fixed bar with safe-area padding, scoped to the phone
# breakpoint; the body reserves room for it there.
for pattern in 'max-width: 43.75rem' 'env(safe-area-inset-bottom)' '.pager-more'; do
  grep -q "$pattern" "$SRC_WEB_DIR/assets/css/main.css" \
    || rd11_fail "main.css must carry $pattern for the bottom bar"
done
# Both scripts stay injection-free and origin-local.
for script in bottom-bar.js load-more.js; do
  if grep -nE 'innerHTML|insertAdjacentHTML|document\.write|localStorage|sessionStorage|document\.cookie|https?://' "$SRC_WEB_DIR/assets/js/$script"; then
    rd11_fail "$script must not use HTML injection, direct storage or absolute URLs"
  fi
done
grep -q 'credentials: "same-origin"' "$SRC_WEB_DIR/assets/js/load-more.js" \
  || rd11_fail "load-more must fetch same-origin pages only"
grep -q 'HSPrefs' "$SRC_WEB_DIR/assets/js/sidebar-tabs.js" \
  || rd11_fail "the sidebar tab choice must persist through the shared preference helper"
check_internal_links "$RD10_OUT"
log "PASS: HS-RD-11 mobile bottom bar and Load more"

# =============================================================================
# Issue #570 / HS-RD-13: light and dark themes with persistent preferences
# =============================================================================
# The dark theme redefines every colour token under html[data-theme="dark"]
# (web/assets/css/main.css); the persisted preference is applied before
# first paint by the inline bootstrap in partials/head.html and driven
# afterwards by assets/js/theme.js (light -> dark -> system, persisted
# through HSPrefs, system reset removes the preference). The masthead
# switch renders hidden on every page. Browsers test the behaviour
# (switching, persistence, system changes, blocked storage, no-JS, both
# themes under axe) in tests/visual/theme.spec.mjs; here the rendered
# markup contract and the token redefinition.
rd13_fail() { log "FAIL: HS-RD-13: $*"; exit 1; }
log "TEST: HS-RD-13 light and dark themes"
# Alias pages are minimal redirect stubs without the site chrome, so the
# first full story page is the one to check.
RD13_STORY="$(grep -rl 'class="site-header"' "$WEB_DIR/public/stories" | grep -v '/stories/index\.html$' | head -1)"
[[ -n "$RD13_STORY" ]] || rd13_fail "no story page to check"
for page in "$WEB_DIR/public/index.html" "$WEB_DIR/public/stories/index.html" "$WEB_DIR/public/sources/index.html" "$RD10_OUT/index.html" "$RD13_STORY"; do
  grep -q 'huddlescope:theme:v1' "$page" \
    || rd13_fail "$page must carry the pre-paint theme bootstrap"
  # The bootstrap must run before the stylesheet so the first paint is
  # already the persisted theme.
  boot_line="$(grep -n 'huddlescope:theme:v1' "$page" | head -1 | cut -d: -f1)"
  css_line="$(grep -n 'rel="stylesheet"' "$page" | head -1 | cut -d: -f1)"
  [[ "$boot_line" -lt "$css_line" ]] \
    || rd13_fail "$page must apply the theme before the stylesheet (bootstrap at $boot_line, CSS at $css_line)"
  grep -qE '<script src="/js/theme\.min\.[0-9a-f]+\.js" integrity="sha256-[^"]+" defer></script>' "$page" \
    || rd13_fail "$page must load the fingerprinted theme script"
  grep -q '<button class="nav-theme-toggle" type="button" data-theme-toggle hidden data-theme-mode="auto"' "$page" \
    || rd13_fail "$page must render the theme switch hidden (no dead control without JavaScript)"
  grep -q 'aria-live="polite" data-theme-status' "$page" \
    || rd13_fail "$page must announce theme changes through a status region"
  # Issue #625 (HS-041): the glyphs live in the cached stylesheet as
  # mode-driven mask rules instead of inline SVGs on every page.
  if grep -q 'theme-icon-' "$page"; then
    rd13_fail "$page must not carry inline theme glyph SVGs (the glyphs are mask rules in main.css)"
  fi
done
# The dark theme redefines the palette tokens (not component patches) and
# opts the whole document into the dark color scheme.
CSS13="$SRC_WEB_DIR/assets/css/main.css"
for mode in light dark auto; do
  grep -q "nav-theme-toggle\[data-theme-mode=\"$mode\"\]::before" "$CSS13" \
    || rd13_fail "main.css must draw the $mode theme glyph as a mask rule"
done
grep -q 'html\[data-theme="dark"\]' "$CSS13" \
  || rd13_fail "main.css must redefine the tokens under html[data-theme=dark]"
for token in '--hs-canvas: #081421' '--hs-surface: #102235' '--hs-text: #eef5ff' '--hs-teal-ink: #60e1cd' '--hs-border: #263c52' 'color-scheme: dark'; do
  sed -n '/html\[data-theme="dark"\]/,/^}/p' "$CSS13" | grep -q -- "$token" \
    || rd13_fail "the dark token block must redefine $token"
done
# The theme script stays injection-free and persists only through HSPrefs
# (the bootstrap in head.html is the one place that reads the raw key).
if grep -nE 'innerHTML|insertAdjacentHTML|document\.write|localStorage|sessionStorage|document\.cookie|https?://' "$SRC_WEB_DIR/assets/js/theme.js"; then
  rd13_fail "theme.js must not use HTML injection, direct storage or absolute URLs"
fi
grep -q 'HSPrefs' "$SRC_WEB_DIR/assets/js/theme.js" \
  || rd13_fail "the theme choice must persist through the shared preference helper"
bash "$REPO_ROOT/scripts/css-check.sh" > /dev/null \
  || rd13_fail "css-check must pass with the dark token block"
log "PASS: HS-RD-13 light and dark themes"

# =============================================================================
# Issue #409 / UX-08: publisher directory
# =============================================================================
# /sources/ is built from data/sources.json (issue #408): one card per
# publisher, every configured feed exactly once with its public RSS link and
# its feed-status anchor, optional permitted logos only, hidden progressive
# filters and a complete fallback. The filter helpers run under `node --test`
# (UX-05 section above); the browser behaviour is
# tests/visual/sources.spec.mjs.
ux08_fail() { log "FAIL: UX-08: $*"; exit 1; }
log "TEST: UX-08 publisher directory (one card per publisher, every feed once, logos, filters, fallback)"
SRC_JSON="$WEB_DIR/data/sources.json"
SRC_HTML="$WEB_DIR/public/sources/index.html"
SRC_MAIN="$(sed -n '/<main/,/<\/main>/p' "$SRC_HTML")"
# Every configured feed is reachable exactly once, inside its publisher's
# card; multi-feed publishers get a single card.
[[ "$(grep -c 'data-source-publisher' <<< "$SRC_MAIN")" == "$(jq '.publishers | length' "$SRC_JSON")" ]] || ux08_fail "one card per publisher"
[[ "$(grep -c 'data-source-feed ' <<< "$SRC_MAIN")" == "$(jq '[.publishers[].items[]] | length' "$SRC_JSON")" ]] || ux08_fail "one entry per feed"
for id in $(jq -r '.publishers[].items[].id' "$SRC_JSON"); do
  [[ "$(grep -c "id=\"source-$id\"" <<< "$SRC_MAIN")" == "1" ]] || ux08_fail "feed $id must be listed exactly once"
done
# A feed links its feed-status row once when the status page has one, and
# never links a missing row (feeds.json only lists feeds with health data).
for id in $(jq -r '.publishers[].items[].id' "$SRC_JSON"); do
  want=0
  jq -e --arg id "$id" 'any(.feeds[]; .source_id == $id)' "$WEB_DIR/data/feeds.json" > /dev/null && want=1
  [[ "$(grep -c "href=\"/status/feeds/#feed-$id\"" <<< "$SRC_MAIN")" == "$want" ]] || ux08_fail "feed $id must link its feed-status row only when it exists"
done
while IFS=$'\t' read -r pub id; do
  card="$(tr -d '\n' <<< "$SRC_MAIN" | grep -o "id=\"publisher-$pub\".*" | sed 's#</li>  *<li class="source-card.*##')"
  [[ "$card" == *"id=\"source-$id\""* ]] || ux08_fail "feed $id must sit in the card of publisher $pub"
done < <(jq -r '.publishers[] | .id as $p | .items[] | [$p, .id] | @tsv' "$SRC_JSON")
# Public RSS links stay; a withheld URL is never shown.
while IFS=$'\t' read -r id url; do
  if [[ -n "$url" ]]; then
    grep -qF "href=\"$url\" rel=\"noopener nofollow\">RSS feed" <<< "$SRC_MAIN" || ux08_fail "feed $id must link its public RSS URL"
  fi
done < <(jq -r '.publishers[].items[] | [.id, (.url // "")] | @tsv' "$SRC_JSON")
[[ "$(grep -c 'Feed address not published' <<< "$SRC_MAIN")" == "$(jq '[.publishers[].items[] | select(.url_withheld)] | length' "$SRC_JSON")" ]] \
  || ux08_fail "a withheld feed URL must say so instead of linking"
# Publisher and feed counts are shown apart, with the paused feeds.
for pair in "Publishers:publishers" "Feeds:feeds" "Enabled:enabled" "Paused:disabled"; do
  grep -q "<div><dt>${pair%%:*}</dt><dd>$(jq ".summary.${pair#*:}" "$SRC_JSON")</dd></div>" <<< "$SRC_MAIN" || ux08_fail "totals must show ${pair%%:*}"
done
grep -q '<span class="source-count">4 feeds · 2 enabled</span>' <<< "$SRC_MAIN" || ux08_fail "a multi-feed card counts its feeds and enabled feeds"
# More than three feeds fold into a native details list; fewer do not.
[[ "$(grep -c '<details class="source-more" data-source-more>' <<< "$SRC_MAIN")" == "$(jq '[.publishers[] | select((.items | length) > 3)] | length' "$SRC_JSON")" ]] \
  || ux08_fail "only publishers with more than three feeds fold their list"
grep -q '<summary>Show all 4 feeds<span class="visually-hidden"> of Test Publisher</span></summary>' <<< "$SRC_MAIN" || ux08_fail "the folded list needs a named summary"
# Feed states in words: paused, failed (+ stale), never checked.
grep -q 'data-enabled="false" data-status="disabled"' <<< "$SRC_MAIN" || ux08_fail "a disabled feed is filterable as paused"
grep -q '#feed-test-error">Failed<span class="visually-hidden"> — feed health for Test Error Feed</span></a><span class="status-pill status-stale">Stale</span>' <<< "$SRC_MAIN" || ux08_fail "a failed stale feed says so"
grep -q '#feed-test-not-checked">Never checked' <<< "$SRC_MAIN" || ux08_fail "a feed never polled says so"
grep -q 'data-leagues="cfl nfl"' <<< "$SRC_MAIN" || ux08_fail "a mixed feed carries each of its leagues"
# Logos: only the publishers the export gives one, beside the name, bounded,
# lazy, without a referrer, empty alt (the heading names the publisher);
# no placeholder or badge otherwise and no favicon lookups.
[[ "$(grep -c '<img' <<< "$SRC_MAIN")" == "$(jq '[.publishers[] | select(.logo)] | length' "$SRC_JSON")" ]] || ux08_fail "only permitted logos are shown"
grep -q '<span class="source-logo" data-publisher-logo><img src="https://example.com/logos/espn.png" alt="" width="144" height="40" loading="lazy" decoding="async" referrerpolicy="no-referrer"></span>' <<< "$SRC_MAIN" \
  || ux08_fail "a permitted logo must be a bounded, lazy, no-referrer image with empty alt"
tr -d '\n' <<< "$SRC_MAIN" | grep -q 'data-publisher-logo><img [^>]*></span>    <h3 class="source-name">ESPN</h3>' || ux08_fail "the logo sits beside the publisher name"
if grep -qE 'source-badge|favicon|google\.com/s2|clearbit|logo\.dev|icon\.horse|duckduckgo\.com/ip' <<< "$SRC_MAIN"; then ux08_fail "no badges or third-party logo lookups"; fi
if grep -q 'No publisher logos are used' "$SRC_HTML"; then ux08_fail "outdated 'no logos' copy"; fi
grep -q 'logos never affect which stories are shown or how they rank' <<< "$SRC_MAIN" || ux08_fail "the page must explain how logos are used"
grep -q 'data-publisher-logo' "$SRC_WEB_DIR/assets/js/media.js" || ux08_fail "a broken logo must be removed by media.js"
# Controls: a labelled search form, hidden until the script runs, with the
# league options from the competitions index (NCAA lists its subdivisions)
# and the status options with their counts.
SRC_FORM="$(tr -d '\n' <<< "$SRC_MAIN" | grep -o '<form class="team-filter" data-source-filter.*</form>' | sed 's#</form>.*#</form>#' | tr -s ' ')"
[[ "$SRC_FORM" == *'data-source-filter role="search" aria-label="Search and filter sources" hidden>'* ]] || ux08_fail "the controls must be a hidden, labelled search form: $SRC_FORM"
for id in source-filter-search source-filter-league source-filter-status; do
  [[ "$SRC_FORM" == *"<label for=\"$id\">"* && "$SRC_FORM" == *"id=\"$id\""* ]] || ux08_fail "control $id needs a visible label"
done
[[ "$SRC_FORM" == *'<option value="ncaa" data-leagues="ncaa-fbs ncaa-fcs"'*'>NCAA</option>'*'<option value="ncaa-fbs" data-leagues="ncaa-fbs"'*'>NCAA FBS</option>'*'<option value="ncaa-fcs" data-leagues="ncaa-fcs"'*'>NCAA FCS</option>'* ]] \
  || ux08_fail "the NCAA option must cover its subdivisions, which follow it: $SRC_FORM"
[[ "$SRC_FORM" == *'<option value="paused">Paused (2)</option>'*'<option value="not_checked">Never checked (2)</option>'* ]] || ux08_fail "status options carry their counts"
[[ "$SRC_FORM" == *'<button class="team-filter-reset" type="reset">Clear</button>'*'data-source-filter-count role="status"'* ]] || ux08_fail "the form needs a reset and a live count"
grep -q '<p class="team-filter-empty" data-source-filter-empty hidden>' <<< "$SRC_MAIN" || ux08_fail "the empty state must be rendered hidden"
grep -q '<div class="page-block" data-source-directory>' <<< "$SRC_MAIN" || ux08_fail "the directory must be one filterable block"
grep -q '^\[data-source-directory\] \[hidden\]\[hidden\] {' "$SRC_WEB_DIR/assets/css/main.css" || ux08_fail "filtered entries must be hidden whatever their display rule"
# The script: local, minified, fingerprinted, only on /sources/, no network
# or HTML injection.
grep -q '<script src="/js/source-directory\.min\.[0-9a-f]*\.js" integrity="sha256-[^"]*" defer></script>' "$SRC_HTML" || ux08_fail "/sources/ must load the fingerprinted directory script"
if grep -q 'source-directory' "$WEB_DIR/public/index.html" "$WEB_DIR/public/status/feeds/index.html"; then ux08_fail "only /sources/ loads the directory script"; fi
if grep -nE 'https?:|fetch\(|XMLHttpRequest|sendBeacon|innerHTML|insertAdjacentHTML|localStorage|document\.cookie' "$SRC_WEB_DIR/assets/js/source-directory.js"; then
  ux08_fail "the directory script must not use the network, storage or HTML injection"
fi
# A hand-written source page reads its state from the directory and links
# back to its feed's anchor.
grep -q '<dt>Feed health</dt><dd><a class="status-pill status-healthy" href="/status/feeds/#feed-espn-nfl">Healthy</a></dd>' "$WEB_DIR/public/sources/espn-nfl/index.html" || ux08_fail "the source page shows its feed health"
grep -q 'href="/sources/#source-espn-nfl"' "$WEB_DIR/public/sources/espn-nfl/index.html" || ux08_fail "the source page links back to its feed"
grep -q '<a class="source-feed-link" href="/sources/espn-nfl/">About this source<span class="visually-hidden">: ESPN NFL</span></a>' <<< "$SRC_MAIN" || ux08_fail "a feed links its hand-written source page"
# Without sources.json (an older snapshot), /sources/ falls back to the
# hand-written pages, and the source data never changes the homepage, so
# logos cannot affect ranking.
UX08_WS="$WORK_DIR/case-ux08-no-sources"
fixture_workspace "$UX08_WS"
rm "$UX08_WS/data/sources.json"
hugo -s "$UX08_WS" >> "$LOG_FILE" 2>&1 || ux08_fail "a build without sources.json must succeed"
grep -q '<ul class="source-page-list">' "$UX08_WS/public/sources/index.html" || ux08_fail "without sources.json the hand-written pages are listed"
if grep -q 'data-source-filter\|source-directory' "$UX08_WS/public/sources/index.html"; then ux08_fail "without sources.json no filters or script"; fi
cmp -s "$UX08_WS/public/index.html" "$WEB_DIR/public/index.html" || ux08_fail "the source directory (and its logos) must not change the homepage"
check_internal_links "$WEB_DIR/public"
log "PASS: UX-08 publisher directory"

# =============================================================================
# Issue #410 / UX-09: team and competition page headers and breadcrumbs
# =============================================================================
# Every league, conference and team page says where it sits, from registry
# data only: one breadcrumb trail whose parents are real pages and whose last
# item (only) is the current page, one H1, and a header that names the
# competition, the team's conference and division (linked when their page
# exists), real counts, the league state and a way back.
ux09_fail() { log "FAIL: UX-09: $*"; exit 1; }
log "TEST: UX-09 page headers and breadcrumbs (hierarchy, parent links, one H1, current page, states, missing metadata, long names, UFL)"
# PAGE: the breadcrumb trail as "href text|...|*current".
trail() {
  tr -d '\n' < "$1" | grep -o '<nav class="breadcrumbs".*' | sed 's#</nav>.*##' \
    | grep -o '<li[^>]*>[[:space:]]*\(<a href="[^"]*">\)\{0,1\}[^<]*' \
    | sed -E 's#<li[^>]*aria-current="page"[^>]*>[[:space:]]*#*#; s#<li>[[:space:]]*<a href="([^"]*)">#\1 #' | paste -sd'|' -
}
# PAGE: the team header, one line, spaces squeezed.
team_header() { tr -d '\n' < "$1" | grep -o '<header class="team-hero.*' | sed 's#</header>.*#</header>#' | tr -s ' '; }
expect_trail() { # OUT PAGE TRAIL
  local got; got="$(trail "$1/$2/index.html")"
  [[ "$got" == "$3" ]] || ux09_fail "$2/ trail must be '$3', got '$got'"
}
# OUT: on every rendered page (alias redirects have no <main>), one H1, at
# most one breadcrumb trail (none on the homepage), one current-page marker
# in it, on its last item, and no empty header link or label.
check_headers() {
  local out="$1" f rel crumbs n
  while IFS= read -r f; do
    grep -q '<main' "$f" || continue
    rel="${f#"$out/"}"
    n="$(grep -o '<h1[ >]' "$f" | wc -l | tr -d ' ')"
    [[ "$n" == "1" ]] || ux09_fail "$rel has $n H1 headings"
    n="$(grep -c '<nav class="breadcrumbs"' "$f" || true)"
    [[ "$rel" == "index.html" || "$rel" == "404.html" || "$n" == "1" ]] || ux09_fail "$rel has $n breadcrumb trails"
    [[ "$n" == "0" ]] && continue
    crumbs="$(tr -d '\n' < "$f" | grep -o '<nav class="breadcrumbs".*' | sed 's#</nav>.*##')"
    [[ "$(grep -o 'aria-current=' <<< "$crumbs" | wc -l | tr -d ' ')" == "1" ]] || ux09_fail "$rel breadcrumbs must mark exactly one current page"
    [[ "$crumbs" =~ aria-current=\"page\"\>[^\<]+\</li\>[[:space:]]*\</ol\>$ ]] || ux09_fail "$rel breadcrumbs must mark their last item, as text: $crumbs"
    if tr -d '\n' < "$f" | grep -o '<header class="[^"]*\(team-hero\|page-header\|league-hero\)[^"]*".*</header>' | sed 's#</header>.*##' \
      | grep -qE '<a [^>]*>[[:space:]]*</a>|<span>[[:space:]]*</span>|<p class="eyebrow">[[:space:]]*</p>'; then
      ux09_fail "$rel header has an empty link or label"
    fi
  done < <(find "$out" -name index.html)
}

# Representative routes: hierarchy and working parent links.
expect_trail "$ML_OUT" nfl/teams/chiefs '/ Home|/nfl/ NFL|/nfl/teams/ Teams|*Chiefs'
expect_trail "$ML_OUT" cfl/teams/bc-lions '/ Home|/cfl/ CFL|/cfl/teams/ Teams|*Lions'
expect_trail "$ML_OUT" ncaa/fbs/teams/alabama '/ Home|/ncaa/ NCAA|/ncaa/fbs/ FBS|/ncaa/fbs/teams/ Teams|*Alabama'
expect_trail "$ML_OUT" ncaa/fcs/teams/montana '/ Home|/ncaa/ NCAA|/ncaa/fcs/ FCS|/ncaa/fcs/teams/ Teams|*Montana'
expect_trail "$ML_OUT" nfl/conferences/afc '/ Home|/nfl/ NFL|/nfl/conferences/ Conferences|*American Football Conference'
expect_trail "$ML_OUT" ncaa/fbs/conferences/sec '/ Home|/ncaa/ NCAA|/ncaa/fbs/ FBS|/ncaa/fbs/conferences/ Conferences|*Southeastern Conference'
expect_trail "$ML_OUT" ncaa/fbs '/ Home|/ncaa/ NCAA|*FBS'
expect_trail "$ML_OUT" ncaa/teams '/ Home|/ncaa/ NCAA|*Teams'
grep -q '<li class="breadcrumbs-name" aria-current="page">Southeastern Conference</li>' "$ML_OUT/ncaa/fbs/conferences/sec/index.html" || ux09_fail "a conference name wraps instead of being truncated"
grep -q '<li aria-current="page">' "$ML_OUT/stories/league-case-lions-signing/index.html" || ux09_fail "a story headline keeps the truncated current item"

# Team headers: competition, conference and division from the registry.
H="$(team_header "$ML_OUT/nfl/teams/chiefs/index.html")"
[[ "$H" == *'conference-accent-red'* && "$H" == *'<p class="eyebrow">National Football League</p>'* ]] || ux09_fail "the Chiefs header names the NFL with the AFC accent: $H"
[[ "$H" == *'<a href="/nfl/conferences/afc/">American Football Conference</a><a href="/nfl/conferences/afc/#nfl-afc-west">AFC West</a>'* ]] || ux09_fail "the Chiefs header links its conference and division: $H"
[[ "$H" == *'<p class="page-back"><a href="/nfl/teams/">All NFL teams</a></p>'* && "$H" != *'league-state'* ]] || ux09_fail "the Chiefs header links back to the NFL teams, with no state for a fresh league: $H"
H="$(team_header "$ML_OUT/ncaa/fbs/teams/alabama/index.html")"
[[ "$H" == *'<a href="/ncaa/fbs/conferences/sec/">Southeastern Conference</a><span>'* && "$H" != *'>SEC<'* && "$H" == *'conference-accent-neutral'* ]] \
  || ux09_fail "a college team links its conference once, without repeating its label as a division: $H"
H="$(team_header "$ML_OUT/cfl/teams/bc-lions/index.html")"
[[ "$H" == *'<p class="eyebrow">Canadian Football League</p>'* && "$H" != *'/conferences/'* ]] || ux09_fail "a team of a league without conferences links none: $H"
# Real counts: the league-scoped story pages of the team.
for t in nfl:chiefs nfl:detroit-lions cfl:bc-lions ncaa-fbs:alabama ncaa-fcs:montana; do
  league="${t%%:*}"; slug="${t#*:}"
  n="$(jq --arg l "$league" --arg s "$slug" '[.stories[] | select((.teams // []) | index($s)) | select((.leagues // []) | index($l))] | length' "$ML_HOME")"
  dir="$(jq -r --arg id "$league" '.competitions[] | select(.id == $id) | .path' "$ML_HOME")"
  word=stories; [[ "$n" == "1" ]] && word=story
  [[ "$(team_header "$ML_OUT${dir}teams/$slug/index.html")" == *"<span>$n $word</span>"* ]] || ux09_fail "$slug must count its $n current $word"
done
# Off-season: the team and conference pages of FCS say so; empty states stay
# in the league.
H="$(team_header "$ML_OUT/ncaa/fcs/teams/montana/index.html")"
[[ "$H" == *'data-league-state="off-season"'* && "$H" == *'All FCS teams'* ]] || ux09_fail "an off-season team page must say so: $H"
grep -q '<a href="/ncaa/fcs/stories/">Browse all FCS stories</a> or <a href="/ncaa/fcs/teams/">pick another FCS team</a>' "$ML_OUT/ncaa/fcs/teams/montana/index.html" \
  || ux09_fail "a team's empty state links its own league's stories and teams"
for page in ncaa/fcs/conferences/big-sky ncaa/fcs/teams ncaa/fcs/conferences; do
  grep -q 'data-league-state="off-season"' "$ML_OUT/$page/index.html" || ux09_fail "$page/ must say the FCS is off-season"
done
check_headers "$ML_OUT"

# Paused leagues: every page of the section says so; a fresh one says nothing.
PAUSED2="$(ml08_variant paused-pro '(.competitions[] | select(.id == "nfl" or .id == "cfl")) |= (.active = false | .state = "disabled")')"
for page in nfl/teams/chiefs nfl/conferences/afc nfl/teams nfl/conferences cfl/teams/bc-lions cfl/teams; do
  grep -q 'data-league-state="disabled"' "$PAUSED2/$page/index.html" && grep -q 'Coverage paused.' "$PAUSED2/$page/index.html" || ux09_fail "$page/ must say coverage is paused"
done
for page in nfl/teams/chiefs nfl/conferences/afc nfl/teams; do
  if grep -q 'class="league-state"' "$ML_OUT/$page/index.html"; then ux09_fail "$page/ must not show a state for an active, fresh league"; fi
done

# Missing optional metadata: no short name, abbreviation, conference or a
# registry division. Labels fall back to full names; nothing is empty or a
# dead link.
META="$(ml08_variant missing-meta '(.competitions[] | select(.id == "cfl")) |= del(.shortName)
  | .teams |= map(if .slug == "bc-lions" then del(.abbreviation, .division)
      elif .slug == "chiefs" then .divisionId = "afc-unknown"
      elif .slug == "detroit-lions" then del(.conference, .divisionId) else . end)')"
expect_trail "$META" cfl/teams/bc-lions '/ Home|/cfl/ Canadian Football League|/cfl/teams/ Teams|*Lions'
H="$(team_header "$META/cfl/teams/bc-lions/index.html")"
[[ "$H" != *'team-mark'* && "$H" == *'All Canadian Football League teams'* ]] || ux09_fail "a team without abbreviation or league short name still reads clearly: $H"
H="$(team_header "$META/nfl/teams/chiefs/index.html")"
[[ "$H" == *'<a href="/nfl/conferences/afc/">American Football Conference</a><span>AFC West</span>'* && "$H" != *'#nfl-afc-unknown'* ]] || ux09_fail "an unknown division is text, never a dead anchor: $H"
H="$(team_header "$META/nfl/teams/detroit-lions/index.html")"
[[ "$H" == *'<span>NFC North</span>'* && "$H" != *'/conferences/'* && "$H" == *'conference-accent-neutral'* ]] || ux09_fail "a team without conference shows its division label as text: $H"
grep -q 'aria-label="Canadian Football League sections"' "$META/cfl/index.html" || ux09_fail "the section navigation is labelled without a short name"
grep -q 'title="Canadian Football League">Canadian Football League</a>' "$META/stories/league-case-grey-cup/index.html" || ux09_fail "a league label falls back to the full name"
check_headers "$META"
check_internal_links "$META"

# Long names and independent teams.
LONG_U="The University of Extraordinarily Long Names at the Northern Plains Agricultural and Mechanical Campus Fighting Pioneers"
LONG_S="Northern Plains Agricultural and Mechanical Campus"
LONGT="$(ml08_variant long-team '(.competitions[] | select(.id == "ncaa-fbs") | .conferences) += [{"id": "independent", "name": "FBS Independents"}]
  | .teams += [{slug: "long-u", name: "'"$LONG_U"'", short_name: "'"$LONG_S"'", abbreviation: "NPAM", league: "ncaa-fbs", conference: "independent"}]')"
LONG_PAGE="$LONGT/ncaa/fbs/teams/long-u/index.html"
grep -q "<h1 class=\"content-title\" id=\"team-heading\">$LONG_U</h1>" "$LONG_PAGE" || ux09_fail "a long university name is the H1 in full"
expect_trail "$LONGT" ncaa/fbs/teams/long-u "/ Home|/ncaa/ NCAA|/ncaa/fbs/ FBS|/ncaa/fbs/teams/ Teams|*$LONG_S"
grep -q "<li class=\"breadcrumbs-name\" aria-current=\"page\">$LONG_S</li>" "$LONG_PAGE" || ux09_fail "a long team name wraps in the trail"
H="$(team_header "$LONG_PAGE")"
[[ "$H" == *'<a href="/ncaa/fbs/conferences/independent/">FBS Independents</a><span>0 stories</span>'* ]] || ux09_fail "an independent team links its independents group, with no division: $H"
check_headers "$LONGT"
check_internal_links "$LONGT"

# An enabled UFL with a team gets the same hierarchy; a disabled one has no
# pages and nothing links to it.
ufl='{"id": "ufl", "name": "United Football League", "shortName": "UFL", "kind": "league", "path": "/ufl/", "leagues": ["ufl"], "inSeason": false, "stories": 0, "teams": 1}'
ufl_team='{slug: "synthetic-ufl", name: "Synthetic UFL Club", short_name: "Synthetic", abbreviation: "SYN", league: "ufl"}'
UFL="$(ml08_variant ufl ".competitions += [$ufl + {section: true, active: true, state: \"off-season\"}] | .teams += [$ufl_team]")"
expect_trail "$UFL" ufl/teams/synthetic-ufl '/ Home|/ufl/ UFL|/ufl/teams/ Teams|*Synthetic'
H="$(team_header "$UFL/ufl/teams/synthetic-ufl/index.html")"
[[ "$H" == *'<p class="eyebrow">United Football League</p>'* && "$H" == *'data-league-state="off-season"'* && "$H" == *'All UFL teams'* ]] || ux09_fail "a UFL team page shows its league, state and way back: $H"
check_headers "$UFL"
check_internal_links "$UFL"
UFL_OFF="$(ml08_variant ufl-off ".competitions += [$ufl + {section: false, active: false, state: \"disabled\"}] | .teams += [$ufl_team]")"
[[ ! -e "$UFL_OFF/ufl/index.html" && ! -e "$UFL_OFF/ufl/teams/synthetic-ufl/index.html" ]] || ux09_fail "a disabled UFL without a section gets no pages"
if grep -rq 'href="/ufl/' "$UFL_OFF"; then ux09_fail "nothing may link to a disabled UFL"; fi
check_internal_links "$UFL_OFF"

# Mobile: trails and local navigation wrap; long names and team text shrink.
CSS="$SRC_WEB_DIR/assets/css/main.css"
for rule in '.breadcrumbs ol' '.league-nav-list' '.team-facts'; do
  sed -n "/^$(sed 's/\./\\./g' <<< "$rule") {/,/^}/p" "$CSS" | grep -q 'flex-wrap: wrap' || ux09_fail "$rule must wrap"
done
sed -n '/^\.breadcrumbs \.breadcrumbs-name {/,/^}/p' "$CSS" | grep -q 'white-space: normal' || ux09_fail "a name in the trail must wrap"
sed -n '/^\.team-hero-text {/,/^}/p' "$CSS" | grep -q 'min-width: 0' || ux09_fail "the team header text must be able to shrink"
log "PASS: UX-09 page headers and breadcrumbs"

# =============================================================================
# Issue #637 / HS-043: the monthly date archive is retired
# =============================================================================
# The 14-day content window made /archive/ show only the current month — a
# duplicate of /stories/. The `month` taxonomy is gone: /archive/ and
# /archive/undated/ are static redirect stubs to /stories/ and
# /stories/undated/, the stories without a publication date have their own
# listing at /stories/undated/ (the /archive/undated/ term of issue #623 /
# HS-039 moved there), and no month page, month pagination or month feed is
# generated. The search index keeps its month field as display data.
log "TEST: HS-043 monthly date archive retired (redirects, /stories/undated/, search intact)"
hs043_fail() { log "FAIL: HS-043: $*"; exit 1; }

# The archive case (web/fixtures/cases/archive): months across two years,
# a repeated slug whose later, older-dated entry owns the story page
# (issue #345 — the ownership follows the later entry), a slug whose owning
# entry is undated and plain undated stories. pagesize=1 forces the
# pagination of the undated listing.
ARCHIVE_WS="$WORK_DIR/case-archive"
fixture_workspace "$ARCHIVE_WS" archive
ARCHIVE_OUT="$WORK_DIR/case-archive-out"
if ! HUGO_PARAMS_ARCHIVE_PAGESIZE=1 hugo -s "$ARCHIVE_WS" --destination "$ARCHIVE_OUT" >> "$LOG_FILE" 2>&1; then
  hs043_fail "the archive snapshot must build"
fi

# /archive/ is a static redirect stub to the story archive: canonical,
# noindex, meta refresh and a visible link — no site chrome, no JavaScript.
ARCHIVE_INDEX="$ARCHIVE_OUT/archive/index.html"
[[ -f "$ARCHIVE_INDEX" ]] || hs043_fail "/archive/ must stay published as a redirect stub"
grep -q '<link rel="canonical" href="https://huddlescope.github.io/stories/">' "$ARCHIVE_INDEX" \
  || hs043_fail "/archive/ must canonically point at the story archive"
grep -q '<meta name="robots" content="noindex">' "$ARCHIVE_INDEX" \
  || hs043_fail "/archive/ must not ask search engines to index the retired page"
grep -q '<meta http-equiv="refresh" content="0; url=/stories/">' "$ARCHIVE_INDEX" \
  || hs043_fail "/archive/ must redirect to the story archive without JavaScript"
grep -q '<a href="/stories/">Continue to the story archive' "$ARCHIVE_INDEX" \
  || hs043_fail "/archive/ must offer a visible link past the redirect"
if grep -q '<script' "$ARCHIVE_INDEX"; then
  hs043_fail "the /archive/ redirect must not carry JavaScript"
fi

# No month pages are generated: none of the snapshot's months, no month
# pagination, no month feeds.
for month in 2024-03 2024-01 2023-04; do
  [[ ! -d "$ARCHIVE_OUT/archive/$month" ]] \
    || hs043_fail "the retired date archive must not generate /archive/$month/"
done
[[ ! -f "$ARCHIVE_OUT/archive/index.xml" ]] || hs043_fail "the retired archive must not publish a feed"

# /archive/undated/ redirects to the undated stories' new home.
UNDATED_REDIRECT="$ARCHIVE_OUT/archive/undated/index.html"
[[ -f "$UNDATED_REDIRECT" ]] || hs043_fail "/archive/undated/ must stay published as a redirect stub"
grep -q '<link rel="canonical" href="https://huddlescope.github.io/stories/undated/">' "$UNDATED_REDIRECT" \
  || hs043_fail "/archive/undated/ must redirect to /stories/undated/"
grep -q '<meta http-equiv="refresh" content="0; url=/stories/undated/">' "$UNDATED_REDIRECT" \
  || hs043_fail "/archive/undated/ must redirect without JavaScript"

# The undated stories keep a server-rendered home at /stories/undated/
# (issue #623 / HS-039's term, moved here): H1, ordered slugs from the
# projection and pre-rendered pagination. This case builds at pagesize 1:
# page/1/ is a redirect stub and the second undated story renders on the
# following page.
UNDATED="$ARCHIVE_OUT/stories/undated"
[[ -f "$UNDATED/index.html" ]] || hs043_fail "the undated listing must be published at /stories/undated/"
grep -q '<h1 class="content-title" id="undated-heading">Undated stories</h1>' "$UNDATED/index.html" \
  || hs043_fail "the undated page needs its own H1"
grep -q '<a href="/stories/archive-case-flip/">' "$UNDATED/index.html" \
  || hs043_fail "the undated page must list the story whose owning entry is undated"
grep -q 'Page 1 of 2' "$UNDATED/index.html" || hs043_fail "the undated page must count its pages"
grep -q '<a class="pager-link" href="/stories/undated/page/2/" rel="next">Older stories</a>' "$UNDATED/index.html" \
  || hs043_fail "the pager must be a real link (no JavaScript needed)"
grep -q '<a href="/stories/archive-case-undated/">' "$UNDATED/page/2/index.html" \
  || hs043_fail "the undated page must list the plain undated stories"
grep -q 'Looking for dated stories? <a href="/stories/">Browse every story, newest first</a>' "$UNDATED/index.html" \
  || hs043_fail "the undated page must point back at the newest-first story archive"
# Only undated stories: the dated stories of the case (including march-a,
# whose owning entry is dated even though an older entry repeated the slug)
# stay out of the listing.
if grep -qE 'archive-case-(march|january|2023)' "$UNDATED/index.html" "$UNDATED/page/2/index.html"; then
  hs043_fail "a dated story must not appear on the undated page"
fi
[[ "$(site_story_pages "$ARCHIVE_OUT")" == "7" ]] || hs043_fail "the archive case must render its 7 unique story pages"

# The navigation drops the retired archive: no /archive/ link anywhere on
# the home page (masthead Explore menu and bottom bar sheet included).
if grep -q 'href="/archive/"' "$ARCHIVE_OUT/index.html"; then
  hs043_fail "the navigation must not link the retired date archive"
fi

# The search index is unchanged: owning entries only, newest first, undated
# last, public fields only (title, slug, month — the month is display data
# since issue #637, the index contract of issue #33 stays).
SEARCH_INDEX="$ARCHIVE_OUT/search/index.json"
[[ -f "$SEARCH_INDEX" ]] || hs043_fail "the search index must be published"
[[ "$(jq -r '.count' "$SEARCH_INDEX")" == "7" ]] || hs043_fail "the search index must carry one entry per unique story"
ORDER=$(jq -r '.entries | map(.s) | join(" ")' "$SEARCH_INDEX")
[[ "$ORDER" == "archive-case-march-c archive-case-march-b archive-case-january archive-case-2023 archive-case-march-a archive-case-flip archive-case-undated" ]] \
  || hs043_fail "the search index must be newest first with undated stories last (got '$ORDER')"
[[ "$(jq -r '.entries[] | select(.s == "archive-case-march-a") | .t' "$SEARCH_INDEX")" == "Archive case: March headline A, reprinted" ]] \
  || hs043_fail "the search index must carry the owning entry's title"
[[ "$(jq -r '[.entries[] | select(.m == "") | .s] | join(" ")' "$SEARCH_INDEX")" == "archive-case-flip archive-case-undated" ]] \
  || hs043_fail "undated stories must stay searchable with an empty month"
FIELDS=$(jq -r '.entries[0] | keys_unsorted | join(",")' "$SEARCH_INDEX")
# Issue #565 (HS-RD-08) adds the dialog chips: at (publication time),
# lg (league, when the story has one) and src (publisher). Issue #567
# (HS-RD-10) adds i (the snapshot story ID the Saved bookmarks resolve).
# Public fields only; the HS-RD-08 block pins the full contract.
[[ "$FIELDS" == "at,m,s,src,t" || "$FIELDS" == "at,lg,m,s,src,t" \
   || "$FIELDS" == "at,i,m,s,src,t" || "$FIELDS" == "at,i,lg,m,s,src,t" ]] \
  || hs043_fail "the search index may carry public fields only (got '$FIELDS')"
[[ "$(jq -r '.maxEntries' "$SEARCH_INDEX")" == "20000" ]] || hs043_fail "the search index must declare its cap"

# The cap: maxEntries=1 publishes exactly one entry (newest first).
SEARCH_CAP_OUT="$WORK_DIR/case-archive-search-cap"
if ! HUGO_PARAMS_ARCHIVE_PAGESIZE=1 HUGO_PARAMS_SEARCH_MAXENTRIES=1 hugo -s "$ARCHIVE_WS" --destination "$SEARCH_CAP_OUT" >> "$LOG_FILE" 2>&1; then
  hs043_fail "the archive snapshot must build with a search cap"
fi
[[ "$(jq -r '.count' "$SEARCH_CAP_OUT/search/index.json")" == "1" ]] \
  && [[ "$(jq -r '.entries | length' "$SEARCH_CAP_OUT/search/index.json")" == "1" ]] \
  || hs043_fail "maxEntries=1 must publish exactly one entry"
[[ "$(jq -r '.entries[0].s' "$SEARCH_CAP_OUT/search/index.json")" == "archive-case-march-c" ]] \
  || hs043_fail "the capped index must keep the newest story"

# /search/ has no HTML output at all.
[[ ! -f "$ARCHIVE_OUT/search/index.html" ]] || hs043_fail "/search/ must not render an HTML page"

# The sitemap lists the redirect stubs, the undated listing and the search
# index — and none of the retired month pages.
for entry in '/archive/' '/archive/undated/' '/stories/undated/' '/search/index.json'; do
  grep -q "<loc>https://huddlescope.github.io$entry</loc>" "$ARCHIVE_OUT/sitemap.xml" \
    || hs043_fail "the sitemap must list $entry"
done
if grep -qE '<loc>https://huddlescope\.github\.io/archive/20' "$ARCHIVE_OUT/sitemap.xml"; then
  hs043_fail "the sitemap must not list the retired month pages"
fi

# Progressive enhancement on /stories/: the form is rendered hidden, one
# inline script reveals it without shifting the cards, and the behaviour
# script is minified, fingerprinted and integrity-checked. Without
# JavaScript the paginated archive is the complete experience.
STORIES_PAGE="$ARCHIVE_OUT/stories/index.html"
grep -q '<form class="site-search" data-site-search data-search-index="/search/index.json" data-stories-base="/stories/" role="search" aria-label="Search stories" hidden>' "$STORIES_PAGE" \
  || hs043_fail "the story archive must render the hidden search form"
grep -qF "<script>document.querySelector('form[data-site-search]').hidden = false;</script>" "$STORIES_PAGE" \
  || hs043_fail "the search form reveal must be a one-line inline script"
JS_PATH=$(grep -o '/js/site-search[^"]*\.js' "$STORIES_PAGE" | head -1)
[[ -n "$JS_PATH" ]] || hs043_fail "the story archive must load the search script"
[[ -f "$ARCHIVE_OUT$JS_PATH" ]] || hs043_fail "the fingerprinted search script must be published"
grep -q '<script src="/js/site-search[^"]*" integrity="sha256-[^"]*" defer></script>' "$STORIES_PAGE" \
  || hs043_fail "the search script must be fingerprinted and integrity-checked"
grep -q 'Looking for a story with no publication date? <a href="/stories/undated/">Browse the undated stories</a>' "$STORIES_PAGE" \
  || hs043_fail "the story archive must point at the undated stories"

# Determinism: a second build of the same snapshot is byte-identical.
ARCHIVE_OUT2="$WORK_DIR/case-archive-out-2"
if ! HUGO_PARAMS_ARCHIVE_PAGESIZE=1 hugo -s "$ARCHIVE_WS" --destination "$ARCHIVE_OUT2" >> "$LOG_FILE" 2>&1; then
  hs043_fail "the second archive build must succeed"
fi
if [[ "$(site_tree_digest "$ARCHIVE_OUT")" != "$(site_tree_digest "$ARCHIVE_OUT2")" ]]; then
  hs043_fail "the archive and search output must be byte-identical across builds"
fi

# The full sample: the redirect stubs replace the month directories, and the
# search form and the four-entry index are unchanged (two dated stories
# newest first, two undated last).
[[ -f "$WEB_DIR/public/archive/index.html" && -f "$WEB_DIR/public/archive/undated/index.html" ]] \
  || hs043_fail "the full sample must build its redirect stubs"
[[ ! -d "$WEB_DIR/public/archive/2024-03" && ! -d "$WEB_DIR/public/archive/2023-04" ]] \
  || hs043_fail "the full sample must not generate month pages"
if grep -q '<a href="/archive/">' "$WEB_DIR/public/index.html"; then
  hs043_fail "the primary navigation must not link the retired archive"
fi
MAIN_SEARCH=$(jq -r '.entries | map(.s + ":" + .m) | join(" ")' "$WEB_DIR/public/search/index.json")
[[ "$MAIN_SEARCH" == "top-free-agents-2024:2024-03 2023-draft-mock:2023-04 preseason-week-1-overview: pro-bowl-2025-format:" ]] \
  || hs043_fail "the full sample search index must be newest first with undated stories last (got '$MAIN_SEARCH')"
grep -q 'form class="site-search"' "$WEB_DIR/public/stories/index.html" \
  || hs043_fail "the full sample story archive must carry the search form"

# The empty snapshot: /archive/ keeps redirecting, and the undated listing
# explains itself instead of 404-ing (the page is always published).
grep -q '<meta http-equiv="refresh" content="0; url=/stories/">' "$EMPTY_WS/public/archive/index.html" \
  || hs043_fail "the empty snapshot must keep the /archive/ redirect"
grep -q 'No stories are missing a publication date.' "$EMPTY_WS/public/stories/undated/index.html" \
  || hs043_fail "the empty snapshot must render the undated empty state"

log "PASS: HS-043 monthly date archive retired (redirects, /stories/undated/, search index intact)"
# =============================================================================
# Issue #573, issue #637 (HS-043): the undated listing is resolved once per
# build
# =============================================================================
# Hugo renders a list template once per paginator page, so the undated
# stories' slugs must not be resolved inside layouts/undated.html: an
# n-story listing at pageSize P would then run n site.GetPage lookups on
# each of its ceil(n/P) pages (n x ceil(n/P) instead of n), the same
# quadratic shape that made the retired month pages of the date archive
# slow (issue #573) and that the note in partials/stories/archive-order.html
# records for /stories/ (issue #506). The undated layout reads the slugs
# through partialCached keyed by the page path, so the lookups run once per
# build. These guards fail if that resolution moves back into the per-page
# template.
log "TEST: HS-573 undated listing resolution"
hs573_fail() { log "FAIL: HS-573: $*"; exit 1; }

if grep -rn 'site\.GetPage' "$SRC_WEB_DIR/layouts/undated.html" >> "$LOG_FILE" 2>&1; then
  hs573_fail "the undated layout resolves story pages inline: Hugo renders it once per paginator page, so the listing would be scanned once per output page instead of once per build"
fi
[[ -f "$SRC_WEB_DIR/layouts/partials/stories/undated-stories.html" ]] \
  || hs573_fail "the cached undated resolver partial is missing"
grep -q 'partialCached "stories/undated-stories.html" . .Path' "$SRC_WEB_DIR/layouts/undated.html" \
  || hs573_fail "the undated page must read its stories through partialCached"
# The resolver is only ever reached through the cache: an uncached partial
# call runs the lookups again on every paginator page, which is the
# regression this guard exists to catch.
if grep -rn 'partial "stories/undated-stories.html"' "$SRC_WEB_DIR/layouts/" >> "$LOG_FILE" 2>&1; then
  hs573_fail "the undated resolver must be called through partialCached, never through a plain partial call"
fi

# The cached list is the whole listing, not a page of it: 30 undated stories
# at pageSize 7 render 5 pages and every story lands on exactly one of them,
# slug-sorted (they have no date to order by). The HS-043 case has two
# undated stories, so this is the shape that exercises a listing spanning
# several pages.
ARCHIVE_BULK_WS="$WORK_DIR/case-archive-bulk"
fixture_workspace "$ARCHIVE_BULK_WS" archive
jq '
  ([range(0; 28)] | map(
    . as $i | ("archive-case-bulk-" + ($i | tostring)) as $s
    | { storyId: $s, slug: $s,
        firstSeenAt: "2024-03-01T00:00:00Z",
        title: ("Archive case: bulk " + ($i | tostring)),
        description: ("Archive case: bulk " + ($i | tostring) + " \u2014 summary."),
        canonical: ("/stories/" + $s + "/"),
        teams: [],
        articles: [{ sourceId: "espn", sourceName: "ESPN",
                     url: ("https://espn.example.com/nfl/" + $s),
                     title: ("ESPN coverage of " + $s) }],
        source: "espn", pageKey: $s })) as $bulk
  | .storyPages += $bulk
  | .stories += ($bulk | map({
      id: .storyId, title: .title, summary: .description,
      score: 50, evidenceLevel: "reported", evidenceLevelCSS: "reported",
      publishers: [{ id: "espn-nfl", name: "ESPN", url: "https://espn.example.com/nfl/x" }],
      teams: [], storyPath: .canonical }))
' "$FIXTURES_DIR/cases/archive/homepage.json" > "$ARCHIVE_BULK_WS/data/homepage.json"
ARCHIVE_BULK_OUT="$WORK_DIR/case-archive-bulk-out"
if ! HUGO_PARAMS_ARCHIVE_PAGESIZE=7 hugo -s "$ARCHIVE_BULK_WS" --destination "$ARCHIVE_BULK_OUT" >> "$LOG_FILE" 2>&1; then
  hs573_fail "the archive snapshot must build with a 30-story undated listing"
fi
ARCHIVE_BULK_UNDATED="$ARCHIVE_BULK_OUT/stories/undated"
# 30 stories at pageSize 7: page 1 plus page/2..page/5.
# The listing's stories are read back through the story identity every card
# carries (data-story, set from the projection's storyId by
# content/stories/_content.gotmpl). Pinning the headline markup instead would
# make this test fail on any card change: the headline target depends on the
# publisher count (#560) and the card is shared with the homepage views
# (#561), so a listing test must not depend on either.
ARCHIVE_BULK_IDS=()
for page_file in "$ARCHIVE_BULK_UNDATED/index.html" "$ARCHIVE_BULK_UNDATED"/page/{2..5}/index.html; do
  [[ -f "$page_file" ]] || hs573_fail "a 30-story listing at pageSize 7 must render page 1 and pages 2-5 (missing $page_file)"
  # A page without a single story is a failure to report, not a pipeline exit:
  # grep finds nothing, and under pipefail that would end the run with no
  # message at all.
  page_ids="$(grep -o 'data-story="[^"]*"' "$page_file" | sed 's/^data-story="//; s/"$//')" || page_ids=""
  [[ -n "$page_ids" ]] || hs573_fail "a page of the undated listing must list its stories (${page_file#"$ARCHIVE_BULK_OUT"})"
  while IFS= read -r story_id; do
    if [[ -n "$story_id" ]]; then
      ARCHIVE_BULK_IDS+=("$story_id")
    fi
  done <<< "$page_ids"
done
ARCHIVE_BULK_COUNT=${#ARCHIVE_BULK_IDS[@]}
[[ "$ARCHIVE_BULK_COUNT" == "30" ]] \
  || hs573_fail "the undated listing must carry all 30 stories across its pages (got $ARCHIVE_BULK_COUNT)"
ARCHIVE_BULK_UNIQUE=$(printf '%s\n' "${ARCHIVE_BULK_IDS[@]}" | sort -u | wc -l | tr -d ' ')
[[ "$ARCHIVE_BULK_UNIQUE" == "30" ]] \
  || hs573_fail "every undated story must land on exactly one of its pages (30 listed, $ARCHIVE_BULK_UNIQUE distinct)"
[[ "${ARCHIVE_BULK_IDS[0]}" == "archive-case-bulk-0" ]] \
  || hs573_fail "the undated listing must be slug-sorted: ${ARCHIVE_BULK_IDS[0]}"
[[ ! -f "$ARCHIVE_BULK_UNDATED/page/6/index.html" ]] \
  || hs573_fail "a 30-story listing at pageSize 7 must stop at page 5"

log "PASS: HS-573 undated listing (resolved once per build, complete across its pages)"
# =============================================================================
# Issue #623 / HS-039: pagination depth cap on the per-entity listings
# =============================================================================
# The per-entity listings (team pages, league story archives) bound their
# paginator tree at [params.archive] maxPages so a listing can never grow an
# unbounded /page/N/ subtree (#620's 203 MB of paginator pages). The
# universal paths are never capped and stay the no-JavaScript route to the
# complete archive: /stories/, /stories/undated/ and the paginated listings
# that stay uncapped.
log "TEST: HS-039 pagination depth cap"
hs039_fail() { log "FAIL: HS-039: $*"; exit 1; }

# The cap case: the leagues fixture plus 14 older-dated chiefs stories, so
# the team's recent list holds 14 stories (its one ranked story is excluded
# from recent) and the NFL listing holds 16 story pages. Built at pageSize 5
# with maxPages 2: every capped listing stops at 10 stories / 2 pages.
CAP_WS="$WORK_DIR/case-cap"
fixture_workspace "$CAP_WS" leagues
jq '
  ([range(0; 14)] | map(
    . as $i | ("hs039-cap-" + ($i | tostring)) as $s
    | { storyId: $s, slug: $s,
        firstSeenAt: "2024-03-01T00:00:00Z",
        title: ("HS-039 cap case " + ($i | tostring)),
        description: ("HS-039 cap case " + ($i | tostring) + " — summary."),
        canonical: ("/stories/" + $s + "/"),
        teams: ["chiefs"],
        leagues: ["nfl"],
        articles: [{ sourceId: "espn", sourceName: "ESPN",
                     url: ("https://espn.example.com/nfl/" + $s),
                     title: ("ESPN coverage of " + $s),
                     publishedAt: "2024-03-10T00:00:00Z" }],
        source: "espn", pageKey: $s,
        firstPublishedAt: "2024-03-01T00:00:00Z",
        lastPublishedAt: "2024-03-10T00:00:00Z" })) as $cap
  | .storyPages += $cap
  | .stories += ($cap | map({
      id: .storyId, title: .title, summary: .description,
      firstPublishedAt: .firstPublishedAt, lastPublishedAt: .lastPublishedAt,
      score: 40, evidenceLevel: "reported", evidenceLevelCSS: "reported",
      publishers: [{ id: "espn-nfl", name: "ESPN", url: "https://espn.example.com/nfl/x" }],
      teams: ["chiefs"], storyPath: .canonical }))
' "$ML_HOME" > "$CAP_WS/data/homepage.json"
CAP_OUT="$WORK_DIR/case-cap-out"
if ! HUGO_PARAMS_ARCHIVE_PAGESIZE=5 HUGO_PARAMS_ARCHIVE_MAXPAGES=2 HUGO_PARAMS_TEAMPAGE_PAGESIZE=5 \
  hugo -s "$CAP_WS" --destination "$CAP_OUT" >> "$LOG_FILE" 2>&1; then
  hs039_fail "the cap snapshot must build"
fi

# The team page stops at maxPages: 14 recent stories at pageSize 5 capped at
# 2 pages, the header still counts all 15 of the team's stories, and the cap
# note is a real server-rendered link past the cap.
TEAM_CAP="$CAP_OUT/nfl/teams/chiefs"
grep -q 'Page 1 of 2' "$TEAM_CAP/index.html" || hs039_fail "the capped team listing must stop at maxPages"
[[ -f "$TEAM_CAP/page/2/index.html" ]] || hs039_fail "the capped team listing must render its last page"
[[ ! -f "$TEAM_CAP/page/3/index.html" ]] || hs039_fail "the capped team listing must not render pages past maxPages"
grep -q '<span>15 stories</span>' "$TEAM_CAP/index.html" \
  || hs039_fail "the team header must still count every story of the team"
grep -q 'This listing shows the newest 10 of 14 stories. <a href="/nfl/stories/">Browse all NFL stories</a> or <a href="/stories/">browse every story</a>.' "$TEAM_CAP/index.html" \
  || hs039_fail "the capped team listing must carry the no-JS cap note past the cap"

# The league story archive is capped the same way: 16 NFL pages at pageSize 5
# stop at 2 pages with the cap note.
LEAGUE_CAP="$CAP_OUT/nfl/stories"
grep -q 'Page 1 of 2' "$LEAGUE_CAP/index.html" || hs039_fail "the capped league listing must stop at maxPages"
[[ ! -f "$LEAGUE_CAP/page/3/index.html" ]] || hs039_fail "the capped league listing must not render pages past maxPages"
grep -q 'This listing shows the newest 10 of 16 stories.' "$LEAGUE_CAP/index.html" \
  || hs039_fail "the capped league listing must carry the cap note"

# The universal paths are never capped: 18 story pages at pageSize 5 render
# all 4 pages of /stories/, and neither page carries a cap note. Issue #637
# (HS-043): the month pages are gone with the date archive; /stories/undated/
# is the other universal path and shares the never-capped template pattern
# (layouts/undated.html calls no cap partial).
[[ -f "$CAP_OUT/stories/page/4/index.html" ]] || hs039_fail "/stories/ must stay uncapped: all pages must render"
grep -q 'Page 1 of 4' "$CAP_OUT/stories/index.html" || hs039_fail "/stories/ must list every story"
if grep -rn 'pagination/cap' "$SRC_WEB_DIR/layouts/undated.html" >> "$LOG_FILE" 2>&1; then
  hs039_fail "/stories/undated/ must stay uncapped like /stories/"
fi
for uncapped_page in "$CAP_OUT/stories/index.html" "$CAP_OUT/stories/page/4/index.html"; do
  if grep -q 'This listing shows the newest' "$uncapped_page"; then
    hs039_fail "an uncapped path must not carry a cap note (${uncapped_page#"$CAP_OUT"})"
  fi
done

# maxPages=0 (or unset) disables the cap: the same snapshot with the cap off
# renders every page of every listing.
CAP_OFF="$WORK_DIR/case-cap-off"
if ! HUGO_PARAMS_ARCHIVE_PAGESIZE=5 HUGO_PARAMS_ARCHIVE_MAXPAGES=0 HUGO_PARAMS_TEAMPAGE_PAGESIZE=5 \
  hugo -s "$CAP_WS" --destination "$CAP_OFF" >> "$LOG_FILE" 2>&1; then
  hs039_fail "the cap snapshot must build with the cap disabled"
fi
[[ -f "$CAP_OFF/nfl/teams/chiefs/page/3/index.html" ]] || hs039_fail "maxPages=0 must disable the team-listing cap"
grep -q 'Page 1 of 3' "$CAP_OFF/nfl/teams/chiefs/index.html" || hs039_fail "the uncapped team listing must render every page"

log "PASS: HS-039 pagination depth cap (team and league listings capped, /stories/ uncapped, cap note without JS)"

# =============================================================================
# Issue #624 (HS-040): two-tier story rendering
# =============================================================================
log "TEST: HS-040 two-tier story rendering"
hs040_fail() { log "FAIL: HS-040: $*"; exit 1; }

# The production defaults ship in web/hugo.toml (documented next to the keys).
grep -q '^  storiesTwoTier = true$' "$SRC_WEB_DIR/hugo.toml" \
  || hs040_fail "hugo.toml must default storiesTwoTier to true"
grep -q '^  storiesFullTierDays = 5$' "$SRC_WEB_DIR/hugo.toml" \
  || hs040_fail "hugo.toml must default storiesFullTierDays to 5"

# The base fixture under the production defaults: its stories are pinned to
# 2023/24 (generatedAt 2026-11-13), so every story renders its stub. The
# canonical URLs never change: the stub pages live at the same paths.
STUB_WS="$WORK_DIR/case-hs040"
fixture_workspace "$STUB_WS"
STUB_OUT="$WORK_DIR/case-hs040-out"
if ! HUGO_PARAMS_STORIESTWOTIER=true hugo -s "$STUB_WS" --destination "$STUB_OUT" >> "$LOG_FILE" 2>&1; then
  hs040_fail "the snapshot must build with the two-tier rendering enabled"
fi

STUB_MAX_BYTES="${STUB_MAX_BYTES:-4096}"
for story in top-free-agents-2024 2023-draft-mock pro-bowl-2025-format preseason-week-1-overview; do
  PAGE="$STUB_OUT/stories/$story/index.html"
  [[ -f "$PAGE" ]] || hs040_fail "the canonical story URL must stay published: /stories/$story/"
  BYTES=$(wc -c < "$PAGE" | tr -d ' ')
  [[ "$BYTES" -le "$STUB_MAX_BYTES" ]] || hs040_fail "the $story stub is ${BYTES} bytes, over the ${STUB_MAX_BYTES}-byte budget (STUB_MAX_BYTES)"
  grep -q '<h1>' "$PAGE" || hs040_fail "the $story stub must carry the headline"
  grep -q 'rel="canonical"' "$PAGE" || hs040_fail "the $story stub must carry its canonical link"
  grep -q 'href="/stories/"' "$PAGE" || hs040_fail "the $story stub must link back into /stories/ without JS"
  if grep -q '<script' "$PAGE"; then
    hs040_fail "the $story stub must not carry JavaScript"
  fi
  if grep -q 'site-header' "$PAGE"; then
    hs040_fail "the $story stub must not carry the site chrome"
  fi
done

# The dated stub: publication dates, the league chip and the link to the
# publisher's original article. Issue #637 (HS-043) retired the month link
# the stub used to carry; the story archive is the way back in.
DRAFT="$STUB_OUT/stories/2023-draft-mock/index.html"
grep -q 'datetime="2023-04-20T10:00:00Z"' "$DRAFT" \
  || hs040_fail "the dated stub must show its first publication date"
if grep -q 'href="/archive/' "$DRAFT"; then
  hs040_fail "the stub must not link the retired monthly date archive (issue #637)"
fi
grep -q 'href="/nfl/"' "$DRAFT" \
  || hs040_fail "the dated stub must carry its league chip"
grep -q 'href="https://www.espn.com/nfl/draft-mock-2023"' "$DRAFT" \
  || hs040_fail "the dated stub must link the original article"

# The team-page navigation: a stub for a story with teams links its team
# page without JS.
grep -q 'href="/nfl/teams/chiefs/"' "$STUB_OUT/stories/top-free-agents-2024/index.html" \
  || hs040_fail "the stub must link its team page without JS"

# The undated stub: the undated stories' page (issue #637; the /archive/
# undated/ term it replaces) and its source link.
UND="$STUB_OUT/stories/preseason-week-1-overview/index.html"
grep -q 'href="/stories/undated/"' "$UND" \
  || hs040_fail "the undated stub must link the undated stories' page"
grep -q 'href="https://www.espn.com/nfl/story/_/id/40000002"' "$UND" \
  || hs040_fail "the undated stub must link its original article"

# Merged-identity alias redirects survive the stub tier.
grep -q 'http-equiv="refresh"' "$STUB_OUT/stories/2023-draft-mock-original/index.html" \
  || hs040_fail "the alias redirects must survive the stub tier"

# No-JS reachability: server-rendered links open the stub pages from the
# story archive and the undated stories' page; the search index
# (same projection) still names the stubs.
grep -q 'href="/stories/2023-draft-mock/"' "$STUB_OUT/stories/index.html" \
  || hs040_fail "the story archive must list stub stories without JS"
# The undated stories are single-source legacy cards: they link their
# publisher directly (RSS-441), so the undated listing carries the stub's
# story card rather than a story-page link.
grep -q 'data-story="preseason-week-1-overview"' "$STUB_OUT/stories/undated/index.html" \
  || hs040_fail "the undated stories' page must carry undated stub stories"
grep -q '"s":"2023-draft-mock"' "$STUB_OUT/search/index.json" \
  || hs040_fail "the search index must keep stub stories findable"

# Tier boundary: a story published inside the newest storiesFullTierDays of
# the snapshot's generatedAt keeps the full layout; the older stories of the
# same snapshot stay stubs.
FRESH_WS="$WORK_DIR/case-hs040-fresh"
fixture_workspace "$FRESH_WS"
jq '.storyPages[0].lastPublishedAt = "2026-11-13T09:00:00Z"' "$STUB_WS/data/homepage.json" > "$FRESH_WS/data/homepage.json"
FRESH_OUT="$WORK_DIR/case-hs040-fresh-out"
if ! HUGO_PARAMS_STORIESTWOTIER=true hugo -s "$FRESH_WS" --destination "$FRESH_OUT" >> "$LOG_FILE" 2>&1; then
  hs040_fail "the tier-boundary snapshot must build"
fi
FRESH="$FRESH_OUT/stories/top-free-agents-2024/index.html"
grep -q 'class="site-header"' "$FRESH" \
  || hs040_fail "a story inside the newest tier must keep the full layout"
grep -q 'story-detail' "$FRESH" \
  || hs040_fail "a story inside the newest tier must render the detail layout"
grep -q 'team-chip' "$FRESH" \
  || hs040_fail "the full layout must keep the team chips"
[[ -f "$FRESH_OUT/stories/2023-draft-mock/index.html" ]] || hs040_fail "the older story must stay published beside the fresh one"

# The threshold is configurable: widening storiesFullTierDays back over the
# 2023 stories moves them into the full tier; undated stories stay stubs.
DAYS_OUT="$WORK_DIR/case-hs040-days-out"
if ! HUGO_PARAMS_STORIESTWOTIER=true HUGO_PARAMS_STORIESFULLTIERDAYS=1350 \
  hugo -s "$STUB_WS" --destination "$DAYS_OUT" >> "$LOG_FILE" 2>&1; then
  hs040_fail "the widened-tier snapshot must build"
fi
grep -q 'class="site-header"' "$DAYS_OUT/stories/2023-draft-mock/index.html" \
  || hs040_fail "storiesFullTierDays must widen the full tier"
grep -q 'No publication date' "$DAYS_OUT/stories/preseason-week-1-overview/index.html" \
  || hs040_fail "undated stories must stay stubs at any threshold"

# The rollback switch: storiesTwoTier = false renders every story page with
# the full layout again (same snapshot, same URLs).
SWITCH_OUT="$WORK_DIR/case-hs040-switch-out"
if ! HUGO_PARAMS_STORIESTWOTIER=false \
  hugo -s "$STUB_WS" --destination "$SWITCH_OUT" >> "$LOG_FILE" 2>&1; then
  hs040_fail "the rollback snapshot must build"
fi
grep -q 'class="site-header"' "$SWITCH_OUT/stories/2023-draft-mock/index.html" \
  || hs040_fail "storiesTwoTier = false must restore the full layout"
grep -q 'class="site-header"' "$SWITCH_OUT/stories/preseason-week-1-overview/index.html" \
  || hs040_fail "storiesTwoTier = false must restore undated story pages too"

log "PASS: HS-040 two-tier story rendering (stubs under the defaults, full pages inside the tier, configurable threshold, rollback switch, no-JS reachability)"

# =============================================================================
# Issue #34 (HS-034): static build size budget
# =============================================================================

# The static build must stay inside the budgets defined in
# docs/performance-budgets.md, which are derived from the GitHub Pages free
# tier limits (a published site may be no larger than 1 GB; see
# https://docs.github.com/en/pages/getting-started-with-github-pages/github-pages-limits).
# This check bounds the fixture build on every PR; the production build is
# bounded by SITE_PUBLISH_MAX_BYTES (default 400 MiB, lowered 2026-12-21
# with measured evidence after the issue #620 shrink levers) in
# .github/workflows/publish-site.yml. Measured fixture baseline: ~2.5 MB
# (Dec 2026). Raise SITE_FIXTURE_MAX_BYTES only with measured evidence.
SITE_FIXTURE_MAX_BYTES="${SITE_FIXTURE_MAX_BYTES:-10485760}"  # 10 MiB
FIXTURE_SITE_KB=$(du -sk "$WEB_DIR/public" | awk '{print $1}')
FIXTURE_SITE_BYTES=$((FIXTURE_SITE_KB * 1024))
if [[ "$FIXTURE_SITE_BYTES" -gt "$SITE_FIXTURE_MAX_BYTES" ]]; then
  log "FAIL: HS-034: the fixture site build is ${FIXTURE_SITE_BYTES} bytes, over the ${SITE_FIXTURE_MAX_BYTES}-byte budget (SITE_FIXTURE_MAX_BYTES); see docs/performance-budgets.md"
  exit 1
fi
log "PASS: HS-034 static build size budget (fixture site ${FIXTURE_SITE_BYTES} bytes ≤ ${SITE_FIXTURE_MAX_BYTES} bytes)"

# =============================================================================
# Issue #251 / PUB-05: the repository tree was not touched
# =============================================================================
if [[ "$(site_tree_digest "$SRC_WEB_DIR")" != "$WEB_DIGEST_BEFORE" ]]; then
  log "FAIL: site-test modified files under web/ (fixture tests must be isolated)"
  exit 1
fi
log "PASS: web/ unchanged (no production data, content or build output touched)"

# =============================================================================
# Issue #640 / HS-045: the league scoreboard strip
# =============================================================================
# The strip is display data only: web/fixtures/games.json (shaped exactly like
# `huddlescope games fetch` output — internal/games writes the same contract)
# lands in the fixture workspace's data/ and web/layouts/partials/league/
# games-strip.html renders one section at the top of each league page whose
# league has a matchday. Every failure degrades silently: no games.json, no
# strip — never an empty titled section, and the page's own content renders
# exactly as before. The strip never gates publication (docs/games-strip.md).
hs045_fail() { log "FAIL: HS-045: $*"; exit 1; }
log "TEST: HS-045 league scoreboard strip"

# The leagues case builds every league section (NFL, CFL, FBS, FCS) with team
# pages for the Chiefs, Lions, BC Lions, Alabama and Montana; the case's
# games.json names those teams under the case's slugs (linked) plus Buffalo
# Bills, San Francisco 49ers, Georgia Bulldogs and Chattanooga Mocs with no
# slug (plain text: the strip links only what the projection resolved).
HS045_WS="$WORK_DIR/case-hs045"
fixture_workspace "$HS045_WS" leagues
if ! hugo -s "$HS045_WS" --destination "$HS045_WS/public" >> "$LOG_FILE" 2>&1; then
  hs045_fail "the leagues snapshot must build with games.json"
fi

HS045_NFL="$HS045_WS/public/nfl/index.html"
HS045_FBS="$HS045_WS/public/ncaa/fbs/index.html"
HS045_FCS="$HS045_WS/public/ncaa/fcs/index.html"

[[ -f "$HS045_NFL" ]] || hs045_fail "the NFL league page was not built"
grep -q 'class="games-strip"' "$HS045_NFL" || hs045_fail "the NFL page renders no scoreboard strip"
grep -q 'data-league="nfl"' "$HS045_NFL" || hs045_fail "the strip is not tagged with its league"
grep -q 'games-strip-week">Week 16' "$HS045_NFL" || hs045_fail "the strip does not show the matchday label"
grep -q 'games-strip-note' "$HS045_NFL" || hs045_fail "the strip is missing the not-a-live-dashboard note"
grep -q 'This is not a live or real-time dashboard' "$HS045_NFL" || hs045_fail "the not-a-live-dashboard wording is missing"

# Registered teams link to their team pages; names the projection did not
# resolve stay plain text (the strip never guesses a link).
grep -q 'href="/nfl/teams/chiefs/"' "$HS045_NFL" || hs045_fail "a registered team lost its team link"
grep -q 'href="/nfl/teams/detroit-lions/"' "$HS045_NFL" || hs045_fail "a registered team lost its team link"
if grep -Eq '<a [^>]*>[^<]*(Buffalo Bills|San Francisco 49ers)' "$HS045_NFL"; then
  hs045_fail "an unmatched team name was linked to a team page"
fi

# The NCAA subdivision pages render their own strips from the same file.
[[ -f "$HS045_FBS" ]] || hs045_fail "the FBS league page was not built"
grep -q 'data-league="ncaa-fbs"' "$HS045_FBS" || hs045_fail "the FBS page renders no strip"
grep -q 'games-strip-week">Week 16' "$HS045_FBS" || hs045_fail "the FBS strip does not show the matchday label"
grep -q 'href="/ncaa/fbs/teams/alabama/"' "$HS045_FBS" || hs045_fail "the FBS strip lost its team link"
if grep -Eq '<a [^>]*>[^<]*Georgia Bulldogs' "$HS045_FBS"; then
  hs045_fail "the FBS strip linked a team with no team page"
fi
[[ -f "$HS045_FCS" ]] || hs045_fail "the FCS league page was not built"
grep -q 'data-league="ncaa-fcs"' "$HS045_FCS" || hs045_fail "the FCS page renders no strip"
grep -q 'href="/ncaa/fcs/teams/montana/"' "$HS045_FCS" || hs045_fail "the FCS strip lost its team link"
if grep -Eq '<a [^>]*>[^<]*Chattanooga Mocs' "$HS045_FCS"; then
  hs045_fail "the FCS strip linked a team with no team page"
fi

# A league with no matchday in games.json renders no strip and no empty
# titled section (CFL is exactly this case in production today: ESPN's CFL
# calendar is stale at 2023).
HS045_CFL="$HS045_WS/public/cfl/index.html"
[[ -f "$HS045_CFL" ]] || hs045_fail "the CFL league page was not built"
if grep -q 'games-strip' "$HS045_CFL"; then
  hs045_fail "a league with no matchday rendered a strip: $HS045_CFL"
fi
if grep -qi 'scoreboard' "$HS045_CFL"; then
  hs045_fail "an empty scoreboard heading leaked into the CFL page"
fi

# The silent-degradation path: without games.json the pages build clean and
# lose nothing but the strip (no games.json is a valid, ordinary state).
HS045_WS2="$WORK_DIR/case-hs045-nostrip"
fixture_workspace "$HS045_WS2" leagues
# fixture_workspace copies the leagues case's own games.json; this workspace
# must model the ordinary no-games.json state instead.
rm -f "$HS045_WS2/data/games.json"
if ! hugo -s "$HS045_WS2" --destination "$HS045_WS2/public" >> "$LOG_FILE" 2>&1; then
  hs045_fail "the site must build without games.json"
fi
for hs045_page in "$HS045_WS2/public/nfl/index.html" "$HS045_WS2/public/ncaa/fcs/index.html"; do
  [[ -f "$hs045_page" ]] || hs045_fail "league page not built: $hs045_page"
  if grep -q 'games-strip' "$hs045_page"; then
    hs045_fail "a strip rendered without games.json: $hs045_page"
  fi
done
# The page's own content is untouched by the strip's absence.
grep -q 'league-header\|story-card\|<h1' "$HS045_WS2/public/nfl/index.html" || hs045_fail "the NFL page lost its own content"

log "PASS: HS-045 league scoreboard strip"

# SUMMARY
# =============================================================================
log "PASS: HS-023 launch verification (sitemap, robots, 404, metadata, internal links, data, secrets, evidence badges)"

# =============================================================================
# SUMMARY
# =============================================================================
log "=== All site tests passed ==="
exit 0
