#!/usr/bin/env python3
"""rss-validate.py — parsed-XML RSS validation for built HuddleScope sites
(issue #445 / RSS-OUT-05).

Validates the RSS output of a built site (a directory containing the Hugo
public/ output) with a real XML parser instead of grep: structure, required
RSS 2.0 fields, the channel self URL, RFC 822 dates, the item cap, unique
non-URL GUIDs, absolute URLs and UTF-8. The membership command additionally
compares every feed against the eligible HTML coverage set derived from the
rendered pages themselves (story page entity chips, team page facts,
conference division sections), so a feed can never carry a story its scope
pages do not list, or miss one they do.

Usage:
  rss-validate.py check SITE_DIR [--limit N]
  rss-validate.py membership SITE_DIR [--limit N]
  rss-validate.py report SITE_DIR [--limit N]

check      validates every index.xml under SITE_DIR structurally. An item
           link is the story's identity in URL form (issue #511): a
           multi-publisher story links this site's story page — absolute,
           trailing slash, resolving to a rendered page — and a
           single-publisher story links the original article, any absolute
           http(s) URL. GUIDs, never links, are the join key of the
           membership check, because a single-publisher item's link has no
           story slug in it.
membership compares feed membership to the HTML coverage set per scope.
report     prints a JSON performance report: feed count, total bytes,
           largest feed (the publication budget baseline, #445).

Exit 0 when everything passes; 1 with one line per problem otherwise.
Only the Python standard library is used, so the check runs offline in CI
and on a laptop with no extra dependency.
"""

import argparse
import email.utils
import json
import os
import re
import sys
import xml.etree.ElementTree as ET

ATOM = "{http://www.w3.org/2005/Atom}link"


def fail(problems, msg):
    problems.append(msg)


def feeds(site):
    out = []
    for root, _dirs, files in os.walk(site):
        if "index.xml" in files:
            out.append(os.path.join(root, "index.xml"))
    return sorted(out)


def rel_path(site, path):
    return os.path.relpath(path, site).replace(os.sep, "/")


def parse_feed(site, path, problems):
    """Parse one feed and return (root, channel) or (None, None) on failure."""
    rel = rel_path(site, path)
    try:
        raw = open(path, "rb").read()
    except OSError as exc:
        fail(problems, f"{rel}: cannot read ({exc})")
        return None, None
    try:
        text = raw.decode("utf-8", "strict")
    except UnicodeDecodeError as exc:
        fail(problems, f"{rel}: not valid UTF-8 ({exc})")
        return None, None
    try:
        root = ET.fromstring(text)
    except ET.ParseError as exc:
        fail(problems, f"{rel}: malformed XML ({exc})")
        return None, None
    if root.tag != "rss" or root.get("version") != "2.0":
        fail(problems, f"{rel}: root is not <rss version=\"2.0\">")
        return None, None
    channels = root.findall("channel")
    if len(channels) != 1:
        fail(problems, f"{rel}: expected exactly one <channel>, found {len(channels)}")
        return None, None
    return root, channels[0]


def is_absolute_url(value):
    return value.startswith("https://") or value.startswith("http://")


def check_rfc822(value):
    parsed = email.utils.parsedate_tz(value)
    return parsed is not None and parsed[9] is not None  # explicit timezone


