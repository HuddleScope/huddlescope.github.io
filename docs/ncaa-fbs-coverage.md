# NCAA FBS coverage

Issue #315 (ML-10). This page records how NCAA Division I FBS college football was onboarded: the season-aware team and
conference registry, the classifier and attribution changes, the sources that were audited (with dated evidence), the
gaps that remain, and how FBS is rolled out and rolled back. FCS was onboarded afterwards by issue #316
([ncaa-fcs-coverage.md](ncaa-fcs-coverage.md)).

| File | What it holds for FBS |
| --- | --- |
| `conf/leagues.yaml` | `ncaa-fbs` enabled, season 2026, `season_months` August–January, 10 conferences and the independents |
| `conf/teams/` | The 138 programs, `ncaa:<key>` identities, a 2026 affiliation each; `attribution.program_name_leagues` |
| `conf/competition_rules.yaml` | Ruleset version 3: FBS vocabulary, `team_sport_qualifiers`, other college sports as unsupported |
| `conf/sources/` | Three new enabled sources, two existing sources extended to `ncaa`, and the three registered sources (enabled 2026-12-15 by the bulk wave, see below) |

## Contents

- [Registry and provenance](#registry-and-provenance)
- [Names and shared names](#names-and-shared-names)
- [Classification](#classification)
- [Source audit (2026-12-06)](#source-audit-2026-12-06)
- [Polling and ranking budgets](#polling-and-ranking-budgets)
- [Rollout and rollback](#rollout-and-rollback)
- [Live verification (2026-12-06)](#live-verification-2026-12-06)
- [Re-probe (2026-12-08, issue #412, FEEDS-12)](#re-probe-2026-12-08-issue-412-feeds-12)
- [New candidates (2026-12-14)](#new-candidates-2026-12-14)

## Registry and provenance

Membership and conference of every program were taken from the official NCAA.com FBS standings
(<https://www.ncaa.com/standings/football/fbs>, page stamped "Last Updated Dec 05, 2026", read 2026-12-06). The list was
checked mechanically: 138 school keys, each in the conference the page lists. Team identities use the NCAA.com school
key (`ncaa:miami-fl`, `ncaa:north-dakota-st`), so a conference or subdivision move only adds an affiliation and never
changes an identity. Each team records `{season: "2026", league: ncaa-fbs, conference: …}`.

| Conference | ID | Programs |
| --- | --- | --- |
| Atlantic Coast Conference | `acc` | 17 |
| American Conference | `american` | 14 |
| Big 12 Conference | `big-12` | 16 |
| Big Ten Conference | `big-ten` | 18 |
| Conference USA | `cusa` | 10 |
| Mid-American Conference | `mac` | 13 |
| Mountain West Conference | `mountain-west` | 10 |
| Pac-12 Conference | `pac-12` | 8 |
| Southeastern Conference | `sec` | 16 |
| Sun Belt Conference | `sun-belt` | 14 |
| FBS Independents | `independent` | 2 (Notre Dame, UConn) |

2026 realignment as recorded: the rebuilt Pac-12 (Boise State, Colorado State, Fresno State, Oregon State, San Diego
State, Texas State, Utah State, Washington State); North Dakota State, UTEP and Northern Illinois in the Mountain West;
Sacramento State in the MAC; Louisiana Tech in the Sun Belt; Delaware and Missouri State in Conference USA.
`TestFBS_RegistryHasEveryProgramWithSeasonProvenance` and `TestFBS_RealignmentAndIndependents` pin all of this.

**Gaps.** Earlier seasons are not backfilled, because NCAA.com serves only the current season (`/standings/football/fbs/2025`
returns the 2026 table). A 2027 move is a new `affiliations:` entry plus `seasons: ["2026", "2027"]`. CollegeFootballData
was not used: its API needs a registered key, and its redistribution terms were not reviewed. No paid or keyed dependency
was added.

## Names and shared names

Names are "<school> <mascot>" and the mascot is the short name. The school name is an alias, except where it is a common
word (Liberty, Temple, Rice, Troy, Charlotte, Ohio) or an NFL team's city (Washington, Houston, Cincinnati, Pittsburgh,
Arizona, Buffalo, Minnesota, Tennessee, Miami). Such an alias would be the only candidate in "Arizona signs a QB" and would
attribute the college team in an NFL story. Those schools match by full name, a qualified alias ("pitt", "miami fl") or
their abbreviation. Abbreviations never repeat an NFL or CFL one (`BOSCOL`, not `BC`).

- **Shared with the NFL:** Eagles, Cowboys, Bears, Broncos, Falcons, Rams, Jaguars, Cardinals, Panthers and 49ers. A bare
  nickname resolves through the story's leagues ([team-identity.md](team-identity.md)): "Eagles beat Cowboys" is
  Philadelphia and Dallas in an NFL story, and nobody without a league. `relevance trace` and `relevance reclassify`
  now attribute an NFL-admitted entry as an NFL story, as ingest does.
- **Shared between colleges:** Tigers, Wildcats, Bulldogs, Cougars, Aggies, Huskies, Owls. These stay unresolved unless
  the full name, the school or a unique alias names one team.
- **Program names:** `attribution.program_name_leagues: [ncaa-fbs]`. In an FBS story's headline, the school name
  attributes on its own ("Indiana defeats UCLA"). Elsewhere, including summaries ("in Charlotte, North Carolina"), it
  stays a city alias that only corroborates ([team-attribution.md](team-attribution.md)).
- **Masks:** a configured college team is no longer masked as noise for the NFL (Golden Bears, Nittany Lions, Washington
  State). UAB masks "Trail Blazers".

FBS teams are never NFL evidence: the NFL gate only counts the relevance league's teams, also in legacy single-league
mode, where the teams file's top-level `league:` decides.

## Classification

Ruleset version 3 (`conf/competition_rules.yaml`):

- `team_sport_qualifiers: [football]` makes "Nebraska football" and "Notre Dame football" explicit FBS evidence. A
  school name alone stays weak because it also names the basketball team. Short names are never qualified.
- `<conference> football` (Big Ten, SEC, MAC, MW, …), the conference championship games, Power Four / Group of Six and
  the bowl games are explicit FBS terms. Bare conference names stay weak, because basketball shares them.
- NCAA grouping terms gain "cfb" and "college gameday". "College football" without a division is the college-only state:
  withheld, never assigned to FBS ([competition-classifier.md](competition-classifier.md)).
- Other college sports are unsupported: wrestling, gymnastics, swimming, track and field, cross country, rowing, hoops,
  point guard and pitcher, in addition to basketball, baseball, softball, volleyball, March Madness, Final Four and the
  College World Series.
- FCS vocabulary is FCS evidence (enabled by issue #316) and was unsupported evidence before: either way an FCS story is
  never FBS news.
- **NFL section feeds.** Enabling FBS releases its terms from the NFL ruleset's other-sport lists. A dedicated NFL feed
  carrying "Heisman Trophy finalists announced" would then have passed its negative check and become NFL news. The
  classifier now overrides the dedicated policy when the NFL has no evidence of its own and another active competition
  names the subject (`relevance_league_policy_overridden`). Golden cases `fbs-dedicated-01` to `-03` pin this.

Coverage areas and how they classify (golden corpus, scenarios `fbs_*`):

| Area | Example | Outcome |
| --- | --- | --- |
| Conference feeds | "Indiana Downs UCLA, 31-21, to Claim Big Ten Football Championship" | FBS |
| CFP and bowls | "UNLV Football Accepts Invite To Sheraton Hawai'i Bowl" | FBS |
| Coaching changes | "Maryland hires Western Michigan's Lance Taylor as its new football coach" (`/college-football/` URL) | FBS |
| Recruiting | "Alabama football lands commitment from five-star quarterback" | FBS |
| Transfer portal | "Minnesota quarterback Drake Lindsey enters the transfer portal" | withheld: college-only (Minnesota is not an alias) |
| NFL draft prospects | "Ohio State receiver Jeremiah Smith tops first NFL mock draft" | NFL; FBS joins only with FBS evidence in the summary or URL |
| Basketball / baseball | "Kentucky basketball lands five-star point guard", "LSU sweeps Ole Miss behind dominant pitcher outing" | unsupported |
| School name only | "Joe Moorhead … step down as Akron's head coach" | withheld: could be any sport |

## Source audit (2026-12-06)

Probed once from a developer workstation with the default identity `HuddleScope/1.0 (+https://huddlescope.github.io)`, with
no retries or workarounds. Permission follows the bar used for the CFL ([cfl-coverage.md](cfl-coverage.md)):

- **allowed:** the publisher's terms explicitly permit RSS display with a link, or the feed is advertised and the terms
  have no clause restricting it;
- **restricted:** personal-use-only, anti-compiling or anti-aggregation terms;
- **unknown:** the terms could not be read.

### Enabled (FBS wave 1)

| Source | Endpoint | Feed | Permission |
| --- | --- | --- | --- |
| `yahoo-college-football` | `https://sports.yahoo.com/college-football/rss/` | 200 `application/xml`, RSS, 50 items, newest minutes old. Partner items (Heavy) included: mixed | Yahoo terms (legal.yahoo.com, updated 2026-11-01), "RSS Feeds": display content unmodified, with attribution and a link to the full article, and no advertising in it |
| `nbcsports-college-football` | `https://www.nbcsports.com/college-football.atom` | 200 `application/atom+xml`, 11 items, dated. Includes betting previews: mixed | Advertised by the section page (`<link rel="alternate">`). robots.txt allows it. The NBCUniversal terms (updated 2024-12-24) have no RSS clause |
| `saturdayblitz` | `https://saturdayblitz.com/feed` | 200 `application/xml`, RSS, 90 items, dated | Homepage autodiscovery. robots.txt blocks only tracking parameters. The FanSided terms state that its outgoing RSS feed may be published by third parties |
| `pfn` (existing, now `[nfl, ncaa]`) | `https://www.profootballnetwork.com/feed/` | 50 items, about 20% under `/cfb/` | Already allowed for the NFL |
| `awfulannouncing` (existing, now `[nfl, ncaa]`) | `https://awfulannouncing.com/feed` | All-sports media coverage | Already allowed for the NFL |

All are `admission: strict`, `scope: mixed`, `leagues` include `ncaa`, `poll_interval: 1h`, and the broad feeds have
`max_entries: 50`. Five independent publishers (Yahoo, NBCUniversal, FanSided/Minute Media, PFN, Comeback Media) meet
the goal of five.

### Registered, disabled

> **Update 2026-12-15:** the bulk re-enable wave
> ([feed-recovery.md](feed-recovery.md#wave-bulk-re-enable-of-the-accessible-disabled-feeds-2026-12-15))
> enabled the feeds listed below and the candidate feeds above, after each
> one answered a live ingestion request with valid RSS. The terms objections
> are recorded unchanged in each source's license note and can still lead to
> a rollback; the table below keeps the findings as they were on the audit
> dates.

| Source | Endpoint | Finding | Status |
| --- | --- | --- | --- |
| `ncaa-com-fbs` | `https://www.ncaa.com/news/football/fbs/rss.xml` | Official. Listed in the NCAA.com RSS directory, 20 items. The terms (last updated 2023-02-21) forbid "copying, redistribution, retransmission, publication" of NCAA Content without express permission, with no RSS exception | **restricted** |
| `cbs-college-football` | `https://www.cbssports.com/rss/headlines/college-football/` | Listed on cbssports.com/xml/rss, 36 items. CBS Interactive terms (effective 2025-05-27): personal, non-commercial viewing; no display, dissemination or "index of any significant portion" without written authorization | **restricted** |
| `on3` | `https://www.on3.com/feed/` | 30 items, football, basketball and recruiting | `unknown`: the terms pages answered 403 |

### Conference feeds: registered and enabled (2026-12-15)

> **Update 2026-12-15:** the official conference gap is closed for the
> non-commercial project. `ingest sources discover` read each conference's
> advertised `/rss_feeds.aspx` index and `relevance shadow --url` verified
> HTTP 200 with 10 dated conference-football items. The SIDEARM Sports terms
> (updated 2023-04-11) limit content to "personal, noncommercial use"; that
> objection is recorded unchanged in each license note, and the operator
> enabled the feeds because Huddlescope is non-commercial. Subject to terms
> review and rollback.

| Source | Endpoint |
| --- | --- |
| `conference-big-ten` | `https://bigten.org/rss.aspx?path=football` |
| `conference-acc` | `https://theacc.com/rss.aspx?path=football` |
| `conference-big-12` | `https://big12sports.com/rss.aspx?path=football` |
| `conference-sun-belt` | `https://sunbeltsports.org/rss.aspx?path=football` |
| `conference-cusa` | `https://conferenceusa.com/rss.aspx?path=football` |
| `conference-mac` | `https://getsomemaction.com/rss.aspx?path=football` (advertised by mac-sports.com on the conference's getsomemaction.com host) |
| `conference-pac-12` | `https://pac-12.com/rss.aspx?path=football` |
| `conference-american` | `https://theamerican.org/rss.aspx?path=football` |

Not covered: **Mountain West** (`mountainwestsports.com` refuses connections
from the ingestion host: TCP connection refused on every advertised path,
2026-12-15) and **SEC** (`secsports.com/rss` 404; no advertised feed index).

### Official team feeds: registered and enabled (2026-12-15 registry sweep)

> **Update 2026-12-15:** the registry sweep
> `ingest sources discover --all-teams --league ncaa-fbs` probed each
> FBS team's own athletics site and took only the football feed the site
> advertises (SIDEARM `rss?path=` convention; no guessed URLs). 96 new
> `official-*` sources were enabled on top of `official-utah`,
> `official-ndsu` and `official-haw` (#538): 99 of 138 FBS teams are now
> covered. The SIDEARM terms objection is recorded in each license note and
> the feeds stay subject to terms review and rollback. `ingest sources
> check` verified every feed (HTTP 200, dated football items).

Not covered (no feed advertised on the team site during the sweep): Miami
(FL), Clemson, Virginia, Stanford, Florida State, Virginia Tech,
Georgia Tech, UTSA, BYU, UCF, Arizona State, Cincinnati, Kansas, UCLA,
Iowa, Ohio State, Wisconsin, Penn State, Northwestern, Nebraska, Purdue,
Liberty, Kennesaw State, Notre Dame, Sacramento State, New Mexico,
San Jose State, San Diego State, Washington State, Auburn, Kentucky, LSU,
Missouri, South Carolina, Arkansas, Texas A&M, Vanderbilt, Georgia State
and Old Dominion. These stay uncovered until a feed is advertised; the
unpublished-feed list is reproducible with
`ingest sources discover --all-teams --league ncaa-fbs`.

### Candidates not registered

| Candidate | Finding (2026-12-06) |
| --- | --- |
| ESPN college football | `espn.com/espn/rss/ncf/news`, `/espn/rss/ncaa/news`, `/espn/rss/collegefootball/news` and `/college-football/rss` all 404 |
| Saturday Down South, Saturday Tradition | Feeds work. The Sportradar terms are personal, non-commercial only and forbid republishing: restricted |
| SB Nation college football | Atom feed works. sbnation.com now links the PMC terms (updated 2026-08-21), which forbid tools that "aggregate" content: restricted |
| The Guardian college football | Feed works (low volume). The terms are personal, non-commercial only and send aggregators to an NLA licence: restricted |
| College Football News | Feed works. Terms page 403: unknown |
| FOX Sports, SI, Athlon, Sporting News, Newsweek, footballscoop | No college football feed found (404 or HTML) |
| University athletics sites | SIDEARM-hosted like the conferences, so the same terms. Covered by the 2026-12-15 registry sweep above (see the team-feed section); schools without an advertised feed stay uncovered |

### Coverage against the goal

- **Independent:** five usable publishers. The goal was at least five.
- **Official (NCAA.com, conferences, schools): mostly closed for the non-commercial project.** Conference and team
  feeds are enabled under the operator decision recorded in each license note; NCAA.com remains restricted. A written
  permission would let `ncaa-com-fbs` be enabled with no code change.
- **ESPN: gap.** ESPN's directory still lists a college football feed, but it is gone (404).

### Pre-existing NFL sources to review (not changed here)

Applying the same bar to publishers already enabled for the NFL raises questions that belong to a separate review: CBS
(`cbs-nfl`, CBS Interactive terms as above), The Guardian (`theguardian-nfl`), and the SB Nation team blogs (PMC terms
since 2026-08-21).

## Polling and ranking budgets

- **Polling.** Every FBS source is fetched at most hourly (`poll_interval: 1h`). The broad feeds keep at most 50 items per
  fetch, and endpoints shared with the NFL are fetched once per run. A selective run is `huddlescope ingest run --league
  ncaa-fbs`.
- **Ranking.** FBS volume cannot crowd the NFL and the CFL off the homepage: `league_diversity` in `conf/scoring.yaml`
  (repeat penalty 0.10, capped at 5, active only while two or more leagues have fresh stories). Each section shows at
  most `[params.league] ranked = 12` stories and `latest = 10` articles (`web/hugo.toml`).

## Rollout and rollback

| Wave | Sources | Condition |
| --- | --- | --- |
| 1 (this change) | `yahoo-college-football`, `nbcsports-college-football`, `saturdayblitz`, plus `pfn` and `awfulannouncing` extended | Permission documented, live dated items |
| 2 | `on3`, College Football News | Terms readable and permitting reuse; `huddlescope relevance shadow --source <id> --items` reviewed |
| Later | `ncaa-com-fbs`, conference and school feeds, `cbs-college-football` | Written permission |

Watch wave 1 with `huddlescope ingest sources --league ncaa-fbs` and `huddlescope relevance shadow --source <id>`.

**Rollback.** Set `enabled: false` on `ncaa-fbs` in `conf/leagues.yaml`. Its sources stop being polled, except `pfn` and
`awfulannouncing`, which keep serving the NFL, and `/ncaa/fbs/` shows "Coverage paused". To drop one source, set that
source's `enabled: false`; never delete it or change its ID.

**Off-season** (February–July): a reachable source with nothing new is `off_season`, not an outage (`TestFBS_SeasonWindow`).

## Live verification (2026-12-06)

The audited feeds were classified offline with the committed configuration:

| Source | Items | FBS | NFL | Withheld | Unsupported |
| --- | --- | --- | --- | --- | --- |
| `yahoo-college-football` | 50 | 48 | 0 | 2 | 0 |
| `nbcsports-college-football` | 11 | 11 | 0 | 0 | 0 |
| `saturdayblitz` | 50 | 25 | 0 | 24 | 1 |
| `pfn` | 50 | 5 | 29 | 4 | 12 |
| `awfulannouncing` | 15 | 10 | 2 | 0 | 3 |

No accepted FBS item carried basketball, baseball or other-sport vocabulary. Basketball items (Bill Self, Will Wade) and
NBA items are unsupported. Saturday Blitz's withheld items are school-name-only headlines, for example coaching opinion
pieces.

A selective run `huddlescope ingest run --league ncaa-fbs` against a scratch SQLite database, followed by `export run`:

- 122 entries fetched and 102 stored. Saturday Blitz had nothing inside the 72 h lookback.
- `homepage.json`: `/ncaa/fbs/` is `active` with 53 stories, all 11 conferences and 138 teams placed. `/ncaa/` lists the
  same 53. The NFL section keeps its 29 NFL stories from the shared sources, and `/cfl/` is `off-season`.
- Teams are attributed from the text, for example `indiana-hoosiers` with `ucla-bruins`, `utsa-roadrunners` with
  `north-texas-mean-green`, and `notre-dame-fighting-irish`.

This run proves the pipeline end to end. It does not replace a probe from the deployment host before wave 2.

## Re-probe (2026-12-08, issue #412, FEEDS-12)

- **Enabled:** `on3` (publicly advertised WordPress feed; the 2026-12-06
  terms 403 was not a restriction — `ingest sources check` reports
  healthy/valid_feed, 30 items, newest 1 day old) and `footballscoop`
  (advertised site feed, robots.txt allows `/rss`; healthy/valid_feed, 10
  items, newest 1 day old). Both strict, mixed, `acceptable_use: allowed`;
  only headline, sanitized summary and link are published.
- **Still disabled by recorded terms decisions** (feeds re-verified alive
  the same day): `ncaa-com-fbs` (NCAA.com terms forbid publication without
  express permission), `cbs-college-football` (CBS terms: personal
  non-commercial viewing only), `hbcugameday` and `hbcusports` (Rashad
  terms: personal and non-commercial use only).
- **Official team feeds:** probed across the 138-team roster — no
  official team-level XML feed found (athletic sites are JS-rendered CMS
  front ends; several serve an HTML "rss News Archive" page with no feed
  endpoint, and many domains were unreachable from the probe environment).
  `scripts/probe-feeds.sh <roster>` re-probes the team feed path patterns
  for any roster, so the search can be repeated from a network that reaches
  the athletic sites.

## New candidates (2026-12-14)

The NCAA coverage-gap search probed four new candidates with the ingestion
request (one request each) and registered them **disabled**: three with
`acceptable_use: unknown` because no terms document feed reuse, and ESPN's
college football feed — gone on 2026-12-06 at the probed paths — as a
monitored candidate, because the hyphenated path answers again but ESPN's
edge answered the ingestion client with an HTML interstitial in production
before (`espn-nfl`, [feed-recovery.md](feed-recovery.md)). Full evidence:
[feed-access-audit.md](feed-access-audit.md#new-candidates-2026-12-14-cfl-and-ncaa-gap-search).

| Source | Endpoint | HTTP / feed | Status |
| --- | --- | --- | --- |
| `heartlandcollegesports` | `https://www.heartlandcollegesports.com/feed/` | 200 `text/xml`, RSS 2.0, 10 items, newest same-day | Disabled, `acceptable_use: unknown` (no terms found) |
| `fbschedules` | `https://fbschedules.com/feed/` | 200 `application/rss+xml`, RSS 2.0, 10 items, newest 2 days old | Disabled, `acceptable_use: unknown` (no terms found) |
| `collegefootballdata` | `https://blog.collegefootballdata.com/rss/` | 200 `application/rss+xml`, RSS 2.0, 15 items, newest 4 days old | Disabled, `acceptable_use: unknown` (published terms cover API data only) |
| `espn-college-football` | `https://www.espn.com/espn/rss/college-football/news` | 200 `text/xml`, RSS 2.0, 19 items, newest same-day | Disabled, monitored (interstitial risk) |

The "Coverage against the goal" conclusion is unchanged: five usable
independent publishers, official gap, ESPN monitored. No `enabled` flag
changed; re-enablement belongs to RSS-ACCESS-05 (#330).
