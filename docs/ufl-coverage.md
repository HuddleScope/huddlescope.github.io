# UFL coverage

Issue #391 (ML-13), issue #392 (ML-14) and issue #393 (ML-15). This page records how the United Football League is
registered and launched: the team directory and its season provenance, the classifier vocabulary, what changes when the
league is enabled and when it is rolled back, the audited news sources, and what is still missing. Everything here is configuration, plus one attribution rule that applies to every league (see
[Ordinary-word nicknames](#ordinary-word-nicknames)). No UFL-specific code exists.

| File | What it holds for the UFL |
| --- | --- |
| `conf/leagues.yaml` | `ufl` **enabled** (#393), seasons 2026 and 2027, `season_months` March–June, no conferences |
| `conf/teams/` | The eight 2027 teams, `ufl:<slug>` identities, season affiliations |
| `conf/competition_rules.yaml` | UFL vocabulary, ruleset version 5 |
| `conf/sources/` | Three enabled sources (wave 1 plus `oursportscentral-ufl` from the 2026-12-15 bulk wave), all `leagues: [ufl]` ([Sources](#sources)) |

The league was registered disabled, as [adding-a-league.md](adding-a-league.md) requires, and is enabled by its own pull
request (issue #393, [Launch](#launch-ml-15)). Enabled, its wave-1 sources are polled, and the generic export and Hugo
layouts give it the `/ufl/` section, its team pages, its menu and homepage-overview entry and global homepage stories.
No UFL-specific code, workflow or template was added. Rolling back is `enabled: false`.

## Sources of truth

Verified on 2026-12-06 against theufl.com:

- [About](https://www.theufl.com/about): the league "will feature eight teams in 2027" and lists them. Oklahoma and Utah
  are listed under "New Markets" for 2028.
- [UFL enters next phase of growth: Rhode Island and Colorado join UFL in 2027](https://www.theufl.com/news/ufl-enters-next-phase-of-growth-rhode-island-and-colorado-join-ufl-in-2027)
  (2026-09-23).
- [UFL names head coaches for 2027 expansion markets](https://www.theufl.com/news/ufl-names-head-coaches-for-2027-expansion-markets)
  (2026-09-30): AJ McCarron (Rhode Island), Rick Neuheisel (Colorado) and Kevin Sumlin (Dallas), with the roster moves
  below.
- [Standings](https://www.theufl.com/standings): the 2026 table, a single "United Football League" table of eight
  teams.

Re-verify them before enabling the league: team names were announced in the autumn of 2026, and the schedule, venues
and any alignment for 2027 may still change.

## Team directory

| Slug | Name | Abbr. | 2026 | 2027 |
| --- | --- | --- | :-: | :-: |
| `colorado-stampede` | Colorado Stampede | COS | | ✓ |
| `columbus-aviators` | Columbus Aviators | CLB | ✓ | ✓ |
| `dallas-renegades` | Dallas Renegades | DALR | ✓ | ✓ |
| `dc-defenders` | DC Defenders | DCD | ✓ | ✓ |
| `louisville-kings` | Louisville Kings | LOUK | ✓ | ✓ |
| `orlando-storm` | Orlando Storm | ORLS | ✓ | ✓ |
| `rhode-island-breakers` | Rhode Island Breakers | RIBK | | ✓ |
| `st-louis-battlehawks` | St. Louis Battlehawks | STLB | ✓ | ✓ |

Each team's identity is `ufl:<slug>`. It records one `affiliations:` entry per season played under that identity
(league `ufl`, no conference), so a later move or rename adds an affiliation, never a new identity.

**Roster transfers are not identity.** For 2027 the league moved three 2026 rosters: Birmingham Stallions to Rhode
Island, Dallas Renegades to Colorado, and Houston Gamblers to Dallas, which keeps the Renegades name. The league calls
Rhode Island and Colorado new teams in their "inaugural season". So they get new identities with only a 2027
affiliation, and Dallas stays `ufl:dallas-renegades` for both seasons. Louisville won the 2026 United Bowl in its own
inaugural season.

**Not registered:**

- The 2026 Birmingham Stallions and Houston Gamblers did not continue into 2027. The team model has no "former team"
  state: a team without an affiliation for a season counts as playing in its league now
  (`catalog.ConfigProvider.Teams`), so registering them would list them as 2027 teams. A story about them is
  classified by the league's vocabulary ("UFL") and gets no team page.
- Oklahoma (MAPS 4 stadium, Oklahoma City) and Utah (America First Field, Sandy) join in 2028. Their names are not
  announced, and they are not 2027 teams.

**No conferences.** The standings publish one league table and no alignment. The site menu groups the eight teams under
an "XFL Conference" heading, but that is no standings group, so no NFL-style conference is assumed. If the league
announces an alignment, add it under `conferences:` and record it in each team's 2027 affiliation.

**Abbreviations.** The UFL publishes none. The keys above are HuddleScope's own. They repeat no NFL, CFL, FBS or FCS
abbreviation (DAL, LOU and COLO are taken) and avoid upper-case tokens of ordinary football news ("DC" is a defensive
coordinator, "STL" the baseball Cardinals). Abbreviations attribute a team only in upper case and with league context.

**No city aliases.** City or state names would be the only candidate in "Dallas wins again" and would attribute the UFL
team in other leagues' stories. Dallas names the Cowboys, Colorado the Buffaloes, Louisville the Cardinals and Rhode
Island the Rams. St. Louis, DC, Orlando and Columbus name other teams and places. The teams match by full name
("D.C. Defenders" and "St Louis Battlehawks" normalize to it), qualified aliases ("STL Battlehawks", "Saint Louis
Battlehawks"), nickname or abbreviation.

**Other sports.** `other_sport_names` masks teams that share a nickname: Sacramento, Los Angeles and LA Kings (NBA,
NHL), Seattle Storm (WNBA), Las Vegas Aviators and Hudson Valley Renegades (minor-league baseball) and the Calgary
Stampede (rodeo).

## Classifier vocabulary (ruleset 5)

| Kind | Phrases | Why |
| --- | --- | --- |
| Explicit `terms` | `ufl`, `united football league`, `united bowl` | The league's name, abbreviation and championship |
| `path_segments` | `ufl` | Publisher UFL sections |
| Team full names | the eight above | Explicit, as for the CFL |
| `weak_terms` | `xfl`, `usfl`, `xfl conference`, `usfl conference` | The UFL formed from the XFL and the USFL (2024), so those names are its history. They also name those leagues' own past (1980s USFL, 2001 XFL), so they are never evidence of a story's subject. |
| `weak_terms` | `spring football league`, `pro spring football`, `spring pro football` | Spring-football context. A bare "spring football" is college spring practice and is no hint. |
| Weak team names | Stampede, Aviators, Renegades, Defenders, Kings, Storm, Breakers, Battlehawks | Short names are always weak. Kings, Storm and Defenders are ordinary words or other teams. |

"UFL" also names unrelated organizations, such as a former Philippine soccer league. Their stories carry that sport's
vocabulary and are withheld (`conflicting_primary_topic`), never accepted as UFL news. Without any other-sport word, an
"UFL" headline about another organization would be accepted. That is a known gap, and the shadow review must check for
it.

`ufl`, `xfl` and `usfl` stay in the NFL ruleset's `non_nfl_terms` (`conf/nfl_relevance.yaml`). Enabling the UFL releases
only its explicit terms (`ufl`). XFL and USFL stay other-sport evidence for the NFL, and as active weak hints they are not
unsupported evidence for the other leagues.

## Enabled (committed) and rolled-back behaviour

Pinned by `internal/config/ufl_coverage_test.go` with the committed registry and a copy with the UFL disabled. The
golden corpus (`internal/domain/testdata/competition/golden.yaml`, cases `ufl-01` to `ufl-28`) pins the enabled
classification.

| Entry | Disabled | Enabled |
| --- | --- | --- |
| "Louisville Kings win the United Bowl" | unsupported | accepted `[ufl]` |
| "Former UFL quarterback leads New York Jets to comeback win" | accepted `[nfl]` | accepted `[nfl]` (`former UFL` is incidental) |
| "Kansas City Chiefs sign UFL MVP to a futures contract" | withheld, as before #391 | accepted `[nfl, ufl]`, primary from the source |
| "Detroit Lions promote …", summary: "… spent two seasons with the DC Defenders …" | accepted `[nfl]` | accepted `[nfl]`: a summary mention never adds a league |
| "Storm sign former practice squad receiver" | unsupported | withheld (nickname only), accepted with a `/ufl/` URL section |
| "Remembering the 1985 USFL championship game" | unsupported | withheld (weak only) |
| "Sacramento Kings rally past the Lakers" (NBA) | unsupported | unsupported |

Rolled back (disabled), every UFL phrase that was unsupported before #391 still is (`ufl` from the NFL ruleset, the league's
terms and team names as an inactive competition), so the committed classification of NFL, CFL and NCAA stories does not
change. `TestCompetition_NFLOnlyMatchesRelevanceGate` and the other leagues' golden cases pass unchanged.

## Ordinary-word nicknames

Short names are always attribution aliases. A nickname only one team declares used to name that team in any admitted
story. With the UFL teams configured (even disabled), "Bills weather the storm" would have landed on the Orlando Storm's
page, and "Chiefs defenders swarm" on the DC Defenders'. Since #391, an unshared nickname, city or abbreviation of a team
outside the story's competitions is not attributed (reason `out_of_league_alias`). Full names still are
([team-identity.md](team-identity.md#shared-names)). Ingest and the export pass the story's stored competitions, and
`relevance reclassify` passes the NFL gate's league for the rows it admits. The rule applies to every league: an NFL
story's "Argos" or "Buckeyes" no longer attributes the CFL or FBS team.

## Sources

Issue #392 (ML-14). Audited on 2026-12-06, in the off-season, from a developer workstation (residential EU network). The
probe used the default identity `HuddleScope/1.0 (+https://huddlescope.github.io)` and the default Accept header, with
one request per URL and no retries, browser identity or workarounds. The primary ingest host was **not** used: repeat
`huddlescope ingest sources check --source <id>` there before enabling the league.

Every UFL source lists `leagues: [ufl]` and uses `admission: strict` and `scope: mixed`. With `ufl` enabled (#393),
`config check --league ufl` lists `polled=[uflnewshub,yahoo-sports-ufl] not_polled=[oursportscentral-ufl]`. Disabling
the league again stops all of them.

### Registered

| Source | Endpoint | HTTP / feed (2026-12-06) | Content | Permission | Status |
| --- | --- | --- | --- | --- | --- |
| `uflnewshub` | `https://uflnewshub.com/rss.xml?category=ufl` | 200 `application/rss+xml`, RSS 2.0, 50 items, all dated, newest 3 days old | Independent UFL outlet ("not affiliated with" the league). The unfiltered feed also carries Indoor Football League items under `/ifl/`. The publisher documents a `?category=` filter, and `ufl` keeps only its UFL category (0 IFL items). | The homepage advertises `/rss.xml` (`<link rel="alternate">`). `robots.txt` allows `/` and disallows only `/api/`, admin and account pages and the `?s=`, `?post_types=` and `?feed_id=` queries. The publisher asks for a link back to the article when its reporting is quoted or summarized. No terms page restricts RSS use (`/terms-of-service` serves the privacy policy). Items carry full text (`content:encoded`), and only headline, sanitized summary and link are published. | **Enabled, wave 1** |
| `yahoo-sports-ufl` | `https://sports.yahoo.com/ufl/rss/` | 200 `application/xml`, RSS 2.0, 50 items, dated, newest 2 days old | Yahoo Sports' UFL section (the same pattern as the registered `/nfl/rss/` and `/college-football/rss/`). In the off-season it is mostly syndicated NFL stories about former UFL players. 3 of 50 items were UFL news (the 2027 UFL Draft). | The same Yahoo RSS terms as `yahoo-college-football`: display unmodified, attribute and link, no advertising in the content | **Enabled, wave 1** |
| `oursportscentral-ufl` | `https://www.oursportscentral.com/feeds/l279.xml` | 200 `application/xml`, RSS 2.0, 15 items, all dated, newest 1 day old. **Does not parse.** | The league's and the teams' own press releases (signings, draft, showcases, schedule), redistributed by OurSports Central, plus its multi-sport "Weekly Sports League and Franchise Report" | The RSS page says the feeds "are also available for website use, free of charge". `robots.txt` allows the feed with `Crawl-delay: 5`. | Disabled, `verification: malformed_xml` |

**Why OurSports Central is disabled (until 2026-12-15).** A release description contains an unescaped `<` (a quoted e-mail header,
`< press@theufl.com >`). The shared parser rejects the whole feed: `ingest sources check` reports `malformed_feed`
("XML syntax error on line 85: expected element name after <"). The publisher does not escape descriptions, so any
release can break the feed again. A malformed feed is not repaired by hand ([source-onboarding.md](source-onboarding.md)).
Enable it only after several probes on different days parse. It is the closest thing to official coverage: the releases
come from the league and the teams.

**Update 2026-12-15: enabled.** The bulk re-enable wave
([feed-recovery.md](feed-recovery.md#wave-bulk-re-enable-of-the-accessible-disabled-feeds-2026-12-15))
re-probed the feed with `ingest sources check --all-disabled`: HTTP 200,
valid RSS, 15 items, fresh, and it has parsed on every probe since 2026-12-14.
The malformed-feed caveat above stands: any release can break it again, and
`source_health` backoff handles a recurrence.

### Candidates not registered

| Candidate | Finding (2026-12-06) |
| --- | --- |
| theufl.com (official, also hosts every team page) | No RSS/Atom. `/feed`, `/rss`, `/rss.xml`, `/feed.xml`, `/atom.xml`, `/news/rss`, `/news/rss.xml`, `/news/feed` and `/rss/news` all return 404, and the homepage has no feed `<link>`. `robots.txt` is empty. The team pages have no domains of their own to probe. |
| FOX Sports UFL (`api.foxsports.com/v2/content/optimized-rss?…&tags=fs/ufl`, listed at foxsports.com/rss-feeds) | Restricted. `api.foxsports.com/robots.txt` is `Disallow: /` for every agent, as for the disabled `fox-nfl` ([feed-access-audit.md](feed-access-audit.md)). The directory page says the feeds "are free of charge to use for individuals and non-profit organizations for non-commercial use" with attribution. The URL also embeds a partner key with no evidence that it was issued to HuddleScope. |
| UFL Board (uflboard.com) | Closed. The site serves a "Goodbye!" page: "UFLBoard/XFLBoard is closed". |
| CBS Sports | `/rss/headlines/ufl/` returns 404. |
| Sports Illustrated | `/ufl/feed` and `/ufl/rss` return 404. |

Nothing above was marked verified, and no dead or guessed URL is in `conf/sources/`. `TestUFL_SourceRegistration`
(`internal/config/ufl_sources_test.go`) fails in these cases:

- a theufl.com or api.foxsports.com URL is registered;
- a restricted source is enabled;
- an enabled UFL source lacks `acceptable_use: allowed`, `verification: confirmed_xml`, a license note, strict admission,
  mixed scope or a poll interval;
- an enabled source is polled while the league is disabled, or not polled once it is enabled;
- fewer than two independent publishers are enabled.

### Existing generalist feeds

On 2026-12-06, 430 items of twelve enabled feeds were sampled: `3downnation`, `awfulannouncing`, `cbs-nfl`, `espn-nfl`,
`nbcsports-college-football`, `pff`, `pfn`, `pfrumors`, `saturdayblitz`, `yahoo-college-football`, `yahoo-sports-nfl` and
`yardbarker-nfl`. `nfltraderrumors` did not answer. One item mentioned the UFL: a 3DownNation CFL workout story. No
generalist feed gets `ufl` in its `leagues:`.

A source's leagues are hints that pick the primary league and the sources of a selective `ingest run --league ufl`. They
are not admission: once the UFL is enabled, a UFL story in any feed is classified UFL on its own evidence. Add `ufl` to a
generalist only when a shadow review in season shows it regularly carries UFL news.

**PFN re-reviewed 2026-12-22 (issue #639).** The 2026-12-21 discovery pass
listed Pro Football Network as a candidate for a `ufl` hint. The shadow
review of its live feed (`relevance shadow --source pfn --items`) classified
50 entries — 29 NFL, 3 FBS — and **none mentioned the UFL** (its UFL pieces
cluster around the season: rosters in late March, ownership and stadium
explainers). A separate category-feed endpoint does not exist to register
instead: `/category/ufl/` redirects to an unrelated article and `/tag/ufl/`
is a 404. So `pfn` keeps `leagues: [nfl, ncaa]` (the decision is recorded
in its `conf/sources/nfl.yaml` comment) and the generalist rule stands:
re-review in season.

### Shadow review and offline fixtures

`testdata/ufl/` (under `internal/config`) holds the three feeds as probed: headline, link, date, categories and the
publisher's excerpt, without full text or media. `TestUFL_SourceFixtures` reads them through the shared RSS fetcher and
classifies them with the UFL enabled. This is the same decision as
`HSC_LEAGUES_FILE=<copy with ufl enabled> huddlescope relevance shadow --source uflnewshub,yahoo-sports-ufl --items`,
which was run live with the same result:

| Source | Fetched | Accepted UFL | Also or only NFL | Other | Withheld |
| --- | --: | --: | --: | --: | --: |
| `uflnewshub` | 50 | 50 | 8 also NFL | 0 | 0 |
| `yahoo-sports-ufl` | 50 | 3 (2 also NFL) | 36 NFL only | 1 FBS (a Florida State coaching story) | 10 |

- No NBA, MLB, soccer or other-sport item is admitted. "Zach LaVine: Raiders fan, but riding with the Seahawks" (NBA) is
  withheld. "From XFL to NFL Prominence…" is withheld because XFL history is only a weak hint.
- `yahoo-sports-ufl`'s NFL items are NFL stories under the NFL gate's `accept_nfl`, as from any strict feed. When the
  same article is in `yahoo-sports-nfl`, both share one canonical URL and form one story. That is why the feed is
  `mixed`, never `dedicated`.
- **Known limit, for the ML-15 review.** Two UFL News Hub stories are also listed for the NFL only because their summary
  names the NFL Draft: "UFL Teams Add 50 Free Agents…" ("Five former NFL Draft picks headline…") and "PARKS: UFL hits
  solid double with first televised draft" ("…what the NFL Draft has become"). With the UFL enabled, `ufl` is no longer
  other-sport evidence for the NFL gate, so a summary NFL term is enough there. The other six NFL co-listings are about
  UFL players in the NFL (the "UFL-To-NFL Pipeline" and "UFL Alumni Watch" series, a UFL punter signed by Miami), which
  is right. The fixture test pins all eight, so a classifier change that removes the two shows up as a diff.

### Coverage against the goal

The goal was official coverage plus at least two independent usable publishers.

- **Official: gap.** theufl.com publishes no feed. The league's releases reach OurSports Central, whose feed is
  permitted but malformed today.
- **Independent: two usable** (UFL News Hub and Yahoo Sports' UFL section). Yahoo carries little UFL news off-season.
- **Off-season activity** (July–February). UFL News Hub published 50 UFL items in the three weeks before the probe (the
  draft, showcases and signings). Yahoo's section had 3 UFL items in 50. Once the league is enabled, a reachable source
  with nothing new is `off_season` outside March–June, not an outage. A failing source is reported as an `outage` in any
  month ([source-onboarding.md](source-onboarding.md#health-per-source-and-league)).

### Rollout

| Wave | Sources | Condition |
| --- | --- | --- |
| 1 (enabled, polled once the league is) | `uflnewshub`, `yahoo-sports-ufl` | Live feeds, permission documented, `poll_interval: 1h`, shadow reviewed |
| 2 | `oursportscentral-ufl` | Several probes on different days parse, then a probe from the ingest host and a shadow review |

To drop one source, set its `enabled: false`. Never delete it or change its ID.

## Launch (ML-15)

Issue #393 sets `enabled: true` on `ufl` in `conf/leagues.yaml`. Nothing else changes: the export, Hugo layouts,
publication workflow, storage and retention are the generic multi-league ones ([site-sections.md](site-sections.md),
[multi-league-release.md](multi-league-release.md)).

Verified offline on every pull request:

| Check | Where |
| --- | --- |
| The UFL is active, its wave-1 sources are polled, and a rolled-back copy polls none and classifies as before #391 | `TestUFL_RegisteredEnabledWithSeasonAwareTeams`, `TestUFL_SourceRegistration`, `TestUFL_ClassificationDisabledAndEnabled` |
| UFL stories publish in the `/ufl/` section; a nickname-only headline is withheld | `TestBinaryMultiLeague_RefreshesAndBudgets` (`internal/e2e/multi_league_test.go`) |
| An NFL/UFL transaction carried by an NFL feed and a UFL feed under one canonical link is **one** story with memberships `[nfl, ufl]` | same, `assertOneStory` |
| Two consecutive refreshes keep the same story IDs; the UFL is `fresh` in `ingest status` | same |
| A quiet (empty) UFL feed keeps the published UFL stories and blocks no other league | `TestBinaryMultiLeague_FailureIsolation/quiet_UFL` |
| Disabling the UFL keeps every other section `active`, keeps published stories, shows `/ufl/` as paused (`disabled`), and re-enabling restores it with the transaction still one story | `TestBinaryMultiLeague_FailureIsolation/UFL_disabled_and_re-enabled` |
| Menu and homepage overview list a new top-level league next to NFL, CFL and NCAA, with FBS/FCS inside NCAA | `scripts/site-test.sh` (ML-16), `internal/application/htmlverify_leagues_test.go` |

**Live evidence: not yet recorded.** The checks below need the production ingest host and `publish-site.yml` after this
change is merged. Record them in [multi-league-release.md](multi-league-release.md#live-evidence) (row "4 UFL") and on
issues #393 and #317. Until they are recorded, the launch is not proven:

1. `huddlescope ingest sources check --source uflnewshub,yahoo-sports-ufl` from the ingest host.
2. Two consecutive scheduled publications with `/ufl/` live, `huddlescope ingest status` showing `ufl` fresh (or
   `off_season` with a reason) and `ingest sources --league ufl` healthy.
3. A code-only deploy (`scripts/deploy.sh`) that keeps the catalog digest and loses no story.
4. A UFL provider outage drill, and a disable/re-enable drill, with the other leagues `fresh`.
5. Source counts, classifier decisions, runtime, memory, Turso growth and snapshot size in the "After UFL" column.

## Gaps and next steps

- **Sources.** Registered by #392 ([Sources](#sources)). There is no official feed, and OurSports Central is malformed.
- **No club-dedicated feeds.** Re-probed `theufl.com` on 2026-12-14 (11 league and team paths, all 404); the "no official feed" conclusion holds. Every UFL outlet found is league-level (`uflnewshub`, `uflblitz.com`, `pfnewsroom.com/ufl`) and the official team pages have no domains of their own, so no team-level source can be added for the UFL ([feed-access-audit.md](feed-access-audit.md#team-level-feed-search-2026-12-14)).

## Re-probe (2026-12-08, issue #412, FEEDS-12)

- **theufl.com:** re-probed — `/news/rss`, `/rss/news` and `/feed` all return
  the 404 SPA page; no XML anywhere on the official site or its eight team
  pages. The "no official feed" conclusion holds.
- **`oursportscentral-ufl`:** `ingest sources check --include-disabled`
  reports `malformed_feed` again ("XML syntax error on line 91: expected
  element name after <"). Per the policy recorded in `conf/sources/ufl.yaml`,
  a malformed feed is never repaired by hand and stays disabled until
  repeated probes parse.
- **`uflnewshub`, `yahoo-sports-ufl`:** unchanged (enabled wave-1 sources).
  Repeat the source check from the ingest host (see [Launch](#launch-ml-15)), and run the shadow review again in season
  (`huddlescope relevance shadow --source uflnewshub,yahoo-sports-ufl --items`).
- **Reference catalog.** No player or coach registry is needed to launch. `huddlescope catalog build --league ufl` builds
  the 2027 team catalog (eight teams) from this configuration offline. It is published with the other leagues' catalogs
  once the league is active ([reference-catalogs.md](reference-catalogs.md)).
- **Season dates.** Season months come from the 2027 home openers (April 2 and April 11) and the league's "next March"
  kickoff. The league has not published the regular-season end or the United Bowl date. Check them before the 2027 season starts.
- **2028 expansion.** Register Oklahoma and Utah with a 2028 affiliation once they are named.

## Discovery pass (2026-12-21/22, issue #639)

A fresh discovery pass (2026-12-21, browser research) found candidates that were not in the audited list. Each was
probed with the onboarding tools — `huddlescope ingest sources check --include-disabled`,
`huddlescope relevance shadow --items` and browser checks for the endpoints the CLI cannot confirm — and dispositioned
on 2026-12-22. **No candidate was accepted**: the registry keeps its three enabled sources, and none of the four
candidates earns a change to `conf/sources/` beyond the recorded evidence (the PFN decision comment in
`conf/sources/nfl.yaml` and the springballstories re-probe in `conf/sources/ufl.yaml`). The probe evidence is also
recorded in [feed-access-audit.md](feed-access-audit.md#ufl-discovery-pass-2026-12-21-issue-639).

| Candidate | Probe (2026-12-22) | Disposition |
| --- | --- | --- |
| Pro Football Newsroom (`pfnewsroom.com`) | `ingest sources check` on the standard WordPress feed URL `https://pfnewsroom.com/feed/`: **HTTP 403, `bot_challenge`** ("anti-bot challenge page"), content type `text/html`; a browser pass meets the same Cloudflare challenge on every path. The discovery pass could not confirm the feed URL either, and robots.txt/sitemap cannot be read through the challenge. | **Not registered.** A challenge is never worked around (onboarding rule 1) and an unconfirmed URL is never registered. Re-probe only from the ingest host and only if the publisher changes its protection; if the 403 lifts, confirm the feed URL by the homepage's feed `<link>` first. |
| Pro Football Network (`pfn`, registered) | `relevance shadow --source pfn --items`: 50 live entries, 29 NFL / 3 FBS, **0 mentioning the UFL**; `/category/ufl/` redirects to an article and `/tag/ufl/` is a 404, so no category feed exists to register. | **`ufl` not added to its `leagues:`** — the generalist rule ("only when a shadow review shows it regularly carries UFL news") is not met off-season. Re-review in season; the decision is recorded in its registry comment. |
| All Access Football (`allaccessfootball.com`, Substack) | The custom domain's `/feed` is a 404; the platform feed `https://allaccessfootball.substack.com/feed` answers HTTP 200 valid_feed, 20 items, fresh (newest 2026-12-22). `relevance shadow --source allaccessfootball --items`: 20 entries, 17 NFL (all draft content), 5 FBS-adjacent, **0 UFL**. | **Not registered.** A draft-scoped generalist whose current sample carries no UFL item earns no `ufl` hint (the same rule as any generalist). Its UFL angles (ownership, draft landscape) are seasonal; re-probe in draft season if volume demands it. |
| Spring Ball Stories (`springballstories`, registered, disabled) | `ingest sources check --include-disabled`: HTTP 200 valid_feed but still **stale** (7 items, newest 2026-11-19, ~802 h old); the terms review (`acceptable_use: unknown`) is still open. | **Stays disabled.** Neither blocking condition resolves (stale feed, unknown permission — onboarding rules 4 and 5). |

The volume goal of the issue is therefore **not met by registration**: no fourth independent publisher is reachable
under the onboarding rules today. The levers that remain are the seasonal ones — re-review `pfn` and
All Access Football in season, re-probe Pro Football Newsroom if its challenge lifts, and re-check
Spring Ball Stories' freshness — and the existing sources stay the floor. Once a candidate is accepted, the
onboarding checklist ([source-onboarding.md](source-onboarding.md)) applies unchanged, and `TestUFL_SourceRegistration`
pins the invariants (the enabled list only grows by an operator decision with recorded evidence).
