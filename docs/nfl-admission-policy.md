# NFL admission policy per source (issue #334, GATE-01)

## Incident

On December 2, 2026 NBA/WNBA stories from Pro Football Network (`pfn`) and
MLB/college football stories from ProFootballTalk (`pft-nbc`) were published,
some on the homepage. Both sources were `category: national` and
`verification: confirmed_xml`. Before this change, gating was derived from
those two fields: only `category: all-sports` or
`verification: requires_nfl_filter` sent a source through the
[NFL relevance gate](nfl-relevance.md). Every other source, and any source
unknown to the registry, passed through unchanged. A feed that parses as
valid RSS is not proof that it carries only NFL content.

## The rule now

**Every entry of every source is classified before it is stored.** Each source
declares an explicit `admission:` policy in `conf/sources.yaml`. That policy
is separate from `category` (editorial grouping) and from `verification` (how
the feed was accessed):

| Policy | Admits | Use for |
| --- | --- | --- |
| `strict` | only entries the classifier decides `accept_nfl` | mixed-content, general, all-sports, draft/aggregator or uncertain feeds |
| `nfl_dedicated` | every entry **except** those with explicit evidence of another sport or competition (non-NFL URL section or slug, tag, term, other-sport team or college headline subject) that the classifier does not accept, and entries without metadata | a feed the publisher scopes to the NFL: an NFL section feed or an NFL-only site |
| `team_dedicated` | same as `nfl_dedicated` | one NFL team's own or team-focused feed (requires `team:`) |

