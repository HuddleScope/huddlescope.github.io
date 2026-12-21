# Turso usage sources and the read-consumption telemetry model (DB-PERF-07a)

Split from [#431](https://github.com/HuddleScope/huddlescope.github.io/issues/431)
(DB-PERF-07). Implements
[#531](https://github.com/HuddleScope/huddlescope.github.io/issues/531).
Builds on the audit in
[db-perf-01-turso-row-audit.md](db-perf-01-turso-row-audit.md) (#425).

This document records **which Turso usage surfaces exist, what each one
actually reports, and how the adapter in `internal/usage/` turns them into an
honest telemetry model.** It is the investigation deliverable for DB-PERF-07a;
the budget engine (07b), alerting (07c), degradation (07d) and stress tests
(07e) build on it.

## Why this exists

The December 2026 quota incident (#425) exhausted the plan's monthly read
quota because the pipeline read far more rows than the plan allowed, with **no
visibility into consumption until the quota was gone**. `turso db inspect`
reported ~402M rows read against a 500M monthly quota at the time of the audit.
The fix is not only cheaper queries (#426, #430, #432) — it is also *knowing
how much is left* before it is too late, which is what this ticket provides.

The honesty rules below come straight from #431 and constrain every part of the
design:

- **Never fabricate billed counts.** A metric with no data is `unavailable`,
  never `0`.
- **Never scrape credentials or the dashboard.**
- **Never run costly full-table `COUNT(*)` as telemetry.**
- **Distinguish observed / estimated / stale / unavailable.**
- **Billed row reads are not storage, not sync bytes, not statement counts.**

## Usage surfaces investigated

### 1. `turso` CLI — `turso db inspect` (chosen)

The `turso` CLI (v1.0.34 at the time of writing) exposes a `db inspect`
subcommand (alias `usage`) that reports consumption for a database:

```
turso db inspect <database>            # aggregate summary
turso db inspect <database> --verbose  # summary + per-location table
turso db inspect <database> --queries  # per-statement rows read/written
```

Observed output shapes (captured verbatim into
`internal/usage/testdata/` so the parser is tested against real output):

```
Total space used: 96 MB
Number of rows read: 402019743
Number of rows written: 565484
Embedded syncs: 36 MB
```

`--verbose` adds a per-location table (`LOCATION / TYPE / INSTANCE NAME / ROWS
READ / ROWS WRITTEN / TOTAL STORAGE / BYTES SYNCED`). `--queries` adds a
per-statement table with `QUERY / ROWS WRITTEN / ROWS READ` columns; the SQL
text wraps across multiple lines and is indented.

**What it reports:** aggregate rows read, rows written, storage used, embedded
sync bytes, and (with `--queries`) rows read/written per statement.

**What it does *not* report:** per-statement **latency** and per-statement
**call/execution counts**. Those appear only in the web dashboard's "Top
Queries" view, which is off-limits for scraping (#431). The adapter therefore
exposes per-statement *rows* and *statement text* and deliberately leaves
latency/call counts unset rather than inventing them. Application-side
instrumentation is the honest path to latency, and is left to a follow-up.

**Authentication:** `turso db inspect` authenticates at the *platform* level
using the CLI's own login state (`turso auth`). The adapter never sees, stores,
or scrapes this credential — it only shells out to the CLI and parses stdout.

### 2. Turso platform API (not used — endpoint unverified)

The CLI help states that API tokens "can be used to implement automations with
the turso CLI or the platform API," implying an HTTP platform API exists.
However, the endpoint and its usage-metrics schema could **not** be verified
from public documentation during this investigation (the docs root returned
404 and searches surfaced unrelated products). Rather than guess an endpoint —
which would risk silently reporting wrong numbers — the adapter uses the CLI,
whose output format is confirmed and captured as test fixtures. If a
least-privilege HTTP endpoint is later verified, it can be added as another
`UsageSource` without touching the telemetry model.

### 3. Web dashboard (off-limits)

The dashboard shows richer metrics (per-query call counts, latency, burn-rate
charts) but reading it requires scraping an authenticated session, which #431
prohibits. It remains the human operator's reference, not a programmatic source.

### 4. Operator-provided and application proxies (fallbacks)

Because the CLI requires a platform-authenticated `turso` binary that is not
guaranteed to be present in every deployment, the model also supports:

- **Operator-provided usage** (`OperatorSource`): a JSON file an operator fills
  in from the dashboard or CLI when automated polling is unavailable. Values are
  marked *observed* (manually relayed); omitted fields are *unavailable*, never
  zero.
- **Application proxies** (`ProxySource`): the pipeline's own counters (e.g. the
  `storyReads` counter in `internal/application`). These are clearly labelled
  *estimated* — they undercount total billed reads because they only track
  instrumented statements — so they are never confused with provider-billed
  counts.

## Credentials and least privilege

The existing storage adapter authenticates with a **database-level** token
(`TURSO_DATABASE_URL` + `TURSO_AUTH_TOKEN`, via libsql). Billing/usage metrics
are **org/platform-level**, so a database token is not the right credential for
them.

The least-privilege credential for a usage source is a **platform API token**
minted with `turso auth api-tokens mint`. These tokens are revocable,
non-expiring, and "authenticate holders as the user who created them." The
operator should mint a dedicated token scoped to the minimum needed and
configure the `turso` CLI to use it (via `turso auth` / a config directory
passed with `-c`). **The adapter holds no credential of its own** — it inherits
whatever the CLI is configured with, so rotation and revocation stay entirely
with the operator.

## Billing interval and quota (context)

Usage is metered against plan limits that reset on a provider-defined schedule.
The operator reported (Dec 2026, **unverified** against provider docs) limits of
~500M rows read, ~10M rows written, ~3 GB sync and ~5 GB storage per billing
period, with the next reset on January 1, 2027. These figures are *context*,
not code constants: the budget engine (07b) must compute remaining budget from
the **actual remaining time** until reset plus a safety reserve, and must never
hardcode a reset date.

Note also that different surfaces can disagree: the Dec 8 dashboard reported
~52.89 MB storage while the Dec 15 CLI reported 96 MB (storage grows over time,
and surfaces may round differently). This is exactly why every metric in the
model carries a **source** and a **timestamp**.

## The telemetry model (`internal/usage`)

| Concept | Purpose |
|---------|---------|
| `Confidence` | `unavailable` (zero value — never silently zero), `estimated`, `stale`, `observed` |
| `MetricKind` | `rows_read`, `rows_written`, `storage_bytes`, `sync_bytes` — each with a unit |
| `Metric` | value + confidence + source + `ObservedAt` timestamp |
| `Metric.Effective(now, maxAge)` | downgrades observed/estimated to `stale` when too old |
| `QueryStat` | per-statement rows read/written + normalized statement text |
| `Snapshot` | a point-in-time view from one source (metrics + optional per-statement stats) |
| `UsageSource` | `Name()` + `Fetch(ctx)`; must not fabricate values |

### Sources

| Source | `Name()` | Confidence | Backing |
|--------|----------|------------|---------|
| `TursoSource` | `turso-cli` | observed | `turso db inspect` subprocess (per-call bounded timeout) |
| `OperatorSource` | `operator` | observed (manual) | JSON file |
| `ProxySource` | `app-proxy` | estimated | application counters |

### Bounded, low-frequency polling

`Poller` wraps any `UsageSource`:

- It re-fetches at most once per `Interval` (default 15 min), so telemetry
  polling itself stays cheap and cannot meaningfully consume quota.
- It caches the last good snapshot. **On a fetch failure it returns the cached
  snapshot together with the error**, so callers keep reasoning about the last
  known values (which are stale) instead of treating unknown usage as zero.
- `Cached()` exposes the last good snapshot without contacting the source.

`Poller` is safe for concurrent use.

## Reproducing the measurements

The captured fixtures were produced with (read-only, bounded):

```sh
turso db inspect nfl-news > internal/usage/testdata/inspect-summary.txt
turso db inspect nfl-news --queries > internal/usage/testdata/inspect-queries.txt
```

`turso db inspect` is a metadata call; it does not scan user rows, so polling it
is cheap. It is **not** a full-table `COUNT(*)` and does not violate the
"no costly counts" rule.

Run the package tests with:

```sh
go test ./internal/usage/
```

## Follow-ups

- **07b (#532):** budget engine — quotas, targets, safety reserve, cadence and
  60/75/90% thresholds, computed from actual remaining time.
- **07c (#533):** expose usage/budget status via CLI/log/heartbeat with
  deduplicated burn-rate and predicted-exhaustion alerts; no secrets.
- **07d (#534):** opt-in budget degradation and schedule coordination.
- **07e (#535):** stale/failed-telemetry handling and quota-stress simulation
  tests; post-hotfix reporting that does not claim the 2M/day target was met.
- ~~Wire `ProxySource` to the live `internal/application` counters and add
  application-side per-statement latency instrumentation~~ — **done** in the
  parent-ticket follow-up below.

## Application-proxy wiring and statement latency (parent #431 follow-up)

The last follow-up above is now implemented. It closes the remaining scope
item of [#431](https://github.com/HuddleScope/huddlescope.github.io/issues/431)
("expose aggregate per-command/run statements, latency, returned rows … and
support … clearly labeled application proxies").

### Application-side statement instrumentation

`internal/application` now aggregates the statements it explicitly
instruments — the bounded working-set loads
(`publishableStories`, `beginIngestMemory`), the scoped list fallback and the
generation commit (`commitIngestBatch`) — into a `StatementStats` record:
statement count, rows returned, rows written, summed wall time and slowest
statement (`Application.Consumption()`).

The honesty rules apply verbatim:

- These are application-side counters and wall-clock latencies, **never
  provider-billed counts**: they cannot see other processes, exports, the
  provider's overhead, so they undercount billed reads.
- Only **successful** statements are recorded; a failed statement's rows are
  unknown and are never invented — the failure surfaces through the run's
  error path.
- Latency is wall time measured around the repository call in this process;
  it says nothing about the provider's internal latency.

The aggregates are exposed per run: an `app telemetry (estimated)` line in
the ingest run log, an `app_telemetry` object in the JSON run log
(`statements`, `rows_read`, `rows_written`, `latency_total_ns`,
`latency_max_ns`; omitted when no statement ran) and the same object in the
export summary.

### ProxySource wired to the live counters

The budget pipeline (`internal/runner`) now wires `ProxySource` to the live
`Application.Consumption()` counters — but only as an **explicit opt-in**
and only when no operator-provided usage file is configured:

```yaml
# conf/read-budget.yaml
usage:
  app_proxy:
    enabled: true
```

- **The operator file stays the preferred source** even when the proxy is
  opted in: it reflects the provider's billed window total across all
  consumers. The proxy is a fallback for deployments that have no usage
  file, not a replacement.
- Without the opt-in (or without live counters — the Step 0 pre-check, the
  `usage` CLI and the site-data re-projection run without an application),
  a missing usage file still means "no usage source": an undercounting
  estimate is **never substituted silently**.
- Every surface carries the provenance: the run-log line and the heartbeat
  budget section report `metric=app-proxy@…(estimated)`; the metric can
  never be confused with an observed reading.
- **Zero observed activity is Unavailable, never an estimated zero**:
  a process that has not instrumented a statement yet knows nothing about
  consumption, so `ProxySource.Fetch` reports `unavailable` metrics and the
  budget applies the operator-defined telemetry fallback (#535) instead of
  treating the missing data as zero.

Enabling the proxy never changes billing, never enables paid overages and
never upgrades a plan; it only changes where the budget numbers come from.

### Verification

- `internal/application/consumption_test.go`: aggregation, copy semantics
  and the working-set row sum.
- `internal/usage/proxy_test.go`: zero-activity Unavailable, partial
  activity Estimated.
- `internal/config/readbudget_test.go`: the `usage.app_proxy` block
  (absent / opt-in / opt-out).
- `internal/runner/budget_test.go`: the proxy drives the status with
  `app-proxy`/`estimated` provenance; the operator file wins when both are
  configured; no silent substitution; zero activity warns instead of
  reporting zero; the JSON run log carries `app_telemetry`.
