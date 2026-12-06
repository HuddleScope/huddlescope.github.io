# UFL coverage

Issue #391 (ML-13). This page records how the United Football League is registered: the team directory and its season
provenance, the classifier vocabulary, what changes while the league is disabled and once it is enabled, and what is
still missing. Everything here is configuration, plus one attribution rule that applies to every league (see
[Ordinary-word nicknames](#ordinary-word-nicknames)). No UFL-specific code exists.

| File | What it holds for the UFL |
| --- | --- |
| `conf/leagues.yaml` | `ufl` **disabled**, seasons 2026 and 2027, `season_months` March–June, no conferences |
| `conf/teams.yaml` | The eight 2027 teams, `ufl:<slug>` identities, season affiliations |
| `conf/competition_rules.yaml` | UFL vocabulary, ruleset version 5 |
| `conf/sources.yaml` | Nothing yet: UFL sources are a follow-up (ML-14) |

The league is registered disabled, as [adding-a-league.md](adding-a-league.md) requires. No source is polled for it, it
has no site section and no team pages, and its vocabulary is unsupported evidence. Enabling it is a separate pull request
after the shadow review.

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

## Disabled (committed) and enabled behaviour

Pinned by `internal/config/ufl_coverage_test.go` with the committed registry and a copy with the UFL enabled. The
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

While disabled, every UFL phrase that was unsupported before #391 still is (`ufl` from the NFL ruleset, the league's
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

## Gaps and next steps

- **Sources (ML-14).** No UFL feed is registered. Audit theufl.com and the outlets that cover the league (terms,
  feed scope), register them, then run the shadow review with the league enabled in a local registry copy
  (`HSC_LEAGUES_FILE=… huddlescope relevance shadow --source <id> --items`).
- **Enabling and site launch (ML-15).** Flip `enabled: true` in its own pull request and follow
  [multi-league-release.md](multi-league-release.md#rollout-by-league-flag). Rolling back is setting it to false again.
- **Reference catalog.** No player or coach registry is needed to launch. `huddlescope catalog build --league ufl` builds
  the 2027 team catalog (eight teams) from this configuration offline. It is published with the other leagues' catalogs
  once the league is active ([reference-catalogs.md](reference-catalogs.md)).
- **Season dates.** Season months come from the 2027 home openers (April 2 and April 11) and the league's "next March"
  kickoff. The league has not published the regular-season end or the United Bowl date. Check them before enabling.
- **2028 expansion.** Register Oklahoma and Utah with a 2028 affiliation once they are named.
