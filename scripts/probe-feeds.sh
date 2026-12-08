#!/usr/bin/env bash
# probe-feeds.sh — probe a roster of team sites for official RSS/Atom feeds
# (issue #412, FEEDS-12).
#
# Usage:
#   scripts/probe-feeds.sh <roster-file>
#
# The roster file holds one line per team:
#   <slug> <domain>
# e.g.:
#   penn-state pennstate.com
#   auburn auburntigers.com
#
# For every domain the script probes the common feed path patterns below
# (one request each, the default HuddleScope identity, 15 s timeout, no
# retries) and prints:
#
#   <slug> <domain> <path> <result>
#
# result is one of:
#   xml      response body starts with an XML/RSS/Atom marker
#   html     an HTML page (no feed)
#   error    HTTP error or fetch failure (status / reason shown)
#
# The script is read-only and respectful: at most one request per
# domain per path, a fixed UA, and no cookies or retries. It never
# publishes or stores anything — it prints a table that is meant to be
# pasted into the dated probe notes of conf/sources/*.yaml and the
# coverage docs (docs/ncaa-fbs-coverage.md, docs/cfl-coverage.md, ...).
#
# NOTE: several athletic sites serve an HTML "rss News Archive" page
# (their /news/rss path) without a feed endpoint; the xml marker check
# below distinguishes real XML from that HTML.

set -u

if [ $# -ne 1 ]; then
  echo "usage: $0 <roster-file>  (one line per team: <slug> <domain>)" >&2
  exit 2
fi

roster="$1"

# Common feed path patterns, in probe order.
paths=(
  /feed
  /rss
  /rss.xml
  /feed.xml
  /feed/
  /news/rss
  /rss/news
  /news/feed
  /news/rss.xml
  /media/rss/news
  /athletics/rss
  /sports/rss
  /sports/feed
)

UA="HuddleScope/0.1 (+https://huddlescope.github.io)"

while read -r slug domain; do
  [ -z "${slug:-}" ] && continue
  case "$slug" in \#*) continue ;; esac
  domain="${domain#https://}"
  domain="${domain%%/*}"
  for p in "${paths[@]}"; do
    url="https://${domain}${p}"
    # -s silent, -L follow redirects, -w grabs the final status.
    status=$(curl -s -L -A "$UA" -m 15 -o /tmp/probe-feeds-body.$$ -w '%{http_code}' "$url" 2>/dev/null || echo "000")
    body_head=$(head -c 200 /tmp/probe-feeds-body.$$ 2>/dev/null | tr -d '\r\n' | cut -c1-80)
    case "$body_head" in
      "<?xml"*|"<rss"*|"<feed"*|"<RSS"*|"<FEED"*) result="xml" ;;
      "<!DOCTYPE"*|"<html"*|"<HTML"*) result="html" ;;
      *) result="empty" ;;
    esac
    if [ "$status" != "200" ]; then
      result="error($status)"
    fi
    echo "$slug $domain $p $result"
  done
  rm -f /tmp/probe-feeds-body.$$
done < "$roster"
