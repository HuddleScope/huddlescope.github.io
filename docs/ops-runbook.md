# Operations runbook

This runbook is written for a maintainer with no prior knowledge of the
deployment. It covers how publication works, first-time provisioning, routine
operations, failure diagnosis and recovery, data maintenance, free-tier costs
and secret rotation.

Related: [release-checklist.md](release-checklist.md) (v0.1 checklist and
evidence rule), [release-gate.md](release-gate.md) (production release gate),
[worker-deployment.md](worker-deployment.md) (Cloudflare Worker first-time
deployment), [snapshot-registry.md](snapshot-registry.md) (GHCR snapshot
distribution). All documents: [docs/README.md](README.md).

## Contents

**Architecture**
- [Publication architecture at a glance](#publication-architecture-at-a-glance)
- [Publication workflow and Pages configuration](#publication-workflow-and-pages-configuration)
- [Publication safety contract](#publication-safety-contract)
- [Ingest run history and freshness](#ingest-run-history-and-freshness-issue-159--hs-port-03)
- [Distributed mutual exclusion for ingest](#distributed-mutual-exclusion-for-ingest-issue-160--hs-port-04)

**Setup**
- [Initial provisioning](#initial-provisioning-first-time-from-scratch)
- [Local execution steps](#local-execution-steps)
- [Secret rotation](#secret-rotation)

**Routine operations**
- [Manual refresh](#manual-refresh)
- [Command reference](#command-reference)
- [Backup ingest procedure](#backup-ingest-procedure-issue-163--hs-port-07)
- [Heartbeat health check](#heartbeat-health-check-issue-163--ac-9)
- [Deciding staleness](#deciding-staleness)
- [Alerting](#alerting)

**Troubleshooting and recovery**
- [Diagnosing a failed refresh](#diagnosing-a-failed-refresh)
- [Snapshot recovery](#snapshot-recovery-issue-249--pub-03)
- [Turso backup/restore](#turso-backuprestore)
- [Feed disable procedure](#feed-disable-procedure)
- [Feed quality and self-diagnostics](#feed-quality-and-self-diagnostics-issue-27--hs-027)

**Data maintenance**
- [Retention and archiving](#retention-and-archiving-hs-065--issue-120-isolated-by-issue-252--pub-06)
- [Correction rules: story lifecycle and aliases](#correction-rules-story-lifecycle-and-aliases-issue-26)
- [People extraction tuning](#people-extraction-tuning-issue-264)
- [Topic tags and tag cloud tuning](#topic-tags-and-tag-cloud-tuning-issue-265)
- [Team registry](#team-registry)
- [Story indexes](#story-indexes-issue-426--db-perf-02)
- [Story upserts](#story-upserts-issue-429--db-perf-05)

**Costs**
- [Free-tier topology and cost review](#free-tier-topology-and-cost-review)
- [Free-tier monitoring](#free-tier-monitoring)

**[Appendix: history](#appendix-history)** — past migrations and their
evidence. Not needed for day-to-day operation.

## Publication architecture at a glance

This section is the operator's map. The detailed procedures it links to are
further down this runbook and in [worker-deployment.md](worker-deployment.md).

### Responsibilities

| Component | Responsibility | Never does | Operator commands |
|-----------|----------------|------------|-------------------|
| **Cloudflare Worker** `huddlescope-dispatcher` (`scheduler/`) | Cron `7,37 * * * *` UTC: sends one `workflow_dispatch` of `publish-site.yml` on `main` (`publish=true`) | Touch Turso, fetch RSS, build or deploy | `cd scheduler && npx wrangler deploy` · `npx wrangler deployments list` · `npx wrangler tail` · `curl https://huddlescope-dispatcher.<subdomain>.workers.dev/ping` |
| **Raspberry Pi / VPS** (`docs/systemd-deployment.md`) | Primary RSS ingest into Turso every 30 min (`ingest run --mode primary`, distributed lease) | Build or deploy the site; write site data (`HSC_PUBLISH_SITE_DATA` unset/`auto`) | `systemctl status huddlescope-ingest.timer` · `huddlescope ingest status --output json` |
| **CI** (`ci.yml`) | Lint/test/fixture-site verification on every PR and push, as parallel jobs; the required `Build` check is an aggregate that fails unless every mandatory job passed (`scripts/ci-required.sh`, see `docs/ci-performance.md`); a green push-to-`main` run triggers publication (`workflow_run`) | Reach production data or deploy | `gh run list --workflow ci.yml` · `scripts/ci-timing.sh runs` |
| **Publication** (`publish-site.yml`) | The only production path (issue #457 / SNAP-08): the privileged `supervisor` job checks freshness → backup ingest when Turso is stale → export → v1 JSON snapshot artifact → GHCR publish; the read-only `publish` job resolves the newest eligible committed generation → fetch the pinned digest → validate → re-project into a clean workspace → Hugo build → rendered-HTML verification → Pages upload; `deploy` re-checks the durable binding, deploys and records the new binding | Commit to Git, open PRs, run retention | `gh workflow run publish-site.yml --ref main -f publish=…` · `gh run list --workflow publish-site.yml` |
| **Retention** (`retention.yml`) | Weekly dry-run (Mon 03:00 UTC); on `apply=true` archives to the private archive repo, then deletes rows | Touch Pages or `web/data` | See "Retention and archiving" |
| **Heartbeat** (`heartbeat-check.yml`) | Every 60 min: Turso ingest freshness + lag of the live `data/heartbeat.json` anchor against the committed state (issue #580) | Gate merges or deploys | `gh run list --workflow heartbeat-check.yml` |
| **Freshness report** (`freshness-report.yml`) | Weekly (Mon 07:23 UTC) + on demand: per-league newest-story timestamps from the newest snapshot artifact and served-generation identity against production (`scripts/freshness-report.sh`, issue #652; see [league-freshness.md](league-freshness.md)) | Gate merges or deploys; read the database | `gh run list --workflow freshness-report.yml` · `gh workflow run freshness-report.yml` |
| **GitHub Pages** (`github-pages` environment, deploys only from `main`) | Serves the rendered HTML of the last allowed deploy | Hold the source of truth for news | `curl -s https://huddlescope.github.io/data/heartbeat.json` |

### Source of truth

| Store | Holds | Lifetime |
|-------|-------|----------|
| **Git** (`main`) | Code, config (`conf/`), templates, fixtures (`web/fixtures/`), docs. **No generated news data**: `web/data/*.json` and generated story pages are gitignored. | Permanent |
| **Turso** | Articles, stories, ingest run history, ingest lease (read only by the privileged supervisor job; publication never queries it) | Until retention archives it |
| **GHCR snapshot package** | Immutable v1 JSON snapshot artifacts under generation tags + the durable `deploy-binding` record (last deployment: digest, generation, data-as-of, source commit, run) | 14-day artifact retention; binding permanent |
| **Actions artifacts** | `snapshot-<runId>` (committed JSON artifact), `pages-<runId>` (binding manifest), built site | 7 days (retention packages: 90 days) |
| **GitHub Pages** | Rendered HTML of the last deploy | Until the next allowed deploy |
| **Private archive repo** `HuddleScope/huddlescope-retention-archive` | Retention packages (durable copy before deletion) | Permanent |

### Operating modes

| Mode | Trigger | What happens | Details |
|------|---------|--------------|---------|
| Scheduled publication | Worker cron, every 30 min | `publish-site.yml` on `main`, `publish=true`; identical data quiesces (`skip-identical`) | "Publication workflow and Pages configuration" |
| CI-triggered publication | Successful `CI` run for a push to `main` | Same path; a frontend-only merge publishes the new templates with the same data | same |
| Manual publication | `gh workflow run publish-site.yml -R HuddleScope/huddlescope.github.io --ref main -f publish=true` | Same path | "Manual refresh" |
| No-op dispatch | `… -f publish=false` | Only `resolve` runs: nothing is ingested, built or deployed | "Manual refresh" |
| Backup ingest | Automatic when Turso is stale (>75 min); forced with `-f force_ingest=true` | GitHub runner ingests under the same lease as the Pi/VPS | "Backup ingest procedure" |
| Artifact recovery | `… -f snapshot_digest=sha256:<hex>` | Redeploys a pinned v1 snapshot artifact from GHCR (the `publish` job never reads Turso, but see the caveat in "Snapshot recovery") | "Snapshot recovery" |
| Retention | `retention.yml` (weekly dry run; `-f apply=true` to delete) | Archive → verify → persist → delete | "Retention and archiving" |
| Rollback | Revert the commit on `main` (CI publishes it), or recover an artifact; Worker: `npx wrangler deployments rollback` | Older data is never deployed over newer data by accident: the gate denies superseded candidates | "Snapshot recovery", "Publication safety contract" |

### Freshness and deployment status

```bash
# Is ingest fresh? (Turso; needs credentials)
huddlescope ingest status --output json

# What did the last publications decide? (verdict in the "Publish gate against the durable binding" step)
gh run list -R HuddleScope/huddlescope.github.io --workflow publish-site.yml --limit 5

# What is live?
curl -s https://huddlescope.github.io/data/heartbeat.json | jq '{status, ingested_at, published_at}'

# Which commit is live? (compare with the publish run's SHA)
curl -s "https://huddlescope.github.io/?nocache=$(date +%s)" | grep -o '<meta name="huddlescope-build"[^>]*>'
bash scripts/live-smoke.sh --url https://huddlescope.github.io/ --build "$(git rev-parse origin/main)" --attempts 1

# Which snapshot is live? (the durable last-deployed binding in GHCR)
huddlescope snapshot binding get | jq .
```

Each publication run uploads `snapshot-<runId>` (the v1 JSON artifact),
`pages-<runId>` (the binding of the rendered site to its snapshot) and
`site-build` (the rendered site). The export summary, including quarantined
stories, is printed in the supervisor's "Export and build the v1 JSON snapshot
artifact" step. The [Diagnosing a failed refresh](#diagnosing-a-failed-refresh)
table maps symptoms to steps.

### Credentials inventory

| Credential | Store | Consumer | Minimum scope | Status (2026-12-01) |
|------------|-------|----------|---------------|---------------------|
| `TURSO_DATABASE_URL`, `TURSO_AUTH_TOKEN` | GitHub repo secrets | `publish-site.yml` (`supervisor` job only), `heartbeat-check.yml`, `retention.yml` | One database | Provisioned |
| Worker `GITHUB_TOKEN` | Cloudflare Worker secret | `huddlescope-dispatcher` only | Fine-grained PAT, this repo, **Actions: read and write** | Provisioned |
| `CLOUDFLARE_API_TOKEN`, `CLOUDFLARE_ACCOUNT_ID` | GitHub repo secrets | `deploy-cloudflare-worker.yml` only | Account-scoped **Workers Scripts: Edit** | Provisioned 2026-12-01; `validate_only=true` run [46654600711](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/46654600711) passed (auth, Worker secret present, dry-run bundle). |
| `RETENTION_ARCHIVE_PAT` | GitHub repo secret | `retention.yml` persist/cleanup steps only | Contents read/write on the archive repo only | Provisioned 2026-12-01, and the private archive repo exists. The dry run [46654606655](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/46654606655) passed, but it skips the persist step, so the token is first exercised by an `apply=true` run (which fails closed before deleting anything if the push fails). |
| `HSC_GHCR_USER`, `HSC_GHCR_TOKEN` (optional) | GitHub repo secrets | `publish-site.yml` GHCR steps only (`snapshot publish/resolve/fetch/binding`), set at step level | Classic PAT with `write:packages` | Not provisioned: without them the steps authenticate with the job's `GITHUB_TOKEN` (issue #491) |
| Actions `GITHUB_TOKEN` | Injected per run | All workflows | Workflow default is `read`. Jobs escalate individually: `packages: write` for `supervisor` (snapshot publish) and `deploy` (binding record), `packages: read` for `publish`, `pages`/`id-token` for `deploy` only | Automatic |
| ~~`SITE_DATA_PAT`~~ | — | **None** | — | **Retired** (issue #253). Must not be recreated. If the token still exists, revoke it at github.com → Settings → Developer settings → Personal access tokens. |

Keep the stores separate: the Cloudflare deploy token, the Worker's dispatch
PAT and the Turso credentials are never reused for each other (see
[Two separate secret stores](#4-two-separate-secret-stores--do-not-mix)).
Secrets are referenced by name only. GitHub masks them in logs, and
`huddlescope config check` prints them redacted.

## Publication workflow and Pages configuration

First-time deployment of the Worker (Cloudflare account, token, `wrangler
login`, verification) is in [worker-deployment.md](worker-deployment.md).

### Cloudflare Worker cron

- Worker name: `huddlescope-dispatcher`
- Cron schedule: `7,37 * * * *` UTC (every 30 minutes, 48 dispatches/day)
- Endpoint: POST to the GitHub Actions dispatch API for `publish-site.yml`
- Timeout: 10 seconds per dispatch (`REQUEST_TIMEOUT_MS` in `scheduler/src/index.js`)
- Retry: exponential backoff with `Retry-After` support, bounded attempts

### GitHub Actions workflow (`publish-site.yml`)

`.github/workflows/publish-site.yml` is the **only** workflow with GitHub
Pages deployment steps and permissions; a contract test enforces it.

**Triggers.** All of them reach the same publication path:

- `workflow_dispatch` on `main`: the Cloudflare Worker (every 30 minutes) and
  operators;
- `workflow_run`: a **successful `CI` run for a push to `main`**, so frontend
  merges publish without waiting for the cron.

Pull requests cannot deploy. There is no `pull_request` trigger,
`workflow_run` is accepted only for a successful push-to-`main` CI run of
this repository, and a dispatch from any other ref is ignored.

**A green CI is not a publication (issue #143 / BRAND-00).** A successful
`CI` run on `main` only *schedules* publication: the `Publish site` run it
triggers re-renders from the trusted main revision, deploys to Pages,
records the durable binding and only then runs the live smoke check
(`Verify live site serves this release`). Until that step succeeds the
site still serves the previous release. Read the three states in order:

1. **Compiled:** `gh run list --workflow ci.yml --branch main --limit 3`.
2. **Published:** `gh run list --workflow publish-site.yml --limit 3`. A
   failed deploy or smoke step fails the whole run: a deploy that never
   went live is never reported as a successful release.
3. **Live:** the served build marker equals the run's commit (the
   `curl` one-liner above), or re-run the check:
   `bash scripts/live-smoke.sh --url https://huddlescope.github.io/ --build "$(git rev-parse origin/main)" --attempts 1`.

Force a publication at any time with `gh workflow run publish-site.yml --ref
main -f publish=true` — the same path the cron uses. A frontend-only merge
never waits for an ingest: the publish job re-renders from the newest
eligible committed snapshot generation and refuses to publish when none
exists, so the site can never fall back to a skeleton homepage.

**Inputs** (`workflow_dispatch` only; cron and CI-triggered runs always
publish):

| Input | Default | Effect |
|-------|---------|--------|
| `publish` | `true` | `false` skips every job after `resolve`: nothing is ingested, built or deployed |
| `force_ingest` | `false` | Run the backup ingest even if Turso is fresh (maintenance; still respects the distributed lease) |
| `snapshot_digest` | empty | Manual recovery: publish this pinned v1 snapshot digest instead of resolving one (see [Snapshot recovery](#snapshot-recovery-issue-249--pub-03)) |

**Jobs.**

1. `resolve`: trusted-event guard. Pins the run to the `main` HEAD SHA at the
   moment the run starts (after any queueing) and computes the publish
   intent. Every later job checks out exactly that SHA.
2. `supervisor` (privileged; the only job with Turso credentials):
   - decide `should-run` (Turso freshness, 75-minute window against the
     30-minute cadence);
   - backup ingest when stale or forced, under the distributed lease;
   - `export run --json-artifact` (commit and v1 artifact in one pass);
   - `snapshot validate`, then `snapshot publish` to GHCR;
   - upload the `snapshot-<runId>` artifact.
3. `publish` (read-only consumer; no Turso credentials, needs `supervisor` to
   succeed):
   - `snapshot resolve` (newest compatible, non-expired committed generation;
     pinned digest and archive SHA-256);
   - `snapshot fetch --expected-sha256`, then `snapshot inspect`;
   - publish gate against the durable `deploy-binding` (see
     [Publication safety contract](#publication-safety-contract));
   - `snapshot validate` and `make site-build` (re-projection into a clean
     workspace, pinned Hugo);
   - demo-marker gate and `publish verify-html` against a fresh projection;
   - upload artifacts and the Pages artifact (when the gate allows).
4. `deploy`:
   - re-check the binding immediately before deploying (same rules as the
     gate; a candidate superseded since the build is skipped);
   - deploy to Pages;
   - record the new binding (`snapshot binding put`: digest, generation,
     data-as-of, source commit, run id; monotonic and write-verified). A
     failed put does not undo the deploy: the next run re-deploys and records;
   - live smoke test (`scripts/live-smoke.sh`): the live homepage must carry
     `huddlescope-build` = the deployed SHA, the approved header and hero, and
     matching fingerprinted assets. It retries with exponential backoff, then
     fails the run ([visual-testing.md](visual-testing.md)).

**Permissions.** Least privilege. The workflow default is `contents: read`.
`supervisor` adds `packages: write`, `publish` `packages: read`, and `deploy`
`pages: write`, `id-token: write` and `packages: write`. No job mutates Git.
Production secrets are referenced only by `supervisor`, which runs only after
the trusted-event guard.

`site.yml` is fixture-only verification (manual dispatch, no secrets, no
Pages). CI runs the same fixture checks on every PR.

**Run duration.** Successful runs alternate between ~12–13 min and ~20–22 min
depending on whether the backup ingest did real work; every run's job summary
now records `Backup ingest: ran/skipped` so the split is visible per run. The
full two-week measurement and the no-action verdict are in
[publish-duration.md](publish-duration.md).

### Pages configuration

- Environment: `github-pages` (used by the `deploy` job)
- Source: **GitHub Actions** (not a branch)
- Branch: `main`
- Deploy preview: disabled

## Publication safety contract

The last-known-good Pages deployment is protected by several independent
checks. Every failure is fail closed: the live site keeps its current
content. Since SNAP-08 (issue #457) the reference for "what is live" is the
durable **deploy binding**, a metadata record in the GHCR snapshot package,
not a manifest in Turso.

### Layers of protection

1. **Artifact validation** (`snapshot validate`, in both `supervisor` and
   `publish`): checksums, schema, path safety, demo markers and secret
   lookalikes. See [versioned-json-snapshots.md](versioned-json-snapshots.md).
2. **Pinned fetch** (`snapshot fetch --expected-sha256`): the `publish` job
   renders exactly the bytes `snapshot resolve` selected, never a mutable tag.
3. **Publish gate** against the binding, comparing the candidate's data-as-of,
   generation and source commit:

   | Candidate vs binding | Verdict |
   |----------------------|---------|
   | No binding yet (never deployed) | `allow` |
   | Older data-as-of | `deny` (superseded) |
   | Same data, same generation and same source commit | `skip-identical` |
   | Same data from a newer site revision (frontend-only merge) | `allow` |
   | Newer data | `allow` |
   | Unreadable or unknown binding | job fails (fail closed) |

4. **Rendered-HTML verification** (`publish verify-html`): the rendered
   homepage must show at least `min(candidate stories, homepage capacity)`
   story cards, a freshness label matching the snapshot, every league section,
   working story links and no demo markers. This catches a skeleton render
   from a valid snapshot (the [#229](root-cause-229.md) failure mode).
5. **Demo-marker gate**: the workflow greps `web/public/` for sample-data
   signatures (`example.com`, `seed-run-`, demo story IDs) before any upload.
6. **Pre-deploy re-check**: the `deploy` job re-reads the binding just before
   deploying, so a candidate superseded while it was building is skipped.
7. **Monotonic binding** (`snapshot binding put`): never lowers the recorded
   generation. Only the manual-recovery path uses `--force`.
8. **Live smoke test** after the deploy.

> **Gap since SNAP-08.** The pre-SNAP-08 gate (`publish gate` against the
> Turso manifest) also denied a candidate with **zero stories** over a
> deployed site with stories (zero-over-N), and a candidate that **emptied a
> league section** deployed with at least 3 stories. The binding gate above
> compares only freshness and identity, and `verify-html` runs without a
> deployed manifest, so neither check runs in production today. Treat
> [site-sections.md](site-sections.md) and [cfl-coverage.md](cfl-coverage.md)
> statements about that guard accordingly until it is restored.

### Failure modes

| Failure | Protection | Outcome |
|---------|------------|---------|
| Turso unreachable or ingest/export error | `supervisor` fails; `publish` and `deploy` are skipped | Last-good site stays live |
| Corrupt or tampered artifact | `snapshot validate` / pinned SHA-256 | Job fails, last-good preserved |
| Older candidate (late or queued run) | Gate `deny` and pre-deploy re-check | No deploy |
| Identical data and revision | Gate `skip-identical` | No redundant Pages write |
| Skeleton render (valid JSON, no cards) | `verify-html` | Job fails, last-good preserved |
| Demo-marker leak | Artifact validation, workflow grep, `verify-html` | Job fails, last-good preserved |
| Corrupt binding record | Gate fails closed | Job fails, last-good preserved |
| Binding put fails after deploy | Next run re-deploys and records | Site is live; binding catches up |
| Transient DB lock (`database is locked`, libSQL idle-stream rollback) | `internal/sqlbusy` bounded retry with backoff (issue #651) | Retry usually succeeds; a persistent lock still fails the run |

### Transient database locks (issue #651)

Ingest and export write through the same database as other hosts (the
30-minute publish runs, the hourly heartbeat check). Two contention errors
were observed in production and are now retried automatically by
`internal/sqlbusy` (six tries, 250 ms exponential backoff capped at 4 s):

- `SQLite error: database is locked` — SQLITE_BUSY from a contended writer,
  relayed by the Turso gateway (2026-12-30 backup ingest, story insert).
- `interactive transaction was rolled back because the stream was idle for
  too long; retry the transaction` — libSQL's explicitly retryable rollback
  of a long-idle read transaction (2026-12-27 export, working-set load).

Local SQLite handles additionally open with `busy_timeout(10000)` and WAL
(`journal_mode`), so readers never block the ingest writer and contended
writers wait instead of failing immediately; `BackupToFile` checkpoints the
WAL sidecar before copying the main file. The retry wraps only idempotent
operations: story upserts, source-health saves and working-set read
transactions. A failed backup ingest still fails the whole run — the
freshness pipeline is fail-closed by design, and a lock that survives six
retries over ~8 seconds indicates a real problem, not contention.

### Concurrency

The `huddlescope-pages-deploy` concurrency group (used only by
`publish-site.yml`) has `cancel-in-progress: false`: a new run waits for the
in-flight deploy to finish and never cancels it, and GitHub keeps only the
newest pending run. Each run builds the `main` HEAD resolved when it starts,
and both the gate and the pre-deploy re-check compare the candidate with the
binding, so a superseded candidate is skipped instead of overwriting newer
content.

### Manual verification

```bash
# What is live
./dist/huddlescope snapshot binding get | jq .

# Re-project a snapshot and verify a locally rendered site against it
./dist/huddlescope snapshot project snapshot.tar.gz --data-dir /tmp/verify-data
./dist/huddlescope publish verify-html --public web/public --candidate /tmp/verify-data/homepage.json
```

## Ingest run history and freshness (issue #159 / HS-PORT-03)

The `ingest_runs` table (migration 008) records one row per ingest run —
run-level history shared by all hosts (Raspberry, VPS, GitHub Actions) via
Turso. It complements, and does not duplicate, the per-feed `feeds.json`
health data and the publication heartbeat.

### Retention limit

Rows are small (~1 KB) and bounded (~50/day across all hosts). There is no
automatic prune; recommend pruning rows older than 90 days
(`domain.DefaultRetentionDays`) manually or via a cron:

```sql
DELETE FROM ingest_runs
WHERE COALESCE(finished_at, started_at) <
      strftime('%Y-%m-%dT%H:%M:%SZ','now','-90 days');
```

### Ingest health vs publication health

- **Ingest health** (`ingest status` / `ingest should-run`): DB-sourced, from
  `ingest_runs`. Answers "did any host successfully ingest recently?"
- **Publication health** (`heartbeat check --file`): file-sourced, from
  `web/data/heartbeat.json`. Answers "was the last homepage committed?"

These are different concepts and are intentionally not merged.

### Per-league freshness (issue #317 / ML-12)

Run-level freshness says nothing about one league: a run can succeed while
every CFL source fails. `ingest status` therefore also lists
`league_freshness` from the last 200 runs (full and selective). For each league
it shows a `state` (`fresh`, `stale` after `--stale-after`, default 75m,
`failing`, `never`, `uncovered`, `inactive`), the last refresh and the latest
outcome with its admission counters (`classified`, `accepted`, `rejected`,
`ambiguous`). It also reports the competition `catalog` of the configuration and
the one each run recorded (migration 021), so a coverage change can be traced
to a ruleset or catalog change.

```bash
huddlescope ingest status --output json | jq '{catalog, league_freshness}'
huddlescope ingest status --league cfl --stale-after 3h
```

Release gate, budgets and rollback by league flag:
[multi-league-release.md](multi-league-release.md).

### `should-run` caller contract (fail closed)

`huddlescope ingest should-run` exits 0 on a correct query **regardless** of
the `should_run` true/false decision. It exits non-zero (with no verdict on
stdout) when the database is unreachable, the schema is invalid, or the
backend is not a shared source of truth (e.g., `memory`). **Callers must treat
a non-zero exit as "cannot decide" and must NOT default to running** — a blind
backup run on DB failure is exactly the failure mode this issue removes.

## Distributed mutual exclusion for ingest (issue #160 / HS-PORT-04)

Multiple hosts (Raspberry/VPS primary + GitHub Actions backup) can run the
ingest pipeline. A shared-database lease guarantees **exactly one host does RSS
work at a time**; the other omits visibly and does **not** count as a false
error.

### The lease

- **Table:** `ingest_lease` (migration 009). Single fixed key `rss-ingest`.
- **Columns:** `holder_id`, `fencing_token` (monotonic), `lease_until`,
  `updated_at`. All timestamps are **server-side** (SQL `now`); a skewed client
  clock can never grant or expire a lease.
- **TTL:** 20 minutes. **Renewal:** every 5 minutes (must stay < TTL so a
  single network blip does not cause a spurious hand-off).
- **Fencing:** each successful (re)acquire increments `fencing_token`. Renew and
  Release are both guarded on `(holder_id, fencing_token)`, so a lagged holder
  whose token was advanced by a newer acquirer can neither renew nor release —
  it stops making changes (its in-flight upserts are bounded by the existing
  GUID/canonical-URL dedup and are harmless no-op duplicates).

### `ingest run` modes and flags (now live, previously hidden no-ops)

| Flag | Meaning |
|------|---------|
| `--mode primary` | Acquire the lease and run. If held, register `skipped_locked`, print a visible skip, exit 0. |
| `--mode backup` | Pre-check freshness (skip + exit 0 if fresh, no lease touch); then acquire; then **re-check freshness inside the held lease** just before fetching (TOCTOU). If fresh in lock, release, register `skipped_fresh`, exit 0 — no RSS work. |
| `--stale-after 75m` | Freshness threshold for the backup checks. |
| `--force` | Skips the staleness **pre-check only**. It **NEVER** skips the lease. Documented manual operation. |

Exit codes: success and all skips → `0`; lease DB failure, lost lease during
the pipeline, or pipeline failure → non-zero (fail closed; never alters
`last_successful_ingest_at`).

### New run statuses (migration 009 widens the `ingest_runs` CHECK)

- `skipped_locked` — could not acquire the lease (another host holds it).
- `skipped_fresh` — held the lease but the in-lock re-check said fresh.

Both are **non-success**: `IsSuccess()` stays `ok||partial`, so they are
invisible to `LastSuccess` / `DecideShouldRun` and never update
`last_successful_ingest_at` (the issue requirement).

### Failure recovery (no manual row deletion)

If the primary dies, its lease simply **expires** after the 20-minute TTL.
Another host's next `Acquire` is a single conditional upsert that takes over the
expired row (fencing token +1) — **recovery is automatic; never delete the
`ingest_lease` row by hand.** An expired row is just re-acquired.

### Deploy order (load-bearing)

Migration 009 widens the `ingest_runs` status CHECK and adds `ingest_lease`.
Because the rebuild is forward-only:

1. **Deploy the new binary to ALL hosts before the backup starts dispatching**
   with `--mode backup`. Old binaries do not understand `skipped_*` rows.
2. The PR ships the binary + workflow together; the workflow ingest step now
   passes `--mode backup --stale-after 75m`.
3. Rollback: reverting the PR is safe — the residual schema is harmless (old
   binaries never read `ingest_lease`; the widened CHECK is backward compatible
   for all old status values). If a rolled-back host serves `ingest status`
   while new hosts write `skipped_*` rows, `status` exits non-zero on that host
   (freshness queries are unaffected — they filter `ok`/`partial` in SQL).

### Backends

- `turso` and `sqlite-file` backends provide the lease (shared store).
- The `memory` backend **cannot** coordinate across hosts: the factory returns
  `ErrLeaseUnavailable`, the runner warns and proceeds without mutual
  exclusion. Use this only for local/dev; never for two live hosts.

Remote coordination is **database-only** (no local files/flock), per the issue.
Writes are assumed to hit the single Turso primary node.

## Initial provisioning (first time, from scratch)

Perform these steps once per environment. Secrets are referenced by **name
only**; never write secret values into the repo, this document, or workflow YAML.

### 1. Turso database and tokens

1. Create the database (Turso console → Databases → New, or CLI):
   ```bash
   turso db create huddlescope
   turso db show huddlescope          # note the database URL
   ```
2. Create an auth token for that database:
   ```bash
   turso db tokens create huddlescope
   ```
3. Set the repository secrets (GitHub repo → Settings → Secrets and variables →
   Actions, or CLI):
   ```bash
   gh secret set TURSO_DATABASE_URL -R HuddleScope/huddlescope.github.io
   gh secret set TURSO_AUTH_TOKEN -R HuddleScope/huddlescope.github.io
   ```
4. `publish-site.yml` runs with `HSC_STORAGE_BACKEND=turso` and validates both
   secrets at startup (`supervisor` job): a missing or invalid value fails the
   ingest step with a clear, **redacted** error (no values are logged). Verify
   after setting them: dispatch the workflow (see [Manual refresh](#manual-refresh))
   and confirm the `supervisor` job passes.

### 2. Cloudflare Worker (scheduler)

The full first-time flow (Cloudflare account, fine-grained PAT, `wrangler
login`, `wrangler deploy`, `wrangler secret put GITHUB_TOKEN`, verification) is
in `docs/worker-deployment.md` (HS-053). Essentials:

- Worker `huddlescope-dispatcher` (source: `scheduler/`, config:
  `scheduler/wrangler.toml`), cron `7,37 * * * *` UTC (48 dispatches/day).
- The worker's `GITHUB_TOKEN` is a **Cloudflare secret**:
  ```bash
  cd scheduler
  npx wrangler secret put GITHUB_TOKEN
  npx wrangler deploy
  ```
- The worker's PAT must **never** be added to GitHub repo secrets or workflow
  YAML; it lives only in Cloudflare secret storage.
- **Deploys are automated** by `.github/workflows/deploy-cloudflare-worker.yml`
  (manual `workflow_dispatch` only, `validate_only` defaults to true). It
  requires repo secrets `CLOUDFLARE_API_TOKEN` (account-scoped,
  **Workers Scripts — Edit** only) and `CLOUDFLARE_ACCOUNT_ID`. It runs
  `npm ci` + `npm test` + `wrangler whoami` + `wrangler secret list` +
  `wrangler deploy --dry-run` before any upload, and smoke-checks the
  deployed `/ping` (`status: ok`). Rollback: revert the workflow file, or
  `npx wrangler deployments rollback`, or disable the cron trigger in the
  Cloudflare dashboard (see `docs/worker-deployment.md`). The workflow never
  auto-deploys and never creates the worker's `GITHUB_TOKEN`.

### 3. GitHub: environment, workflow, Pages

- Ensure the `github-pages` GitHub environment exists
  (repo → Settings → Environments). The `deploy` job uses it (with
  `pages: write` + `id-token: write`).
- Pages source must be **GitHub Actions** (repo → Settings → Pages → Build and
  deployment → Source: "GitHub Actions"), **not** a branch. The deploy job
  (`actions/deploy-pages@v5`) publishes the `web/public/` artifact.
- The snapshot package `ghcr.io/huddlescope/site-snapshot` is created by the
  first `snapshot publish`; its settings and retention are described in
  [snapshot-registry.md](snapshot-registry.md).
- Default branch: `main`.
- `secrets.GITHUB_TOKEN` is provided automatically by Actions (checkout,
  artifact download); no workflow commits to the repository, and no manual
  token is needed. The repository default workflow permission is `read`.

### 4. Two separate secret stores — do not mix

| Store | Secret | Used by |
|-------|--------|---------|
| GitHub repo secrets (Actions) | `TURSO_DATABASE_URL`, `TURSO_AUTH_TOKEN` | `publish-site.yml` (`supervisor` job) |
| GitHub repo secrets (Actions) | `CLOUDFLARE_API_TOKEN`, `CLOUDFLARE_ACCOUNT_ID` | `deploy-cloudflare-worker.yml` (manual Worker deploy) |
| Cloudflare Worker secrets | `GITHUB_TOKEN` | `huddlescope-dispatcher` (cron dispatch) |
| GitHub repo secrets (Actions) | `RETENTION_ARCHIVE_PAT` | `retention.yml` (persist/cleanup steps only) |

`SITE_DATA_PAT` (the old data-PR credential) is **retired** (issue #253) and
must not be recreated. See [Credentials inventory](#credentials-inventory).

The Cloudflare worker `GITHUB_TOKEN` is **never** a GitHub repo secret and
**never** appears in workflow YAML. Rotating one does not affect the other
(see Secret rotation). The `CLOUDFLARE_API_TOKEN` is a separate, scoped
Cloudflare credential (Workers Scripts — Edit only) and must not be reused
for anything else.

## Local execution steps

### Prerequisites (versions CI actually uses)
- Go 1.27.4 (`go.mod`; CI installs from `go.mod` via `go-version-file`)
- Node.js ≥20 for the scheduler (`scheduler/package.json` engines); CI installs Node 22
- Hugo: pinned in `tools/hugo/go.mod` (Dependabot-managed) and run via `scripts/hugo.sh`; `ci.yml`, `site.yml` and `publish-site.yml` build that same version (issue #289)
- wrangler `^4.163.0` (`scheduler/package.json` devDependency)
- `wrangler` CLI for Cloudflare Worker deployment (if needed)

### Quick start
```bash
# Clone and setup
git clone https://github.com/HuddleScope/huddlescope.github.io.git
cd huddlescope.github.io
cp .env.example .env
# Edit .env with your local values (optional; defaults will be used if omitted)

# Build the unified Go binary
make build
# Binary appears in dist/huddlescope

# Run ingest (fetch feeds) — local default backend is memory/sqlite-file, not turso
./dist/huddlescope ingest run
# or with a .env-format config file:
./dist/huddlescope ingest run -config .env

# Export snapshot to Hugo data
./dist/huddlescope export
# or with config:
./dist/huddlescope export -config .env

# Check heartbeat staleness
./dist/huddlescope heartbeat check --file web/data/heartbeat.json --stale-after 90m

# Build Hugo site (local development, builds web/ in place)
make site
# Production build: only from a validated snapshot archive (issue #251;
# v1 JSON snapshots are detected and re-projected, issue #457)
make site-build SNAPSHOT=dist/snapshot.tar.gz
# or run local dev server
make site-watch

# Run site verification
make site-test

# Run all checks (CI pipeline)
make check
```

Local development: point ingest/export at the gitignored fixture dir
(`HSC_HEARTBEAT_FILE`, `HSC_FEEDS_FILE`, `HSC_DATA_DIR`, `HSC_DATA_FILE` — see
`.env.example`) so a local run never dirties the tracked `web/data/` files, and
use `make site-seed` for representative sample content (see
`web/README-data.md`).

### Make targets
- `make help` — Show all available targets
- `make build` — Build the unified `dist/huddlescope` binary
- `make fmt` — Format Go files
- `make tools` — Build the pinned linters/scanners from `tools/ci-tools.txt` with the active Go into `~/go/bin` (fixes toolchain mismatches)
- `make lint` — Run golangci-lint (`GOLANGCI_LINT=~/go/bin/golangci-lint` to use the pinned build)
- `make test` — Run the full `go vet ./...`, then the Go suite once with the race detector and coverage together; writes `coverage.out` and `test-events.jsonl`
- `make coverage` — Run the suite once (race + coverage) and print per-function coverage
- `make check-coverage` — Coverage gate (>= 80% application/config/domain, >= 70% other internal packages); runs the suite once itself
- `make check-coverage-report` — Same gate from the reports `make test` wrote; runs no tests (CI)
- `make security` — Run gosec and govulncheck (run `make tools` first if they were built with another Go)
- `make check` — Run fmt, lint, test (suite runs once), coverage gate from its reports, security
- `scripts/ci-timing.sh runs|go-tests` — Measure CI and test timings (see `docs/ci-performance.md`)
- `make site` — Build Hugo site (local development, in place)
- `make site-build SNAPSHOT=...` — Production build from a validated snapshot
- `make site-test` — Fixture verification (temporary directory)
- `make site-build-test` — Production build tests (synthetic snapshots)
- `make site-watch` — Run Hugo server for local development

## Secret rotation

### GitHub Actions secrets
- `TURSO_DATABASE_URL`
- `TURSO_AUTH_TOKEN`
- `RETENTION_ARCHIVE_PAT` — fine-grained PAT, Contents read/write on the
  private archive repo (`HuddleScope/huddlescope-retention-archive`) only.
  Used only by the persist/cleanup steps in `retention.yml` as `GH_TOKEN`.
- `GITHUB_TOKEN` (provided automatically by Actions; not a manually stored secret)

**Rotation procedure** (Turso pair):
1. Generate a new token in Turso (`turso db tokens create huddlescope`) and
   revoke the old one after the new one is verified.
2. Update in GitHub repository settings → Secrets and variables → Actions
   (`gh secret set …`).
3. Dispatch a refresh run (`gh workflow run publish-site.yml … --field publish=false`)
   and verify the ingest step passes.

**Rotation procedure** (`RETENTION_ARCHIVE_PAT`):
1. Create a new fine-grained PAT scoped to Contents read/write on
   `HuddleScope/huddlescope-retention-archive` only.
2. `gh secret set RETENTION_ARCHIVE_PAT -R HuddleScope/huddlescope.github.io`
   (use the new token) — the old token is then revoked.
3. Dispatch a dry-run (`gh workflow dispatch retention.yml`) and confirm the
   persist step still authenticates (it will skip if `apply=false`, but the
   secret presence is logged). No re-deploy is required to change a repo
   secret.

### Cloudflare Workers secrets
- `GITHUB_TOKEN` (worker-specific, 90-day recommended)

**Rotation procedure**:
1. Generate a new token at GitHub → Settings → Developer settings → Personal
   access tokens (fine-grained, repo scope: workflows).
2. Update in worker: `cd scheduler && npx wrangler secret put GITHUB_TOKEN`
3. Verify dispatch works: `gh run list -R HuddleScope/huddlescope.github.io
   --workflow publish-site.yml --limit 5` shows fresh cron-triggered runs.
   (No re-deploy is required to change a Worker secret.)

### Cloudflare deploy credentials (GitHub repo secrets)
- `CLOUDFLARE_API_TOKEN` — account-scoped, **Workers Scripts — Edit** only.
- `CLOUDFLARE_ACCOUNT_ID`

**Rotation procedure**:
1. Re-issue the token in Cloudflare (same minimal scope) and note the
   account ID.
2. `gh secret set CLOUDFLARE_API_TOKEN -R HuddleScope/huddlescope.github.io`
   (and `CLOUDFLARE_ACCOUNT_ID` if it changed).
3. Run `deploy-cloudflare-worker.yml` with `validate_only=true`; the
   `wrangler whoami` step proves the new credentials work.

These stores are independent (see Initial provisioning §4): rotating the
worker token never touches repo secrets, and vice versa.

## Manual refresh

Dispatch a publication run (with or without the Pages deploy) and check the
result:

```bash
# Build, gate and verify, but do not deploy
gh workflow run publish-site.yml -R HuddleScope/huddlescope.github.io --ref main -f publish=false

# Build and deploy to Pages
gh workflow run publish-site.yml -R HuddleScope/huddlescope.github.io --ref main -f publish=true

# Wait for completion (bounded)
gh run list -R HuddleScope/huddlescope.github.io --workflow publish-site.yml --limit 1 --json databaseId,url
gh run wait --run-id <RUN_ID> -R HuddleScope/huddlescope.github.io --timeout 15m
gh run view <RUN_ID> -R HuddleScope/huddlescope.github.io
```

The "Publish gate against the durable binding" step of the `publish` job logs
the verdict: `allow`, `deny` (superseded) or `skip-identical`.

**Reading what a run produced.** The `web/data/*.json` files are never
committed. To look at what a run published, fetch its snapshot and re-project
it locally. This needs no database and no credentials:

```bash
./dist/huddlescope snapshot fetch sha256:<digest> --output /tmp/snapshot.tar.gz
./dist/huddlescope snapshot project /tmp/snapshot.tar.gz --data-dir /tmp/site-data
jq '{status, ingested_at, published_at}' /tmp/site-data/heartbeat.json
```

The digest is in the run log ("Resolve the committed generation to publish")
and in `huddlescope snapshot binding get` for the live site.

Heartbeat status values: `ok` (ingestion and publication completed),
`partial` (completed with warnings, some sources failed), `failed` (critical
failure). See [web/README-heartbeat.md](../web/README-heartbeat.md).

## Command reference

```bash
# Ingest (primary host, e.g. the Raspberry Pi):
huddlescope ingest run --mode primary            # fetch + admit + commit one generation
huddlescope ingest run --mode backup             # re-check freshness; skip if fresh (no fetch)

# Freshness decision (cron-ready; parse the JSON):
huddlescope ingest should-run --stale-after 75m --output json

# Run history and per-source feed quality (from the shared DB):
huddlescope ingest status --output json
huddlescope ingest sources --output json

# Export: cluster, score, rank; write web/data/ (and a v1 artifact with --json-artifact)
huddlescope export run                           # or --dry-run to preview

# Snapshot artifacts (offline unless noted; see versioned-json-snapshots.md, snapshot-registry.md):
huddlescope snapshot validate <archive>
huddlescope snapshot inspect <archive>
huddlescope snapshot project <archive> --data-dir <dir> [--media-dir <dir>]
huddlescope snapshot resolve                     # GHCR: newest eligible committed generation
huddlescope snapshot fetch sha256:<digest> --output <archive>
huddlescope snapshot binding get                 # GHCR: what is live

# Rendered-site verification:
huddlescope publish verify-html --public web/public --candidate <data-dir>/homepage.json

# Heartbeat staleness:
huddlescope heartbeat check --file web/data/heartbeat.json --stale-after 90m

# Reclassify stored stories with the current NFL gate (dry run by default, see reclassify.md):
huddlescope relevance reclassify --dry-run -o json

# Explain why one article would be admitted or withheld (offline, see admission-diagnostics.md):
huddlescope relevance explain --source pfn --url <url> --title "<title>"

# Validate config (no network):
huddlescope config check
```

**Configuration.** All settings come from environment variables (`HSC_*`), a
`.env`-format file via `--config`, or CLI flags (precedence: flags > env >
file > defaults). The storage backend is the single source of truth for run
history and the lease: `HSC_STORAGE_BACKEND=turso` (shared, remote) or
`sqlite-file` (a shared file for single-host or failover tests). In
production the backend must not be `memory`.

**Offline test clock (dev only).** `HSC_FAKE_NOW=<RFC3339>` pins the
freshness decisions in `dev`. It is never honored in `production`: setting it
there fails closed. The e2e matrix uses it to test `should-run` without
waiting real time. It must never appear in a production `.env`.

The `publish gate`, `publish stamp`, `publish manifest` and `publish report`
commands belong to the pre-SNAP-08 publication path (deployed manifest in
Turso). The production workflow no longer runs them; see
[Appendix: history](#appendix-history).

## Backup ingest procedure (issue #163 / HS-PORT-07)

The GitHub Actions backup ingest runs only when Turso is stale (>75 min). The
`should-run` decision step queries Turso and gates the ingest step. When
`force_ingest=true` is set, the staleness pre-check is skipped but the
distributed lease is still enforced (a held lease produces `skipped_locked`).

### Manual forced ingest (maintenance)

1. Dispatch the workflow with `force_ingest=true`:
   ```bash
   gh workflow run publish-site.yml -R HuddleScope/huddlescope.github.io \
     -f publish=false -f force_ingest=true
   ```
2. Monitor the run: `gh run watch` or check the Actions log.
3. The ingest step will run `ingest run --mode backup --stale-after 75m --force`.
   If another host holds the lease, it will be skipped (`skipped_locked`) and
   exit 0 — this is expected, not an error.
4. The export step always runs and publishes a new snapshot artifact.

### Verifying ingest freshness from Turso

```bash
# From a host with Turso credentials:
HSC_STORAGE_BACKEND=turso \
TURSO_DATABASE_URL=$TURSO_DATABASE_URL \
TURSO_AUTH_TOKEN=$TURSO_AUTH_TOKEN \
./dist/huddlescope ingest should-run --stale-after 75m --output json

# Expected output:
# {
#   "should_run": false,
#   "reason": "last successful ingest is fresh (age 12m0s <= threshold 1h15m0s)",
#   "last_successful_ingest_at": "2026-01-15T11:48:00Z",
#   "committed_as_of": "2026-01-15T11:47:12Z"
# }
# ``committed_as_of`` is the start of the newest successful ingest run that
# CHANGED editorial content: the anchor the published snapshot's content
# identity carries (issue #580 / SNAP-11). It is null until the first such
# run. Comparing it with
# `huddlescope snapshot binding get` (the live binding's `dataAsOf`) is what
# tells you whether the committed state has reached the live site.
```

## Heartbeat health check (issue #163 / AC-9)

The `heartbeat-check.yml` workflow is split into two independent checks:

1. **Ingest freshness (Turso)** — `huddlescope ingest should-run --stale-after 90m --output json`.
   Fail-closed on DB error. Answers "did any host successfully ingest recently?"
2. **Publication freshness (deployed site)** — HTTP `curl` of
   `https://huddlescope.github.io/data/heartbeat.json`, then a **lag check**
   (issue #580 / SNAP-11): the deployed `ingested_at` (the data anchor the
   artifact carries) must not be older than Turso's `committed_as_of`.
   Answers "does the live site reflect the newest committed state?"

Publication **quiesces** by design: a news cycle that changes nothing produces
the same generation and the publish gate deploys nothing. The live site's
`published_at` therefore stays at the last real content change, and a
wall-clock threshold on it would alarm on a healthy, unchanged site. `age` of
`published_at` is still reported for context; it is not the gate.

Neither check reads the checkout's `web/data/heartbeat.json` (a historical
repo file) as a remote signal.

## Deciding staleness

`huddlescope heartbeat check` treats a heartbeat as stale when `published_at`
is missing, unparseable, or older than the threshold. Use it on a heartbeat of
a run that just published; for the live site compare anchors as above.

```bash
# Check a heartbeat file's staleness (exit 1 if stale)
./dist/huddlescope heartbeat check --file web/data/heartbeat.json --stale-after 90m

# View file content and assess
jq . web/data/heartbeat.json
```

## Alerting

GitHub Actions provides email/Slack notifications per workflow run. Configure in repository settings:

- Workflow run success/failure notifications
- Individual job failure notifications

Heartbeat staleness is visually indicated in the `heartbeat-check` workflow run
output (it fails the run when the committed heartbeat is missing,
unparseable, or older than 90 minutes).

## Diagnosing a failed refresh

Find the failing job and step of `.github/workflows/publish-site.yml`, then
apply the action. The release-gate matrix in [release-gate.md](release-gate.md)
covers the same ground from the release side.

| Symptom | Likely cause | Action |
|---------|--------------|--------|
| `supervisor` fails in "Decide whether backup ingest should run" or "Run backup ingest" with a redacted storage error | Missing or invalid `TURSO_DATABASE_URL` / `TURSO_AUTH_TOKEN` (validated at startup) | Re-set the repo secrets ([Initial provisioning §1](#1-turso-database-and-tokens)); re-dispatch |
| `supervisor` fails in "Run backup ingest (when stale or forced)" with feed errors | RSS fetch failures (timeouts, network) | Per-source failures are isolated; only a total feed failure fails the run. Check `enabled` flags in `conf/sources/`; re-dispatch after network issues |
| `supervisor` fails in "Export and build the v1 JSON snapshot artifact" | Export error (e.g. storage read failure), or more than `HSC_STORY_MAX_FAILURE_RATIO` (default 5%) of stories quarantined | Read the step log; verify Turso access; re-dispatch. For a quarantine failure, inspect the listed story IDs and reasons (issue #262) |
| Run succeeds with a "Quarantined stories" warning | A few stories failed validation and were skipped (below the failure ratio); the rest is published | Not blocking. IDs and reasons are in the annotation of the export step; fix the source data or the feed |
| `supervisor` fails in "Validate" or "Publish the JSON snapshot artifact" | Invalid artifact, or GHCR permissions / outage | Read the validation error. For GHCR, check `packages: write` and the package settings ([snapshot-registry.md](snapshot-registry.md)) |
| `publish` and `deploy` skipped | `supervisor` failed, or a manual run with `publish=false` | Fix the `supervisor` failure. To redeploy without Turso, use [Snapshot recovery](#snapshot-recovery-issue-249--pub-03) |
| Gate verdict `deny` | The resolved snapshot is older than what is live (a delayed run) | Not an incident: the newer deployment is kept |
| Gate verdict `skip-identical` | Same data and same commit already live | Not an incident. If ingest should have produced new data, check the Pi/VPS timer and `ingest status` |
| `publish` fails in the gate step with "unreadable binding record" | Corrupt or unknown `deploy-binding` record in GHCR | Inspect it with `huddlescope snapshot binding get`; do not bypass the gate. Recover by digest if needed |
| Site shows "No stories published yet" | The snapshot holds zero stories (e.g. only articles older than `HSC_LOOKBACK=24h`) | Investigate the export: story count in the export summary, article ages in Turso. Note the zero-over-N guard does not run since SNAP-08 (see [safety contract](#publication-safety-contract)) |
| `publish` fails in "Verify no demo markers" | Sample-data signatures (`example.com`, `seed-run-`, demo story IDs) in `web/public/` | A fixture leak or a committed demo file. Do **not** bypass the gate; fix the source and rebuild |
| `publish` fails in "Verify rendered HTML" | Skeleton render, missing league section, broken story links | Read the verify JSON in the log; reproduce with `make site-build SNAPSHOT=…` |
| `deploy` fails in "Deploy to Pages" | Pages upload or permission failure | Check the `github-pages` environment, Pages source = GitHub Actions, `pages: write` + `id-token: write` |
| `deploy` fails in the live smoke test | The live site does not serve the deployed build (CDN lag, broken assets) | See [visual-testing.md](visual-testing.md). The deploy itself happened; re-run after checking the live page |
| `heartbeat-check` red while `publish-site` is green | Verdicts are `skip-identical`/`deny` (nothing new deployed), or ingest is stale on every host | Check the Pi/VPS timer and `ingest status`. The live heartbeat only changes when a deploy happens |
| No `publish-site.yml` `workflow_dispatch` runs for > 35 min | Worker cron not firing: expired Worker `GITHUB_TOKEN`, a Worker still built for the retired `refresh-news.yml` (404), or scheduled-event quota exhausted | Check the Cloudflare Worker logs (401 = token); rotate with `wrangler secret put GITHUB_TOKEN` |
| Run green, live site shows old content | Deploy skipped by the gate, or `deploy` failed | Compare the gate verdict and the binding (`snapshot binding get`) with the site's "Data as of" |

## Snapshot recovery (issue #249 / PUB-03)

Every committed generation is published by the privileged `supervisor` job as
a deterministic, checksummed v1 JSON snapshot artifact (schema/snapshot/v1)
under immutable generation tags in the GHCR snapshot package (14-day
retention) and as a `snapshot-<runId>` Actions artifact (7 days). The rendered
output is separately bound to its snapshot and run identity in a
`pages-<githubRunId>` artifact (`dist/pages-binding.json`: snapshot digest,
generation id, archive sha256, run id/number, commit sha, rendered index hash).
The publication consumer writes no DB of any kind (issue #457 / SNAP-08;
retention is isolated to retention.yml).

When a source permits copying its images (issue #322), the archive also holds
the prepared variants under `media/<sha256 prefix>.jpg|png`, each checksummed
in the manifest. Validation fails on a variant that is missing, unreferenced,
renamed or malformed. Structural validation **does not re-check the images
against the publisher's current policy**; `snapshot validate --admission`
does (the v1 port of the retired `export validate --admission`, issue #459):
it fails closed on items the current admission gate does not admit and on
variants a publisher's current policy no longer permits. Recovering to an
artifact from before a revocation without `--admission` republishes the
revoked photographs. See
[image-policy.md](image-policy.md#revoking-a-permission).

### Inspecting / reproducing a deployment

1. Find the run and its artifacts:
   ```bash
   gh run list -R HuddleScope/huddlescope.github.io --workflow publish-site.yml --limit 5
   gh run view <RUN_ID> --json jobs,databaseId
   gh api repos/HuddleScope/huddlescope.github.io/actions/runs/<RUN_ID>/artifacts
   ```
2. Download `snapshot-<runId>` (or fetch by digest: `./dist/huddlescope
   snapshot fetch sha256:<digest>`) and inspect:
   ```bash
   tar -tzf snapshot-<runId>.tar.gz              # manifest.json, *.json documents, media/*
   ./dist/huddlescope snapshot validate snapshot-<runId>.tar.gz
   ./dist/huddlescope snapshot inspect snapshot-<runId>.tar.gz
   ```
3. The `pages-<runId>` artifact (`pages-binding.json`) records the exact
   snapshot digest + generation + archive sha256 + commit sha behind the Pages
   deployment from that run; the GHCR `deploy-binding` manifest records what
   is live right now (`./dist/huddlescope snapshot binding get`).

### Manual recovery (Turso-down or data-corrupted)

Recovery publishes a previously committed v1 snapshot artifact by its immutable
OCI digest — **without touching the database at all** (the consumer path never
queries Turso).

> **Caveat: Turso outage.** The `supervisor` job runs on every publishing
> run, including a recovery dispatch, and `publish` needs it to succeed.
> When Turso is unreachable the `supervisor` fails closed at "Decide whether
> backup ingest should run", so `publish` and `deploy` are skipped and the
> recovery does not run. Until the workflow skips `supervisor` on the
> recovery path, recovery by digest works for corrupted data, not for a
> Turso outage. It is a deliberate operator action, never automatic, and
requires `publish=true`:

```bash
gh workflow run publish-site.yml \
  -f publish=true \
  -f snapshot_digest=sha256:<digest>
```

What happens: the `publish` job fetches exactly the pinned bytes from the GHCR
snapshot package (manifest re-hashed to the requested digest, archive checksum
and size verified), validates the artifact (fail closed), re-projects the
committed state into a fresh copy of the Hugo source (`snapshot project`, no
storage, no credentials), renders with the pinned Hugo and runs the
rendered-site checks; the `deploy` job skips the binding gate only on this
explicit path and records the new binding with `--force`. No rollback to older
snapshots happens automatically: operators choose the digest explicitly.

Local equivalents (offline, for testing):

```bash
./dist/huddlescope export run --json-artifact /tmp/snapshot.tar.gz   # producer
./dist/huddlescope snapshot validate /tmp/snapshot.tar.gz
./dist/huddlescope snapshot project /tmp/snapshot.tar.gz --data-dir web/data --media-dir web/static/media
```

Notes:
- The v1 artifact contains **JSON documents + content-addressed media members
  only** (never the full `web/`: config, static assets, templates are unchanged
  repo content) — keep the package small and reviewable (PUB-02, issue #248;
  schema/snapshot/v1, issue #450).
- Validation is fail-closed: truncated/corrupt archives, checksum mismatches,
  undeclared or unsafe paths (absolute, `..` escapes, symlinks), mixed
  generations, unknown documents and secret lookalikes all fail; every
  consumer operation validates before writing.
- Artifacts expire after 14 days (GHCR retention); durable state remains in
  Turso plus the immutable package, so recovery targets a *published*
  generation, not a replacement for the database.

## Turso backup/restore

See `internal/adapters/storage/sqlite/backup.go` and
`internal/adapters/storage/sqlite/retention.go` for the in-repo implementation
(HS-041).

### Operational backup (Turso Cloud)

1. **Export from Turso**
   ```bash
   # Via Turso Cloud console: Database > Export > Download
   # Or via CLI:
   turso db shell huddlescope "SELECT * FROM stories;" > stories_dump.sql
   ```

2. **Backup workflow** (manual, quarterly recommended)
   - Export current database to a local SQL file
   - Store the file securely (not in the repo; it may contain content identifiers)
   - Verify restore on a fresh database before relying on it

3. **Restore from backup**
   - Create a fresh Turso database
   - Run the SQL dump: `turso db shell new-db < backup.sql`
   - Point your application to the new database

### In-repo backup functions (HS-041, implemented)

The following functions are available in the sqlite package:

- `BackupToFile(dbPath, backupPath)` — full Turso-compatible backup
- `RestoreFromFile(backupPath, dbPath)` — restore from backup file
- `Dump(dbPath)` — SQL dump as string
- `DumpToFile(dbPath, dumpPath)` — SQL dump to file
- `ApplyRetention(dbPath)` — archive rows older than 90 days in bounded batches

These functions are now wired into the retention pipeline via the
`huddlescope retention` CLI (issue #120) and the dedicated `retention.yml`
maintenance workflow (issue #252).

## Feed disable procedure

To disable a feed source without deleting it permanently:

1. **Disable in configuration**
   ```yaml
   # conf/sources/
   sources:
     - id: source-id
       name: Source Name
       # ... other fields
       enabled: false  # change to false
   ```

2. **Commit and deploy**
   - Commit the change to `conf/sources/` on `main`
   - The next scheduled refresh (≤30 min) stops polling the feed; no manual
     pipeline run is required in production (locally:
     `./dist/huddlescope ingest run` then `./dist/huddlescope export`)

3. **Re-enable**
   - Follow [feed-recovery.md](feed-recovery.md) (issue #330): document
     permission, probe once from an authorized host, enable with
     `poll_interval: 1h`, and record production evidence before calling the
     feed recovered. Feeds labelled `restricted` or `retired` stay disabled
     (enforced by `TestRepoEnabledSourcesAreNotRestricted`).
   - Set `enabled: true` and re-commit
   - The next scheduled run will resume data collection

## Feed quality and self-diagnostics (issue #27 / HS-027)

Each ingest run folds every source's outcome into the `source_health` table
(migration 013, same database as `ingest_runs`). This history is kept
separately from story ranking. It holds the last attempt, last success and
last new item, consecutive failures and consecutive 304 answers, the
outcomes of the last `health.window` attempts (the failure rate), malformed
items (no title, link/GUID or date), the last HTTP status, the sanitized
last error, and any backoff deadline. A run is applied once per source
(keyed by run id), so retries never double-count.

Read it with `huddlescope ingest sources` (text or `--output json`), or on
`/status/feeds/` (the Diagnosis column), which the export step now builds
for every configured feed from this table. The diagnosis keeps a source
outage apart from a lack of news:

| Diagnosis | Meaning | Action |
|---|---|---|
| `healthy` | Reachable and published new items recently | none |
| `quiet` | Reachable, but nothing new for longer than `health.quiet_after` | none, unless it lasts; check the feed still carries news |
| `filtered` | Gated (mixed-sport) feed: reachable and serving entries, but the NFL relevance gate withheld everything it served for longer than `health.quiet_after` (`nfl_gate` counters in `feeds.json` and `ingest sources --output json`) | none; a content decision, not an outage. Review with `huddlescope relevance shadow --source <id> --items` (see `docs/nfl-relevance-rollout.md`) |
| `unchanged` | `health.repeated_not_modified` consecutive 304 answers | none; the server says nothing changed |
| `degraded` | Reachable, but the last fetch had malformed items | check the feed's markup |
| `outage` | The latest attempt failed | read `reason`, `last_error` / `last_http_status` |
| `backing_off` | Failed `backoff_after` times in a row, or the publisher sent a `Retry-After`; skipped until `backoff_until` | if permanent (404, 403 anti-bot), disable the feed (below) |
| `disabled` / `unknown` | Disabled in config / never attempted | — |

Thresholds live in the `health:` block of `conf/sources/`. A source can
override `after`, `base` and `max` under its own `backoff:` key
(`after: 0` turns backoff off). Backoff only waits: nothing retries a blocked
source through another route, user agent or proxy. If the state cannot be
read, the run continues without backoff and does not write the state, so a
read error never wipes the history. To clear a source's history (for
example after fixing its URL), delete its row:
`DELETE FROM source_health WHERE source_id = '<id>';`.

### Reason codes, Retry-After and retries (issue #329)

Every failed fetch carries a reason code, stored as `last_reason`
(migration 015) and shown as `reason` in `ingest sources` and `feeds.json`.
The same codes come from `ingest sources check` and the feed validator:

| Reason | Meaning |
|---|---|
| `rate_limited` | HTTP 429 |
| `forbidden`, `auth_required`, `payment_required`, `bot_challenge` | explicit access denial: 403, 401/407, 402, or an anti-bot page under any status |
| `invalid_url` | the configured URL breaks the source policy (absolute http/https) |
| `retired` | 404 / 410 |
| `unavailable` | 5xx |
| `html_page`, `malformed_feed`, `too_large`, `read_error` | a body that is not a usable feed |
| `timeout`, `dns_error`, `tls_error`, `connection_error`, `redirect_error` | transport failures |
| `http_error` | any other unexpected status |

A quiet feed has no reason (its latest fetch succeeded) and the diagnosis
`quiet`, so it never looks like a rate limit or a denial.

Retry rules of the ingestion fetcher:

- Only transient failures are retried within a run: a 5xx without
  `Retry-After` and connection errors, at most 3 attempts with exponential
  backoff and jitter, each with its own timeout and its own wait on the
  per-host rate limiter (1 request/second per host, shared by all sources).
- A 429, or a 429/5xx with `Retry-After` (seconds or HTTP date), ends the
  fetch at once. The `Retry-After` instant (capped at 7 days) becomes the
  source's `backoff_until` from the first failure, and wins over a shorter
  policy backoff, so it persists across runs. For the rest of the run the
  host is blocked in the shared limiter: other sources on the same host are
  skipped (recorded as backing off, not as failures) and get no request.
- Denials (`forbidden`, `auth_required`, `payment_required`,
  `bot_challenge`) are never retried, with this or any other identity,
  user agent, proxy or location.
- A failing source never interrupts the other feeds; the run is `partial`
  and the stories already stored stay published.

### Reproducing one source: `ingest sources check`

`huddlescope ingest sources check --source <id> [--output json]` sends one
GET to the selected source, built exactly like an ingestion request (its
request profile, redirect policy, timeout and body cap), with no retries.
It inserts, publishes and stores nothing, and never prints bodies, cookies
or response headers.

It reports:

- the requested and final URL (user info and sensitive query values such as
  `api_key` or `token` redacted);
- HTTP status, content type, reason, verdict, item count, freshness, newest
  entry and latency;
- the request profile (`profile_id`: `source`, `global` or `builtin`, plus
  the User-Agent and Accept sent) and any `Retry-After`;
- for a parseable feed, the article image coverage (`images`: items with
  image metadata, eligible images under the source's policy, counts per
  provenance and rejection reason; no article page is requested, see
  [image-policy.md](image-policy.md));
- the feed-level publisher logo (`logo`: candidates, the admitted URL and
  provenance, rejections; see [publisher-logos.md](publisher-logos.md)).

- A disabled source is checked only with `--include-disabled`.
- No request is sent while a cooldown runs: the source's `backoff_until` in
  `source_health` (DB backends; an unreadable database exits 4 without a
  request), or an entry in the local cooldown file
  (`<user cache dir>/huddlescope/feed-cooldowns.json`, or
  `--cooldown-file`). A 429/503 `Retry-After` or a 429 without one adds a
  host-wide entry; a denial adds a per-source entry for `health.backoff.base`.
  The file is local state only; delete an entry once a publisher has
  granted access.
- `--record` folds the result into `source_health` like an ingest attempt
  (turso or sqlite-file backend only). Without it, the database is only read.

Exit codes: `0` reachable and parseable feed (fresh, quiet, stale or
undated); `1` the source failed (see `reason`); `2` invalid invocation
(unknown source, disabled source without `--include-disabled`, bad flag,
`--record` on the memory backend); `3` no request sent because of a cooldown
(`cooldown_until`, `cooldown_scope`: `health`, `source` or `host`); `4` the
cooldown state could not be read or written, or `--record` failed.

Live checks are manual and opt-in: run them for one permitted source at a
time, never from CI or on every refresh. CI exercises the command only
against local mock servers.

Conditional GET validators (ETag/Last-Modified) are kept only for the
lifetime of one process today, so `ingest run` invocations from a timer rarely
see 304s. The `unchanged` diagnosis matters mainly for long-lived processes.

## Retention and archiving (HS-065 / issue #120; isolated by issue #252 / PUB-06)

Hot tables (`articles`, `stories`, `ranking_snapshots`) are bounded to a
retention window (default **90 days**, `HSC_RETENTION_DAYS`). Rows older than
the window are moved into `*_archive` mirrors (they stay in the same database;
the archives are *not* dropped).

The story ranking history behind the homepage trend badges
(`story_rank_history`, issue #29) is not part of this process: `export run`
prunes it on every write to `trends.retention` (default 7 days,
`conf/scoring.yaml`), so it is never archived. See
[docs/scoring.md](scoring.md#ranking-trends).

### Routine content window (issue #427)

Physical retention (above) is 90 days. The **logical** editorial window is
separate and much shorter: clustering, ranking, the committed homepage and the
story pages only read stories published in the last **14 days**
(`HSC_CONTENT_RETENTION_DAYS`, default `14`; it must not exceed
`HSC_RETENTION_DAYS`). Older rows stay in the database for audit, import and
reprocessing; they are not deleted by this change. The publication supervisor
currently exports a **7-day** window (`HSC_CONTENT_RETENTION_DAYS: "7"` in
`publish-site.yml`) as the emergency headroom lever of issue #622 while
#623/#624 shrink the build structurally; raise it back to 14 with measured
evidence in `docs/performance-budgets.md` once they land.

- **One as-of per run.** `export run` resolves the effective clock once
  (`HSC_FAKE_NOW` in dev, wall clock in production) and uses it for the
  snapshot and the story pages, so a story cannot expire between them.
- **Bounded, index-served query.** The bound is a bound parameter in the
  canonical stored form (`YYYY-MM-DDTHH:MM:SSZ`) and the indexed column is
  never wrapped in a date function:
  `published_at >= ? AND published_at <= ?` over
  `idx_stories_published_story_id (published_at DESC, story_id ASC)`, in that
  order and without a temporary sort. Both bounds are inclusive.
- **Future and missing dates.** A publication time beyond the run's as-of by
  more than the 5-minute publisher-clock skew is withheld (never clamped);
  an undated row (the zero timestamp) is withheld too. A story dated a few
  minutes ahead appears on the next run.
- **Mixed-age groups.** A persisted story group whose representative (its
  first publication) has expired is still selected when one of its linked
  articles is inside the window: a bounded member lookup, not a full-history
  read.
- **No unbounded fallback.** A repository that cannot list by scope fails the
  routine path instead of silently reading the full history again.
- **Full-history operations stay explicit.** `repo.List()` remains the
  unbounded read used by import, `relevance reclassify`, admission/tag/people
  audits and the membership tools. `storage window` and `storage timestamps`
  are read-only diagnostics.

Measured on the 2026-12-08 production snapshot (14,124 stored stories): 10,349
published inside the 14-day window (73.2%) and 3,775 older (26.8%). The story
list query therefore touches 26.8% fewer candidate rows per call (the ticket
recorded ~26.4% at authoring time); the provider bills rows read, and the
snapshot's `story_data` is still read for the in-window rows, so the saving is
in candidates and index entries, not a guaranteed proportional cut in billed
rows. Re-measure with:

```bash
huddlescope storage window                 # text; -o json for machines
huddlescope storage window --days 30
```

An export that finds zero stories while a previous homepage had content still
exits 3 (zero-over-N), but the message now distinguishes **legitimate expiry**
(all stored stories outside the window) from data loss and prints the window
distribution. If it reports expiry, nothing is broken; if it reports stored
stories in the window yet zero exported, investigate ingestion or the
eligibility gate.

Stored timestamps must be canonical UTC. Audit and, when needed, repair a
database written by an older schema (`audit` never writes; `repair` is a dry
run unless `--apply`):

```bash
huddlescope storage timestamps audit
huddlescope storage timestamps repair --apply
```

`repair` canonicalizes the *form* only: it never changes the instant, never
touches a story id/key, never guesses an unparseable value and never clamps a
future date.

### Story-load budget per command (issue #428)

Each routine command has a fixed budget of story-catalogue loads (a "load" is
one content-window read of the `stories` table; bounded batching inside it is
one load):

| Command | Story loads | Notes |
| ------- | ----------- | ----- |
| `ingest run` (primary, backup, `--force`, `--leagues`) | **0** | Fetches, admits and upserts the new/changed entries, then persists the source health and the run outcome. It never reads the catalogue, clusters or ranks; the old in-process homepage was discarded (log publisher) and is gone. A skipped run (fresh, locked) does no story work at all. |
| `export run` | **1** | One coherent read of the content window at one as-of. The snapshot, the league/team/tag/people projections, trends and the story pages are built from that single result; the story pages reuse the snapshot's corrected groups (only for the same as-of) and are written once. |
| `export run --dry-run` | **1** | The preview build only. |
| `snapshot validate`, `snapshot inspect`, `snapshot restore`, `snapshot project`, `publish gate`, `publish verify-html`, `publish manifest`, code-only deploys | **0** | They work from the validated artifact and manifest; they never open the story repository. |

Justified exceptions: the zero-over-N diagnostic of an empty export runs the
`storage window` count query (cold path, only when the export is empty), and
the explicit full-history maintenance commands (`relevance reclassify`, tag
and people audits, import, membership tools) keep their `List()` read.

The count is reported as `story_reads` in the JSON run log of `ingest run`
and `export run` (`HSC_JSON_LOG=true`) and in the `export run --summary`
file, so a regression is visible per run without the provider dashboard.

**Isolation (issue #252):** retention is a dedicated, separately scheduled
maintenance process — `retention.yml`. The news publication workflow
(`publish-site.yml`) performs NO retention export/apply, deletes no rows, and
commits no archive files (AC-1). All destructive lifecycle work is isolated,
scheduled, and defaults to non-destructive dry-run (AC-2, AC-5).

### Durable storage (two layers, fail-closed before delete)

1. **Primary archive of record** — the `*_archive` tables *inside* the Turso
   database. `retention apply` moves each batch with `INSERT OR IGNORE` into
   the archive mirror **and** `DELETE` from the hot table **in one
   transaction**, re-evaluating the window per batch: every deleted row is
   archived in-DB before its delete commits. `*_archive` rows are never
   dropped.
2. **Secondary durable copy (required before any deletion)** — the pre-delete
   package, persisted to a **private archive repository on the same org**
   (`HuddleScope/huddlescope-retention-archive`), using a fine-grained PAT
   (repo secret `RETENTION_ARCHIVE_PAT`, Contents read/write on the archive
   repo only) injected only as the persist step's `GH_TOKEN` (no workflow
   permission escalation: the job stays `contents: read`).

**Fail-closed gate (AC-2):** if `RETENTION_ARCHIVE_PAT` is unset, or the
verify or persist step fails, **`retention apply` never runs** — no deletion
without a durable copy. Until the operator provisions the archive repo +
secret, the workflow runs **dry-run only** (export + verify, no persist, no
apply). Generated packages are never committed to this repository's Git
history (the issue forbids it) and never rely on short-lived Actions
artifacts (this repo is a public Pages site; its artifacts are public and
time-boxed). `archive/retention/` in this repo is a local-development
convenience only.

### How the pipeline runs (`retention.yml`)

Schedule: weekly, `0 3 * * 1` UTC (Mondays 03:00). Manual dispatch is also
available. Dedicated concurrency group `huddlescope-retention`
(`cancel-in-progress: false`).

1. **Status (pre)** — `retention status` against Turso; a DB error fails the
   run (fail closed). Logs schema version, size, budget.
2. **Export** — `retention export --output dist/retention` writes rows older
   than the window to `retention-<UTC-stamp>.tar.gz` (format
   `huddlescope-retention-package`, v1: `manifest.json` +
   `tables/{articles,stories,ranking_snapshots}.sql` with `INSERT OR REPLACE`
   statements in bounded 500-row transactions). Export never deletes.
   A no-op export (no rows expired) ends the run successfully.
3. **Verify** — `shasum -a 256` of the package + a scratch-DB restore:
   `retention import --package <pkg>` against a **throwaway sqlite-file DB**
   (temp path; never Turso). Exercises the full v1 validation chain (format
   pin, version pin, table whitelist, statement classifier, size cap) and
   proves restorability (AC-4) without touching production.
4. **Persist** — *only when the operator dispatches `apply=true`.* Pushes the
   package + a secret-free `manifest.json` (sha256, run identity, timestamp)
   to the private archive repo. Missing secret or failed push → non-zero exit
   → apply never runs.
5. **Apply** — `retention apply`; gated on `apply=true` AND persist success.
   Archives expiring rows in bounded batches; checks the 1 GB free-tier
   budget (`BudgetOK=false` warns).
6. **Status (post) + report** — `retention status` plus a secret-free JSON run
   report uploaded as a 90-day **diagnostic** artifact (explicitly NOT a
   backup).
7. **Cleanup** (best-effort, `if: always()`, log-only): on a failed run after
   a successful persist, remove the pushed commit so an orphan package never
   lingers. Packages are immutable and re-exportable, so a failed cleanup
   never masks the real failure.

### Manual invocation

```bash
# Dry-run (default): status + export + verify, no deletion.
gh workflow dispatch retention.yml
# Authorize deletion (archive + delete rows):
gh workflow dispatch retention.yml -f apply=true
# Window override (days):
gh workflow dispatch retention.yml -f apply=true -f window=120
```

Local usage:

```bash
# Full local run (export + apply)
huddlescope retention run
# Export only (no archiving)
huddlescope retention run --dry-run
# Individual steps
huddlescope retention export --output archive/retention
huddlescope retention apply
huddlescope retention import --package archive/retention/retention-20260101T000000Z.tar.gz
huddlescope retention status
```

Disable retention locally or in CI with `HSC_RETENTION_ENABLED=false`.

### Access controls

- **Archive repo**: private; org-membership access only (HuddleScope org).
- **PAT (`RETENTION_ARCHIVE_PAT`)**: fine-grained, Contents read/write on the
  archive repo **only**; injected only as the persist/cleanup step's
  `GH_TOKEN`; never echoed in logs or reports. Rotation procedure in the
  Secret rotation section below.
- **Turso**: the `*_archive` tables are token-restricted like the rest of the
  database (`TURSO_AUTH_TOKEN`); `retention apply` is the only writer.

### Expiry / retention of archives

- `*_archive` tables: **never auto-dropped** (the durable archive of record).
- Archive-repo packages: one immutable commit per package, under
  `packages/<YYYY>/<MM>/`. Prune old packages only after confirming the rows
  are already in `*_archive` (verify with `retention status` + a spot check),
  and only in a deliberate operator action — never automatic.
- Actions diagnostic artifacts: 90-day retention (explicitly not a backup).

### Free-tier storage budget (1 GB) — evaluation

- **Turso free tier**: 1 GB database total (hot + archive). The hot tables
  are bounded to the 90-day window by retention; archives accumulate the
  pre-window rows. `retention status` / `retention apply` report
  `db_size` and `budget_ok`; a `BudgetOK=false` result warns (apply still
  succeeds — archival only reduces hot size, but a sustained overage means the
  window is too large for the tier).
- **Per-package estimate**: a package contains only the expiring rows of the
  three hot tables in one run, bounded by the 90-day window and the 500-row
  batch limit. In steady state the weekly package is a fraction of the hot
  set (only rows crossing the window that week); with ~3k ranked stories and
  a few hundred articles, expect low-MB packages, well under the cap.
- **Archive-repo cap**: the 1 GB shared org free tier applies to the private
  archive repo too. If persist fails because of size, apply is blocked
  (fail-closed); the remediation is pruning already-archived packages (above)
  or enlarging the tier. A push failure is the *safe* failure: no rows are
  deleted.
- **Remediation on overage**: shrink `HSC_RETENTION_DAYS` (fewer hot rows),
  prune archive-repo packages, or move to a paid tier. Documented alarm:
  `retention status` shows `budget_ok=false`.

### Recovery procedure (archive → hot)

1. **From the archive repo**: clone `HuddleScope/huddlescope-retention-archive`
   (needs org membership), locate the package under `packages/<YYYY>/<MM>/`,
   verify its `manifest.json` sha256, then restore:
   ```bash
   huddlescope retention import --package <pkg>.tar.gz
   ```
   Import is idempotent (INSERT OR REPLACE with stable primary keys); re-import
   duplicates nothing. The import runs against the configured backend
   (sqlite-file locally; Turso in production).
2. **From the in-Turso `*_archive` tables**: direct SQL `INSERT OR REPLACE`
   from `*_archive` back into the hot table for a known set of rows (manual,
   operator action).
3. **Tertiary**: a Turso Cloud backup taken before the import (see Turso
   backup/restore above).
4. If a restore must roll back, delete the restored rows by primary key (the
   package manifest lists per-table row counts) — or restore the database
   from the Turso Cloud backup taken before the import.

### Safety properties

- Packages contain **only** the three whitelisted hot tables — never sources,
  tokens, correction rules, or link tables.
- Import executes only `INSERT OR REPLACE` / `BEGIN` / `COMMIT` statements
  classified against the file's declared table; anything else aborts the
  import.
- The manifest pins `format` + `version: 1`; unknown formats or versions are
  rejected rather than guessed.
- Packages are portable: no absolute paths, no foreign keys, stable primary
  keys.
- **Window-boundary invariant (AC-3)**: only rows strictly older than the
  window are deletable. A row refreshed (`published_at` → now) between export
  and apply no longer matches the window and is not deleted; and because
  apply re-evaluates the window per batch in the same transaction as its
  delete, any deleted row is always present in `*_archive` first.
- **Concurrency (AC-3)**: a dedicated `concurrency` group per workflow
  (`huddlescope-retention`) serializes retention runs; per-batch
  archive-then-delete transactions + the publish gate (`--require-manifest`)
  + `verify-html` prevent an empty-site deploy if retention races a
  publication.
- **Rollback**: retention is stateless in Git; reverting the workflow change
  restores the prior behaviour. Packages already pushed to the private
  archive repo remain valid inputs to `retention import`.

## Correction rules: story lifecycle and aliases (issue #26)

Correction rules are stored overrides applied after clustering. Issue #26 adds
lifecycle and alias kinds alongside the existing split/merge kinds. Rules
persist in the `correction_rules` table (migration 007); the `kind` column is
untyped TEXT, so new kinds require **no schema migration**. Lifecycle rules
reference stories by their **stable slug** (carried in the `story_id` column),
not by group ID.

### Rule kinds

| Kind | `story_id` | `into_story_id` | `article_ids` | Effect |
|------|-----------|----------------|--------------|--------|
| `split` | group to split (group ID) | — | articles to remove | Re-partitions the cluster |
| `merge` | source group (group ID) | target group (group ID) | — | Folds source into target; records an alias |
| `archive` | story slug | — | — | Sets status to `archived` |
| `close` | story slug | — | — | Sets status to `closed` |
| `reactivate` | story slug | — | — | Sets status back to `active` |
| `alias` | target story slug | alias slug to record | — | Appends an explicit alias (representative-swap escape hatch) |

### Applying a lifecycle rule

1. **Determine the story slug.** The slug is the stable public identity, derived from the representative article's headline. Read it from the story page's `slug:` front-matter (e.g. `/stories/{slug}/`).
2. **Save the rule.** Use the `CorrectionRuleRepository` (`SaveRule`) with the appropriate kind. For `archive`/`close`/`reactivate`, set `StoryID` to the slug. For `alias`, set `StoryID` to the target slug and `IntoStoryID` to the alias slug.
3. **Verify.** The next `RunStoryPages` pass applies the rule. The story page will carry `status: "archived"` (or `"closed"`) front-matter and an archive banner; alias rules append to the `aliases:` front-matter and "Merged From" section.

### Slug validation

Lifecycle slugs are restricted to the `[a-z0-9-]` charset (the same charset
`ComputeStorySlugFromHeadline` emits). Slugs with uppercase, underscores,
slashes, or whitespace are rejected at `Validate()` time — this keeps them
path-safe and G306-safe.

### Known limitations

- **No undo of a merge.** Merging records an alias but does not re-split articles. To revert, you would need to manually re-seed the articles.
- **No undo of an archive automatically.** A `reactivate` rule restores `active` status but does not recreate removed articles.
- **Ambiguous slugs fail loudly.** If a lifecycle rule's slug matches more than one group's representative slug, `ApplyLifecycle` returns an error and the partition is left unmodified. This can occur after a split of a same-title group.
- **Alias cap.** Alias lists are capped at 20 entries (front-matter and body) to keep output bounded for very large merges.
- **Representative swap.** If a story's representative article changes (e.g. a new earlier-dated source arrives), the slug changes and the old slug is recorded as an alias automatically (via merge) or can be recorded explicitly (via `alias` rule). The merged page takes over the source's URL via Hugo-native `aliases:` front-matter.

## People extraction tuning (issue #264)

People shown on stories are extracted dynamically at export time; there is no
roster. A candidate is a 2-3 word capitalised name in a title or summary. It
is published when it has a strong signal in sentence-cased text (role prefix
such as `QB`/`coach`, team possessive such as `Titans' Cam Ward`, or a quote
attribution), or when at least `min_sources` distinct sources mention it.
Team names/cities (`conf/teams/`) and publication names
(`conf/sources/`) are never people.

To inspect or tune (read-only, needs Turso credentials):

```bash
huddlescope people report --config .env --limit 50        # most mentioned
huddlescope people report --config .env --rejected        # what is filtered out
```

Fix false positives by adding words to `people.stopwords` or full phrases to
`people.blocked_names` in `conf/entities.yaml`; merge variants with
`people.aliases`. No code change is needed. The quality gate is
`TestPeopleCorpusPrecision` (220 hand-labelled headlines,
`internal/domain/testdata/people_corpus.yaml`, precision >= 0.9).

## Topic tags and tag cloud tuning (issue #265)

Topic tags are one- or two-word terms extracted from headlines at export time
(after people, whose name words are never topics). A two-word term is
published when `min_stories` stories from `min_sources` sources use it; a
one-word term needs `min_stories_single` (frequent single words are mostly
verbs). The tag cloud ranks teams, people and topics by distinct stories
updated within `cloud_window`, capped per kind by `cloud_max`; topics must
also be trending (`min_trend`).

```bash
huddlescope tags report --config .env --published   # current topics
huddlescope tags report --config .env --limit 100   # candidates, incl. rejected
```

Tune the `tags` section of `conf/entities.yaml`: `stopwords` (never part of a
topic), `single_stopwords` (allowed in two-word topics only, e.g. "power" for
"power ranking"), `banned` (full terms) and `synonyms`. No code change needed.

## Team registry

The team registry is now stored in `conf/teams/` and loaded via
`config.TeamRegistry()`. The former database tables (`teams` and
`article_teams`) were orphaned and removed in migration 005 (HS-063).

The `ranking_snapshots` table retains a `team_id` column but it is now a plain
business key, not a foreign key to the teams table. This allows retention
archiving and backups to continue working without referencing the dropped
tables.

To view or interact with team data:
1. Inspect `conf/teams/` directly
2. Use the application's team registry API via `config.TeamRegistry()` in code
3. The ranking system uses team identity from the configuration, not the database

## Story indexes (issue #426 / DB-PERF-02)

Migration 023 persists the two indexes an operator created by hand during the
dedupe-scan incident and verifies them on every database open. It is
index-only: no table rebuild, no row rewrite, and no UNIQUE constraint (two
stories may still share a `dedupe_key`).

| Index | Serves |
|-------|--------|
| `idx_stories_dedupe_key` | the single `dedupe_key` identity lookup of a story upsert (`upsert.go`, issue #429) |
| `idx_stories_published_story_id` | the bounded list range filter and its `published_at DESC, story_id ASC` order |

On a database the operator already hotfixed with these exact definitions, the
migration is a no-op and the indexes are not rebuilt. The existing
`admission_quarantine` indexes are unchanged.

`MigrateDB` compares the live PRAGMA index metadata (columns, order,
direction, collation, uniqueness, partial) with the required definitions. If a
same-name index has a *different* definition, `CREATE INDEX IF NOT EXISTS`
would silently keep it, so the migration fails with the actual and required
definitions instead. The migration never drops or replaces an index; fix the
named index manually, then re-run:

```sql
-- Run only the statement for the index named in the error.
DROP INDEX IF EXISTS idx_stories_dedupe_key;
CREATE INDEX IF NOT EXISTS idx_stories_dedupe_key ON stories(dedupe_key);

DROP INDEX IF EXISTS idx_stories_published_story_id;
CREATE INDEX IF NOT EXISTS idx_stories_published_story_id ON stories(published_at DESC, story_id ASC);
```

Creating these indexes is a one-time cost proportional to the stories row
count. Their effect on billed reads is measured separately (DB-PERF-01); the
unbounded list still reads every visible story and only loses its temporary
sort. The `ingest_runs` last-success/attempt queries still scan + sort; that
table is small and bounded (~90 days), so no index is added here without
measured read evidence.

## Story upserts (issue #429 / DB-PERF-05)

Ingest persists each entry with one transaction per identity unit: one
indexed `story_key` lookup, a `dedupe_key` lookup only on a miss, and writes
by primary key only when a stored value would change. An identical replay of
a feed (or of a persisted group) performs point reads only: no stories,
articles, links or league-index writes. Links and the league index are
synchronised by set difference, so a missing derived row is repaired on the
next upsert of its story without touching the rest.

Expect one burst of `updated` counts on the first ingest after deploying
this change: rows whose columns had drifted from `story_data` (the former
story-key path never refreshed `title`, `summary`, `canonical_url`,
`headline`, `guid`) and rows stored with unsorted entities are rewritten once,
then replays are unchanged again. Semantics, the duplicate-key rules and the
before/after statement counts are in [story-upserts.md](story-upserts.md).

## Free-tier topology and cost review

HuddleScope is designed to run entirely on free tiers. Verified 2026-11-24
against the live deployment and official documentation:

| Component | Free-tier limit | Current usage | Notes |
|-----------|----------------|---------------|-------|
| Cloudflare Workers | Per `scheduler/wrangler.toml` comment (citing the Cloudflare limits page): 100k requests/day; 50 scheduled events/day | 48 cron triggers/day | Cron `7,37 * * * *` UTC. The 48/50 proximity is a **known exposure**: re-verify the current official free-plan scheduled-event limit (https://developers.cloudflare.com/workers/platform/limits/) before relying on it; if the limit is ≤48, reduce cron frequency or move off free tier (follow-up issue) |
| GitHub Actions | Standard GitHub-hosted runners in **public** repositories are free (this repo is public; https://docs.github.com/en/billing/managing-billing-for-github-actions/about-billing-for-github-actions) | ~5–10 minutes/run estimate × 48 runs/day | Estimates are estimates: measure with `gh run list` + run durations |
| GitHub Pages | 1 GB storage (GitHub Free plan) | ~690 MB measured 2026-12-19 (69% of the limit; see [issue #620](https://github.com/HuddleScope/huddlescope.github.io/issues/620)) | Static site only; verify in repo → Settings → Pages. The static build size and page-weight budgets are enforced in CI — see [performance-budgets.md](performance-budgets.md). **Known exposure**: the build grows ~52 KB per story toward the 1 GB hard limit; issue #620 tracks the reduction |
| Turso Cloud | Free database storage per Turso's current free plan (re-verify at https://turso.tech/pricing/) | <100 MB estimate | Check with `turso db info huddlescope` |

**Re-reviewed 2026-12-01 (issue #253, after the PUB-01..07 migration):** the
migration added no services and no paid tiers. Retiring `refresh-news.yml`
removes one forwarding run per cron tick (about 48 short runs/day). Measured:
about 1.3 GB of unexpired Actions artifacts (snapshot, binding, diagnostic and
site artifacts are kept for 7 days, retention packages for 90) and about
4.8 GB of Actions caches (the 10 GB per-repository cap evicts the least
recently used entries). Because the repository is public, standard-runner
minutes and artifact storage are free. The 500 MB artifact figure below only
applies if the repository becomes private. Re-measure with:

```bash
gh api "repos/HuddleScope/huddlescope.github.io/actions/artifacts?per_page=100" --paginate \
  --jq '[.artifacts[] | select(.expired==false) | .size_in_bytes] | add' | awk '{s+=$1} END {print s/1048576 " MB"}'
gh api repos/HuddleScope/huddlescope.github.io/actions/cache/usage
```

**Conclusion:** zero paid services are required by this configuration. The only
free-tier number that cannot be re-verified from the repository is the
Cloudflare scheduled-event limit (recorded above as a known exposure). No
`wrangler.toml` change is made here; if the official limit is lower than
48/day, file a follow-up issue to reduce cron frequency or upgrade the plan.

**Usage check commands** (repeatable):

```bash
# GitHub Actions: recent runs and their durations
gh run list -R HuddleScope/huddlescope.github.io --limit 50 --json databaseId,createdAt,displayTitle

# Turso storage
turso db info huddlescope

# Live site size (rough)
curl -s https://huddlescope.github.io/sitemap.xml | grep -c '<loc>'
```

**What degrades first** (and how to detect):
- Cloudflare Workers: Workers dashboard shows request count and scheduled-event
  count; if approaching the limits, trim sources or reduce cron frequency.
- GitHub Actions: usage visible in repo → Settings → Actions → Logs / billing
  dashboard; minutes are free for standard runners in public repos, but
  artifact storage (500 MB free) is the first thing to exhaust — the workflow
  uploads `web/public/` with `retention-days: 7`.
- Turso storage: `turso db info` or the Turso console; if approaching the free
  limit, archive old data (HS-041, implemented in the sqlite package).

## Free-tier monitoring

| Metric | Alert threshold | Location |
|--------|-----------------|----------|
| Turso storage | 900 MB | Turso Cloud console / `turso db info` |
| Cloudflare Worker requests | 90k/day | Cloudflare dashboard |
| GitHub Actions artifact storage | 400 MB of the 500 MB free allowance | GitHub billing dashboard |
| Data freshness | Ingest: Turso `ingest should-run --stale-after 90m`; Publication: HTTP fetch of deployed `data/heartbeat.json` `published_at` > 90 min | `heartbeat-check.yml` (Turso-backed + HTTP fetch, not checkout files) |

**Response to warnings**:
- Turso near limit: archive old data (HS-041, implemented in sqlite package) or review sources for trimming
- Cloudflare near limit: reduce cron frequency or trim sources
- Actions artifact storage near limit: lower `retention-days` on the site-build artifact

## Appendix: history

These sections record past migrations and the evidence collected for them.
They describe the system **as it was**, including workflows, files and
credentials that no longer exist. Do not follow them as current procedures.

### Timeline of the publication path

- **v0.1** (2026-11): `refresh-news.yml` ingested, exported and committed
  `web/data/*.json` to `main` with `SITE_DATA_PAT`. Incident #229
  ([root-cause-229.md](root-cause-229.md)) led to the publish gate.
- **PUB-01..07** (issues #247–#253, 2026-11/12): generated data left Git; the
  deployed manifest moved to Turso (`publish manifest get/put`, `publish gate
  --require-manifest`); retention moved to `retention.yml`; the workflow was
  renamed `publish-site.yml`; `refresh-news.yml` and `SITE_DATA_PAT` were
  retired. `TestWorkflowContract_NoLegacyPublicationPaths` keeps them out.
- **HS-PORT-01..09** (issues #157–#165): the legacy cron scripts were replaced
  by the unified CLI, a shared run history and a distributed ingest lease.
- **SNAP-01..09** (issues #450–#458, 2026-12): publication became a read-only
  consumer of immutable JSON snapshots in GHCR; the deploy binding in GHCR
  replaced the Turso manifest ([Publication safety contract](#publication-safety-contract)).
- **SNAP-10** (issue #459, in progress): removal of the legacy Markdown and
  database-driven publication code.

### Known issues (historical)

- **Fixed (#247, PUB-01):** `web/data/*.json` is no longer committed; the
  missing push step of #163 became irrelevant.
- **Fixed (#252, PUB-06):** retention is isolated in `retention.yml`, dry run
  by default, with a fail-closed persist step.
- **Fixed (#163):** the heartbeat check reads Turso and the live
  `data/heartbeat.json`, never checkout files.
- **Observed 2026-11-24:** the export wrote 0 stories while Turso held 3017
  ranked stories older than the 24 h lookback; the site showed the labelled
  empty state.

### Migrating an existing installation (pre-PUB setup)

Use this if the installation predates PUB-01..07: the Worker dispatches
`refresh-news.yml`, `SITE_DATA_PAT` exists, or `web/data/*.json` is
committed. Do the steps in order. **Nothing destructive happens before
step 4**, and steps 1–3 can be rolled back by redeploying the previous Worker
version (`npx wrangler deployments rollback`).

1. **Update `main`** to a revision that contains `publish-site.yml` and run a
   dry run: `gh workflow run publish-site.yml -R HuddleScope/huddlescope.github.io --ref main -f publish=false`.
   It must succeed.
2. **Redeploy the Worker** so it dispatches `publish-site.yml`:
   `cd scheduler && npm ci && npm test && npx wrangler deploy --dry-run && npx wrangler deploy`
   (or the *Deploy Cloudflare Worker* workflow with `validate_only=false`).
   `/ping` must return `status: ok`.
3. **Validate.** At the next two `:07`/`:37` UTC windows,
   `gh run list --workflow publish-site.yml` shows `workflow_dispatch` runs
   that succeed. Merge one frontend-only change and confirm that its
   `workflow_run` publication deploys. No new commits touch `web/data`, and no
   bot PRs are opened.
4. **Retire legacy pieces** (only after step 3):
   - delete `.github/workflows/refresh-news.yml` if it is still present;
   - `gh secret delete SITE_DATA_PAT -R HuddleScope/huddlescope.github.io`,
     then revoke the PAT on github.com;
   - close any open site-data PRs and delete their branches;
   - `git rm --cached web/data/*.json` if they are still tracked (PUB-01);
   - on every Pi/VPS: install the current release and leave
     `HSC_PUBLISH_SITE_DATA` unset (`auto`).

**First-time setup** (no prior installation): follow "Initial provisioning"
below, then step 3 above.

### Validation evidence (issue #253)

Recorded 2026-12-01 for the cutover in this repository:

- Worker redeployed from `main` at 2026-12-01T10:51Z (version
  `8b0e1686-3432-45ed-bf5b-8257e5dff11d`); the last legacy `refresh-news.yml`
  dispatch was
  [46628391289](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/46628391289)
  (10:37Z).
- Scheduled `publish-site.yml` publications dispatched directly by the
  Worker (gate `allow` → Pages deploy → manifest recorded in Turso):
  [46642990412](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/46642990412) (12:07Z) and
  [46647928621](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/46647928621) (12:37Z), both on `23a71be`.
- Frontend-only merge published through `workflow_run` with no
  generated-data commit or PR: #293 (a template plus a fixture) →
  [46640363762](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/46640363762) (11:50Z, deployed).
- Outage observed during the cutover: #292 broke the production build
  (relative story canonicals), and runs
  [46630973629](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/46630973629), [46633323708](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/46633323708) and
  [46638183216](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/46638183216) failed in the build job. The deploy job was
  skipped each time, and the last-good Pages deployment stayed live. The fix
  (#293) recovered publication with its first CI-triggered run.
- `SITE_DATA_PAT` repo secret deleted (`gh secret list` no longer shows it).
  No workflow references it (`TestWorkflowContract_NoLegacyPublicationPaths`).
- No generated-data commits on `main` since PUB-01:
  `git log origin/main --since=2026-11-27 -- web/data` is empty, and no
  data branches or PRs remain (`git ls-remote --heads origin`).
- Other outage modes (Turso down, empty export, superseded candidate,
  failed deploy) are covered by the release-gate and publication-contract
  tests (`docs/release-gate.md`, "Publication safety contract"). No live
  drill of those modes was run for this issue.

### Migrating from the legacy cron scripts (HS-PORT-09)

HuddleScope used to run news ingestion as a series of shell/cron steps
(`publish-site.yml` dispatching ad-hoc scripts, per-feed curl fetches, a
separate score/rank script, and a hand-rolled "is it fresh?" check). Issue #165
(HS-PORT-09) consolidates all of that into the unified `huddlescope` CLI. The
legacy steps map onto CLI commands as follows;

| Legacy step (cron script)                        | Unified CLI command                              | Notes |
| ------------------------------------------------ | ------------------------------------------------ | ----- |
| Fetch all RSS feeds (per-feed `curl` + parse)    | `huddlescope ingest run --mode primary`          | The runner fetches every enabled source through the registry; a per-feed failure is non-fatal (the run is `partial`, not `failed`). |
| "Is the data fresh yet?" ad-hoc check            | `huddlescope ingest should-run --output json`    | Prints `{should_run, reason, last_successful_ingest_at}`; the reason is `never_succeeded`, `stale`, or `fresh`. Exit 0 either way; non-zero only on a DB query error (fail closed). |
| Record the run outcome / last success            | (automatic during `ingest run`) + `huddlescope ingest status` | Every run is recorded in the shared `ingest_runs` table; `ingest status` reads the last attempt/success from the shared source of truth. |
| Score + rank stories                             | (inside `export run`)                            | Since issue #428 ingest is ingestion-only; clustering, scoring and ranking run once per export, from one read of the content window. |
| Export homepage.json + story pages               | `huddlescope export run`                         | Reads the stored snapshot and publishes `web/data/homepage.json`, `web/data/sources.json` (every configured feed, issue #408) + story pages. `--dry-run` previews without committing. |
| Write heartbeat.json                             | (automatic during `ingest run`)                  | `heartbeat.json` + `feeds.json` are written to the workspace when `HSC_PUBLISH_SITE_DATA=true` (`publish-site.yml` sets this and ships them in the snapshot artifact; nothing is committed; a Pi/VPS leaves it unset). |
| Heartbeat staleness gate (`heartbeat-check.yml`) | `huddlescope heartbeat check --file … --stale-after 90m` | Exit 1 if stale; a missing file is a clean exit 0 (first run). |
| Distributed mutual exclusion (one ingester)      | (automatic during `ingest run`)                  | The runner holds a shared `ingest_lease` (fenced, server-side time). `--mode backup` re-checks freshness before AND after acquiring the lease (TOCTOU-safe). |
| Validate config                                  | `huddlescope config check`                       | Validates and prints the resolved config (no network). |

The current commands are in [Command reference](#command-reference).

### Recovery: controlled cut and rollback (HS-PORT-09)

This is the procedure for switching the production host from the legacy cron
pipeline to the unified CLI (the "cut"), and the rollback if the cut goes
wrong. The cut is **controlled**: the legacy pipeline keeps running (read-only)
until the CLI's first run is verified healthy, and rollback is a one-line cron
change plus a heartbeat check.

#### Pre-cut checklist

1. **Snapshot the legacy state.** Record the last successful legacy run and the
   current committed `web/data/heartbeat.json`:
   ```bash
   cp web/data/heartbeat.json /tmp/heartbeat.before-cut.json
   gh run list -R HuddleScope/huddlescope.github.io --workflow publish-site.yml --limit 1 --json databaseId,url
   ```
2. **Verify the CLI against the same config.** Build and smoke the binary with
   the production `.env` (no network side effects from `config check`):
   ```bash
   make build
   ./dist/huddlescope config check     # must exit 0 against the production config
   ```
3. **Run the offline e2e matrix** to confirm the binary + failover paths are
   green on this build:
   ```bash
   make e2e                            # binary suite + 8 failover scenarios, offline
   ```
4. **Confirm the storage backend is shared and non-memory** (`turso` in
   production): `HSC_STORAGE_BACKEND` must be `turso` (or `sqlite-file` for a
   single shared file), and `TURSO_DATABASE_URL` / `TURSO_AUTH_TOKEN` present.
   `huddlescope config check` fails closed otherwise.
5. **Stakeholder sign-off** (the "two-host cut" needs an operator on the
   standby host): confirm who holds the production `.env` and the Turso tokens.

#### The cut (steps a–i)

The cut is a sequence of controlled steps. Each step is independently
verifiable; stop and roll back (below) if any step fails.

| Step | Action | Verification |
| ---- | ------ | ------------ |
| **a** | On the primary host, **disable the legacy cron** (do not delete it yet — keep it for rollback): `sudo systemctl stop huddlescope-cron && sudo systemctl disable huddlescope-cron` (or comment out the crontab entries). | `systemctl is-active huddlescope-cron` reports `inactive`. |
| **b** | Install the unified binary: `make build` (or copy `dist/huddlescope` from a release). | `./dist/huddlescope version` prints the stamped version + revision. |
| **c** | Point the host's config at the shared storage backend: set `HSC_STORAGE_BACKEND=turso`, `TURSO_DATABASE_URL`, `TURSO_AUTH_TOKEN`, `HSC_ENV=production`, `HSC_RUNNER_ORIGIN=<raspberry\|vps>`. | `./dist/huddlescope config check` exits 0 and shows `turso`. |
| **d** | Do a **dry-run freshness read** to confirm the CLI sees the shared run history: `./dist/huddlescope ingest status --output json`. | The `state` is `healthy`/`degraded`/`unknown` (not a DB error). |
| **e** | Run the **first CLI ingest**: `./dist/huddlescope ingest run --mode primary`. | Exit 0; `Ingest committed successfully`; a new `ingest_runs` row appears. |
| **f** | Verify the **heartbeat** was published: after the next `publish-site.yml` run, `curl -s https://huddlescope.github.io/data/heartbeat.json`, or check the run log. | `status` is `ok` (or `partial` with a known failing feed); `published_at` is fresh. |
| **g** | Run the **heartbeat gate**: `./dist/huddlescope heartbeat check --file web/data/heartbeat.json --stale-after 90m`. | Exit 0 (not stale). |
| **h** | (If two hosts) On the **standby host**, run `./dist/huddlescope ingest run --mode backup` to confirm it correctly **skips** when the primary is fresh: it must print "Ingest skipped" and exit 0 without fetching. | Exit 0; `ingest status` shows a `skipped_fresh` row from the standby origin. |
| **i** | **Enable the new cron** for the CLI: schedule `./dist/huddlescope ingest run --mode primary` (primary host) and `--mode backup` (standby) at the same cadence the legacy cron used. | `systemctl is-active huddlescope-unified` (or the new crontab entry) reports `active`; a `should-run` check confirms the cadence. |

#### Rollback

Rollback is the inverse of the cut and is safe at any point before the legacy
cron is deleted:

1. **Disable the new CLI cron** (stop the unified service / remove the crontab
   entry).
2. **Re-enable the legacy cron** (the one disabled in step a): `sudo systemctl
   enable huddlescope-cron && sudo systemctl start huddlescope-cron`.
3. **Verify the legacy pipeline resumed**: dispatch a legacy refresh and confirm
   the committed `web/data/heartbeat.json` updates and the heartbeat gate passes:
   `./dist/huddlescope heartbeat check --file web/data/heartbeat.json --stale-after 90m`.
4. **Compare against the pre-cut snapshot** (`/tmp/heartbeat.before-cut.json`) to
   confirm the rollback restored the expected state.
5. Only after the rollback is verified **and** the root cause of the cut failure
   is understood, re-attempt the cut (or keep the legacy pipeline indefinitely —
   the CLI is additive; nothing is lost by rolling back).

**What is NOT lost on rollback.** The unified CLI writes to the *same* shared
storage (Turso / `ingest_runs` / `ingest_lease`) the legacy pipeline reads, and
it never mutates the committed site files outside the normal publish path. A
rollback therefore reverts to the legacy pipeline's behavior without data loss;
the only divergence is that the CLI's run-history rows remain in the shared DB
(visible via `ingest status`) — harmless.

#### Evidence template (fill in after each cut attempt)

```
Cut date (UTC): 2026-11-25T15:00:00Z
Operator: <name>
Build: huddlescope version <v> (commit <sha>)
Primary host: <raspberry|vps>  Standby host: <raspberry|vps>
Step a–i results: PASS / FAIL (list any FAIL)
First CLI ingest run_id: <run-id>   status: ok|partial|failed
Heartbeat gate: exit 0 (not stale) / exit 1 (stale)
Standby backup skip: skipped_fresh confirmed / not confirmed
Outcome: CUT COMPLETE / ROLLED BACK
Rollback reason (if any): <root cause>
```
