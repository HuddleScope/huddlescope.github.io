#!/bin/bash
# scripts/live-smoke.sh — release smoke check of a deployed HuddleScope site
# (issue #150 / BRAND-07).
#
# Usage:
#   scripts/live-smoke.sh --url <site URL> --build <expected build marker>
#                         [--attempts N] [--initial-delay S] [--max-delay S]
#
# Fetches the homepage until it serves the expected release, with
# exponential backoff (GitHub Pages propagation takes a variable time; no
# fixed sleep), and then checks that the page is the approved design and not
# an old page served next to new code:
#   1. <meta name="huddlescope-build" content="..."> equals --build (the
#      deployed commit SHA in production);
#   2. the approved header and hero markers are present (site header with
#      the HuddleScope logo, a single <h1>, the home intro and the "Data as
#      of" freshness label);
#   3. every stylesheet and script the page references resolves (HTTP 200)
#      and its bytes match both the content fingerprint in the file name and
#      the Subresource Integrity hash, so a stale or missing fingerprinted
#      asset fails instead of rendering an unstyled page;
#   4. optional story photographs (issue #324): every <figure
#      data-story-media> holds exactly one image (no empty or broken frame),
#      each photograph served by the site (/media/...) answers 200 with an
#      image body, each embedded publisher photograph is https (it is not
#      fetched: a publisher outage must never fail a release), and every
#      credit links to its original article over https. A page with no
#      photographs at all passes: coverage may be zero;
#   5. the published homepage feed (issue #445 / RSS-OUT-05): /index.xml is
#      served, parses as RSS 2.0 with exactly one channel, an absolute
#      channel link and unique item GUIDs. Issue #481: so do representative
#      scope feeds — the first league, conference, team, person and topic
#      feed listed by the deployed /rss/ subscription directory (a kind the
#      site does not publish is skipped; at least one scope feed must be
#      listed). A bounded, parsed-XML check only: the full scope/coverage
#      validation runs in CI against the fixture build
#      (scripts/site-test.sh), never against production data.
# Exit 0 when every check passes on some attempt; 1 when the attempts run out
# (the last failure is printed); 2 on usage errors.

set -euo pipefail

URL=""
BUILD=""
ATTEMPTS=8
DELAY=10
MAX_DELAY=120

usage() { sed -n '4,6p' "$0" | sed 's/^# //' >&2; }

while [[ $# -gt 0 ]]; do
  case "$1" in
    --url) URL="${2:-}"; shift 2 ;;
    --build) BUILD="${2:-}"; shift 2 ;;
    --attempts) ATTEMPTS="${2:-}"; shift 2 ;;
    --initial-delay) DELAY="${2:-}"; shift 2 ;;
    --max-delay) MAX_DELAY="${2:-}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) usage; echo "ERROR: unknown argument: $1" >&2; exit 2 ;;
  esac
done
[[ -n "$URL" && -n "$BUILD" ]] || { usage; exit 2; }
URL="${URL%/}/"

WORK="$(mktemp -d "${TMPDIR:-/tmp}/huddlescope-live-smoke.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT

# sri FILE: the sha256 Subresource Integrity value of FILE.
sri() { printf 'sha256-%s' "$(openssl dgst -sha256 -binary "$1" | base64 | tr -d '\n')"; }
sha256_hex() { openssl dgst -sha256 -r "$1" | cut -d' ' -f1; }