The negative-content check applies to dedicated feeds too. For example, ESPN's
NFL section feed sometimes carries a `/college-football/` story, and CBS's
NFL feed carries multi-sport betting promos ("Knicks vs. Bulls, Duke vs.
Florida"). Those are withheld unless the classifier itself accepts them.

`internal/domain/admission.go` (`AdmissionPolicy.Admit`) implements the
mapping. `internal/application/relevancegate.go` (`admitEntries`) applies it
on every ingest path: the pipeline (`ingest run`, primary and backup),
`RunIngest` with a registry, and the legacy fetcher path.

### Fail closed

| Situation | Behavior |
| --- | --- |
| `admission:` missing or not one of the three values | configuration loading fails (`config check`, `ingest run` exit non-zero) |
| `nfl_dedicated` / `team_dedicated` without `admission_reason` | configuration loading fails |
| `team_dedicated` without `team:` | configuration loading fails |
| a dedicated policy on `category: all-sports` or `verification: requires_nfl_filter` | configuration loading fails (only `strict` is allowed) |
| source unknown to the registry, legacy fetcher without registry, `HSC_SOURCES` env sources | classified `strict` |
| ruleset (`conf/nfl_relevance.yaml`) missing | every entry of every source is withheld (counted `ambiguous`); the run is `partial` with `nfl relevance gate unavailable` |

A missing ruleset is a **run** error, not a source failure. The fetch
succeeded, so the source keeps its health: no failure count, no backoff, and
it shows as `filtered` rather than `outage`. Withheld entries are reported in
the `nfl_gate` counters of `web/data/feeds.json` (`accepted` = admitted,
`rejected`/`ambiguous` = withheld, `policy` = the policy applied). Transport
failures (HTTP, parse) are reported separately as before.

## Audit of all declarations (December 2, 2026)

Shadow evidence comes from `huddlescope relevance shadow --source <id> --items`
against the live feeds on December 2, 2026, ruleset 2. Counts are admitted /
classified under the policy shown.

| Source(s) | Policy | Reason | Shadow |
| --- | --- | --- | --- |
| `pfn` | strict | PFN publishes NBA, WNBA and college football (`/nba/`, `/wnba/`, `/cfb/`) | 34/50 admitted; all 16 NBA/WNBA/CFB items withheld, including the 4 reported URLs |
| `pft-nbc` | strict, **disabled** | MLB and college stories under `/nfl/profootballtalk/` URLs | ruleset 2: 30/30 admitted, **including** "Long-expected MLB lockout is coming tonight" and "Colorado State fires Jim Mora for cause". Ruleset 3 (GATE-02, #335): 23/30, both reported stories rejected, the "Colorado State's allegations" follow-up withheld, 4 NFL stories without a team name withheld |
| `pff` | strict | PFF also covers college football | 21/25; withholds "College Football Playoff Rankings", "NFL & NCAA" trackers |
| `walterfootball` | strict | NFL draft site with college prospect coverage | 9/10 |
| `bbc-american-football` | strict | the section is American football, not only the NFL | 47/48 |
| `yardbarker-nfl` | strict | aggregator of third-party blogs | 20/20 (every item under `/nfl/`) |
| `bleacherreport`, `sportsillustrated`, `frontofficesports`, `awfulannouncing`, `espn-fantasy` | strict | all-sports feeds (forced strict) | see [rollout](nfl-relevance-rollout.md) |
| `espn-nfl` | nfl_dedicated | ESPN NFL news section feed | 23/24 (fantasy football admitted; a `/college-football/` item withheld) |
| `cbs-nfl` | nfl_dedicated | CBS Sports NFL headlines section | 34/36 (2 multi-sport betting promos withheld) |
| `yahoo-sports-nfl` | nfl_dedicated | Yahoo Sports NFL section | 50/50 |
| `theguardian-nfl`, `skysports-nfl` | nfl_dedicated | NFL section feeds | 20/20, 20/20 |
| `pfrumors`, `nfltraderrumors` | nfl_dedicated | NFL-only transaction sites | 15/15, 10/10 |
| `fox-nfl`, `nfl-com`, `nfl-com-boxscore`, `usa-today-nfl`, `the-score`, `the-athletic-nfl`, `reddit-r-nfl` | nfl_dedicated | NFL section or league feeds (all disabled today) | not fetched |
| `official-*` | team_dedicated | official team site news feed | `official-atl` 35/35 (13 weak-only titles such as "Falcons injury report" admitted that strict would withhold) |
| SB Nation team sites (`thephinsider`, `bigblueview`, ...) | team_dedicated | team-focused site covering one NFL team | `bigblueview` 10/10 |
| `pff-*-team` | team_dedicated | PFF per-team NFL feed (disabled) | not fetched |

`TestCommittedSourcesAdmissionAudit` (`internal/config/admission_test.go`)
keeps these declarations honest. Every source must have a valid policy, every
dedicated one a reason, and the mixed-content publishers above must stay
`strict`.

## PFT and the `/nfl/` path (GATE-02)

The strict policy alone was not enough for PFT. Its non-NFL stories live under
`/nfl/profootballtalk/`, and ruleset 2 treated an NFL URL section as decisive.
`pft-nbc` was therefore disabled (its id and history are kept).

Ruleset 3 (issue #335) makes an NFL URL section a routing hint: it accepts
only when a team name corroborates it, and it never overrides a headline about
another sport or a college. A shadow run on December 2, 2026 rejected both
reported stories, withheld the follow-up "Jim Mora strongly denies Colorado
State's allegations", and admitted 23 of 30 entries, all NFL news.
`TestPFTReportedLeaksWithheld` (`internal/config/admission_test.go`) fails if
the committed ruleset would admit either reported story under PFT's policy.

PFT stays disabled until an operator re-enables it. Before setting
`enabled: true`, review a fresh run:

```bash
huddlescope relevance shadow --source pft-nbc --items   # review every decision
```

Disabling does not remove stories already published during the incident;
GATE-04 (#337) cleans those up.

## Changing a declaration

1. Run `huddlescope relevance shadow --source <id> --items`. The report applies
   the source's own policy (columns `POLICY` and admitted counts; items show
   `decision -> admission` when the policy changes the outcome).
2. Prefer `strict` whenever the publisher mixes sports or competitions.
   Declare a dedicated policy only for a feed the publisher itself scopes to
   the NFL or to one team, and record why in `admission_reason`.
3. Update the audit table above.

## Records stored before a fix

A gate fix only affects new ingests. To remove stories the old gate already
stored, and to recompute their team associations, run
`huddlescope relevance reclassify` (GATE-04, #337). See
[reclassify.md](reclassify.md).

## Regression tests for the reported leaks (GATE-05, #338)

The six December 2, 2026 leaks are pinned at every layer, offline, in regular
CI (`make test`, `make e2e`). Live feeds are checked only by the separate
`huddlescope relevance shadow` run, never by CI.

| Layer | Test | What it proves |
| --- | --- | --- |
| Classifier | `internal/domain/relevance_golden_test.go` (`pro-football-network.yaml`, `profootballtalk.yaml`) | exact decision and reason codes for every reported URL and the positive controls; none admitted under any policy, with an `NFL` category or breaking-news wording added; pre-fix reproducer for the `national`/`confirmed_xml` bypass |
| Team attribution | `internal/domain/testdata/team_attribution/cases.yaml` | no reported leak is attributed to an NFL team, even on a dedicated feed |
| Pipeline | `internal/application/reportedleaks_test.go` | production config, real `pfn`/`pft-nbc` IDs: nothing stored, clustered, scored, ranked or listed on a team; repeat runs and input order give the same result; no classifier stores nothing |
| Binary and site | `internal/e2e/reported_leaks_test.go` | primary and backup ingest, export and a Hugo build: no leak in the database, `homepage.json`, story pages or any rendered page; the Falcons page keeps genuine Falcons news |
| Stored records | `internal/application/reclassify_test.go` (GATE-04) | contaminated rows are quarantined, repeat runs are idempotent, nothing resurrects |

The E2E renders HTML with `$HUGO` or `hugo` on `PATH`; it skips that step
locally without Hugo and fails under CI without it.
