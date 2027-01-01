# HuddleScope documentation

Start here. Every document in `docs/` (and the READMEs that live next to the
code) is listed once, grouped by what you are trying to do.

- New to the project? Read the [root README](../README.md), then
  [Architecture](#architecture-and-the-pipeline).
- Operating production? Go to the [operations runbook](ops-runbook.md).
- Adding a feed or a league? See [Sources and leagues](#sources-and-leagues).

Documents marked **historical** describe a past state on purpose (incident
reports, release records, measurements). Do not follow their procedures:
each one links to the document that replaced it.

## Contents

- [Architecture and the pipeline](#architecture-and-the-pipeline)
- [Snapshots and publication](#snapshots-and-publication)
- [Content: admission, evidence, ranking](#content-admission-evidence-ranking)
- [Sources and leagues](#sources-and-leagues)
- [The website](#the-website)
- [Operations and deployment](#operations-and-deployment)
- [CI, testing and quality](#ci-testing-and-quality)
- [Historical records](#historical-records)
- [READMEs next to the code](#readmes-next-to-the-code)

## Architecture and the pipeline

The engine ingests RSS into Turso, then commits each generation and
publishes it as an immutable JSON snapshot that Hugo renders.

| Document | What it covers |
|----------|----------------|
| [adr/0001-json-snapshot-contract.md](adr/0001-json-snapshot-contract.md) | ADR: the presentation-independent JSON snapshot contract (SNAP series) |
| [working-set.md](working-set.md) | One bounded, fail-closed working-set load per generation (SNAP-02) |
| [league-freshness.md](league-freshness.md) | Per-league "newest story" freshness validation: the repeatable check, the weekly report job, and the 2026-12-25 – 2027-01-01 stale-content statement (HS-047) |
| [in-memory-ingest.md](in-memory-ingest.md) | Ingestion, dedupe and identity decided in memory (SNAP-03) |
| [ingest-fetch-concurrency.md](ingest-fetch-concurrency.md) | Fetching the enabled feeds concurrently with a bounded, configurable pool (issue #581): what is parallel, what is not, and the measurement |
| [transactional-generation-commit.md](transactional-generation-commit.md) | One atomic, fenced commit per ingest generation (SNAP-04) |
| [story-upserts.md](story-upserts.md) | How stories are upserted; unchanged rows are not rewritten (DB-PERF-05) |
| [league-storage.md](league-storage.md) | League-aware storage and the `storage memberships` migration (ML-02) |
| [clustering.md](clustering.md) | How articles are grouped into stories, and how clustering is measured |
| [publication-timestamps.md](publication-timestamps.md) | Shared timestamp policy: no future-dated article is stored or published |

## Snapshots and publication

| Document | What it covers |
|----------|----------------|
| [versioned-json-snapshots.md](versioned-json-snapshots.md) | The v1 `.tar.gz` artifact: build, validate, inspect, restore (SNAP-05) |
| [snapshot-registry.md](snapshot-registry.md) | Distribution through GHCR: tags, digests, resolve, retention (SNAP-06) |
| [../schema/snapshot/v1/README.md](../schema/snapshot/v1/README.md) | The JSON Schema files of contract v1 |
| [../web/README-data.md](../web/README-data.md) | The site data files Hugo renders and their guarantees |
| [rss-publication.md](rss-publication.md) | The site's own RSS 2.0 feeds (RSS-OUT series) |
| [publish-duration.md](publish-duration.md) | The 12-min vs 20-min `Publish site` duration pattern: measured correlation with backup-ingest activation, and the no-action verdict (HS-052) |

How a snapshot reaches GitHub Pages (supervisor → publish → deploy) is in the
runbook: [Publication architecture at a glance](ops-runbook.md#publication-architecture-at-a-glance).

## Content: admission, evidence, ranking

| Document | What it covers |
|----------|----------------|
| [editorial-policy.md](editorial-policy.md) | Editorial boundaries and copyright approach |
| [nfl-relevance.md](nfl-relevance.md) | The deterministic NFL relevance gate every entry passes |
| [nfl-admission-policy.md](nfl-admission-policy.md) | The required per-source `admission:` policy (`strict`, `nfl_dedicated`, `team_dedicated`) |
| [competition-classifier.md](competition-classifier.md) | Which competitions an entry is about, with stable league IDs |
| [admission-diagnostics.md](admission-diagnostics.md) | Why an article was admitted or withheld (`relevance explain`) |
| [reclassify.md](reclassify.md) | Re-running the gate over stored stories (`relevance reclassify`) |
| [team-attribution.md](team-attribution.md) | When a story is listed on a team page |
| [team-identity.md](team-identity.md) | Team identity and shared names across competitions |
| [entity-registry.md](entity-registry.md) | Players and coaches: the controlled entity registry |
| [evidence.md](evidence.md) | Evidence states (rumor, reported, corroborated, confirmed) |
| [evidence-recompute.md](evidence-recompute.md) | Recomputing evidence and teams of stories already published |
| [evidence-golden.md](evidence-golden.md) | Golden regressions from the Tyler Shough incident |
| [scoring.md](scoring.md) | Explainable homepage scoring and ranking |
| [image-policy.md](image-policy.md) | Article images, per-source image policies, prepared thumbnails |
| [publisher-logos.md](publisher-logos.md) | Publisher logos read from feeds, and their policy |

## Sources and leagues

| Document | What it covers |
|----------|----------------|
| [source-onboarding.md](source-onboarding.md) | **How to add a feed** for any league |
| [../conf/sources/README.md](../conf/sources/README.md) | Layout of the source registry, one file per league |
| [source-directory.md](source-directory.md) | `sources.json`, the public inventory of configured feeds |
| [feed-access-audit.md](feed-access-audit.md) | Why each disabled feed is disabled, with dated evidence |
| [feed-recovery.md](feed-recovery.md) | Ledger of feeds brought back after the audit |
| [nfl-relevance-rollout.md](nfl-relevance-rollout.md) | Enabling mixed-sport feeds behind the NFL gate |
| [leagues.md](leagues.md) | The multi-league domain model (`conf/leagues.yaml`) |
| [adding-a-league.md](adding-a-league.md) | **How to add a league** (configuration only) |
| [reference-catalogs.md](reference-catalogs.md) | Per-league reference catalogs published as release assets |
| [cfl-coverage.md](cfl-coverage.md) | CFL onboarding: teams, sources, gaps, rollout |
| [ncaa-fbs-coverage.md](ncaa-fbs-coverage.md) | NCAA FBS onboarding |
| [ncaa-fcs-coverage.md](ncaa-fcs-coverage.md) | NCAA FCS onboarding |
| [ufl-coverage.md](ufl-coverage.md) | UFL onboarding |
| [games-strip.md](games-strip.md) | The league scoreboard strip: ESPN's unofficial API at build time, the 24 h matchday grace, the FBS/FCS split (issue #640 / HS-045) |
| [multi-league-release.md](multi-league-release.md) | Multi-league release gate: budgets, per-league rollout and rollback |

## The website

| Document | What it covers |
|----------|----------------|
| [../web/README-site.md](../web/README-site.md) | Hugo site: layout, design tokens, components, pages |
| [site-sections.md](site-sections.md) | One section per competition (`/nfl/`, `/cfl/`, ...) |
| [story-detail.md](story-detail.md) | The canonical story page |
| [static-browsing.md](static-browsing.md) | Story archive, undated stories, directories and the client-side search (issue #33; #637 retired the date archive) |
| [archive-render-regression.md](archive-render-regression.md) | The archive/search Hugo render regression (issue #573): measurement, root cause, fix and how to re-measure (historical — the date archive was retired in #637) |
| [../web/README-heartbeat.md](../web/README-heartbeat.md) | `heartbeat.json`: what it reports and how staleness is checked |
| [visual-testing.md](visual-testing.md) | Visual regression, accessibility and live smoke tests |

## Operations and deployment

| Document | What it covers |
|----------|----------------|
| [ops-runbook.md](ops-runbook.md) | **The operations runbook**: architecture, provisioning, refresh, recovery, retention, secrets |
| [db-perf-01-turso-row-audit.md](db-perf-01-turso-row-audit.md) | Turso row-consumption audit (DB-PERF-01): pre/post-index baseline, query attribution, quota and remediation |
| [db-perf-06-incremental-snapshot-gate.md](db-perf-06-incremental-snapshot-gate.md) | Incremental snapshot generation gate (DB-PERF-06): measured go/no-go decision — no-go, the simple pipeline meets the budget after DB-PERF-02/03/04/05 and the DB-PERF-07 safety net |
| [db-perf-07a-turso-usage-sources.md](db-perf-07a-turso-usage-sources.md) | Turso usage-source investigation (DB-PERF-07a): usage surfaces, least-privilege credentials, the read-consumption telemetry model, and the parent-#431 follow-up (application-proxy wiring and statement-latency instrumentation) |
| [db-perf-07b-read-consumption-budgets.md](db-perf-07b-read-consumption-budgets.md) | Read-consumption budgets (DB-PERF-07b): configurable quota/targets/reserve/cadence, remaining-time budget math, and operator verification |
| [db-perf-07c-budget-exposure-alerts.md](db-perf-07c-budget-exposure-alerts.md) | Budget exposure and alerts (DB-PERF-07c): the `usage` CLI, run-log and heartbeat budget surfaces, and deduplicated threshold/exhaustion alerts |
| [db-perf-07d-budget-degradation.md](db-perf-07d-budget-degradation.md) | Budget degradation (DB-PERF-07d): opt-in deferral and skipping under a constrained budget, `skipped_budget` status, last-known-good preservation and schedule coordination |
| [db-perf-07e-telemetry-resilience.md](db-perf-07e-telemetry-resilience.md) | Budget telemetry resilience (DB-PERF-07e): unavailable/stale handling with bounded retries and operator fallbacks, the burn-rate guard, quota-stress simulations and the post-hotfix usage report |
| [db-perf-08-query-performance-regression.md](db-perf-08-query-performance-regression.md) | Query performance regression harness (DB-PERF-08): deterministic 14K fixture, access-pattern regression tests, ingest/bounded-list benchmarks, schema-variant plan parity and the missing-index detector |
| [portable-deployment.md](portable-deployment.md) | Running the binary outside the repo (VPS, Raspberry Pi) |
| [systemd-deployment.md](systemd-deployment.md) | Installing the ingest timer with systemd |
| [../scripts/deploy/README.md](../scripts/deploy/README.md) | Deployment helper scripts |
| [../deploy/docker/README.md](../deploy/docker/README.md) | Running the Docker image as a oneshot job |
| [worker-deployment.md](worker-deployment.md) | First-time Cloudflare Worker deployment |
| [../scheduler/README.md](../scheduler/README.md) | The Cloudflare Worker cron dispatcher |
| [release-gate.md](release-gate.md) | Production end-to-end release gate |
| [../archive/retention/README.md](../archive/retention/README.md) | Retention archive layout |

## CI, testing and quality

| Document | What it covers |
|----------|----------------|
| [ci-performance.md](ci-performance.md) | CI baseline, budgets, bottlenecks and how to re-measure |
| [performance-budgets.md](performance-budgets.md) | Static build size, page weight, RSS and CI budgets vs the GitHub Pages free tier (issue #34) |
| [coverage-methodology.md](coverage-methodology.md) | How coverage is measured and gated |
| [../.local-checks.md](../.local-checks.md) | Running the CI checks locally |
| [../web/fixtures/cases/README.md](../web/fixtures/cases/README.md) | Site fixture cases |
| [../web/fixtures/visual/README.md](../web/fixtures/visual/README.md) | Visual-test fixtures |

## Historical records

Kept as evidence. They describe the system as it was at the time.

| Document | What it records |
|----------|-----------------|
| [release-checklist.md](release-checklist.md) | The v0.1 release checklist and its evidence rule (mentions the retired `refresh-news.yml`) |
| [release-notes-v0.1.md](release-notes-v0.1.md) | v0.1 release notes |
| [root-cause-229.md](root-cause-229.md) | Incident #229: stories disappearing after a refresh |
| [snap-09-resource-report.md](snap-09-resource-report.md) | SNAP-09 measured resource consumption against the DB-PERF budgets |

## READMEs next to the code

Test-data READMEs that explain a corpus, not a procedure:

- [../internal/domain/testdata/evidence_golden/README.md](../internal/domain/testdata/evidence_golden/README.md)
- [../internal/domain/testdata/nfl_relevance/golden/README.md](../internal/domain/testdata/nfl_relevance/golden/README.md)