def cmd_check(site, limit):
    problems = []
    all_feeds = feeds(site)
    if not all_feeds:
        fail(problems, f"no feeds found under {site}")
    for path in all_feeds:
        rel = rel_path(site, path)
        root, channel = parse_feed(site, path, problems)
        if root is None:
            continue
        # Required channel fields (RSS 2.0 spec) with absolute URLs.
        for field in ("title", "link", "description"):
            el = channel.find(field)
            if el is None or not (el.text or "").strip():
                fail(problems, f"{rel}: channel <{field}> missing or empty")
        link = channel.find("link")
        if link is not None and link.text and not is_absolute_url(link.text):
            fail(problems, f"{rel}: channel link is not absolute: {link.text}")
        # The channel self URL (atom:link rel="self"). Per the site
        # contract (partials/rss/feed.xml) it is the page Permalink, which
        # for a division feed is the conference-page anchor, so only the
        # absolute-URL shape is asserted here.
        selves = [
            el for el in channel.findall(ATOM)
            if el.get("rel") == "self" and el.get("type") == "application/rss+xml"
        ]
        if len(selves) != 1:
            fail(problems, f"{rel}: expected one atom:link rel=self, found {len(selves)}")
        elif not is_absolute_url(selves[0].get("href") or ""):
            fail(problems, f"{rel}: self URL is not absolute: {selves[0].get('href')}")
        # Derive the site URL prefix from the channel link (the page
        # Permalink, which ends with the feed's directory path) so item
        # links can be resolved against this build under any baseURL.
        prefix = None
        link_el = channel.find("link")
        link_text = (link_el.text or "") if link_el is not None else ""
        dir_part = rel[: -len("index.xml")]
        if is_absolute_url(link_text) and link_text.endswith(dir_part):
            prefix = link_text[: len(link_text) - len(dir_part)]
        last = channel.find("lastBuildDate")
        if last is not None and last.text and not check_rfc822(last.text):
            fail(problems, f"{rel}: lastBuildDate is not RFC 822: {last.text}")
        # Item cap.
        items = channel.findall("item")
        if len(items) > limit:
            fail(problems, f"{rel}: {len(items)} items exceed the limit ({limit})")
        # Item fields, unique non-URL GUIDs, absolute links, RFC 822 dates.
        guids = set()
        for i, item in enumerate(items):
            where = f"{rel} item #{i + 1}"
            item_guids = item.findall("guid")
            if len(item_guids) != 1:
                fail(problems, f"{where}: expected exactly one <guid>, found {len(item_guids)}")
                continue
            guid = item_guids[0]
            if not (guid.text or "").strip():
                fail(problems, f"{where}: <guid> missing or empty")
            else:
                if guid.text in guids:
                    fail(problems, f"{where}: duplicate GUID {guid.text}")
                guids.add(guid.text)
                if guid.text.startswith("http://") or guid.text.startswith("https://"):
                    fail(problems, f"{where}: GUID must not be a URL: {guid.text}")
                if guid.get("isPermaLink") != "false":
                    fail(problems, f"{where}: GUID must be isPermaLink=\"false\": {guid.text}")
            title = item.find("title")
            if title is None or not (title.text or "").strip():
                fail(problems, f"{where}: <title> missing or empty")
            ilink = item.find("link")
            if ilink is None or not (ilink.text or "").strip():
                fail(problems, f"{where}: <link> missing or empty")
            elif not is_absolute_url(ilink.text):
                fail(problems, f"{where}: item link is not an absolute URL: {ilink.text}")
            elif prefix and ilink.text.startswith(prefix):
                # This site's own link (issue #511: the story page of a
                # multi-publisher story): it must be a page URL — trailing
                # slash — and resolve to a rendered page of this build
                # (after the base path). A single-publisher story's item
                # link is the original article instead: any absolute
                # http(s) URL, checked above and never here.
                if not ilink.text.endswith("/"):
                    fail(problems, f"{where}: site item link is not an absolute page URL: {ilink.text}")
                else:
                    # No broken advertised link.
                    target = os.path.join(site, ilink.text[len(prefix):].strip("/") or "index")
                    if not os.path.isfile(os.path.join(target, "index.html")) \
                            and not os.path.isfile(target):
                        fail(problems, f"{where}: item link does not resolve to a page: {ilink.text}")
            desc = item.find("description")
            if desc is None or not (desc.text or "").strip():
                fail(problems, f"{where}: <description> missing or empty")
            pub = item.find("pubDate")
            if pub is not None and pub.text and not check_rfc822(pub.text):
                fail(problems, f"{where}: pubDate is not RFC 822: {pub.text}")
    for problem in problems[:20]:
        print(f"rss-validate check: {problem}", file=sys.stderr)
    if len(problems) > 20:
        print(f"rss-validate check: ... and {len(problems) - 20} more", file=sys.stderr)
    return 1 if problems else 0


# ---------------------------------------------------------------------------
# membership: feed contents vs the eligible HTML coverage set
# ---------------------------------------------------------------------------

def read_page(path):
    try:
        return open(path, encoding="utf-8").read()
    except OSError:
        return ""


def story_pages(site):
    """Rendered story detail pages: slug -> html. Excludes archive pagination,
    the undated listing and alias redirects (the same rules as
    scripts/lib/site-workspace.sh)."""
    base = os.path.join(site, "stories")
    pages = {}
    if not os.path.isdir(base):
        return pages
    for entry in sorted(os.listdir(base)):
        page = os.path.join(base, entry, "index.html")
        if not os.path.isfile(page) or entry in ("page", "undated"):
            continue
        html = read_page(page)
        if 'http-equiv="refresh"' in html:
            continue
        pages[entry] = html
    return pages


