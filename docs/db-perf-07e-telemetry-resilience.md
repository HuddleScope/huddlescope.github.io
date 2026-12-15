# Budget telemetry resilience and quota-stress simulation (DB-PERF-07e)

Split from [#431](https://github.com/HuddleScope/huddlescope.github.io/issues/431)
(DB-PERF-07). Implements
[#535](https://github.com/HuddleScope/huddlescope.github.io/issues/535).
Builds on the telemetry model in
[db-perf-07a-turso-usage-sources.md](db-perf-07a-turso-usage-sources.md)
(#531), the budget engine in
[db-perf-07b-read-consumption-budgets.md](db-perf-07b-read-consumption-budgets.md)
(#532), the exposure/alerts in
[db-perf-07c-budget-exposure-alerts.md](db-perf-07c-budget-exposure-alerts.md)
(#533) and the degradation layer in
[db-perf-07d-budget-degradation.md](db-perf-07d-budget-degradation.md)
(#534).

This document describes the **telemetry resilience** layer: how the budget
system behaves when the usage metric is stale, failed or missing, the
operator-defined fallbacks, the burn-rate guard against partial-day
extrapolation, the single-evaluation-per-cycle invariant, the quota-stress
simulation suite, and the post-hotfix usage report required by the issue.

The core rule: **unknown usage is never treated as zero.** An unavailable
metric omits every budget surface; a stale metric keeps using the last known
reading with honest provenance; a missing metric never fabricates numbers.

## Why this exists

DB-PERF-07a–07d made the budget observable, alertable and actionable — but
each of those surfaces assumes the usage metric *exists*. The December 2026
incident (#425) was a telemetry-adjacent failure: the operator learned about
quota exhaustion from the billing dashboard, not from the pipeline. If the
usage source itself fails (file missing, permission denied, metric absent),
the pipeline must not:

- treat the missing reading as zero consumption (the budget would look
  infinite and every guard would silently disable itself);
- extrapolate a burn rate from a 30-minute spike (partial-day observations
  would drive schedule decisions — "overly aggressive auto-scheduling");
- discard a usable stale reading just because a fresher fetch failed; or
- double-count an observation, which would zero the burn rate of every cycle
  that runs (a real bug this issue's simulations caught — see
  [Single evaluation per cycle](#single-evaluation-per-cycle)).

## Configuration

Telemetry resilience is a nested, **opt-in** block inside the same budget
policy file (`HSC_READ_BUDGET_FILE`, `conf/read-budget.yaml`, template in
`conf/read-budget.example.yaml`). There is no new file and no new
environment key:

```yaml
telemetry:
  retries: 2            # additional attempts after the first failed/stale fetch
                        # (must be in [0, 5]; a typo cannot unbound the retries)
  retry_delay: 2s       # pause between attempts (must not be negative)
  stale_after: 12h      # metric older than this is stale and the fetch is
                        # retried; defaults to the rolling window length when
                        # absent; explicit 0s disables the staleness check
  on_unavailable: warn  # warn (default) | defer | skip
```

The block is parsed and validated even when the budget policy is disabled
(a malformed value still fails at config load — a typo never stays latent),
but it changes no behaviour unless `enabled: true`. The `defer` and `skip`
fallbacks are **independent opt-ins**: they do not require the `degradation:`
block (#534) to be enabled.

## Unavailable vs stale vs fresh

`fetchUsageWithRetries` (`internal/runner/budget.go`) classifies every fetch:

| State | Meaning | Handling |
| --- | --- | --- |
| fresh | `rows_read` observed within `stale_after` | used directly |
| stale | `rows_read` older than `stale_after` | retried once more (an operator updater may land a fresh reading mid-window); the last known reading is **kept and used**, with a visible warning and `stale` provenance |
| unavailable | fetch failed on every attempt, or the snapshot carries no usable `rows_read` | the operator-defined fallback applies after bounded retries |

Two invariants:

1. **Stale is not unavailable.** Stale data is real data, just old. The
   budget math keeps using it (`Warning: usage metric is stale (observed
   …); budget math uses the last known reading`), the heartbeat reports
   `metric_confidence: stale`, and — even under `on_unavailable: skip` — the
   cycle runs. Being aggressive about stale data would itself be a bug.
2. **A stale reading beats a later fetch error.** If attempt 1 yields a
   usable (even stale) snapshot and attempt 2 fails, the snapshot is used:
   usable data is never discarded by a subsequent failure.

## The fallbacks (`on_unavailable`)

When the metric is unavailable after bounded retries:

| Fallback | Cycle behaviour | Surfaces |
| --- | --- | --- |
| `warn` (default) | runs normally (pre-#535 behaviour) | visible warning; **no budget section on any surface** — no numbers are invented |
| `defer` | runs; non-essential work deferred | run-log/heartbeat marker `budget degradation: active (telemetry_unavailable)`; export defers media preparation while still building the essential snapshot artifact |
| `skip` | cycle skipped before any fetch | `skipped_budget` run, reason `telemetry_unavailable`; last-known-good site preserved; no overage enabled |

The skip message is explicit:
`Ingest skipped (budget): usage telemetry unavailable after bounded retries;
last-known-good site preserved, no overage enabled`.

No fallback ever fabricates a number: the `warn` path omits the heartbeat
budget section entirely (there is nothing truthful to put in it), and the
skip path publishes nothing. Alerts, payloads, state files and run-log budget
fields carry budget numbers, times and telemetry provenance only — never
credentials (tests assert the absence of `token`/`secret`/`password`/`auth`/
`dsn` in every surface).

## The burn-rate guard (`MinBurnSpan`)

`budgetalert.MinBurnSpan = time.Hour` (`internal/budgetalert/burn.go`): a
burn rate derived from an observation span shorter than one hour reports
`ok=false` and drives **nothing**. A 30-minute spike of +500K reads would
extrapolate to ~24M reads/day if short spans were trusted — the guard keeps
partial-day observations from triggering deferral or skipping. Span-free
signals (consumed totals, remaining allowance, level alerts) stay fully
available; only the *rate* is withheld until the span is trustworthy.

## Single evaluation per cycle

Issue #535's simulations caught a real bug on `main`: when the Step 0
budget pre-check ran (degradation enabled, or `on_unavailable: skip`), the
reporting phase **re-evaluated** the budget after the pipeline. The second
evaluation re-loaded the alert state — which Step 0 had already updated with
this cycle's observation — so:

- the burn rate was recomputed against the cycle's own reading (zero span →
  `burn=0/day`), silently emptying the projection in the run log and the
  heartbeat of every executed run; and
- the alert state machine re-ran against its own output: alerts fired by
  Step 0 were marked as fired but never printed (Step 0 only prints on the
  skip path), so level/exhaustion alerts were silently consumed.

The fix: the budget is evaluated **exactly once per cycle**. Step 0 runs the
full evaluation (fetch, compute, alert state machine, observation persist)
and the reporting phase reuses that evaluation, re-deriving only the status
with the run's pipeline attribution (`PipelineReads`) — nothing is re-fetched,
re-alerted or re-persisted. Paths without a pre-check (the export
re-projection) keep the single full evaluation they always had.

## Quota-stress simulation suite

`internal/runner/quota_stress_test.go` simulates the full DB-PERF-07 chain
on real runners with real (temporary) usage files, alert state and run
repositories — no mocks of the budget logic itself:

| Scenario | Contract proven |
| --- | --- |
| missing telemetry (`warn`) | cycle runs, warning visible, **no budget numbers invented** (heartbeat carries no budget section) |
| permission denied (`skip`) | cycle skipped before any fetch; last-known-good run and heartbeat untouched; `skipped_budget` recorded |
| missing `rows_read` (`defer`) | cycle runs with the degradation marker; export defers media but still builds the essential artifact |
| stale telemetry | retried, warned, last known reading kept with `stale` provenance; never triggers the unavailable fallback — even under `skip` |
| high-burn arc (5 cycles) | no rate from a 30-min span; exhaustion **early-warning alert** fires the moment the projection shows exhaustion (defer cycle); exhausted cycle skips with the level alert escalated to critical and the exhaustion alert deduplicated (once per window); operator correction restores normal cadence automatically (nothing is sticky) |
| billing-window reset | level alerts re-arm per window — the same consumption warns once per window, not once per cycle and not once ever |
| primary source failure | every fetch failing is reported honestly (run record, heartbeat errors); budget telemetry is independent of the feed outage and keeps carrying the real reading; a budget skip afterwards does not erase the failure history |

The last-known-good site is preserved at every constrained step: skips publish
nothing, deferrals still commit the essential artifact, and `LastSuccess`
moves only on real success-class runs.

## Post-hotfix usage report (required by #535 AC-4)

All figures below come from **read-only** `turso db inspect` runs against
`nfl-news` (primary location `aws-eu-west-1`); no dashboard was scraped and
no credentials were touched.

| Observation | Timestamp (UTC) | Rows read | Rows written | Storage |
| --- | --- | ---: | ---: | ---: |
| #425 audit baseline (DB-PERF-01) | 2026-12-15 (exact time not recorded) | 401,821,741 | 564,734 | 96 MB |
| #535 measurement | 2026-12-15T13:42:50Z | 402,613,559 | 570,252 | 98 MB |

**Observed same-day delta:** +791,818 rows read between the two 2026-12-15
measurements. Both figures are database-level cumulative totals from the same
inspect surface in the same billing period, so the subtraction is same-scope
and legitimate — unlike the 2026-12-08 incident figure (393.93M / 500M),
which is an **organization-level** total of unknown interval and is *not*
subtracted from these (the #425 audit warns against exactly that error).

**What can and cannot be claimed:**

- The exact interval between the two measurements is not recorded, so the
  delta **cannot be converted into a precise daily rate**. It includes all
  database activity (ingest, exports, snapshots, manual runs), not only the
  30-minute pipeline.
- **The 2M rows/day target is not confirmed as achieved.** No multi-day
  observation window has been measured yet; the same-day delta is consistent
  with consumption well below the target, but consistency is not measurement.
  The target will be confirmed only by consecutive daily `rows_read`
  observations through the operator-provided usage file (`internal/usage`),
  once the budget policy is deployed.
- **Does the 30-minute cadence fit within budget?** Enforcement is **not
  currently active in production**: the budget policy, degradation and
  telemetry blocks are all opt-in and no operator-configured
  `conf/read-budget.yaml` has been observed. Conditional on the operator-
  reported billing boundary (500M cap, reset 2027-01-01 — unverified):
  ~97.4M rows remained with ~16.4 days to reset at the time of measurement,
  i.e. an allowable ~5.9M rows/day. The observed same-day increment (+791,818
  over an unknown interval of the same day) is far below that allowance if
  extrapolated over a full day, and the post-index query plans (dedupe family
  at 4,990 rows, #425 audit) removed the incident-era consumption pattern.
  On that basis the 30-minute cadence **appears to fit** — but this is a
  conditional estimate, not a measurement, and the billing boundary must be
  confirmed against the dashboard before it is used for budgeting.
- **Temporary mitigations** (available today, all opt-in): deploy
  `conf/read-budget.yaml` with `enabled: true` to activate the allowance
  math; enable `degradation:` to defer/skip under constraint (#534); set
  `telemetry.on_unavailable: skip` for the most conservative telemetry
  posture (#535). The dispatcher cadence (`7,37 * * * *`, 30-minute) is
  unchanged by this issue — no automatic schedule changes are made by the
  budget system, only the documented opt-in deferral/skip behaviour.

## Verification

- `internal/readbudget/telemetry_test.go`: defaults, validation bounds,
  explicit-zero staleness disable.
- `internal/config/readbudget_test.go`: telemetry parsing, defaults
  substitution (`stale_after` → rolling window), validation failures at load
  time, inertness without the policy, example-file conformance.
- `internal/runner/telemetry_test.go`: bounded retries (fresh, recovering,
  exhausted, zero-retry), missing `rows_read`, stale-then-fresh precedence,
  and the `warn`/`defer`/`skip` fallback mapping.
- `internal/runner/quota_stress_test.go`: the simulation suite above.
- No secret material appears in any alert payload, state file, heartbeat
  field, degradation marker or run-log budget field (asserted by tests).