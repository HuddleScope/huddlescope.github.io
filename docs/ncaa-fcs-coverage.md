# NCAA FCS coverage

Issue #316 (ML-11). This page records how NCAA Division I FCS college football was onboarded after FBS
([ncaa-fbs-coverage.md](ncaa-fbs-coverage.md)): the season-aware team and conference registry, the classifier and
attribution changes, the sources that were audited (with dated evidence), the gaps that remain, and how FCS is rolled
out and rolled back. FCS uses the same classifier, source health, budgets and catalog pattern as FBS. There is no
separate engine.

| File | What it holds for FCS |
| --- | --- |
| `conf/leagues.yaml` | `ncaa-fcs` enabled, season 2026, `season_months` August–January, 13 conferences and the independents |
| `conf/teams/` | The 127 programs, `ncaa:<key>` identities, a 2026 affiliation each; `ncaa-fcs` in `attribution.program_name_leagues` |
| `conf/competition_rules.yaml` | Ruleset version 4: FCS vocabulary and `team_sport_qualifiers` |
| `conf/sources/` | Four audited FCS sources, registered and (as of 2026-12-15) enabled by the bulk wave; FCS is also reached through the five FBS wave 1 sources |

## Contents

- [Registry and provenance](#registry-and-provenance)
- [Names and shared names](#names-and-shared-names)
- [Classification](#classification)
- [Source audit (2026-12-06)](#source-audit-2026-12-06)
- [Polling and ranking budgets](#polling-and-ranking-budgets)
- [Rollout and rollback](#rollout-and-rollback)
- [Live verification (2026-12-06)](#live-verification-2026-12-06)
- [Re-probe (2026-12-08, issue #412, FEEDS-12)](#re-probe-2026-12-08-issue-412-feeds-12)

## Registry and provenance

Membership and conference of every program were taken from the official NCAA.com FCS standings
(<https://www.ncaa.com/standings/football/fcs>, page stamped "Last Updated Dec 06, 2026 06:35 AM EDT", read 2026-12-06).
The list was checked mechanically: 127 school keys, each in the conference the page lists, and no key shared with an
FBS program. Each nickname was checked against the program's NCAA.com school page (`/schools/<key>`). Four of those pages
answered 404 or redirected to a missing page (Saint Francis, Incarnate Word, McNeese, East Texas A&M). They keep their
long-standing nicknames (Red Flash, Cardinals, Cowboys, Lions).

| Conference | ID | Programs |
| --- | --- | --- |
| Big Sky Conference | `big-sky` | 13 |
| Coastal Athletic Association Football | `caa` | 13 |
| The Ivy League | `ivy-league` | 8 |
| Mid-Eastern Athletic Conference | `meac` | 6 |
| Missouri Valley Football Conference | `mvfc` | 9 |
| Northeast Conference | `nec` | 8 |
| Ohio Valley Conference | `ovc` | 8 |
| Patriot League | `patriot` | 10 |
| Pioneer Football League | `pioneer` | 11 |
| Southern Conference | `socon` | 10 |
| Southland Conference | `southland` | 10 |
| Southwestern Athletic Conference | `swac` | 12 |
| United Athletic Conference | `uac` | 7 |
| FCS Independents | `independent` | 2 (Merrimack, Chicago State) |

Conference IDs follow the NCAA.com standings filter (`ivy-league`, `uac`). Utah Tech is in the Big Sky and Chicago State
is an independent in 2026. `TestFCS_RegistryHasEveryProgramWithSeasonProvenance` pins every conference size.

**Identity across subdivisions.** FBS and FCS share the `ncaa:` namespace, keyed by the NCAA.com school key. A program
that moves between subdivisions keeps its ID and gains a season affiliation: North Dakota State (FCS, Missouri Valley,
until 2025) is `ncaa:north-dakota-st` in FBS in 2026, and a `{season: "2025", league: ncaa-fcs, conference: mvfc}`
entry would not change that. `TestFCS_IdentityIsStableAcrossSubdivisions` pins it, and also that no school key names
one program in each subdivision.

**Gaps.** Earlier seasons are not backfilled. As for FBS, NCAA.com serves only the current season
(`/standings/football/fcs/2025` returns the 2026 table), so the historical affiliations of the 2026 movers (North Dakota
State and Sacramento State to FBS) could not be verified from an official source and are not recorded. Adding one is a
new `affiliations:` entry plus the season in the league's `seasons`.

## Names and shared names

Names are "<school> <mascot>" and the mascot is the short name. The school name is an alias (city kind: in a headline
of an FCS story it attributes on its own), except:

- **People's names:** Howard, Drake, Lamar, Butler, Mercer, Campbell, Bryant, Elon, Wagner, Stetson, Furman, Davidson,
  Hampton, Brown, Robert Morris. On 2026-12-06 the national feeds carried "Desmond Howard continues knocking Jeremiah
  Smith's Heisman case" and "Minnesota quarterback Drake Lindsey enters the transfer portal". As aliases they would be
  weak FCS hints, so a Heisman story would resolve to FCS through a person.
- **Common words:** Southern, Presbyterian.
- **Places that name someone or something else:** Montana (Joe Montana), Columbia, Richmond, San Diego, Lafayette (UL
  Lafayette), St. Thomas, Saint Francis.
- **The prefix of another program:** Penn (Penn State).

These programs match by full name ("Howard Bison", "Southern Jaguars"), a qualified alias ("southern university",
"upenn") or their abbreviation. Abbreviations repeat no NFL, CFL or FBS abbreviation and avoid English words and content
cues (`HOWU`, `CHA`, not `HOW` or `CHAT`).

- **Shared with the NFL:** Texans (Tarleton State), Raiders (Colgate), Bengals (Idaho State), Vikings (Portland State),
  Seahawks (Wagner), Buccaneers (Charleston Southern, ETSU), Cowboys (McNeese), Eagles, Bears, Lions, Rams, Panthers,
  Cardinals and Jaguars. In an NFL story the nickname is the NFL team ("Texans clinch the AFC South"). In an FCS story
  the full name names the program ("Tarleton State Texans clinch the UAC title"). The NFL gate never counts an FCS
  program: "Tarleton State Texans name a new head coach" is not NFL news. A story without competition membership (no
  competition classifier configured) was admitted by the NFL gate, so ingest attributes it as an NFL story: "Bengals
  sign kicker" stays on Cincinnati's page, as `relevance trace` and `relevance reclassify` already did (issue #315).
- **Shared between FBS and FCS:** Bulldogs, Tigers, Wildcats, Bobcats, Eagles, Aggies, Bears, Lions, Cougars, Huskies,
  Panthers, Spartans and others. A bare nickname stays unresolved and never chooses a division.
- **Overlapping school names:** "North Dakota" (FCS) and "North Dakota State" (FBS), "Indiana" (FBS) and "Indiana
  State" (FCS), and "South Dakota" and "South Dakota State" both resolve by the longest name.

## Classification

Ruleset version 4 (`conf/competition_rules.yaml`):

- `team_sport_qualifiers: [football]` for FCS: "Jackson State football" and "Harvard football" are explicit FCS
  evidence, while the school name alone stays weak.
- Explicit FCS terms: `fcs`, the playoffs, "Division I football championship" (the official name of the FCS title; FBS
  has no NCAA championship), the Walter Payton, Buck Buchanan and Jerry Rice awards, the Celebration Bowl,
  the SWAC championship game, `<conference> football` for the FCS-only football conferences (Big Sky, CAA, MVFC, Ivy
  League, Patriot League, Pioneer Football League, Southland, SoCon, NEC, OVC, UAC, MEAC, SWAC) and the HBCU classics
  between FCS programs (Bayou, Magic City, Florida). Bare conference names stay weak because basketball shares them.
- "HBCU" is never FCS evidence: the HBCU outlets also cover Division II programs (CIAA, SIAC), which are not in the
  catalog. "Virginia State stays perfect, dominate Chris Paul HBCU Classic" is never FCS.
- **Choosing a division.** NCAA evidence without a division ("college football", "Heisman", "transfer portal") resolves
  to a division only when weak hints point to exactly one of them. Since issue #316, a weak hint that both divisions
  match does not count: "Bulldogs" names Georgia (FBS) and Yale, Samford, Drake (FCS). "Georgia Bulldogs" in the same
  entry still points to FBS, and a bare "Bulldogs" stays withheld (`discriminatingLeaves` in
  `internal/domain/competition_classifier.go`). Without this rule, enabling FCS would have withheld the real FBS headline
  of golden case `fbs-school-04`, which is tagged "Georgia", "Georgia Bulldogs" and "Bulldogs".
- **FCS never becomes FBS because it is NCAA football.** An FCS story is FBS only with FBS evidence of its own. A
  crossover game that names both programs' football teams or both subdivisions carries both: "Montana State football
  stuns Oregon State football" and "FCS power upsets FBS opponent" are `[ncaa-fbs, ncaa-fcs]`. An FCS opponent named
  only by its school stays out of an FBS story ("Big Ten football opener set as Ohio State hosts Youngstown State" is
  FBS only).

Golden corpus scenarios `fcs_*` (`internal/domain/testdata/competition/golden.yaml`, corpus version 5):

| Area | Example | Outcome |
| --- | --- | --- |
| Playoffs | "WILD ending to Austin Peay-Lamar in FCS playoffs second round" | FCS |
| Championship and awards | "2026 Celebration Bowl: Date, time, location…", "…finalists for Walter Payton Award" | FCS |
| Conference feeds | "2026 SWAC Football Championship Game…" | FCS |
| Conference without "football" | "Prairie View A&M wins SWAC championship in triple-overtime thriller" | withheld: weak only |
| School + football | "Jackson State football hires a new defensive coordinator" | FCS |
| School name only | "Indiana State hiring New Mexico assistant Erik Link as head coach" | withheld: could be any sport |
| Transfers | "North Dakota football quarterback enters the transfer portal" | FCS |
| Crossover | "Montana State football stuns Oregon State football in the season opener" | FBS and FCS |
| Mover into FBS | "North Dakota State football clinches the Mountain West title" | FBS only |
| Person names | "Desmond Howard continues knocking Jeremiah Smith's Heisman case…" | withheld: college only |
| Shared nickname | "Texans clinch the AFC South…" (NFL feed) / "College football: Bulldogs rally…" | NFL only / withheld |
| Division II and basketball | "Virginia State stays perfect…", "Howard University takes wins in BET return to HBCU basketball" | withheld / unsupported |

`internal/config/fcs_coverage_test.go` runs the same checks against the committed configuration.

## Source audit (2026-12-06)

Probed once from a developer workstation with the default identity `HuddleScope/1.0 (+https://huddlescope.github.io)`,
with no retries or workarounds. Permission follows the bar used for the CFL and FBS: **allowed** (terms permit RSS
display with a link, or an advertised feed whose terms have no restricting clause), **restricted** (personal-use-only,
anti-compiling or anti-aggregation terms), **unknown** (terms unreadable).

### Polled for FCS (FBS wave 1 sources)

FCS is a league of the `ncaa` grouping, so the five FBS wave 1 sources, which list `ncaa`, also target FCS. Their
permission is documented in [ncaa-fbs-coverage.md](ncaa-fbs-coverage.md):

Their items of 2026-12-06, classified offline with the committed configuration (at most 50 per feed):

| Source | Publisher | Items | FBS | NFL | FCS | Withheld | Unsupported |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `yahoo-college-football` | Yahoo Sports | 50 | 49 | 0 | 0 | 1 | 0 |
| `nbcsports-college-football` | NBC Sports | 11 | 10 | 0 | 0 | 1 | 0 |
| `saturdayblitz` | FanSided / Minute Media | 50 | 25 | 0 | 0 | 24 | 1 |
| `pfn` | Pro Football Network | 50 | 5 | 29 | 0 | 4 | 12 |
| `awfulannouncing` | Comeback Media | 15 | 9 | 2 | 0 | 1 | 3 |

During the FCS playoffs these feeds carried no FCS story. **The actual FCS coverage from permitted sources is close to
none**, and `/ncaa/fcs/` shows its "quiet" state until a permitted FCS source is enabled.

### Registered, disabled

> **Update 2026-12-15:** the bulk re-enable wave
> ([feed-recovery.md](feed-recovery.md#wave-bulk-re-enable-of-the-accessible-disabled-feeds-2026-12-15))
> enabled `ncaa-com-fcs`, `cbs-college-football`, `hbcugameday`,
> `hbcusports` and the candidate feeds, after each one answered a live
> ingestion request with valid RSS. The terms objections are recorded
> unchanged in each source's license note and can still lead to a rollback;
> the table below keeps the findings as they were on the audit dates.

| Source | Endpoint | Finding | Status |
| --- | --- | --- | --- |
| `ncaa-com-fcs` | `https://www.ncaa.com/news/football/fcs/rss.xml` | The NCAA-documented FCS feed. 200 `application/xml`, 20 items, newest 2026-12-06 (playoffs, Celebration Bowl, SWAC title game): live, current and FCS-specific. Same NCAA.com terms as `ncaa-com-fbs` (last updated 2023-02-21): no publication of NCAA Content without express permission, no RSS exception | **restricted** |
| `hbcugameday` | `https://hbcugameday.com/feed/` | 200 RSS, 50 items, dated. SWAC and MEAC football, but also HBCU basketball, bands and Division II. Terms (`/terms-conditions/`, Rashad Interactive): "personal and non-commercial use" | **restricted** |
| `hbcusports` | `https://hbcusports.com/feed/` | 200 RSS, 10 items, dated, Division II included. Terms (`/terms-conditions/`, Rashad Media): "personal and non-commercial use" | **restricted** |
| `footballscoop` | `https://www.footballscoop.com/rss` | Advertised (`<link rel="alternate">`), 10 items, dated. Coaching news at every level (2 of 10 FCS on 2026-12-06). robots.txt allows `/rss`. The terms page (`/page/terms`) renders client-side, and no terms text could be read | `unknown` |

### Conference feeds: registered and enabled (2026-12-15)

> **Update 2026-12-15:** the FCS official conference gap is closed for the
> non-commercial project. `ingest sources discover` read each conference's
> advertised `/rss_feeds.aspx` index and `relevance shadow --url` verified
> HTTP 200 with 10 dated conference-football items each. The SIDEARM Sports
> terms limit content to "personal, noncommercial use"; that objection is
> recorded unchanged in each license note, and the operator enabled the feeds
> because Huddlescope is non-commercial. Subject to terms review and rollback.
> FBS conferences are covered in [ncaa-fbs-coverage.md](ncaa-fbs-coverage.md).

| Source | Endpoint |
| --- | --- |
| `conference-big-sky` | `https://bigskyconf.com/rss.aspx?path=football` |
| `conference-swac` | `https://swac.org/rss.aspx?path=football` |
| `conference-ivy-league` | `https://ivyleague.com/rss.aspx?path=football` |

### Official team feeds: registered and enabled (2026-12-15 registry sweep)

> **Update 2026-12-15:** the registry sweep
> `ingest sources discover --all-teams --league ncaa-fcs` probed each FCS
> team's own athletics site and took only the football feed the site
> advertises (SIDEARM `rss?path=` convention; no guessed URLs). 108 new
> `official-*` sources were enabled — 109 of 127 FCS teams advertise a feed,
> and `official-harvard-crimson` is the exception: the feed is advertised but
> the site answers automated requests with a bot challenge, so it stays
> registered with `enabled: false` (a denial is never retried through
> another route). The SIDEARM terms objection is recorded in each license
> note and the feeds stay subject to terms review and rollback.
> `ingest sources check` verified every enabled feed (HTTP 200, dated
> football items).

Not covered (no feed advertised on the team site during the sweep):
North Carolina A&T, Chicago State, Delaware State, Morgan State,
Youngstown State, Central Connecticut, Stonehill, Southeast Missouri State,
Holy Cross, Colgate (host unreachable during the sweep), Valparaiso,
Presbyterian, Tennessee Tech, Chattanooga, East Tennessee State, Western
Carolina, UTRGV and Southern. The list is reproducible with
`ingest sources discover --all-teams --league ncaa-fcs`.

### Candidates not registered

| Candidate | Finding (2026-12-06) |
| --- | --- |
| School athletics sites | SIDEARM-hosted like the conferences: the same terms. Covered by the 2026-12-15 registry sweep above, except Harvard (bot challenge, kept disabled) |
| Andscape (`theundefeated.com/feed`, now andscape.com) | Live, HBCU football features. Disney terms forbid compiling content by automated means: restricted |
| HERO Sports (`herosports.com/feed/`) | Live XML, but the newest item is from 2026-08-23: stale |
| College Football Network (`collegefootballnetwork.com/feed/`) | 100 items, mostly FBS and NFL, plus tennis. Site and terms answer 403: unknown |
| FCS Football Central, FCS Nation, Skyline Sports, SI (FCS, HBCU), Yahoo FCS and team feeds, Saturday Blitz FCS, Athlon FCS | Unreachable (TLS refusal, DNS), 404 or HTML |

### Coverage against the goal

- **Independent:** five permitted publishers target FCS through the `ncaa` grouping, but they carry almost no FCS news.
  **Gap: no permitted FCS-specific independent feed was found.** HBCU Gameday and HBCU Sports (restricted), FootballScoop
  and College Football Network (unknown) are the closest candidates.
- **Official (NCAA.com, conferences, schools): mostly closed for the non-commercial project.** Conference and team
  feeds are enabled under the operator decision recorded in each license note; NCAA.com remains restricted. With written
  permission, `ncaa-com-fcs` can be enabled without a code change.

## Polling and ranking budgets

Unchanged from FBS. Every source is fetched at most hourly (`poll_interval: 1h`), the broad feeds keep at most 50 items,
and endpoints shared by several leagues are fetched once per run. A selective run is `huddlescope ingest run --league
ncaa-fcs` (it polls the `ncaa` sources). `league_diversity` in `conf/scoring.yaml` and the per-section limits in
`web/hugo.toml` keep FCS volume from crowding other sections.

## Rollout and rollback

| Wave | Sources | Condition |
| --- | --- | --- |
| 1 (this change) | FCS enabled in the registry. FCS stories come from the FBS wave 1 sources | Registry verified, classifier fixtures reviewed |
| 2 | `footballscoop`, College Football Network | Terms readable and permitting reuse; `huddlescope relevance shadow --source <id> --items` reviewed |
| Later | `ncaa-com-fcs`, `hbcugameday`, `hbcusports`, conference and school feeds | Written permission |

Watch FCS with `huddlescope ingest sources --league ncaa-fcs`.

**Rollback.** Set `enabled: false` on `ncaa-fcs` in `conf/leagues.yaml`. FCS vocabulary becomes unsupported evidence
again, `/ncaa/fcs/` shows "Coverage paused", and the shared `ncaa` sources keep serving FBS. Never delete a source or
change its ID: set its `enabled: false`.

**Off-season** (February–July): a reachable source with nothing new is `off_season`, not an outage
(`TestFCS_SeasonWindow`).

## Live verification (2026-12-06)

`huddlescope ingest run --league ncaa-fcs --force` against a scratch SQLite database (`HSC_STORAGE_BACKEND=sqlite-file`),
then `export run` and a Hugo build of the export:

- 117 entries fetched from the five `ncaa` sources, 95 stored, none of them FCS (the run was before the "Division I
  football championship" term, which no item of these feeds contains).
- `homepage.json`: `/ncaa/fcs/` is `active`, `inSeason`, state `quiet`, 0 stories, 127 teams, 14 conferences. FBS and
  the NFL keep their stories, and `/cfl/` is `off-season`.
- The site build generates `/ncaa/fcs/`, its 14 conference pages and 127 team pages, linked from the home page and
  `/ncaa/`.
- `huddlescope catalog build` builds `ncaa-fcs` season 2026 with 127 teams, and `catalog verify` passes
  ([reference-catalogs.md](reference-catalogs.md)).

The disabled candidates were classified offline the same way:

| Source | Items | FCS | FBS and FCS | NFL and FCS | Other accepted | Withheld | Unsupported |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `ncaa-com-fcs` | 20 | 20 | 0 | 0 | 0 | 0 | 0 |
| `hbcugameday` | 50 | 13 | 1 | 2 | 1 (NFL) | 20 | 13 |
| `hbcusports` | 10 | 2 | 0 | 0 | 0 | 7 | 1 |
| `footballscoop` | 10 | 0 | 0 | 0 | 2 (NFL) | 7 | 1 |

No item of the NCAA.com FCS feed is FBS. "2026 NCAA Division I football championship field announced" is FCS through
the championship's official name (it was unsupported before that term was added).

HBCU Gameday's own categories ("SWAC Football", "Bayou Classic", "Jackson State football") are primary evidence, as they
are for every source. Its FCS items therefore include an academics story filed under "Bayou Classic" ("HBCU Names Former
Congressman Interim President as Search Reopens") and a Colorado story filed under "Jackson State football" (FBS and
FCS). The source is restricted and stays disabled. If permission is ever granted, review it with `huddlescope relevance
shadow` and the competition labels before wave 2.

## Re-probe (2026-12-08, issue #412, FEEDS-12)

- **Still disabled by recorded terms decisions** (feeds re-verified alive the
  same day with `ingest sources check --include-disabled`): `ncaa-com-fcs`
  (NCAA.com terms forbid publication without express permission),
  `hbcugameday` (50 items) and `hbcusports` (10 items, Rashad terms: personal
  and non-commercial use only).
- **Enabled 2026-12-08** (documented in `conf/sources/ncaa.yaml`): `on3`
  and `footballscoop` — publicly advertised feeds with no recorded terms
  objection; they poll the ncaa grouping and cover FCS on its own evidence.
- **Official team feeds:** probed across the 127-team roster — no official
  team-level XML feed found (same CMS situation as FBS, see
  [ncaa-fbs-coverage.md](ncaa-fbs-coverage.md#re-probe-2026-12-08-issue-412-feeds-12)).