def chip_links(html, label):
    """Story page entity chips: the hrefs inside <ul aria-label="LABEL">."""
    m = re.search(
        r'<ul [^>]*aria-label="' + re.escape(label) + r'"[^>]*>(.*?)</ul>', html, re.S)
    if not m:
        return []
    return re.findall(r'href="(/[^"]*)"', m.group(1))


def teams_of(html):
    return {t.strip("/") for t in chip_links(html, "Teams")}


def league_labels(html):
    return re.findall(r'<a class="league-label" href="(/[^"]*)"', html)


def team_facts(html):
    """The team page facts: (conference href, division anchor) or (None, None)."""
    m = re.search(r'class="team-facts">(.*?)</p>', html, re.S)
    if not m:
        return None, None
    seg = m.group(1)
    conf = re.search(r'href="(/[^"#]*/conferences/[^"#]*/)"', seg)
    div = re.search(r'href="[^"]*#([a-z0-9-]+)"', seg)
    return (conf.group(1) if conf else None,
            (div.group(1) if div else None))


def feed_exists(site, scope_path):
    return os.path.isfile(os.path.join(site, scope_path, "index.xml"))


def collect_html_coverage(site):
    """scope feed path -> set of story slugs, from the rendered pages."""
    coverage = {}
    pages = story_pages(site)
    universe = set(pages)

    def add(scope, slug):
        coverage.setdefault(scope, set()).add(slug)

    for scope in ("", "stories"):
        coverage[scope] = set(universe)

    # Team pages: the rendered conference fact.
    team_conf = {}    # team page path -> conference page path
    for root, _dirs, files in os.walk(site):
        for name in files:
            if name != "index.html":
                continue
            path = os.path.relpath(os.path.join(root, name), site).replace(os.sep, "/")
            if not re.search(r"(?:^|/)(?:[a-z0-9-]+/)+teams/[a-z0-9-]+/index\.html$", path):
                continue
            conf, _div = team_facts(read_page(os.path.join(site, path)))
            if conf:
                team_conf[path[: -len("/index.html")]] = conf.strip("/")

    # Conference pages: each division section maps its feed to its teams.
    div_teams = {}    # division feed dir -> set of team page paths
    for root, _dirs, files in os.walk(site):
        for name in files:
            if name != "index.html":
                continue
            path = os.path.relpath(os.path.join(root, name), site).replace(os.sep, "/")
            if "/conferences/" not in path:
                continue
            html = read_page(os.path.join(site, path))
            for block in re.findall(r'<section class="teams-division".*?</section>', html, re.S):
                fm = re.search(r'href="(/[^"]+/index\.xml)"', block)
                if not fm:
                    continue
                feed_dir = fm.group(1)[: -len("/index.xml")].strip("/")
                div_teams.setdefault(feed_dir, set()).update(
                    t.strip("/") for t in
                    re.findall(r'href="(/[a-z0-9-]+/teams/[a-z0-9-]+/)"', block))

    for slug, html in pages.items():
        labels = {l.strip("/") for l in league_labels(html)}
        teams = teams_of(html)
        for scope in ("", "stories"):
            add(scope, slug)
        for label in labels:
            # The rendered league section feed and its story archive feed.
            if feed_exists(site, label):
                add(label, slug)
                add(f"{label}/stories", slug)
            # Grouping ancestors (ncaa/fbs -> ncaa) carry the union feeds,
            # including the grouping's story archive feed.
            parts = label.split("/")
            for i in range(1, len(parts)):
                ancestor = "/".join(parts[:i])
                if feed_exists(site, ancestor):
                    add(ancestor, slug)
                    if feed_exists(site, f"{ancestor}/stories"):
                        add(f"{ancestor}/stories", slug)
        for team in teams:
            if feed_exists(site, team):
                add(team, slug)
            conf = team_conf.get(team)
            if conf and feed_exists(site, conf):
                add(conf, slug)
        for person in {p.strip("/") for p in chip_links(html, "People")}:
            if feed_exists(site, person):
                add(person, slug)
        for tag in {t.strip("/") for t in chip_links(html, "Topics")}:
            if feed_exists(site, tag):
                add(tag, slug)

    # Division feeds: the stories whose teams sit in their division block.
    for feed_dir, tset in div_teams.items():
        if not feed_exists(site, feed_dir):
            continue
        for slug, html in pages.items():
            if teams_of(html) & tset:
                add(feed_dir, slug)
    return coverage, universe


