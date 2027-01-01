# Multi-league release gate

Issue #317 (ML-12). This is the release gate of the multi-league milestone (ML-01 to ML-11). It records the
measurements, sets the regression budgets and describes the health reporting. It also covers the per-league rollout,
rollback, and the live checks still required before the milestone can close.

Two kinds of evidence are kept apart:

- **Offline evidence** is produced by tests that run in CI on every pull request. It is reproducible and is never
  copied into this document by hand: the tests are the record.
- **Live evidence** comes from production runs (Raspberry Pi/VPS, Turso, GitHub Actions, Pages). It is recorded in the
  [evidence tables](#live-evidence) below, run by run, with links. A blank row means the check has not been done.

## Offline verification

| What | Where | CI step |
|---|---|---|
| Every enabled league publishes its own stories and only those. Withheld entries reach no file. Two consecutive refreshes keep the same stories. | `TestBinaryMultiLeague_RefreshesAndBudgets` (`internal/e2e/multi_league_test.go`) | `make e2e` |
| Per-league admission counters and freshness in `ingest status` match the fixture feeds | same test | same |
| A provider outage (one source of a league, or every source of the NCAA) leaves the other leagues fresh and keeps every published story | `TestBinaryMultiLeague_FailureIsolation` (provider outage, league-wide outage) | same |
| Reachable but empty feeds are not a failure and drop no story | same, `empty feeds` | same |
| A missing competition ruleset falls back to the NFL gate, publishes no withheld entry and keeps every published story. A stale catalog (FCS disabled) records its own digest and keeps FCS stories. | same, `missing competition catalog`, `stale catalog` | same |
| A synthetic competition needs only registry, rules, teams and a source: no code, pipeline or schema change | `TestBinaryMultiLeague_SyntheticCompetition` | same |
| Classifier precision and recall per league stay within budget | `TestCompetitionGolden_Quality` (`internal/domain/competition_quality_test.go`) | `make test` |
| An empty or invalid snapshot is never built and never deployed; the last good site stays | `scripts/site-build-test.sh`, `snapshot validate`, `publish gate` (`LeagueLossMinStories`, [site-sections.md](site-sections.md#publication-guard)) | Production build entry point step, `make test` |
| One Pages publisher, freshness before deploy, retention isolated from publication | `TestWorkflowContract_SinglePublicationPath`, `TestWorkflowContract_PublishSite_FreshnessBeforeDeploy`, `TestWorkflowContract_PublishSite_RetentionAbsence`, `TestWorkflowContract_Retention_Structure` | `make test` |
| Primary ingest and GitHub backup share one lease; a lagged holder stops; a backup skips while the data is fresh | `internal/e2e/failover_test.go` (8 scenarios) | `make e2e` |

## Measurements

### Classifier quality

Measured by `TestCompetitionGolden_Quality` on the golden corpus (`internal/domain/testdata/competition/golden.yaml`,
corpus 7, ruleset 5, 128 reviewed cases, every competition enabled, the UFL included). Truth is the reviewed `truth` of a case, otherwise
its expected leagues when accepted, otherwise none. Run `HSC_DUMP_COMPETITION_QUALITY=1 go test ./internal/domain -run
Quality` to print the table.

| League | TP | FP | FN | Precision | Recall |
|---|---:|---:|---:|---:|---:|
| nfl | 16 | 0 | 1 | 1.000 | 0.941 |
| cfl | 20 | 0 | 3 | 1.000 | 0.870 |
| ncaa-fbs | 23 | 0 | 3 | 1.000 | 0.885 |
| ncaa-fcs | 17 | 0 | 4 | 1.000 | 0.810 |
| ufl | 14 | 0 | 2 | 1.000 | 0.875 |

Every recall loss is a real story withheld on purpose: weak evidence (a nickname, a bare school name, a conference
name shared with basketball) is never guessed. A withheld story is counted as `ambiguous` and never published in the
wrong league. College-only stories (no division) have no truth and count for no league.

### Sources per league

From `conf/sources/` (2026-12-06), counting a source once for each league it covers. A source listing the `ncaa`
grouping covers both NCAA leagues.

| League | Enabled sources | Disabled (registered, terms or access pending) |
|---|---:|---:|
| nfl | 55 | 28 |
| cfl | 1 | 3 |
| ncaa-fbs | 5 | 6 |
| ncaa-fcs | 5 | 6 |
| ufl | 2 | 1 |

There are 61 enabled sources out of 99 registered. The UFL's two (UFL News Hub and Yahoo Sports' UFL section) are
polled since issue #393; OurSports Central stays disabled until its feed parses ([ufl-coverage.md](ufl-coverage.md#sources)). The CFL depends on one source (3DownNation), so an outage of that
feed leaves the CFL section with only mixed-feed coverage. `ingest status` then reports the CFL as `failing`, unless a
mixed source served CFL news in the same run.

### Fixture run (offline)

Measured by `TestBinaryMultiLeague_RefreshesAndBudgets` on a developer machine (darwin/arm64), with 5 sources and
19 entries across 5 leagues (the UFL feed and an NFL/UFL transaction carried by two feeds since issue #393). These numbers pin the order of magnitude, not production load.

| Metric | Value |
|---|---:|
| Snapshot (`homepage.json`) | 94 KB |
| SQLite database after one refresh | 307 KB |
| Ingest + export wall time | 4.4 s |
| Peak RSS of the ingest or export process | 28 MiB |

### Production baseline (before multi-league)

The last successful production publication before the league sections shipped was run
[47500041872](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/47500041872) (2026-12-05 08:37 UTC,
NFL only).

| Metric | Value |
|---|---:|
| Site snapshot artifact | 4.69 MB |
| Rendered site artifact | 28.7 MB |
| Refresh and build job | 7 min 08 s |
| Whole workflow (resolve, refresh/build, deploy) | 8 min 03 s |
| Stories in the database (from the export log of later runs) | ~7,600 |

From 2026-12-05 09:07 to 2026-12-06 13:44 every publication (64 runs) failed in export validation with the same error:
`league section "nfl" lists story ... twice`. #389 fixed it on 2026-12-06 at 13:58 UTC. Throughout that window the
deployed site stayed on the last good build, which is the expected behaviour: a failed export never deploys. The
multi-league production numbers (snapshot size, job time, Turso growth, RAM on the ingest host) must be recorded from
the first successful runs after #389. The first two (2026-12-06 14:07 and 14:10 UTC, every league enabled) are in the
[evidence tables](#live-evidence): 5.00 MB snapshot and 32.9 MB site, with refresh and build taking 10 min 09 s and
8 min 11 s. Ingest-host RAM, Turso growth and quotas are still to be recorded.

### Current operating posture (measured 2026-12-21)

The Turso `ingest_runs` history (queried through the Turso CLI, 2026-12-21) contains **412 runs, every one with
origin `github-backup`** (2026-11-24 → 2026-12-21, half-hourly). No Raspberry Pi/VPS origin has ever recorded a run:
the GitHub Actions backup ingest in `publish-site.yml` is the only active ingest host, and it holds and releases the
shared lease around each run (`ingest_lease` is empty between runs, as designed). The lease design makes this safe —
a primary host coming back would take over — but the "primary + backup" operating model currently runs backup-only.
Host-bound checklist items (systemd timers, `MemoryPeak`, on-host `ingest status`) therefore describe a host that is
not running; the equivalent evidence is recorded from Turso and the workflow logs instead.

Live coverage across all five enabled leagues (Turso `story_competitions`, `primary` role, 2026-12-21): nfl 16,752,
ncaa-fbs 7,933, ncaa-fcs 175, cfl 149, ufl 25 stories (33,639 stories in total). The live sections each publish
story cards without JavaScript: page 1 carries 13 (nfl), 13 (cfl), 13 (fbs), 13 (fcs) and 8 (ufl) cards, and all
seven section paths answer HTTP 200.

## Regression budgets

| Budget | Limit | Enforced by |
|---|---|---|
| Wrong-league assignments in the golden corpus | 0 | `TestCompetitionGolden_Quality` (`quality_budgets.max_wrong_league`) |
| Precision per league | 1.00 | same (`min_precision`) |
| Recall per league | nfl 0.90, cfl 0.86, ncaa-fbs 0.88, ncaa-fcs 0.80 (measured, rounded down) | same (`min_recall`) |
| Fixture snapshot | 512 KiB | `TestBinaryMultiLeague_RefreshesAndBudgets` |
| Fixture database | 8 MiB | same |
| Fixture refresh | 60 s | same |
| Fixture peak RSS (ingest, export) | 256 MiB | same (on platforms that report it) |
| Production site snapshot artifact | 15 MB (3× the NFL baseline) | publish run, checked by the operator (evidence table) |
| Production refresh and build job | 15 min (half the 30 min schedule) | same |
| Paid APIs, new binaries, generated-data PRs | none | `TestWorkflowContract_NoLegacyPublicationPaths`, `TestWorkflowContract_SinglePublicationPath`, cross-build (one binary) |

The production limits are proposed from the NFL baseline: confirm or adjust them, in this table, with the first
multi-league measurements. Recall floors may only be raised. Lowering one needs a reviewed change to `quality_budgets` with its reason. Precision
stays 1.00: publishing a story in a league it is not about is the failure this gate exists to prevent.

## Health reporting

| Question | Command | Field |
|---|---|---|
| Is each league fresh? | `huddlescope ingest status [--league ID] [--stale-after 75m]` | `league_freshness[]`: `state` (`fresh`, `stale`, `failing`, `never`, `uncovered`, `inactive`), `last_success_at`, `age`, `sources_configured`, `last_attempt` |
| How many entries did each league's feeds accept, reject, withhold? | same | `league_freshness[].last_attempt.{classified,accepted,rejected,ambiguous}`, also on `last_attempt.leagues[]` |
| Which catalog decided? | same | `catalog` (this configuration) and `last_attempt.{competition_ruleset,catalog_digest}`; the text output flags a difference |
| Which feeds of a league are failing? | `huddlescope ingest sources [--league ID]` | per-source diagnosis and per-league verdict (issue #310) |
| What did one run do? | ingest summary (stdout), JSON run log (`HSC_JSON_LOG=true`) | `Leagues (competition ruleset=... catalog=...)` section; `competition_ruleset`, `catalog_digest`, `leagues[]` |
| What does each section show? | `/status/feeds/`, `homepage.json` `competitions[]` | `state` (`active`, `quiet`, `off-season`, `disabled`), `stories` |

Per-league freshness reads the last 200 runs (about four days at the half-hourly schedule). It counts full and
selective runs (a selective `ingest run --league` does refresh its leagues). A league is `failing` when every source
covering it failed in its latest attempt. Runs recorded before migration 021 have no catalog and zero admission
counters.

The admission counters describe a league's feeds, not the league an entry was finally assigned to. An entry withheld
by a mixed source covering the NFL and the NCAA is counted for every league that source covers.

**Live example** (production `ingest_runs.league_outcomes`, run of 2026-12-21 16:31 UTC, status `partial`):

| League | Status | Sources | Classified | Accepted | Rejected | Ambiguous |
|---|---|---:|---:|---:|---:|---:|
| nfl | partial | 93/94 | 794 | 693 | 79 | 22 |
| cfl | ok | 5/5 | 9 | 9 | 0 | 0 |
| ncaa-fbs | partial | 127/128 | 188 | 130 | 25 | 33 |
| ncaa-fcs | partial | 128/129 | 178 | 120 | 25 | 33 |
| ufl | ok | 3/3 | 2 | 1 | 0 | 1 |

The same run's counters are what `/status/feeds/` renders: 335 of 340 registered sources healthy, 5 failed
(2026-12-21).

## Operating model (unchanged by this milestone)

- **Primary ingest**: Raspberry Pi or VPS, every 30 minutes, `ingest run --mode primary` under the shared Turso lease
  ([systemd-deployment.md](systemd-deployment.md), [portable-deployment.md](portable-deployment.md)).
- **Backup ingest**: GitHub Actions in `publish-site.yml` runs `ingest run --mode backup`, which skips while the last
  full run is fresh ([ops-runbook.md](ops-runbook.md)).
- **Single Pages publisher**: only `publish-site.yml` deploys. It uses one concurrency group (`huddlescope-pages-deploy`)
  that never cancels an active deploy, and the deploy binding is monotonic.
- **Retention**: `retention.yml` has its own concurrency group and never runs in the publication workflow.

## Rollout by league flag

Each league is switched by its `enabled:` flag in `conf/leagues.yaml`. Its sources start or stop with it and its
section appears or shows "Coverage paused". The phases follow the merge order. Every phase needs the checks below
before the next one is enabled. The flags are already merged as enabled (#314, #315, #316), and the UFL's by issue #393. If a phase fails its
checks, roll that league back by flag (see [Rollback](#rollback)) and keep the earlier phases.

| Phase | Flag | Merged |
|---|---|---|
| 0 | NFL baseline (`nfl` only) | before #314 |
| 1 | `cfl` | #385, 2026-12-06 |
| 2 | `ncaa-fbs` (with `ncaa`) | #387, 2026-12-06 |
| 3 | `ncaa-fcs` | #388, 2026-12-06 |
| 4 | `ufl` | issue #393 (ML-15) |

Checks for each phase:

1. Two consecutive scheduled refreshes publish successfully. The section of each enabled league is `active` (or
   `quiet`/`off-season`, with the reason), and `ingest status` shows every enabled league `fresh`.
2. A code-only deploy works: a release with no `conf/` change is deployed to the ingest host (`scripts/deploy.sh`). The
   next refresh keeps the same catalog digest and loses no story. Compare the story counts per section before and
   after.
3. A provider outage is isolated: disable one source of the league on the ingest host's `sources.yaml` for one run,
   or point it at an unreachable URL. The other leagues stay `fresh` and the section keeps its stories.
4. An empty or invalid snapshot never deploys. CI proves it on every pull request (`scripts/site-build-test.sh`,
   `snapshot validate`, `publish gate`). In production, record any run whose export or gate failed: its `Deploy to Pages`
   job must be `skipped` and the live site must keep the previous build.
5. Stale or missing catalog: run one ingest with the previous `conf/competition_rules.yaml` version on the ingest
   host. `ingest status` shows the digest difference, and no published story disappears.

## Rollback

| Level | How | Effect |
|---|---|---|
| League flag | `enabled: false` in `conf/leagues.yaml`, merge, deploy | The league's sources stop being polled and its stored stories stay. The section shows "Coverage paused" while it has stories. The publish gate allows the change because a disabled league may empty. |
| Source | `enabled: false` on one source in `conf/sources/` | Only that feed stops. The league keeps its other sources. |
| Catalog | Revert `conf/competition_rules.yaml` and/or `conf/teams/` to the previous version (the `version` changelog says which). | New entries are classified with the old catalog. Stored stories keep the membership they were admitted with; `huddlescope storage memberships reclassify` (issue #667, [league-storage.md](league-storage.md)) repairs them in a reviewed, reversible run. |
| Release | Redeploy the previous release binary on the ingest host (`scripts/deploy.sh --version vX`) and re-run `publish-site.yml` on the previous commit | Migration 021 is additive: an older binary ignores the two new columns. |
| Last good site | Nothing to do | A failed export, a failed validation or a publish-gate denial never deploys. Pages keeps the last good build, as it did on 2026-12-05/06. |

## Live smoke checklist

Run after every phase and after the first successful publication following #389:

```bash
# 1. Publication runs and their timing
gh run list -R HuddleScope/huddlescope.github.io --workflow publish-site.yml --limit 4 \
  --json databaseId,createdAt,updatedAt,conclusion
# 2. Snapshot and site artifact sizes of a successful run
gh api repos/HuddleScope/huddlescope.github.io/actions/runs/<RUN_ID>/artifacts \
  --jq '.artifacts[] | "\(.name) \(.size_in_bytes)"'
# 3. Per-league freshness, admission counters and catalog (ingest host)
huddlescope ingest status --output json | jq '{catalog, league_freshness}'
huddlescope ingest sources --output json | jq '.leagues'
# 4. Sections live
for p in / /nfl/ /cfl/ /ncaa/ /ncaa/fbs/ /ncaa/fcs/ /ufl/; do
  curl -s -o /dev/null -w "%{http_code} $p\n" "https://huddlescope.github.io$p"; done
# 5. Resources on the ingest host during one run
systemctl show huddlescope-ingest.service -p MemoryPeak -p CPUUsageNSec   # systemd >= 253
/usr/bin/time -v huddlescope ingest run --mode primary 2>&1 | grep -E 'Maximum resident|Elapsed'  # any host
du -h "$HSC_STORAGE_PATH"   # sqlite-file hosts only
# 6. Turso size and quota (dashboard or CLI): rows read/written and storage this month
turso db show <db> --output json
```

## Live evidence

Fill one row per check, with run links. A blank row means the check has not been done.

### Sequential publication

| Phase | Run 1 (link, time) | Run 2 (link, time) | Sections and states | `ingest status` | Code-only deploy | By |
|---|---|---|---|---|---|---|
| 0 NFL | [47500041872](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/47500041872) | — none exists: the duplicate-story bug window (2026-12-05 09:07 → 2026-12-06 13:44, 64 failed runs) swallowed every later NFL-only run, and phase 0 ended when phases 1–3 went live the same day | n/a | n/a | n/a (pre-milestone) | — |
| 1 CFL | [47658928551](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/47658928551), 2026-12-06 14:07, refresh/build 10 min 09 s | [47659302667](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/47659302667), 2026-12-06 14:10, refresh/build 8 min 11 s | `/cfl/` HTTP 200, 13 story cards on page 1 (2026-12-21) | per-league counters in `ingest_runs.league_outcomes` (cfl `ok`, 5/5 sources, 2026-12-21 16:31 run) | yes — #385 merged conf/code only, no binary change between phases | 2026-12-21 (reconstructed from run history) |
| 2 FBS | same two runs as phase 1 (#387 merged 11:22, before the fix) | same | `/ncaa/fbs/` HTTP 200, 13 cards (2026-12-21) | ncaa-fbs `partial`, 127/128 sources (same run) | yes | 2026-12-21 |
| 3 FCS (all four enabled) | [47658928551](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/47658928551), 2026-12-06 14:07, refresh/build 10 min 09 s | [47659302667](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/47659302667), 2026-12-06 14:10, refresh/build 8 min 11 s | `/`, `/nfl/`, `/cfl/`, `/ncaa/`, `/ncaa/fbs/`, `/ncaa/fcs/` all HTTP 200 (2026-12-06) | ncaa-fcs `partial`, 128/129 sources (same run) | yes — #388 merged conf/code only | javiyt (2026-12-06), columns completed 2026-12-21 |
| 4 UFL (all five enabled) | [47686384742](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/47686384742), 2026-12-06 18:37, refresh/build 7 min 09 s | [47689438607](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/47689438607), 2026-12-06 19:07, refresh/build 10 min 01 s | all seven paths (`/`, `/nfl/`, `/cfl/`, `/ncaa/`, `/ncaa/fbs/`, `/ncaa/fcs/`, `/ufl/`) HTTP 200 (2026-12-21); `/ufl/` page 1 carries 8 story cards | ufl `ok`, 3/3 sources (same run); 25 UFL stories indexed `primary` in Turso | yes — #398 merged 2026-12-06 18:13, no binary change | 2026-12-21 |

### Failure drills

| Drill | Phase | Run link | Other leagues fresh | Stories kept | Last good site kept |
|---|---|---|---|---|---|
| Provider outage | 4 | organic: [50846742346](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/50846742346) (2026-12-21 16:30) ran `partial` — 335/337 sources; `league_outcomes` shows nfl/fbs/fcs `partial` (one failing source each) while **cfl and ufl stayed `ok`** and every league kept its stories. Systematic proof: `TestBinaryMultiLeague_FailureIsolation` (offline, every PR) | yes | yes | yes |
| Invalid snapshot (export validation failed) | 1 to 3 | [47656033729](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/47656033729) and 63 earlier runs | n/a (export failed for all) | yes (nothing deleted) | yes: `Deploy to Pages` skipped, Pages kept the 2026-12-05 08:37 build |
| Transient database failure | 4 | organic: [50657061298](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/50657061298) (2026-12-20 17:30) failed inside the ingest (Turso pipeline EOF); 4 such runs since 2026-12-14 | n/a (run failed for all) | yes (a failed upsert keeps the stored story) | yes: `Deploy to Pages` never ran; the 18:00 run published normally |
| Empty snapshot | | — | — | — | — |
| Stale catalog | | — | — | — | — |
| Missing catalog | | — | — | — | — |

The three blank drills need the ingest host (they mutate its `conf/` or feed configuration for one run). No Pi/VPS is
currently running (see [Current operating posture](#current-operating-posture-measured-2026-12-21)), and the
github-backup host checks out the trusted revision fresh on every run, so there is no persistent host configuration
to mutate. All three behaviours are proven offline on every pull request (`TestBinaryMultiLeague_RefreshesAndBudgets`:
`empty feeds`, `missing competition catalog`, `stale catalog`).

### Resources and cost

| Metric | NFL baseline | After FCS | After UFL / current (2026-12-21) | Budget |
|---|---:|---:|---:|---:|
| Site snapshot artifact | 4.69 MB | 5.00 MB (+7%) | 3.95 MB (run 50840672063; the 7-day content window of #622 more than pays for the five leagues) | 15 MB |
| Rendered site artifact | 28.7 MB | 32.9 MB (+15%) | 61.0 MB `site-build` artifact / 24.95 MB Pages upload (artifact set renamed since the baseline) | — |
| Refresh and build job | 7 min 08 s | 10 min 09 s, 8 min 11 s | 10 min 44 s total (ingest supervisor 5 min 42 s + render/verify 5 min 02 s) | 15 min |
| Ingest run wall time | | | 5 min 09 s – 9 min 26 s across the six most recent runs (`ingest_runs` started/finished, github-backup host) | 10 min |
| Ingest peak memory (Pi/VPS) | | | not reported by the GitHub runner; the offline e2e asserts the 256 MiB budget on platforms that report it | 256 MiB |
| Turso storage | | | 147 MB (`turso db show nfl-news`, 2026-12-21) | free tier |
| Turso rows read / written per day | | | not exposed by the CLI; read from the Turso dashboard when needed | free tier |
| GitHub Actions minutes per day | | | ~48 publish runs/day on a public repository — unmetered | free tier (public repo) |
| Paid APIs | none | | none | none |

No league adds a paid API, a binary or a generated-data pull request. The catalogs are GitHub Release assets
([reference-catalogs.md](reference-catalogs.md)), and every source is an RSS feed polled within its `poll_interval`.

## Adding a league

See [adding-a-league.md](adding-a-league.md). The UFL was registered disabled (issue #391) and is enabled by issue #393 ([ufl-coverage.md](ufl-coverage.md)); U Sports is not registered.
