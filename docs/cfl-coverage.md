# CFL coverage

Issue #314 (ML-09). This page records how the Canadian Football League was onboarded: the team directory, the sources
that were audited (with dated evidence), the gaps that remain, and how the CFL is rolled out and rolled back. Everything
here is configuration. No CFL-specific code exists.

| File | What it holds for the CFL |
| --- | --- |
| `conf/leagues.yaml` | `cfl` enabled, season 2026, `season_months` May–November, East and West Division |
| `conf/teams/` | The nine clubs, `cfl:<slug>` identities, English and French names |
| `conf/competition_rules.yaml` | CFL vocabulary (English and French) and U Sports exclusions, ruleset version 2 |
| `conf/sources/` | Four enabled sources (wave 1 plus the 2026-12-15 bulk wave) and the two French sources registered, disabled |

## Contents

- [Team directory](#team-directory)
- [A CFL club is never NFL evidence](#a-cfl-club-is-never-nfl-evidence)
- [Source audit (2026-12-05)](#source-audit-2026-12-05)
- [How 3DownNation entries are classified](#how-3downnation-entries-are-classified)
- [Rollout](#rollout)
- [Failure and off-season behaviour](#failure-and-off-season-behaviour)
- [Live verification (2026-12-05)](#live-verification-2026-12-05)
- [Re-probe (2026-12-08, issue #412, FEEDS-12)](#re-probe-2026-12-08-issue-412-feeds-12)
- [New candidates (2026-12-14)](#new-candidates-2026-12-14)

## Team directory

All nine clubs were verified on 2026-12-05 against the cfl.ca standings (names, abbreviations, divisions) and lcf.ca
(French names).

| Slug | Name | Abbr. | Division | French aliases |
| --- | --- | --- | --- | --- |
| `bc-lions` | BC Lions | BC | West | Lions de la C.-B., Lions de la Colombie-Britannique |
| `calgary-stampeders` | Calgary Stampeders | CGY | West | Stampeders de Calgary |
| `edmonton-elks` | Edmonton Elks | EDM | West | Elks d'Edmonton |
| `saskatchewan-roughriders` | Saskatchewan Roughriders | SSK | West | Roughriders de la Saskatchewan |
| `winnipeg-blue-bombers` | Winnipeg Blue Bombers | WPG | West | Blue Bombers de Winnipeg |
| `hamilton-tiger-cats` | Hamilton Tiger-Cats | HAM | East | Tiger-Cats de Hamilton |
| `toronto-argonauts` | Toronto Argonauts | TOR | East | Argonauts de Toronto |
| `ottawa-redblacks` | Ottawa Redblacks | OTT | East | Rouge et Noir (d'Ottawa) |
| `montreal-alouettes` | Montreal Alouettes | MTL | East | Alouettes de Montréal |

The divisions are modelled as the league's two conferences (`east`, `west`), so `/cfl/conferences/east/` lists the East
Division. Winnipeg has crossed over to the East in some past seasons. A season with a different alignment gets an
`affiliations:` entry, never a new identity.

**Shared nicknames.** "Lions" names both the BC Lions and the Detroit Lions. It resolves through the story's
competitions, then through co-mentioned teams ([team-identity.md](team-identity.md)). With no evidence either way it
stays unresolved and never attributes a team. Two aliases were left out on purpose: "Als" (also ALS, the disease) and a
bare "Bombers" for another sport (`other_sport_names: bronx bombers` masks the Yankees).

**French without translation.** Accents, hyphens and apostrophes are normalized away before matching. "Alouettes de
Montréal", "Elks d’Edmonton" and "Coupe Grey" therefore match their configured forms directly. No translation and no
model is involved.

## A CFL club is never NFL evidence

The NFL relevance gate only counts the relevance league's teams. The competition classifier always filtered the teams
it passes to the gate. The NFL classifier that `config` builds for export, `relevance trace` and `relevance reclassify`
now does the same (`Config.relevanceTeams`). Without that filter, "Toronto Argonauts extend Jonathan Kongbo" would have
been explicit NFL evidence once the CFL clubs were in `conf/teams/`. `TestCFL_ClubsAreNotNFLEvidence` pins this.

## Source audit (2026-12-05)

Probed once from a developer workstation (residential EU network) with the default identity `HuddleScope/1.0
(+https://huddlescope.github.io)` and the default Accept header. No browser identity, no retries, no workarounds. The
primary ingest host was **not** used: repeat the probe there before wave 2 (checklist in
[source-onboarding.md](source-onboarding.md)).

### Registered

| Source | Endpoint | HTTP / feed | Content | Permission | Status |
| --- | --- | --- | --- | --- | --- |
| `3downnation` | `https://3downnation.com/feed/` | 200 `text/xml`, RSS 2.0, 10 items, all dated, newest 3 h old | Independent CFL outlet. Also covers U Sports and CFL players' NFL workouts: **mixed** | Feed advertised by the homepage `<link rel="alternate">`. `robots.txt` disallows nothing. The terms of service have no RSS clause. Only headline, sanitized summary and link are published. | **Enabled, wave 1** |
| `sportsnet-cfl` | `https://www.sportsnet.ca/cfl/feed/` | 200 `text/xml`, RSS 2.0, 50 items, dated. Includes `?sn-collection=` collection entries. | Publisher's CFL section (all items under `/cfl/`) | `robots.txt` allows it with `Crawl-delay: 10`. The terms of use could not be found (no RSS terms page, footer rendered client-side). | Disabled, `acceptable_use: unknown` |
| `radio-canada-football` | `https://ici.radio-canada.ca/info/rss/sous-theme/football` (redirect target of `/rss/1000057`) | 200 `text/xml`, RSS 2.0, 50 items | French. LCF, NFL, U Sports, CEGEP: mixed | RSS terms: "à titre personnel seulement". Other use requires writing to distribution@radio-canada.ca. | Disabled, **restricted** |
| `journaldemontreal-alouettes` | `https://www.journaldemontreal.com/sports/football/alouettes/rss.xml` | 200 `application/rss+xml`, 15 items | French. Alouettes team feed | The terms forbid compiling content, "incluant par la reproduction et transmission d'un extrait des Contenus accompagné ou non d'un hyperlien". | Disabled, **restricted** |

### Candidates with no usable feed (not registered)

| Candidate | Finding (2026-12-05) |
| --- | --- |
| CFL.ca, LCF.ca (official) | The September 2026 platform (Nuxt) serves no RSS/Atom. `/feed`, `/feed/`, `/rss`, `/rss.xml`, `/feed.xml`, `/atom.xml`, `/news/feed`, `/news/rss.xml`, `/rss/news`, `/en/rss`, `/news.rss` all return 404, and the homepage has no feed `<link>`. Only `sitemap.xml` remains, and a sitemap is not a news feed. `robots.txt` allows everything. |
| The nine club sites (bclions.com, stampeders.com, goelks.com, riderville.com, bluebombers.com, ticats.ca, argonauts.ca, ottawaredblacks.com, montrealalouettes.com) | Same platform: `/feed/`, `/rss`, `/rss.xml` all 404. |
| TSN | `/rss/cfl`, `/cfl/rss`, `/feed` all 404. No CFL feed found. |
| CBC Sports | `/webfeed/rss/rss-sports-cfl` and `rss-sports-football`: connection timed out with no response. Not retried. |
| RDS | `/football/lcf/rss` 404. |
| Ottawa Sun (Postmedia) | `/category/sports/football/cfl/feed` redirects to `feed.xml`, which serves stale **NHL** items from 2024–2025. Not a CFL feed. |
| Edmonton Journal (Postmedia) | The CFL category feed redirects to an HTML page. |
| Winnipeg Free Press | `?path=/sports/football/bombers` is ignored. The feed serves general news. |

Nothing above was marked verified, and no dead or guessed URL is in `conf/sources/`.
`TestCFL_SourceRegistration` fails if a cfl.ca or lcf.ca URL is registered, if a restricted source is enabled, or if an
enabled CFL source lacks `acceptable_use: allowed`, `verification: confirmed_xml`, a license note, strict admission or a
poll interval.

### Coverage against the goal

The goal was official coverage plus at least two independent usable sources.

- **Official: gap.** No official feed exists. If the CFL publishes one, onboard it through the checklist.
- **Independent: one usable today** (3DownNation). Sportsnet is the next candidate once its terms are confirmed.
  Radio-Canada needs written permission.
- **French: gap.** Both French feeds found are restricted by their terms. French items are still classified and
  attributed correctly (golden cases `cfl-fr-*`), so a permitted French source needs no code change.

## How 3DownNation entries are classified

The feed is `scope: mixed` with `admission: strict`. Every entry is classified on its own
([competition-classifier.md](competition-classifier.md)). 3DownNation's own categories are feed tags, so a club's full
name in a category ("Edmonton Elks") is primary CFL evidence.

| Entry | Outcome |
| --- | --- |
| Club news ("Edmonton Elks extend …") | accepted, CFL |
| "Denver Broncos host seven CFL players for NFL workout" | accepted, NFL and CFL: one story, listed in both sections |
| "Laval Rouge et Or moving on from Hec Crighton Trophy winner" (tagged U Sports and CFL) | withheld (ambiguous). U Sports is unsupported, so never CFL. |
| "Les Carabins champions de la Coupe Vanier" | rejected (unsupported) |

Known, deliberate limits:

- A headline that names a club only by nickname ("Blue Bombers hire …") needs corroboration: a club's full name in a
  category, a CFL term in the summary, or a `/cfl/` URL section. The same applies in French ("… avec les Alouettes").
  Otherwise it is withheld, never placed in a guessed league.
- A draft story whose summary also names U Sports, with no CFL term in the headline, is withheld as conflicting (golden
  case `cfl-draft-02`).
- When 3DownNation tags a CFL story "NFL" (a player with NFL history), the NFL gate takes the publisher's category as
  NFL evidence, so the story is also listed in the NFL section. This is existing NFL-gate behaviour for an explicit
  category, not new CFL logic.

## Rollout

| Wave | Sources | Condition |
| --- | --- | --- |
| 1 (this change) | `3downnation` | Live feed, permission documented, `poll_interval: 1h` |
| 2 | `sportsnet-cfl` | Sportsnet's terms located and permitting headline/summary/link use. Then a probe from the ingest host and `huddlescope relevance shadow --source sportsnet-cfl` reviewed. |
| Later | `radio-canada-football` | Written permission from Radio-Canada |

Watch wave 1 with `huddlescope ingest sources --league cfl` (per-source diagnosis and the league verdict) and `huddlescope
relevance shadow --source 3downnation` (accepted, withheld and rejected counts per league).

**Rollback.** Set `enabled: false` on `cfl` in `conf/leagues.yaml`. Its sources stop being polled, the NFL is unaffected,
and `/cfl/` shows "Coverage paused" while it still has stories. To drop only one source, set that source's `enabled:
false`, and never delete it or change its ID.

## Failure and off-season behaviour

- **Source failure.** Sources are fetched independently, so a 3DownNation outage never blocks NFL ingestion. `ingest
  sources` reports it as an `outage` and backs off as for any source.
- **Off-season** (December–April). A reachable source with nothing new is `off_season`, not `quiet` or an error
  (`TestCFL_SeasonWindow`). The `/cfl/` section shows "Off-season" when it has no current story, and is never padded
  with another league's stories.
- **Publication guard.** `publish gate` refuses a candidate that empties a CFL section the deployed manifest recorded
  with at least 3 stories while the league is enabled and in season. It allows an off-season or disabled CFL
  ([site-sections.md](site-sections.md)). Since SNAP-08 the production workflow no longer runs this gate (see
  [Publication safety contract](ops-runbook.md#publication-safety-contract)).

## Live verification (2026-12-05)

A selective run `huddlescope ingest run --league cfl` against a scratch SQLite database, followed by `export run`:

- 3DownNation: 9 entries fetched in the 24 h lookback window, 8 accepted, 1 withheld (the Laval U Sports story), 0
  rejected.
- `homepage.json`: the `cfl` section is `active` with 8 stories. All of them are in the all-football ranking. The 4 that
  also concern the NFL (workouts, one NFL-tagged extension) are listed in the NFL section too.
- Teams were attributed from the text: for example `edmonton-elks`, `toronto-argonauts`, `winnipeg-blue-bombers`, and
  `denver-broncos` with `winnipeg-blue-bombers` on the workout story.

This run proves the pipeline end to end. It is not a substitute for the deployment-host probe that wave 2 requires.

## Re-probe (2026-12-08, issue #412, FEEDS-12)

- **Club feeds:** the 2026-12-05 conclusion holds — no club site serves an
  RSS/Atom feed (common feed paths return 404 or HTML; several club domains
  were parked or unreachable from the probe environment). `scripts/probe-feeds.sh
  <roster>` re-probes the feed path patterns for any roster, so the search can
  be repeated from a network that reaches the club sites.
- **League feeds re-verified alive** with `ingest sources check
  --include-disabled` (one request each, default identity): `sportsnet-cfl`
  (50 items, newest 1 day old), `radio-canada-football` (50 items),
  `journaldemontreal-alouettes` (15 items).
- **Still disabled by recorded terms decisions**, not by access:
  `sportsnet-cfl` (terms of use could not be located — the only remaining
  blocker), `radio-canada-football` (written permission required from
  distribution@radio-canada.ca), `journaldemontreal-alouettes` (terms forbid
  compiling extracts).
- **Update 2026-12-15:** the bulk re-enable wave
  ([feed-recovery.md](feed-recovery.md#wave-bulk-re-enable-of-the-accessible-disabled-feeds-2026-12-15))
  enabled `sportsnet-cfl`, `cflnewshub` and `cflpa` after each answered a
  live ingestion request with valid RSS; the terms caveats are recorded in
  each source's license note. `radio-canada-football` and
  `journaldemontreal-alouettes` stay disabled: the wave is English-only and
  both sources are French.
- **Re-probed 2026-12-14:** the nine club domains were re-checked across six
  feed paths (54 requests, at least 4 s apart per host): all 404, so the "no
  official club feed" conclusion holds. No dedicated CFL team blog with a feed
  exists either — the fan directories list only league-level outlets and
  `cflfan.com` is league-level and stale since 2026-06-05
  ([feed-access-audit.md](feed-access-audit.md#team-level-feed-search-2026-12-14)).

## New candidates (2026-12-14)

The CFL coverage-gap search probed two new independent candidates with the
ingestion request (one request each) and registered both **disabled** with
`acceptable_use: unknown` — the feeds work, but no terms document feed
reuse. Full evidence, `robots.txt` and terms findings:
[feed-access-audit.md](feed-access-audit.md#new-candidates-2026-12-14-cfl-and-ncaa-gap-search).

| Source | Endpoint | HTTP / feed | Permission | Status |
| --- | --- | --- | --- | --- |
| `cflnewshub` | `https://cflnewshub.com/feed/` | 200 `application/rss+xml`, RSS 2.0, 10 items, all dated, newest 1 day old | No terms of use page found (privacy policy only). robots.txt allows the path. | Disabled, `acceptable_use: unknown` |
| `cflpa` | `https://cflpa.com/feed` | 200 `application/rss+xml`, RSS 2.0, 10 items, all dated, newest 4 days old | App-oriented terms; redistribution needs explicit permission. robots.txt allows with `Crawl-delay: 10`. | Disabled, `acceptable_use: unknown` |

This adds two candidates pending terms to the independent picture: 3DownNation
is the only usable source today, Sportsnet is next once its terms are
confirmed, and `cflnewshub` and `cflpa` join the queue once theirs are
documented. No `enabled` flag changed; re-enablement belongs to
RSS-ACCESS-05 (#330).