def item_ids(channel):
    """The item identities: the stable GUIDs. Issue #511 keys membership on
    the GUID, never the link: a single-publisher item links the original
    article, an external URL with no story slug in it, while the GUID is
    the story identity everywhere. The checked snapshots keep the story
    identity equal to its page slug (storyID == slug), the same key the
    HTML coverage set is built from."""
    ids = []
    for item in channel.findall("item"):
        guid = item.find("guid")
        if guid is not None and guid.text:
            ids.append(guid.text.strip())
    return ids


def cmd_membership(site, limit):
    problems = []
    coverage, universe = collect_html_coverage(site)
    # Pre-seed every published feed (empty scopes legitimately have no
    # stories) so each one is compared and none is skipped silently.
    for path in feeds(site):
        scope = rel_path(site, path)[: -len("/index.xml")]
        coverage.setdefault(scope, set())
    covered = set()
    for path in feeds(site):
        rel = rel_path(site, path)
        scope = rel[: -len("/index.xml")]
        root, channel = parse_feed(site, path, problems)
        if root is None:
            continue
        actual = item_ids(channel)
        expected = coverage.get(scope, set())
        covered.add(scope)
        actual_set = set(actual)
        if len(actual) >= limit:
            # Capped feed: must stay inside the coverage set. Ordering is by
            # the last valid publication (the feed contract in
            # partials/rss/select.html); lastPublished is not exposed in
            # RSS, so from the XML alone the checkable property is that
            # items whose publication was withheld (no pubDate, future-skew)
            # sort last. Byte-level ordering determinism is covered by the
            # consecutive-build checks in scripts/site-build-test.sh.
            extra = actual_set - expected
            if extra:
                fail(problems, f"{rel}: capped feed carries stories outside coverage: {sorted(extra)[:5]}")
            seen_withheld = False
            for item in channel.findall("item"):
                pub = item.find("pubDate")
                if pub is None or not (pub.text or "").strip():
                    seen_withheld = True
                elif seen_withheld:
                    fail(problems, f"{rel}: an item with a pubDate follows a withheld one")
                    break
        elif actual_set != expected:
            missing = sorted(expected - actual_set)
            extra = sorted(actual_set - expected)
            detail = []
            if missing:
                detail.append(f"missing {missing[:5]}")
            if extra:
                detail.append(f"extra {extra[:5]}")
            fail(problems, f"{rel}: membership differs from HTML coverage ({'; '.join(detail)})")
    for scope in sorted(coverage):
        if scope not in covered and feed_exists(site, scope):
            fail(problems, f"{scope}/index.xml: published but not compared")
    for problem in problems[:20]:
        print(f"rss-validate membership: {problem}", file=sys.stderr)
    if len(problems) > 20:
        print(f"rss-validate membership: ... and {len(problems) - 20} more", file=sys.stderr)
    if not problems:
        print(f"membership OK: {len(feeds(site))} feeds match the HTML coverage "
              f"({len(universe)} story pages)")
    return 1 if problems else 0


def cmd_report(site, limit):
    total = 0
    largest = (0, "")
    count = 0
    for path in feeds(site):
        size = os.path.getsize(path)
        total += size
        count += 1
        if size > largest[0]:
            largest = (size, rel_path(site, path))
    print(json.dumps({
        "feeds": count,
        "total_bytes": total,
        "max_bytes": largest[0],
        "largest": largest[1],
        "limit": limit,
    }, indent=2))
    return 0


def main():
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("command", choices=("check", "membership", "report"))
    parser.add_argument("site", help="built site directory (the Hugo public/ output)")
    parser.add_argument("--limit", type=int, default=50, help="configured RSS item cap")
    args = parser.parse_args()
    if not os.path.isdir(args.site):
        print(f"rss-validate: {args.site} is not a directory", file=sys.stderr)
        return 2
    if args.command == "check":
        return cmd_check(args.site, args.limit)
    if args.command == "membership":
        return cmd_membership(args.site, args.limit)
    return cmd_report(args.site, args.limit)


if __name__ == "__main__":
    sys.exit(main())