# check_media PAGE: the optional story photographs of PAGE (issue #324).
# Prints a one-line summary, or the first problem and returns 1.
check_media() {
  local page="$1" flat="$WORK/flat.html" figs local=0 remote=0 src fig ctype
  tr '\n' ' ' < "$page" | sed 's/<figure /\n<figure /g; s/<\/figure>/<\/figure>\n/g' > "$flat"
  figs=$(grep -c '^<figure [^>]*data-story-media' "$flat" || true)
  if [[ "$figs" -eq 0 ]]; then
    echo "no story photographs (text only)"
    return 0
  fi
  while IFS= read -r fig; do
    if [[ "$(grep -o '<img ' <<<"$fig" | wc -l | tr -d ' ')" != "1" ]]; then
      echo "a story photograph frame holds no image or several (broken frame)"
      return 1
    fi
    src=$(grep -oE '<img [^>]*src="[^"]*"' <<<"$fig" | sed -E 's/.* src="//; s/"$//')
    case "$src" in
      /media/*)
        ctype=$(curl -fsSL --max-time 30 -o "$WORK/photo" -w '%{content_type}' "${URL%/}$src") || {
          echo "story photograph $src is not served"
          return 1
        }
        if [[ "$ctype" != image/* || ! -s "$WORK/photo" ]]; then
          echo "story photograph $src is not an image ($ctype)"
          return 1
        fi
        local=$((local + 1)) ;;
      https://*) remote=$((remote + 1)) ;;
      *)
        echo "story photograph with an invalid URL: ${src:-<empty>}"
        return 1 ;;
    esac
    while IFS= read -r href; do
      if [[ "$href" != https://* ]]; then
        echo "a photograph credit does not link to its original article over https: $href"
        return 1
      fi
    done < <(grep -oE '<figcaption.*</figcaption>' <<<"$fig" | grep -oE 'href="[^"]*"' | sed 's/^href="//; s/"$//')
  done < <(grep '^<figure [^>]*data-story-media' "$flat")
  echo "$figs story photograph(s) ($local served, $remote embedded)"
}

# check_feed PATH: one published feed (issue #445 / RSS-OUT-05), PATH
# relative to the site URL. Prints the item count, or the first problem and
# returns 1.
check_feed() {
  local feed_path="$1" feed="$WORK/feed.xml" count
  if ! curl -fsSL --max-time 30 -o "$feed" "${URL}${feed_path}?smoke=$(date +%s)"; then
    echo "the feed /$feed_path is not served"
    return 1
  fi
  if ! count=$(python3 - "$feed" "/$feed_path" <<'PYEOF'
import sys, xml.etree.ElementTree as ET
name = sys.argv[2]
try:
    root = ET.parse(sys.argv[1]).getroot()
except ET.ParseError as exc:
    print(f"the feed {name} does not parse as XML: {exc}")
    sys.exit(1)
if root.tag != "rss" or root.get("version") != "2.0":
    print(f"the feed {name} root is not <rss version=\"2.0\">")
    sys.exit(1)
channels = root.findall("channel")
if len(channels) != 1:
    print(f"the feed {name} holds {len(channels)} channels")
    sys.exit(1)
link = channels[0].find("link")
if link is None or not (link.text or "").startswith(("https://", "http://")):
    print(f"the feed {name} channel link is missing or not absolute")
    sys.exit(1)
guids = [i.findtext("guid") for i in channels[0].findall("item")]
if any(not g for g in guids) or len(set(guids)) != len(guids):
    print(f"the feed {name} item GUIDs are missing or duplicated")
    sys.exit(1)
print(len(guids))
PYEOF
  ); then
    echo "${count:-the feed check of /$feed_path failed}"
    return 1
  fi
  echo "$count"
}

# check_feeds: the homepage feed plus representative scope feeds (issue
# #481), discovered from the deployed /rss/ subscription directory: the
# first listed feed of each scope kind. Prints a one-line summary, or the
# first problem and returns 1.
check_feeds() {
  local dir="$WORK/rss.html" items total feed_path kind n=0
  local -a picked=()
  items=$(check_feed "index.xml") || { echo "$items"; return 1; }
  total=$items
  if ! curl -fsSL --max-time 30 -o "$dir" "${URL}rss/?smoke=$(date +%s)"; then
    echo "the RSS subscription directory /rss/ is not served"
    return 1
  fi
  # Directory links are root-relative (relURL): strip the site's own path
  # prefix so a subpath deployment resolves them against URL too.
  local prefix
  prefix=$(sed -E 's#^https?://[^/]+##' <<<"$URL")
  for kind in league conference team person topic; do
    feed_path=$(grep -oE 'class="rss-feed-link" href="[^"]*index\.xml"' "$dir" \
      | sed 's/.*href="//; s/"$//' \
      | sed "s#^${prefix}##; s#^/##" \
      | awk -v k="$kind" '
          $0 == "index.xml" || $0 ~ /(^|\/)stories\/index\.xml$/ { next }
          k == "team" && $0 ~ /\/teams\/[^\/]+\/index\.xml$/ { print; exit }
          k == "conference" && $0 ~ /\/conferences\/[^\/]+\/index\.xml$/ { print; exit }
          k == "person" && $0 ~ /^people\/[^\/]+\/index\.xml$/ { print; exit }
          k == "topic" && $0 ~ /^tags\/[^\/]+\/index\.xml$/ { print; exit }
          k == "league" && $0 !~ /\/(teams|conferences|divisions)\// && $0 !~ /^(people|tags)\// { print; exit }')
    [[ -n "$feed_path" ]] || continue
    items=$(check_feed "$feed_path") || { echo "$items"; return 1; }
    total=$((total + items))
    picked+=("$kind")
    n=$((n + 1))
  done
  if [[ "$n" -eq 0 ]]; then
    echo "the RSS subscription directory /rss/ lists no scope feed"
    return 1
  fi
  echo "$((n + 1)) feed(s) with $total item(s) (home + ${picked[*]})"
}

# check_once: one full check; prints the first problem and returns 1.
check_once() {
  local page="$WORK/index.html" marker ref href integrity asset name fp
  # Cache-busting query: Pages' CDN must not hand back an older copy.
  if ! curl -fsSL --max-time 30 -H 'Cache-Control: no-cache' -o "$page" "${URL}?smoke=$(date +%s)"; then
    echo "homepage not reachable at $URL"
    return 1
  fi

  marker=$(grep -o '<meta name="huddlescope-build" content="[^"]*"' "$page" | sed 's/.*content="//; s/"$//' | head -1 || true)
  if [[ -z "$marker" ]]; then
    echo "no huddlescope-build marker in the served homepage (an old page without BRAND-00?)"
    return 1
  fi
  if [[ "$marker" != "$BUILD" ]]; then
    echo "served build $marker, expected $BUILD (old page still served?)"
    return 1
  fi

  local -a want=(
    'class="site-header"'
    'class="site-brand"'
    'huddlescope-logo-horizontal-reversed.svg'
    'class="home-intro"'
    'Data as of'
  )
  for ref in "${want[@]}"; do
    if ! grep -qF -- "$ref" "$page"; then
      echo "approved header/hero marker missing: $ref"
      return 1
    fi
  done
  if [[ "$(grep -o '<h1[ >]' "$page" | wc -l | tr -d ' ')" != "1" ]]; then
    echo "homepage must have exactly one <h1>"
    return 1
  fi

  # Every local stylesheet/script: reachable, fingerprint and SRI match.
  local n=0
  while IFS= read -r ref; do
    href=$(grep -oE '(href|src)="[^"]*"' <<<"$ref" | head -1 | sed -E 's/^(href|src)="//; s/"$//')
    [[ "$href" == http* && "$href" != "$URL"* ]] && continue
    n=$((n + 1))
    asset="$WORK/asset"
    if ! curl -fsSL --max-time 30 -o "$asset" "${URL%/}/${href#/}"; then
      echo "referenced asset $href is not served (stale fingerprint?)"
      return 1
    fi
    integrity=$(sed -n 's/.*integrity="\([^"]*\)".*/\1/p' <<<"$ref" | sed 's/&#43;/+/g; s/&#x2b;/+/gi; s/&#x2f;/\//gi; s/&#61;/=/g')
    if [[ -n "$integrity" && "$integrity" != "$(sri "$asset")" ]]; then
      echo "asset $href does not match its integrity hash (stale asset served?)"
      return 1
    fi
    name=$(basename "$href")
    fp=$(sed -n 's/.*\.\([0-9a-f]\{64\}\)\.[a-z]*$/\1/p' <<<"$name")
    if [[ -n "$fp" && "$fp" != "$(sha256_hex "$asset")" ]]; then
      echo "asset $href content does not match its fingerprint"
      return 1
    fi
  done < <(grep -oE '<link rel="stylesheet"[^>]*>|<script [^>]*src="[^"]*"[^>]*>' "$page")
  if [[ "$n" -eq 0 ]]; then
    echo "homepage references no local stylesheet"
    return 1
  fi

  local media feed_items
  media=$(check_media "$page") || { echo "$media"; return 1; }
  feed_items=$(check_feeds) || { echo "$feed_items"; return 1; }

  echo "OK: $URL serves build $marker with the approved header/hero, $n verified asset(s), $media and $feed_items"
}

echo "Smoke-checking $URL (expected build $BUILD, up to $ATTEMPTS attempts)..."
for ((i = 1; i <= ATTEMPTS; i++)); do
  if result=$(check_once); then
    echo "$result"
    exit 0
  fi
  echo "Attempt $i/$ATTEMPTS: $result"
  if ((i < ATTEMPTS)); then
    echo "Retrying in ${DELAY}s..."
    sleep "$DELAY"
    DELAY=$((DELAY * 2 > MAX_DELAY ? MAX_DELAY : DELAY * 2))
  fi
done
echo "ERROR: $URL did not serve build $BUILD with the approved design after $ATTEMPTS attempts: $result" >&2
exit 1
