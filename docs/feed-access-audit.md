# Disabled RSS feed access audit (issue #327, RSS-ACCESS-02)

This audit records, with dated evidence, why each disabled source in
[`conf/sources/`](../conf/sources/) is disabled: whether the
publisher really refuses access, or whether the failure came from a wrong
endpoint, a validator bug (fixed in #326, RSS-ACCESS-01) or ordinary HTTP
content negotiation. It also defines the procedure to repeat the audit and to
vet new sources, including CFL and NCAA onboarding.

**Nothing in this audit changes an `enabled` flag.** A successful probe is
not permission to aggregate. Verified results are handed to RSS-ACCESS-05
(#330), which re-enables sources one at a time. The only config change made
with this audit corrects 14 wrong PFF team-feed URLs. Those feeds stay
disabled (see [PFF team feeds](#pff-team-feeds)).

## Summary

| Disposition | Sources |
| --- | --- |
| Usable (feed parses, publisher permits feed use; still needs a deployment-environment check) | `espn-nfl` |
| Usable at feed level, disabled by design for the NFL-gate rollout | `bleacherreport`, `sportsillustrated`, `frontofficesports`, `awfulannouncing` |
| Migrated endpoint (configured URL was wrong; corrected, still disabled) | 14 PFF team feeds |
| Usable at feed level, permission not yet documented | `pff-mia-team` |
| Genuinely restricted | `fox-nfl`, `reddit-r-nfl`, `usa-today-nfl`, `nfl-com`, `nfl-com-boxscore`, `the-athletic-nfl` |
| Invalid (URL retired, no official replacement found) | `espn-fantasy`, `the-score` |
| Not an access problem (feed stale) | `official-was` (commented out) |
| Needs documented headers | none: no source behaved differently because of the request profile alone |
| Temporarily rate-limited | none: Reddit's 429 is part of a policy refusal, see below |
| Unresolved | none of the four initial candidates; see "Not tested" for the environments not covered |

The four initial candidates:

| Source | Disabled as | Finding (2026-12-02) | Disposition |
| --- | --- | --- | --- |
| `espn-nfl` | `bot_protection` | Valid RSS, 24 items, newest 7.2 h old. Not reproduced from the tested environment. ESPN's RSS terms permit feed display with links. | Usable, pending confirmation from the deployment environments |
| `espn-fantasy` | `bot_protection` | HTTP 404 with both profiles. ESPN's official RSS directory lists no fantasy feed. | Invalid |
| `usa-today-nfl` | `rate_limited` | HTTP 402 Payment Required to the ingestion request. | Genuinely restricted (from the tested environment) |
| `reddit-r-nfl` | `rate_limited` | robots.txt disallows `/` for every agent and points to Reddit's Public Content Policy. HTTP 404, then 429. | Genuinely restricted |

## Method

### Environment

| Environment | Tested | Notes |
| --- | --- | --- |
| Developer workstation (macOS, residential EU network) | Yes, 2026-12-02 08:52–09:05 UTC | USA Today geo-redirects this network to `eu.usatoday.com`, so its results may differ from US hosts. |
| Primary ingest host (Raspberry Pi / VPS) | **No** | Not reachable from this change. RSS-ACCESS-05 must repeat the `espn-nfl` and gated-source probes there before enabling. |
| GitHub Actions runners | **No** | No workflow runs feed probes today. Adding one belongs to RSS-ACCESS-04 (#329). Data-centre IPs are a likely cause of earlier `bot_protection` results. |

### Request profiles

Both profiles send the request that ingestion sends. They use the shared
`newFeedRequest` and redirect policy from
[`internal/adapters/rss/feedhttp.go`](../internal/adapters/rss/feedhttp.go)
through `rss.Validator.Check`, with one request each, no retries, a 20 s
timeout and the 10 MiB body cap.

| Profile | User-Agent | Accept |
| --- | --- | --- |
| A: ingest default | `huddlescope/0.1` (`rss.DefaultUserAgent`) | `rss.FeedAccept`: `application/rss+xml, application/atom+xml, application/xml;q=0.9, text/xml;q=0.8, */*;q=0.5` |
| B: descriptive | `HuddleScope/0.1 (+https://huddlescope.github.io; NFL headline aggregator; feed-access audit)` | same |

No browser User-Agent, cookies, challenge solving, proxies, alternate hosts or
IP rotation were used.

Since RSS-ACCESS-03 (#328), ingestion and the validator send a descriptive
identity by default, `HuddleScope/0.1 (+https://huddlescope.github.io)`. A
source can override User-Agent and Accept with an `http:` block in
`conf/sources/`, and only where the publisher documents the requirement.
No audited source needs one ("Needs documented headers: none" above). See
[Feed request profiles](../README.md#feed-request-profiles).

### Probe rules

1. Read the publisher's RSS directory, terms and `robots.txt` first.
2. Send profile A once. A parseable feed with items ends probing for that
   source.
3. On an explicit denial (`bot_challenge`, `forbidden`, `rate_limited`,
   `auth_required`, and from now on HTTP 402), stop: no second profile and no
   retry. Respect `Retry-After`.
4. On any other failure, send profile B once. If B also fails without a
   denial, fetch the site root once to look for `<link rel="alternate">`
   feed discovery links.
5. Keep at least 4 s between requests to the same host.
6. A feed is "recovered" only when the body parses as RSS/Atom and has
   entries. Status 200 alone counts for nothing: an HTTP 200 HTML or
   challenge page is classified `html_page` / `bot_challenge` by the
   validator, as with the USA Today redirect below.
7. Record no credentials, cookies, full bodies or private URL parameters.
   Query keys named `*key*`/`*token*`/`*secret*` are written as `REDACTED`.

One deviation: USA Today's first answer was HTTP 402, which the validator
reports as a generic `http_error`, so the probe sent profile B once. Rule 3
now names 402 explicitly. Classifying 402 as a denial in the validator is a
follow-up for RSS-ACCESS-04.

## Evidence

All probes ran on 2026-12-02 (UTC) from the developer workstation. "Age" is
the age of the newest published/updated item. "Parsed" is the number of feed
entries.

### National and aggregator feeds

| Source | Tested URL | Time (UTC) | Profile | Status | Content type | Outcome | Parsed | Age | Redirect destination |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `espn-nfl` | `https://www.espn.com/espn/rss/nfl/news` | 08:52:34 | A | 200 | `text/xml;charset=UTF-8` | `valid_feed` | 24 | 7.2 h | none |
| `espn-fantasy` | `https://www.espn.com/fantasy/football/rss` | 08:52:38 | A | 404 | `text/html` | `retired` | 0 | – | none |
| | | 08:52:42 | B | 404 | `text/html` | `retired` | 0 | – | none |
| `fox-nfl` | `https://api.foxsports.com/v2/content/optimized-rss?partnerKey=REDACTED&size=30&tags=fs/nfl` | 08:52:48 | A | 200 | `text/xml;charset=UTF-8` | `valid_feed` | 18 | 5.0 h | none |
| `nfl-com` | `https://www.nfl.com/news/rss` | 08:52:49 | A | 404 | `text/html; charset=utf-8` | `retired` | 0 | – | none |
| | | 08:52:52 | B | 404 | `text/html; charset=utf-8` | `retired` | 0 | – | none |
| `nfl-com-boxscore` | `https://www.nfl.com/scoreboard/rss` | 08:53:00 | A | 404 | `text/html` | `retired` | 0 | – | none |
| | | 08:53:04 | B | 404 | `text/html` | `retired` | 0 | – | none |
| `usa-today-nfl` | `https://www.usatoday.com/rss-sports/nfl` | 08:53:12 | A | 402 | `text/html; charset=utf-8` | `http_error` (`Retry-After: 0`) | 0 | – | none |
| | | 08:53:17 | B | 200 | `text/html; charset=utf-8` | `html_page` | 0 | – | `https://eu.usatoday.com/` (4 hops) |
| `the-score` | `https://www.thescore.com/nfl/rss` | 08:53:20 | A | 404 | `text/html; charset=utf-8` | `retired` | 0 | – | none |
| | | 08:53:24 | B | 404 | `text/html; charset=utf-8` | `retired` | 0 | – | none |
| `the-athletic-nfl` | `https://theathletic.com/nfl/rss` | 08:53:29 | A | 404 | `text/html; charset=utf-8` | `retired` | 0 | – | `https://www.nytimes.com/athletic/nfl/rss/` (2 hops) |
| | | 08:53:33 | B | 404 | `text/html; charset=utf-8` | `retired` | 0 | – | same |
| `reddit-r-nfl` | `https://www.reddit.com/r/nfl/.rss` | 08:53:37 | A | 404 | `application/atom+xml; charset=UTF-8` | `retired` | 0 | – | none |
| | | 08:53:41 | B | 429 | – | `rate_limited` (no `Retry-After`) | 0 | – | none |

Feed discovery on the site root (one request each, profile B) found no RSS/Atom
alternate links on `www.espn.com`, `www.nfl.com`, `www.usatoday.com` or
`www.thescore.com`. `theathletic.com/` answered 403.

### Mixed-sport publishers (behind the NFL gate)

| Source | Tested URL | Time (UTC) | Profile | Status | Content type | Outcome | Parsed | Age |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `bleacherreport` | `https://feeds.bleacherreport.com/articles` | 08:53:09 | A | 200 | `text/xml; charset=utf-8` | `valid_feed` | 682 | 3.8 h |
| `sportsillustrated` | `https://www.si.com/feed` | 08:53:10 | A | 200 | `application/xml` | `valid_feed` | 90 | 0.4 h |
| `frontofficesports` | `https://frontofficesports.com/feed/` | 08:53:10 | A | 200 | `application/rss+xml; charset=UTF-8` | `valid_feed` | 50 | 7.9 h |
| `awfulannouncing` | `https://awfulannouncing.com/feed` | 08:53:12 | A | 200 | `application/rss+xml; charset=UTF-8` | `valid_feed` | 15 | 4.8 h |

None redirected.

### PFF team feeds

Every configured URL parsed with profile A (HTTP 200, `text/xml;
charset=utf-8`, 25 entries, newest 15 h old, no redirect, 08:53:41–08:54:37
UTC). However, the channel titles showed that the URLs pointed at the wrong
teams. PFF's official directory, <https://www.pff.com/pff-rss>, maps
`feed/teams/N` alphabetically by franchise name (1 = Arizona … 32 =
Washington, with the Raiders at 23). The previous config comment claimed that
page as the source of a mapping that did not match it.

| Source | Configured URL | Team at that ID (PFF directory) | Corrected URL | Corrected URL verified by channel title |
| --- | --- | --- | --- | --- |
| `pff-mia-team` | `/feed/teams/17` | Miami Dolphins | unchanged | yes |
| `pff-kc-team` | `/feed/teams/11` | Detroit Lions | `/feed/teams/16` | yes |
| `pff-gb-team` | `/feed/teams/21` | New York Giants | `/feed/teams/12` | yes |
| `pff-dal-team` | `/feed/teams/25` | Pittsburgh Steelers | `/feed/teams/9` | yes |
| `pff-det-team` | `/feed/teams/9` | Dallas Cowboys | `/feed/teams/11` | yes |
| `pff-chi-team` | `/feed/teams/5` | Carolina Panthers | `/feed/teams/6` | yes |
| `pff-cle-team` | `/feed/teams/6` | Chicago Bears | `/feed/teams/8` | yes |
| `pff-cin-team` | `/feed/teams/24` | Philadelphia Eagles | `/feed/teams/7` | yes |
| `pff-lac-team` | `/feed/teams/4` | Buffalo Bills | `/feed/teams/27` | yes |
| `pff-lar-team` | `/feed/teams/3` | Baltimore Ravens | `/feed/teams/26` | yes |
| `pff-no-team` | `/feed/teams/18` | Minnesota Vikings | `/feed/teams/20` | yes |
| `pff-nyg-team` | `/feed/teams/22` | New York Jets | `/feed/teams/21` | yes |
| `pff-nyj-team` | `/feed/teams/23` | Las Vegas Raiders | `/feed/teams/22` | yes |
| `pff-pit-team` | `/feed/teams/30` | Tampa Bay Buccaneers ("Tampa Buccaneers" in the directory) | `/feed/teams/25` | yes |
| `pff-sf-team` | `/feed/teams/26` | Los Angeles Rams | `/feed/teams/28` | yes |

The middle column comes from PFF's directory. For IDs 17, 11 and 16 it was
also confirmed by the channel title: `teams/11` is titled "PFF Detroit Lions
Team Feed". Each corrected URL was fetched once with profile B later the same
morning (2026-12-02) to read its channel title.

Relevance caveat for RSS-ACCESS-05: the first items of the Miami, Detroit and
Kansas City feeds were the same league-wide articles (for example "Fantasy
Football IDP Report: NFL Week 13"). A team feed therefore isn't team-only. If
these feeds are tagged with `team:`, league-wide articles will be attributed to
that team unless clustering or tagging accounts for it.

### Commented-out source

| Source | Tested URL | Time (UTC) | Status | Outcome | Parsed | Age |
| --- | --- | --- | --- | --- | --- | --- |
| `official-was` | `https://www.commanders.com/rss/news` | 08:54:37 | 200 | `valid_feed` (stale) | 20 | 258.8 h (10.8 days) |

### Permission evidence

Policy pages and `robots.txt` were read on 2026-12-02. The `robots.txt` column
covers the `User-agent: *` group, since no group names HuddleScope.

| Publisher | robots.txt for the feed path | Terms / RSS policy |
| --- | --- | --- |
| ESPN | Allowed (the `*` group blocks only `/espn/now` and an EA podcast path) | [ESPN RSS FAQ](https://www.espn.com/espn/news/story?page=rssinfo), dated 2020-01-28, lists `espn/rss/nfl/news` and states: "you are only permitted to display the content that is provided in the feed", "you must link to the full article on espn.com using the URLs provided in the feed", "You may not incorporate advertising into any ESPN RSS content", "You may not modify any content provided in the feed, including … story headlines, story summaries, or URLs." No fantasy feed is listed. |
| FOX Sports (`api.foxsports.com`) | **`Disallow: /`** for every agent | No public feed documentation found. The configured URL embeds a `partnerKey`, and nothing in the repo shows that the key was issued to HuddleScope. |
| NFL.com | Allowed (feed paths not disallowed) | [NFL.com terms](https://www.nfl.com/legal/terms), updated 2024-05-16. §1.3: "You may use the Services solely for your own individual non-commercial and informational purposes only" and "Systematic retrieval of data or other content from the Services … is prohibited absent our express prior written consent." §6 covers RSS "Modular Content" and forbids excerpting or editing it, or placing it next to advertising. |
| USA Today | `robots.txt` answered 302 (geo redirect), not read | <https://www.usatoday.com/rss/> could not be read by the audit tooling. Undocumented. |
| theScore | Allowed | The homepage has no RSS link. Terms (hosted on `thescoresupport.zendesk.com`) not reviewed. |
| The Athletic | `/rss-feed/` disallowed, and many named crawlers fully disallowed | Subscription product (`acceptable_use: restricted` in config). |
| Reddit | **`Disallow: /`** for every agent. The file points to Reddit's [Public Content Policy](https://support.reddithelp.com/hc/en-us/articles/26410290525844-Public-Content-Policy). | The Data API wiki and Data API terms could not be read by the audit tooling (403 / fetch refused). |
| PFF | Allowed (only partner, API, account and login paths are disallowed) | <https://www.pff.com/pff-rss> publishes `/feed` and all 32 team feeds. The page states no usage terms. <https://www.pff.com/terms> not reviewed. |
| Sports Illustrated | Allowed (`*` groups block only tracking query parameters) | Terms not reviewed in this audit. The config `license` note records headline + summary + link use. |
| Bleacher Report | `feeds.bleacherreport.com/robots.txt` answered 401 | Terms not reviewed in this audit. |
| Front Office Sports | Allowed (`Disallow:` empty) | Terms not reviewed in this audit. |
| Awful Announcing | Allowed (only 2006–2012 archive indexes disallowed) | Terms not reviewed in this audit. |
| Washington Commanders | Allowed | Team site. Not reviewed (the source is disabled for staleness). |

## Dispositions

### espn-nfl: usable, pending a deployment-environment check

The ingestion request got a valid, fresh feed with no challenge. The earlier
`bot_protection` verdict was not reproduced. It most likely came from the
validator bugs fixed in #326 or from a data-centre IP. ESPN publishes this
exact URL and permits display with links to espn.com. That condition fits
HuddleScope's headline + summary + link cards, provided headlines, summaries
and URLs are not modified.

ESPN also forbids "advertising into any ESPN RSS content". RSS-ACCESS-05 must
confirm that no ads are shown next to ESPN items, and must probe from the Pi
/ VPS and from Actions before enabling.

### espn-fantasy: invalid

HTTP 404, and ESPN's official directory lists no fantasy RSS feed. No
replacement exists. Keep disabled, and consider deleting the entry in a later
config cleanup.

### fox-nfl: genuinely restricted

The feed parses (18 entries, 5 h old), so `broken_feed` is out of date.
However, `api.foxsports.com/robots.txt` disallows every path for every agent.
The URL also depends on a partner key with no evidence that FOX issued it to
HuddleScope. Do not enable it without written permission or a public FOX feed.
Treat the key as a third-party credential: it is redacted in this document.

### nfl-com, nfl-com-boxscore: genuinely restricted (and retired)

Both URLs return 404, and no feed is advertised on nfl.com. More importantly,
NFL.com's terms forbid systematic retrieval without written consent and
commercial use of the services. Even a restored feed would need that consent.

### usa-today-nfl: genuinely restricted from the tested environment

The ingestion request was refused with HTTP 402 Payment Required. That is an
explicit refusal, not rate limiting. The policy page could not be read, and
the test network is geo-redirected to the EU edition. A single profile A
probe from a US deployment host could show whether the 402 is regional, but
only if RSS-ACCESS-05 has a documented basis to try. Keep disabled.

### the-score: invalid

HTTP 404, and theScore's homepage advertises no feed. Keep disabled.

### the-athletic-nfl: genuinely restricted (and retired)

The URL now redirects to `nytimes.com/athletic/nfl/rss/`, which returns 404.
The product is subscription-only, and robots.txt disallows `/rss-feed/`. Keep
disabled.

### reddit-r-nfl: genuinely restricted

Reddit's robots.txt disallows everything for unnamed agents and points to its
Public Content Policy. The generic User-Agent got 404, and the descriptive one
got 429 without `Retry-After`. Probing stopped there. Access would need
Reddit's authenticated Data API and terms that allow this use, not different
headers. Keep disabled. Do not retry it as rate-limited.

### Mixed-sport publishers: usable at feed level, disabled by design

All four parse with the ingestion request and are fresh. They are disabled
because #175/#178 roll them out one at a time behind the NFL gate
([nfl-relevance-rollout.md](nfl-relevance-rollout.md)), not because access
fails. Before enabling each one, RSS-ACCESS-05 should add the publisher's
terms to the permission evidence above.

### PFF team feeds: migrated endpoint (14) / usable at feed level (MIA)

14 of 15 URLs served another team's feed. They are corrected in
`conf/sources/` with this audit and stay disabled. PFF publishes the feeds
and robots.txt allows them, but PFF's terms page has not been reviewed. Also
note the league-wide-items caveat above.

### official-was: not an access problem

The feed is reachable and parseable, but its newest item is 10.8 days old.
It stays commented out until the feed resumes.

## Re-probe 2026-12-08 (issue #412, FEEDS-12)

The disabled sources above were re-probed with `huddlescope ingest sources
check --include-disabled` (default HuddleScope identity, one request per
source) plus raw channel-title reads. Outcomes:

| Source | Result | Disposition |
| --- | --- | --- |
| 15 PFF team feeds | HTTP 200, RSS 2.0, ~25 items, lastBuildDate 2026-12-07; every corrected URL re-verified against its raw channel `<title>` (6 Chicago, 7 Cincinnati, 8 Cleveland, 9 Dallas, 11 Detroit, 12 Green Bay, 16 Kansas City, 17 Miami, 20 New Orleans, 21 NY Giants, 22 NY Jets, 25 Pittsburgh, 26 LA Rams, 27 LA Chargers, 28 San Francisco) | **Enabled** (`verification: confirmed_xml`); the 2026-12-02 URL correction holds |
| `official-was` | Valid RSS, newest item 2026-11-21, full season archive | **Re-enabled** (`team: WSH`); the Commanders publish less often than other clubs, so low frequency is normal |
| `fox-nfl` | Alive: 30 NFL items, newest 1 day old | Still restricted — the partnerKey terms remain undocumented |
| `nfl-com`, `nfl-com-boxscore` | 404 | Retired (confirmed) |
| `espn-fantasy` | 404 | Retired (confirmed) |
| `the-score` | 404 | Retired (confirmed) |
| `the-athletic-nfl` | 404 | No public XML feed (subscription service) |
| `usa-today-nfl` | 402 | Bot check / paywall for non-browser clients |
| `reddit-r-nfl` | 429 | Bot block (unchanged from 2026-12-02) |

All probes: default identity, one request each, no retries, 2026-12-08.
Dated notes with the same evidence are in `conf/sources/nfl.yaml`.

## New candidates 2026-12-14 (CFL and NCAA gap search)

A search for feeds the active leagues still lack (CFL above all, plus NCAA
FBS/FCS and UFL) probed every candidate found through feed directories and
search engines. Each candidate got one ingestion request (`rss.Validator`,
the same code path `ingest sources check` uses, one request per candidate,
developer workstation, default HuddleScope identity), then its `robots.txt`
and terms of use were read. The six usable feeds below are registered
**disabled** with `acceptable_use: unknown`: the feed works, but no terms
document permission for feed reuse, so they wait for RSS-ACCESS-05 (#330)
like every other undocumented source. **No `enabled` flag changed.**

| Source | Tested URL | Status | Content type | Parsed | Newest item | Feed image hosts | robots.txt | Terms / RSS policy | Disposition |
| --- | --- | --- | --- | ---: | --- | --- | --- | --- | --- |
| `cflnewshub` | `https://cflnewshub.com/feed/` | 200 | `application/rss+xml` | 10 | 2026-12-13 | – | allows `/` | none found (privacy policy only) | Candidate, disabled: permission undocumented |
| `cflpa` | `https://cflpa.com/feed` | 200 | `application/rss+xml` | 10 | 2026-12-10 | `cflpa.com` | allows, `Crawl-delay: 10` | app-oriented terms; redistribution needs explicit permission; the licensing page covers NIL and merchandising | Candidate, disabled: permission undocumented |
| `heartlandcollegesports` | `https://www.heartlandcollegesports.com/feed/` | 200 | `text/xml` | 10 | 2026-12-14 | own host | disallows only `/wp-admin/` | none found | Candidate, disabled: permission undocumented |
| `fbschedules` | `https://fbschedules.com/feed/` | 200 | `application/rss+xml` | 10 | 2026-12-12 | – | no feed restriction | none found | Candidate, disabled: permission undocumented |
| `collegefootballdata` | `https://blog.collegefootballdata.com/rss/` | 200 | `application/rss+xml` | 15 | 2026-12-10 | Unsplash + operator host | 404 | `/terms` (Rad Sports Analytics LLC) governs API access and API data only; §8 excludes photographs and editorial content | Candidate, disabled: permission undocumented |
| `espn-college-football` | `https://www.espn.com/espn/rss/college-football/news` | 200 | `text/xml` | 19 | 2026-12-14 | – | allowed | ESPN RSS terms (recorded for `espn-nfl`): display unmodified, link to espn.com, no advertising | Candidate, disabled: monitor the interstitial pattern |

The ESPN college football note in [Procedure](#procedure-for-repeat-audits-and-new-sources-cfl-ncaa)
records `/espn/rss/ncf/news` as a 404 (2026-12-06, #315); the hyphenated
`/espn/rss/college-football/news` path answers with valid XML on 2026-12-14.
ESPN's edge answered the ingestion client with HTTP 202 plus an HTML
interstitial in production before (`espn-nfl`, enabled 2026-12-02, rolled
back 2026-12-13 — [feed-recovery.md](feed-recovery.md)). An HTML interstitial
is the publisher refusing automated access, so `espn-college-football` is
monitored, not enabled, and if the interstitial reappears the disposition is
`restricted` and it is never retried through another route.

### Rejected on terms (feed works, permission refused)

| Candidate | Tested URL | Finding | Disposition |
| --- | --- | --- | --- |
| ClutchPoints — NCAA Football | `https://clutchpoints.com/ncaa-football/feed` | 200, 75 items, newest 2026-12-14; terms forbid scraping/crawling and redistribution without written permission; robots.txt allows the feed path but blocks AI crawlers (GPTBot, ClaudeBot, CCBot, anthropic-ai) | Genuinely restricted; not registered |
| The Athletic — College Football | `https://www.nytimes.com/athletic/rss/college-football/` | 200, 100 items, newest 2026-12-14 (the freshest feed found); NYT Terms of Service (effective 2026-01-20) §2.1 limit content to personal, non-commercial use, §2.3 forbids reproduction/distribution, and scraping and automated collection are banned | Genuinely restricted; not registered |

### Not registered (no feed, stale, or out of scope)

| Candidate | Finding (2026-12-14) |
| --- | --- |
| `cfl.ca/feed/rss/` | HTTP 404 — the league-feed conclusion of 2026-12-05 and 2026-12-08 holds |
| 613sportsblog, `cflaa.ca`, `cfbnewsnow.com` | feeds answer but the newest items are 2023-05-25, 2025-10-12 and 2025-12-01 — stale |
| `rivals.com`, `247sports.com` | no parseable feed (`parse_error` / HTML) |
| `ufl.com`, `www.ufl.com` feed paths | TLS certificate mismatch on every path probed (the certificate is valid for `homepage.p02.wp.it.ufl.edu`) |
| SportsBettingDime — College Football | fresh feed (20 items, newest 2026-12-12) but no public terms of use could be found and the editorial fit is low (betting affiliate) |

## Team-level feed search (2026-12-14)

A follow-up to the league-level search above: do the clubs themselves — official
sites or dedicated fan blogs — publish feeds, for every team of the active
leagues (314 teams in `conf/teams/`: NFL 32, CFL 9, NCAA FBS 138, NCAA FCS
127, UFL 8)? Probes used the repository validator with the default identity, one
request per URL, and at least 4 s between requests to the same host.

### Official club sites publish no feeds (re-confirmed 2026-12-14)

- **CFL.** The nine club domains (`bclions.com`, `stampeders.com`, `goelks.com`,
  `riderville.com`, `bluebombers.com`, `ticats.ca`, `argonauts.ca`,
  `ottawaredblacks.com`, `montrealalouettes.com`) were re-probed across `/feed/`,
  `/feed`, `/rss`, `/rss.xml`, `/news/rss` and `/rss/news`: **54/54 return 404**.
  The 2026-12-05 and 2026-12-08 audits hold ([cfl-coverage.md](cfl-coverage.md));
  the club platform still serves no RSS.
- **UFL.** The official site `theufl.com` — which hosts every team page — was
  re-probed across 11 league and team paths: **all 404**. The 2026-12-06 and
  2026-12-08 audits hold ([ufl-coverage.md](ufl-coverage.md)). The separate
  domain `ufl.com` carries the TLS mismatch recorded above; it is not the
  official site and is not registered.

### No dedicated team sites for CFL or UFL

- **CFL.** The largest fan directories list only league-level outlets (Feedspot's
  CFL blogs, refreshed 2026-11-17, are all league-level). `cflfan.com` carries
  per-team categories but is league-level and has been inactive since 2026-06-05.
  No active club-dedicated blog with a feed exists for any of the nine teams.
- **UFL.** Every UFL outlet found is league-level (`uflnewshub`, `uflblitz.com`,
  `pfnewsroom.com/ufl`); the official team pages have no domains of their own
  ([ufl-coverage.md](ufl-coverage.md)). No club-dedicated feed exists.

### NFL is the one league with team feeds

All 32 official feeds (`official-*`) are enabled. Dedicated third-party coverage
reached **18 of 32** clubs (11 SB Nation team blogs and 15 PFF team feeds,
overlapping), leaving 14 clubs — ARI, ATL, CAR, DEN, HOU, IND, JAX, LV, MIN,
NE, PHI, SEA, TB and TEN — without one. That gap **closed on 2026-12-14**:
PFF's directory publishes all 32 team feeds and the repository had registered
only 15, so the remaining 17 were probed (HTTP 200 XML, 25 items each, newest
same-day, channel title matched to the club) and registered enabled, matching
the 15 already in place. PFF is an allowed publisher — its robots.txt disallows
only partner, API, account and login paths — so no new terms question arises.
All 32 clubs now have dedicated coverage, and the SB Nation PMC review
(2026-08-21, [ncaa-fbs-coverage.md](ncaa-fbs-coverage.md)) no longer bounds it.

### NCAA dedicated coverage

No NCAA club publishes a feed (documented 2026-12-08; the athletic sites are
JavaScript-rendered and SIDEARM-restricted). The only dedicated networks are
On3 (registered and enabled) and SB Nation (restricted, PMC terms). Independent
club blogs exist for major programmes only; the staged sweep is tracked in
[ncaa-fbs-coverage.md](ncaa-fbs-coverage.md) and
[ncaa-fcs-coverage.md](ncaa-fcs-coverage.md).

### Dedicated-site search for the NFL and NCAA gaps (2026-12-14)

Following up on the two gaps above, a directory-level search looked for
dedicated (non-official) club sites for the 14 NFL clubs without one and for
NCAA programmes. It surfaced media **networks** rather than independent club
blogs: SB Nation (a blog for every club), FanSided and 32BeatWriters (team
networks), plus message boards (247Sports, collegesports-fans) and a years-old
Reddit listing of non-SB-Nation independent blogs. SB Nation is the largest and
the only network covering every gap club, but it sits under the PMC terms
review the repository has deferred ([ncaa-fbs-coverage.md](ncaa-fbs-coverage.md)),
and the search did not surface an active independent club blog with a
permissively-licensed feed, so no new *independent* source was registered.
The NFL gap closed a different way the same day: the repository's own audit
had left 17 of PFF's 32 team feeds untested, probing confirmed all 17, and
they were registered enabled (see the NFL section above) — closing the
14-club gap without touching SB Nation. The NCAA club gap stays bounded by
the network and SIDEARM structure.
## NCAA team-dedicated fan-site search (2026-12-14)

The league-level gap search above leaves a second question open: do the
biggest FBS programs have a team-dedicated fan site with a usable feed? A
search across Alabama, Michigan, Ohio State, Georgia, Texas and LSU found the
usual structure — a large message-board forum, network sites (247Sports, On3,
SB Nation) and a few independent fan blogs. Each candidate feed got one
ingestion request (`rss.Validator`, the same code path `ingest sources check`
uses, default HuddleScope identity, one request per candidate). Six feeds
answered and are registered **disabled** with `acceptable_use: unknown`; the
rest returned 404 or an HTML page. **No `enabled` flag changed.**

| Source | Team | Tested URL | Status | Content type | Parsed | Newest item | Disposition |
| --- | --- | --- | ---: | --- | --- | --- | --- |
| `tidefans` | Alabama | `https://news.tidefans.com/feed/` | 200 | `application/rss+xml` | 10 | 2026-12-10 | Candidate, disabled: forum news feed, permission undocumented |
| `gbmwolverine` | Michigan | `https://gbmwolverine.com/feed` | 200 | `application/xml` | 78 | 2026-12-13 | Candidate, disabled: fan site, permission undocumented |
| `dawnofthedawg` | Georgia | `https://dawnofthedawg.com/feed` | 200 | `application/xml` | 83 | 2026-12-13 | Candidate, disabled: fan blog, permission undocumented |
| `hookemheadlines` | Texas | `https://hookemheadlines.com/feed` | 200 | `application/xml` | 78 | 2026-12-13 | Candidate, disabled: fan blog, permission undocumented |
| `orangebloods` | Texas | `https://www.orangebloods.com/feed/` | 200 | `application/rss+xml` | 10 | 2026-12-13 | Candidate, disabled: fan and recruiting site, permission undocumented |
| `austinhornsfan` | Texas | `https://austinhornsfan.com/feed/` | 200 | `application/rss+xml` | 10 | 2026-12-11 | Candidate, disabled: fan blog, permission undocumented |

These are fan-run sites, not official or permissively licensed news sources.
None has had its robots.txt or terms of use reviewed, so `acceptable_use`
stays `unknown` and each waits for RSS-ACCESS-05 (#330) like every other
undocumented source. GBMWolverine carries betting advertisements and TideFans
is the news section of a forum; both are still registered as candidates,
because the terms review — not the probe — is what decides their fate.

### Not registered (no feed, or not a feed)

| Candidate | Team | Finding (2026-12-14) |
| --- | --- | --- |
| Eleven Warriors | Ohio State | `/rss` and `/feed` both HTTP 404 — the site is active but publishes no public feed |
| And The Valley Shook | LSU | `/feed` answers HTTP 200 but returns an HTML page, not a feed |
| TigerBait, LSU Fans | LSU | HTTP 404 |
| Dawg Sports, Dawg Post, The Dawgbone, Dawgs.com, DawgsCentral | Georgia | HTTP 404, an HTML page, or a 403 bot challenge (DawgsCentral) |
| On Texas Football, Surly Horns | Texas | HTTP 404 or an HTML page |

### Structural conclusion

NCAA admission has no team-dedicated category: no registered NCAA source uses
a `team:` field or a dedicated admission, so a team-dedicated NCAA source would
be a new category rather than an extension of an existing one. Team-level NCAA
coverage therefore stays bounded by networks (On3 is enabled; SB Nation is
restricted pending the deferred PMC terms review) and by conference feeds
blocked by SIDEARM terms. The six fan-site feeds above are registered only as
candidates; whether any becomes a source is an RSS-ACCESS-05 decision, and the
same probe can be repeated for the remaining programs in a later session.

## FEEDS-13 NFL candidate publishers (2026-12-15, issue #536)

Issue #536 supplied seven NFL publisher candidates. Each was probed with
`ingest sources check` (ingestion identity, one request) on 2026-12-15 and the
relevance shadow read the samples; publisher terms and robots.txt were read
in a browser. **None was enabled.**

| Candidate | Probe (2026-12-15) | Terms / robots | Disposition |
| --- | --- | --- | --- |
| SB Nation NFL index `sbnation.com/rss/nfl/index.xml` | 200 Atom, 10 items, fresh, 10/10 NFL | PMC terms (2026-08-21) forbid aggregating tools; index also cross-posts the per-team SB Nation blogs already registered | Registered disabled, `verification: restricted` |
| NFL Spinzone `nflspinzone.com/feed` | 200 RSS, 90 items, fresh, 90/90 NFL, thumbnails on all items | FanSided/Minute Media terms forbid redistribution without written consent and any automated gathering ("Bots, Crawlers, Spiders, Robots"); robots.txt allows crawling, but a reachable feed is not permission | Registered disabled, `verification: restricted` |
| Heavy NFL `heavy.com/sports/nfl/feed/` | 200 RSS, 30 items, fresh, 28/30 NFL (2 celebrity items withheld) | Terms of service (2026-04-25) §4–§5 forbid copying/republishing without permission and automated extraction; footer RSS link advertises the feed, not a reuse licence; sample quality is prediction/listicle framing | Registered disabled, `verification: restricted` |
| The Cold Wire NFL `thecoldwire.com/sports/nfl/feed/` | 200 RSS but **stale**: newest item 2025-11-30 | n/a — fails the dates rule before terms | **Not registered** (stale, onboarding rule 4) |
| Pro Football Mania `profootballmania.com/feed/` | 200 RSS, 10 items, quiet (newest 2026-12-09), 6/10 accepted (fantasy columns withheld) | robots.txt allows all; **no terms of use published** (About/Contact/Privacy only) | Registered disabled, `acceptable_use: unknown` pending terms review |
| ClutchPoints NFL `clutchpoints.com/nfl/feed` | not re-probed | The publisher's terms were audited on its NCAA feed 2026-12-14 (forbid scraping and redistribution); the terms are site-wide and a denial is never retried through another route | **Not registered** (restricted, see "Rejected on terms") |
| Chiefs Crowd (website only; discovered `chiefscrowd.com/feed/`) | 200 RSS, 4 items, fresh, all Kansas City scope | robots.txt allows all; **no terms of use published** | Registered disabled, `acceptable_use: unknown`, eligible as `team_dedicated` (KC) once permission is documented |

On the #536 question about SB Nation syndication: the network index answers
with network-level columns under `sbnation.com/nfl/...`, and the per-team SB
Nation blogs (11, enabled) already cover team-level reporting; registering the
index would double-count publishers as well as violating the PMC terms.
Reported transactions vs speculation: the enabled strict sources already gate
this at classification; among the candidates only Heavy and NFL Spinzone serve
speculation-heavy content, and both are rejected on terms before editorial fit
matters.

Deferred (usable feeds, undocumented permission): `profootballmania`,
`chiefscrowd`. Both stay disabled until a terms review (RSS-ACCESS-05-style)
confirms acceptable use; neither needs an access workaround.

## FEEDS-14 national college football candidates (2026-12-15, issue #537)

Issue #537 supplied five national college football candidates. Three were
already dispositioned by the 2026-12-14 gap search and were not re-probed;
the other two were probed on 2026-12-15 with the relevance shadow and their
terms and robots.txt read. **None was enabled.**

| Candidate | Finding (2026-12-15 unless noted) | Disposition |
| --- | --- | --- |
| ClutchPoints — NCAA `clutchpoints.com/ncaa-football/feed` | Rejected on terms 2026-12-14 (above); a denial is never retried through another route | Not re-probed, not registered |
| The Athletic — College Football `nytimes.com/athletic/rss/college-football/` | Rejected on terms 2026-12-14 (above) | Not re-probed, not registered |
| CFB News Now `cfbnewsnow.com/feed/` | Stale: newest item 2025-12-01, documented 2026-12-14 (above) | Not registered (onboarding rule 4) |
| GameDay Cole `gamedaycole.com/feed/` | 200 RSS, 4 items only; sample is graded betting picks and celebrity-pick columns ("CFB gambling picks are graded", "WINNERS from Scott Van Pelt"), not reported news | Not registered — editorial fit fails, as with the SportsBettingDime rejection (2026-12-14) |
| Yardbarker — College Football `yardbarker.com/rss/sport_merged/5` | Sport ID confirmed: 5 is the site's NCAAF section (`/college_football`); 200 RSS, 20 items, fresh, college football with occasional NFL crossover and no betting content. YB Media terms (2022-09-16) Restrictions forbid "any automated tool (e.g., robots, spiders) to use the Service or store, copy, modify, distribute, or resell any Content" and database compilation; robots.txt allows the feed path | Registered disabled, `verification: restricted` |

**Follow-up flagged:** `yardbarker-nfl` (enabled since #52, `acceptable_use:
allowed`) is governed by the same YB Media terms read here. It is out of
scope for #537 and was left untouched; it needs an operator terms review
(RSS-ACCESS-05-style) and rollback if the restrictions stand.

## FEEDS-15 official NCAA team football feeds (2026-12-15, issue #538)

Issue #538 (FEEDS-15) asks for a repeatable way to discover the official
feeds university athletics sites publish, not a one-off probe. This ticket
adds the tooling and enables the pilot batch.

**New tooling — `ingest sources discover`** (new package
`internal/feeddiscovery`, CLI `internal/cli/sources_discover.go`): a manual,
read-only audit command. It reads the feed locations an athletics site
*advertises* — the SIDEARM feed indexes `/rss_feeds` and
`/rss_feeds.aspx`, plus the homepage `<link rel="alternate">` feed
metadata — resolves and deduplicates the links, classifies each by sport
evidence (link text and path: `football` vs `other`), and matches the
probed domain against the team registry (`conf/teams/`, www-stripped and
case-insensitive) so a feed is only reported for the team that owns the
website; a domain shared by several registry teams is reported as
ambiguous and never auto-matched. It never guesses feed URLs from
patterns. Respectful by construction: a fixed request budget per domain
(the two index paths, plus the homepage only when no football feed was
found yet), one request per path, no retries, the standard HuddleScope
identity, a 1s per-host delay, a 15s per-request timeout, at most 5
redirects (counted in the report), a 1 MiB body cap, a bounded worker pool
(default 2, max 8) and deterministic, timestamp-free JSON output. Nothing
of it ever runs during routine ingestion. Targets: `--domain` (bare host
or full URL), `--all-teams` and `--league ncaa-fbs|ncaa-fcs`. Exit codes:
0 probed, 1 request failure, 2 usage.

**Pilot run 2026-12-15** — `ingest sources discover --domain
gobison.com,utahutes.com,hawaiiathletics.com` found exactly the three
feeds the ticket named, each on a domain matching one registry team, and
`relevance shadow` confirmed HTTP 200 with 10 fresh team-scoped football
items on each:

| Domain | Registry team | Advertised football feed | Evidence | Disposition |
| --- | --- | --- | --- | --- |
| gobison.com | `ncaa:north-dakota-state-bison` | `https://gobison.com/rss?path=football` | Discovery matched the team; shadow 200, 10 items (bowl game coverage, conference results); `ingest sources check` valid_feed, 10 items | **Enabled** `official-ndsu` |
| utahutes.com | `ncaa:utah` | `https://utahutes.com/rss?path=football` | Same chain; items include awards and pros coverage | **Enabled** `official-utah` |
| hawaiiathletics.com | `ncaa:hawaii` | `https://hawaiiathletics.com/rss.aspx?path=football` | `/rss_feeds` 404, `/rss_feeds.aspx` 200 (the discovery run records the status per path); shadow 200, 10 items | **Enabled** `official-haw` |

All three are official athletics-department feeds published by the school
itself on its own SIDEARM site, provided for public redistribution:
`acceptable_use: allowed`, `admission: team_dedicated`,
`scope: dedicated`, `category: team-official`, league `ncaa-fbs`,
priority 100. Image embedding stays off for the new sources: the feeds
carry `media_thumbnail`/`rss_enclosure` images, but the images policy is
per-source and undocumented here, so `ingest sources check` reports
`policy_unknown` and withholds embedding until an operator sets it (same
pattern as the restricted-label follow-ups below).

**Extension procedure** (documented in the sources block comment):

1. `go run ./cmd/huddlescope ingest sources discover --all-teams --league
   ncaa-fbs --output json` (and `ncaa-fcs`). Start with bounded batches —
   `--league` keeps each run small; use `--domain` for targeted probes.
2. For every domain that matched exactly one team and reported a
   football feed, register it in `conf/sources/ncaa.yaml` following the
   pilot block: `team:` the matched slug, `admission: team_dedicated`,
   `scope: dedicated`, `category: team-official`, the team's current
   league in `leagues:`, then `relevance shadow --url` and
   `ingest sources check --source` before enabling.
3. Domains reported **ambiguous** (two registry teams share a website,
   e.g. a shared athletics hub) or **unmatched** (no registry team lists
   the website) need an operator decision first: register them disabled,
   or fix the registry website, before enabling anything.
4. A domain that advertises no feed is recorded in the audit doc as
   checked; never retry a site through guessed URL patterns, and never
   re-probe a source already denied on terms.

**Follow-up:** the full registry sweep (`--all-teams`) has not run yet —
that is deliberately the next operator step, batched by league, since it
hits every athletics website in `conf/teams/`.

## FEEDS-16 additional CFL candidates (2026-12-15, issue #539)

Issue #539 supplied four candidates. All four answered HTTP 200 with
parseable feeds on 2026-12-15 (relevance shadow) and were then dispositioned
with `ingest sources check --include-disabled` (dated evidence below).
**One was enabled; three are not registered.** None duplicates an existing
endpoint: `oursportscentral.com/feeds/l6.xml` serves no redirect and is the
CFL league id, distinct from the registered UFL feed `l279.xml`.

| Candidate | Finding (2026-12-15) | Disposition |
| --- | --- | --- |
| OurSports Central — CFL `oursportscentral.com/feeds/l6.xml` | 200, 15 items, fresh (newest 2026-12-14): CFL clubs' own press releases (Blue, Lions, Riders, Elks, Redblacks signings and roster moves, Grey Cup schedule items) plus the multi-sport weekly report, so `scope: mixed`. Terms cross-checked against the UFL audit: the same service whose RSS page states feeds are "available for website use, free of charge", robots.txt allows the feed with Crawl-delay: 5 (conf/sources/ufl.yaml, oursportscentral-ufl) | **Enabled** `oursportscentral-cfl` |
| 613 Sports — CFL tag `613sportsblog.com/tag/cfl/feed/` | 200, 10 items, **stale**: newest 2023-05-25 — a dormant tag archive of Ottawa Redblacks posts from an Ottawa sports blog whose main beat is not CFL league news (the tag mixes club coverage with general Ottawa sport) | Not registered — stale (onboarding rule 4) |
| CFL Alumni Association `cflaa.ca/feed/` | 200, 10 items, **stale**: newest 2025-10-12; the sample is alumni updates and obituaries ("CFL Alumnus … Passes"), not current league news — the alumni/league distinction the ticket asked for | Not registered — alumni scope plus stale |
| Ride The Guy `rytheguy.substack.com/feed` | 200, 20 items, **stale**: newest 2025-09-22 — the newsletter is inactive (over a year without a post); the sample also mixes UFL (San Antonio Brahmas) and unrelated sports (March Madness) | Not registered — inactive newsletter plus mixed scope |

Off-season note: December is inside the CFL off-season (after the Grey
Cup); the enabled feed stays fresh through press-release traffic, and the
seasonal-gap rule for enabled CFL sources is unchanged.

**FEEDS-16 report:** new enabled ID `oursportscentral-cfl` (league `cfl`,
strict admission, headline + sanitized summary + link only — no images are
embedded: the feed carries no image metadata, 0/15). Deferred candidates:
none — the three rejections are permanent dispositions recorded above and
are not re-probed. Estimated ingestion impact: one request per hour per
the feed's own Crawl-delay: 5 allowance, ≤15 items per fetch, typically a
handful of new items per day in season and fewer in the off-season; each
stored entry is a headline, summary and link (no media), in line with the
existing `oursportscentral-ufl` footprint.

## FEEDS-17 independent UFL candidates (2026-12-15, issue #540)

Issue #540 supplied two candidates. Both were probed 2026-12-15; **neither
was enabled**.

| Candidate | Finding (2026-12-15) | Disposition |
| --- | --- | --- |
| Spring Ball Stories `springballstories.substack.com/feed` | 200, parseable RSS, 7 items, UFL-scoped editorial (2027 draft reactions, ownership questions, fandom guides) — but `ingest sources check` flags it **stale** (newest item 2026-11-19; low-cadence newsletter) and the publisher's permission is **undocumented** (`acceptable_use: unknown`) | Registered **disabled**; stale feeds are never enabled (onboarding rule 4) and unknown permission stays disabled pending a terms review, the same disposition as the #536 candidates. Re-probe only if the newsletter demonstrably revives or an operator terms review lands |
| UFL Blitz `uflblitz.com` (website only, feed discovery required) | No publisher-advertised feed exists: `/feed`, `/rss`, `/rss.xml`, `/feed.xml` and `/atom.xml` all 404; `ingest sources discover` found no advertised links on the homepage or `/news` (no `<link rel="alternate">`, no feed anchors) | Not registered — **an HTML page is never registered as a feed** (ticket rule). The site is a live independent fan site (original news, briefs summarized from @TheUFL on X); if it ever advertises a feed, revisit with a terms read |

Off-season note: the UFL 2026 season ended with the United Bowl on
2026-06-13; December traffic is draft-cycle only, which is why the
newsletter's November draft post is its newest item. The three enabled
UFL sources (`uflnewshub`, `oursportscentral-ufl`, `yahoo-sports-ufl`)
keep their existing off-season handling; league switches are untouched.

**FEEDS-17 report:** new enabled IDs: none. Deferred candidates:
`springballstories` (registered disabled — stale + undocumented
permission). Estimated ingestion impact: zero new requests until either
re-probe condition above is met.

## FEEDS-18 NFL team coverage audit for SB Nation (2026-12-15, issue #541)

Issue #541 asked for a 32-team comparison of SB Nation coverage against
`conf/sources/*.yaml` (including disabled entries) and the prior audits.
No new source was probed, registered or enabled, for the reasons below.

**Findings**

1. **Every club already has dedicated coverage.** All 32 clubs publish an
   official club feed (`official-*`, all enabled), and all 32 PFF team
   feeds are registered and enabled (the 15 verified on 2026-12-08 in
   #412/FEEDS-12 plus the 17 probed 2026-12-14). Eleven SB Nation team
   blogs are enabled from the FEEDS-06 rollout. The 14-club third-party
   gap recorded on 2026-12-14 closed via PFF without touching SB Nation
   (see "NFL is the one league with team feeds" above).
2. **The 21 remaining SB Nation blogs are not eligible.** SB Nation sits
   under PMC's terms of use (updated 2026-08-21), which forbid aggregating
   tools — the same denial FEEDS-13 recorded for the network index
   (registered disabled, `verification: restricted`) and
   [ncaa-fbs-coverage.md](ncaa-fbs-coverage.md) records for SB Nation
   college football. Registering or probing the remaining club blogs would
   retry a denied publisher through another route, so none was touched.
   The existing 11 enabled blogs predate the PMC review and stay under the
   deferred operator terms review ("Pre-existing NFL sources to review",
   ncaa-fbs-coverage.md); nothing here relaxes that review.
3. **Double counting.** The enabled strict sources already gate
   syndicated items at classification (FEEDS-13), and the network index
   cross-posts the per-team blogs, so enabling more SB Nation endpoints
   would double-count one publisher without adding coverage.

**32-team table** (registered NFL sources only; “SB Nation blog” columns
name the enabled FEEDS-06 blogs):

| Team | Official | PFF team feed | SB Nation blog | Gap reason (SB Nation) |
| --- | --- | --- | --- | --- |
| ARI | `official-ari` | `pff-ari-team` | – | PMC terms denial; official + PFF cover the club |
| ATL | `official-atl` | `pff-atl-team` | – | PMC terms denial; official + PFF cover the club |
| BAL | `official-bal` | `pff-bal-team` | `baltimorebeatdown` | already covered |
| BUF | `official-buf` | `pff-buf-team` | `buffalorumblings` | already covered |
| CAR | `official-car` | `pff-car-team` | – | PMC terms denial; official + PFF cover the club |
| CHI | `official-chi` | `pff-chi-team` | – | PMC terms denial; official + PFF cover the club |
| CIN | `official-cin` | `pff-cin-team` | – | PMC terms denial; official + PFF cover the club |
| CLE | `official-cle` | `pff-cle-team` | – | PMC terms denial; official + PFF cover the club |
| DAL | `official-dal` | `pff-dal-team` | `bloggingtheboys` | already covered |
| DEN | `official-den` | `pff-den-team` | – | PMC terms denial; official + PFF cover the club |
| DET | `official-det` | `pff-det-team` | `prideofdetroit` | already covered |
| GB | `official-gb` | `pff-gb-team` | `acmepackingcompany` | already covered |
| HOU | `official-hou` | `pff-hou-team` | – | PMC terms denial; official + PFF cover the club |
| IND | `official-ind` | `pff-ind-team` | – | PMC terms denial; official + PFF cover the club |
| JAX | `official-jax` | `pff-jax-team` | – | PMC terms denial; official + PFF cover the club |
| KC | `official-kc` | `pff-kc-team` | `arrowheadpride` | already covered; `chiefscrowd` (independent KC site) registered disabled, `acceptable_use: unknown` |
| LAC | `official-lac` | `pff-lac-team` | – | PMC terms denial; official + PFF cover the club |
| LAR | `official-lar` | `pff-lar-team` | – | PMC terms denial; official + PFF cover the club |
| LV | `official-lv` | `pff-lv-team` | – | PMC terms denial; official + PFF cover the club |
| MIA | `official-mia` | `pff-mia-team` | `thephinsider` | already covered |
| MIN | `official-min` | `pff-min-team` | – | PMC terms denial; official + PFF cover the club |
| NE | `official-ne` | `pff-ne-team` | – | PMC terms denial; official + PFF cover the club |
| NO | `official-no` | `pff-no-team` | – | PMC terms denial; official + PFF cover the club |
| NYG | `official-nyg` | `pff-nyg-team` | `bigblueview` | already covered |
| NYJ | `official-nyj` | `pff-nyj-team` | `ganggreennation` | already covered |
| PHI | `official-phi` | `pff-phi-team` | – | PMC terms denial; official + PFF cover the club |
| PIT | `official-pit` | `pff-pit-team` | – | PMC terms denial; official + PFF cover the club |
| SEA | `official-sea` | `pff-sea-team` | – | PMC terms denial; official + PFF cover the club |
| SF | `official-sf` | `pff-sf-team` | `ninersnation` | already covered |
| TB | `official-tb` | `pff-tb-team` | – | PMC terms denial; official + PFF cover the club |
| TEN | `official-ten` | `pff-ten-team` | – | PMC terms denial; official + PFF cover the club |
| WSH | `official-was` | `pff-wsh-team` | `hogshaven` | already covered |

The disabled-entry sweep over `conf/sources/*.yaml` found no other
club-scoped NFL feed waiting on any of the 21 gap clubs besides
`chiefscrowd` (KC), whose disposition is unchanged from FEEDS-13.

**FEEDS-18 report:** new enabled IDs: none (no eligible missing feed —
the publisher is uniformly restricted pending the deferred PMC terms
review, and every club is already covered by an official feed and a PFF
team feed). Deferred candidates: none new — the open questions stay the
operator PMC review of the 11 enabled SB Nation blogs and the FEEDS-13
unknown-permission candidates (`profootballmania`, `chiefscrowd`).
Estimated ingestion impact: zero — no polling change.

## SIDEARM conference football feeds enabled (2026-12-15, operator follow-up)

Operator decision: Huddlescope is a non-commercial project, so the SIDEARM
Sports restriction (terms updated 2023-04-11, content limited to "personal,
noncommercial use") does not block ingestion. The objection is recorded
unchanged in each license note, and every feed stays subject to terms review
and rollback (same pattern as the 2026-12-15 bulk wave,
[feed-recovery.md](feed-recovery.md)).

Method (no guessed URLs): `ingest sources discover` read each conference
site's advertised `/rss_feeds.aspx` index, and `relevance shadow --url`
verified HTTP 200 with 10 dated conference-football items per feed. Domain
evidence: Big Ten, ACC, Big 12, Sun Belt, C-USA, Pac-12 and American sites
confirmed by Google search and probe; the MAC feed is advertised on the
conference's `getsomemaction.com` host; SWAC is `swac.org` (`swacsports.com`
is an unrelated parked domain) and Ivy League is `ivyleague.com`.

**Enabled (11):** `conference-big-ten`, `conference-acc`, `conference-big-12`,
`conference-sun-belt`, `conference-cusa`, `conference-mac`,
`conference-pac-12`, `conference-american` (FBS); `conference-big-sky`,
`conference-swac`, `conference-ivy-league` (FCS).

**Not covered:** Mountain West (`mountainwestsports.com` refuses TCP
connections from the ingestion host on every path, 2026-12-15), SEC
(`secsports.com/rss` 404, no advertised feed index), American alternative
`americanathleticsports.com` (expired TLS certificate; the live feed is on
`theamerican.org`). Every other FBS/FCS conference (SEC, MEAC, CAA, MVFC,
NEC, OVC, Patriot, Pioneer, SoCon, Southland, UAC, independents) has no
registered feed yet; the SIDEARM team-site sweep remains available via
`ingest sources discover --all-teams`.

`ingest sources check` on all 11: HTTP 200 `valid_feed`, 10 items each,
newest entries 2026-12-04..2026-12-14 (bowl/CFP season). Some answer
`stale`/`quiet` freshness labels because conference feeds publish sparsely
in December and go quiet in the offseason; that is expected seasonality for
conference feeds, not dormancy (contrast the dormant 2026-08-23 candidates
rejected above).

Estimated ingestion impact: 11 new polled feeds at `poll_interval: 1h`,
10 items each.

## SIDEARM team football feeds enabled (2026-12-15, registry sweep)

The operator follow-up extended the same decision to school athletics sites,
which the earlier audits also classified as SIDEARM-hosted with the same
"personal, noncommercial use" terms (ncaa-fcs-coverage.md).

Method (no guessed URLs, no repeated denials): the full registry sweep
`ingest sources discover --all-teams --league ncaa-fbs` and `--league
ncaa-fcs` probed only what each school's own site advertises on its
`/rss_feeds(.aspx)` index or homepage. Every hit uses the SIDEARM
`rss?path=football` convention, which is platform evidence in itself;
spring feeds (`?path=sfootball`) were not registered. Teams that the sweep
could not match were skipped, and no feed was invented for them.

**Sweep results:** FBS 138 teams probed, 99 advertise a football feed, 39
do not. FCS 127 probed, 109 advertise one, 18 do not (including Colgate,
whose host was unreachable during the sweep).

**Registered and enabled (204):** 96 new FBS `official-*` sources plus
`official-utah`, `official-ndsu` and `official-haw` already enabled in #538
were left untouched, and 108 new FCS `official-*` sources. `ingest sources
check` on all 205 candidates: 204 answered HTTP 200 `valid_feed` with dated
football items; December sparsity (`stale`/`quiet`) is treated as the same
expected seasonality documented for the conference feeds.

**Denied, kept disabled (1):** `official-harvard-crimson`
(`gocrimson.com/rss.aspx?path=football`) is advertised, but the site answers
automated requests with a bot challenge instead of the feed. A denial is
never retried through another route or user agent, so it stays registered
with `enabled: false` and `verification: restricted`.

**Policy notes:** the sweep changed `internal/config/fcs_coverage_test.go`
to accept the `team_dedicated` admission for `team-official` sources with a
`team:` field, mirroring the FBS exception introduced in #538. No other
admission, scope or attribution policy was relaxed. FBS teams without an
advertised feed (39, incl. Ohio State, Penn State, Auburn, Kentucky, LSU,
Missouri, South Carolina, Arkansas, Texas A&M, Vanderbilt) and FCS teams
without one (18, incl. Colgate, Holy Cross, UTRGV) stay uncovered until a
feed is actually advertised; see the coverage docs for the full lists.

Estimated ingestion impact: 204 new polled feeds at `poll_interval: 1h`,
about 10 items each.

## Procedure for repeat audits and new sources (CFL, NCAA)

New-league onboarding (#314 CFL, #315 NCAA FBS, #316 NCAA FCS) uses the same
procedure for every candidate feed before it is registered:

1. **Permission first.** Find the publisher's official RSS directory, the
   feed's discovery link, the terms of use and `robots.txt`. Record URLs,
   dates and short quotes in a table like [Permission evidence](#permission-evidence).
   A publicly reachable URL is not permission.
2. **Probe sparsely** from each deployment environment you are authorized to
   use (Pi/VPS, Actions), following the [probe rules](#probe-rules). Use the
   ingestion request (`rss.Validator.Check`) and nothing more aggressive.
3. **Record** source ID, URL with secrets redacted, UTC time, environment,
   profile, status, content type, validator outcome, parsed count, newest-item
   age, redirect destination and `Retry-After`.
4. **Classify** as usable, needs documented headers, migrated endpoint,
   temporarily rate-limited, genuinely restricted, invalid or unresolved.
   Anything uncertain stays disabled.
5. **Hand over** usable sources to the re-enable process (RSS-ACCESS-05)
   rather than flipping `enabled` on the strength of a probe.

The full registration checklist (relevance sample, dates, publisher
independence, scope and league fields) is in
[source-onboarding.md](source-onboarding.md).

An official NCAA candidate was seen in ESPN's RSS directory while auditing
ESPN: College Football Headlines, `https://www.espn.com/espn/rss/ncf/news`. It
falls under the same ESPN terms. Probed for #315 on 2026-12-06: HTTP 404, and no
other ESPN college football feed path answered
([ncaa-fbs-coverage.md](ncaa-fbs-coverage.md)).

## UFL discovery pass (2026-12-21, issue #639)

A discovery pass on 2026-12-21 listed fresh UFL candidates that were not in
the audited tables. Each was probed 2026-12-22 with `huddlescope ingest
sources check --include-disabled`, `huddlescope relevance shadow --items`
and browser checks; **none was accepted** (the dispositions, with the
league-side record, are in
[ufl-coverage.md](ufl-coverage.md#discovery-pass-2026-12-2122-issue-639)).

| Candidate | Probe (2026-12-22) | Disposition |
| --- | --- | --- |
| Pro Football Newsroom `pfnewsroom.com` (WordPress + Yoast, per the pass) | `ingest sources check` on `https://pfnewsroom.com/feed/`: **HTTP 403, `bot_challenge`** (content type `text/html`), and the browser meets the same Cloudflare challenge on every path, so the feed URL and robots.txt cannot be confirmed | Not registered. **A challenge is never worked around** (onboarding rule 1) and an unconfirmed URL is never registered. Re-probe only from the ingest host and only if the publisher changes its protection |
| Pro Football Network `pfn` (registered, `leagues: [nfl, ncaa]`) | Shadow review of the live feed: 50 entries (29 NFL, 3 FBS), **0 mentioning the UFL**; no UFL category or tag feed to register instead (`/category/ufl/` redirects to an article, `/tag/ufl/` is a 404) | `ufl` **not added**; the generalist rule needs a shadow review showing regular UFL carriage. The decision is recorded in its `conf/sources/nfl.yaml` comment; re-review in season |
| All Access Football `allaccessfootball.substack.com/feed` (Ric Serritella) | The custom domain's `/feed` is a 404; the Substack feed is 200 valid_feed, 20 items, fresh. Shadow review: 17 NFL (all draft content), 5 FBS-adjacent, **0 UFL** | Not registered. A draft-scoped generalist with no UFL sample earns no `ufl` hint; re-probe in draft season if volume demands it |
| Spring Ball Stories `springballstories` (registered, disabled) | `ingest sources check --include-disabled`: 200 valid_feed but still **stale** (7 items, newest 2026-11-19); the terms review is still open | Stays disabled — neither blocking condition resolves (onboarding rules 4 and 5) |

**Ticket report:** new enabled IDs: none; `conf/sources/ufl.yaml` keeps the
three enabled sources and the disabled `springballstories` candidate.
Estimated ingestion impact: zero new requests until a seasonal re-review
(or a lift of the Pro Football Newsroom challenge) changes one of the
conditions above.

## Follow-ups

- **RSS-ACCESS-04 (#329), done:** HTTP 402 is reported as the denial
  `payment_required`, 5xx as `unavailable`; `SourceCheck` captures
  `Retry-After`; `huddlescope ingest sources check --source <id>` is the
  reproducible probe (one request, cooldown-aware, credentials redacted; see
  "Reproducing one source" in [ops-runbook.md](ops-runbook.md)). Running it
  from the Pi/VPS and Actions rows above is still a manual, opt-in step.
- **RSS-ACCESS-05 (#330), in progress:** wave 1 enabled `espn-nfl` and
  `awfulannouncing` on 2026-12-02. Production evidence, exit criteria, later
  waves and rollback are in [feed-recovery.md](feed-recovery.md).
- **Config hygiene, done in #330:** `espn-fantasy` and `the-score` are labelled
  `verification: retired`. `fox-nfl`, `nfl-com`, `nfl-com-boxscore`,
  `usa-today-nfl` and `reddit-r-nfl` are `verification: restricted`, with
  `acceptable_use: restricted` (`unknown` for USA Today, whose policy could not
  be read). A test keeps restricted and retired feeds disabled.
