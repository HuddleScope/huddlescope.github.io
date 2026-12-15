# Read-consumption budgets computed from actual remaining time (DB-PERF-07b)

Split from [#431](https://github.com/HuddleScope/huddlescope.github.io/issues/431)
(DB-PERF-07). Implements
[#532](https://github.com/HuddleScope/huddlescope.github.io/issues/532).
Builds on the telemetry model in
[db-perf-07a-turso-usage-sources.md](db-perf-07a-turso-usage-sources.md)
(#531) and the audit in
[db-perf-01-turso-row-audit.md](db-perf-01-turso-row-audit.md) (#425).

This document describes the budget configuration and computation engine in
`internal/readbudget/`: how the quota, targets, safety reserve, cadence and
alert thresholds are configured, how the remaining allowance, rolling burn,
projection and predicted exhaustion are derived **from the actual remaining
time in the billing window** — never from a hardcoded reset date — and how
operators verify the math without touching real billing. Alerting (#533),
degradation (#534) and resilience testing (#535) consume the results; they
are separate tickets.

## Why this exists

The December 2026 quota incident (#425) exhausted the monthly read quota with
no visibility until it was gone. DB-PERF-07a (#531) made consumption
*observable*; DB-PERF-07b (#532) turns that observation into a **budget the
pipeline can be held to**: a configurable allowance computed from the time
actually left in the billing window, so the 30-minute cadence stays viable
only while the budget allows, and a provider reset change is a configuration
change — not a code change.

The honesty rules from #431 still apply: never fabricate billed counts, never
scrape credentials or the dashboard, and never conflate billed row reads with
storage usage, sync bytes or statement counts.

## Configuration

The policy lives in `conf/read-budget.yaml` (override the path with
`HSC_READ_BUDGET_FILE`, environment or `--config` env file). **Without the
file the policy stays disabled and no behaviour changes** — nothing is
inventated. A working template with the documented targets is committed as
`conf/read-budget.example.yaml`; copying it to `conf/read-budget.yaml` (or
pointing `HSC_READ_BUDGET_FILE` at it) enables budget evaluation.

| Key | Meaning | Default | Validation when enabled |
| --- | --- | --- | --- |
| `enabled` | Turn budget evaluation on | `false` | — |
| `quota` | Billed row-reads allowed in the billing window, all consumers combined | none | must be positive |
| `target_per_day` | Row-reads-per-day target the pipeline steers towards | none | must not be negative |
| `reserve` | Safety reserve held back for other consumers of the quota | none | must be in `[0, quota]` |
| `cadence` | Nominal interval between pipeline cycles | `30m` | must be positive |
| `rolling_window` | Span the rolling burn rate averages over | `24h` | must be positive |
| `warn_fraction` | Alert threshold as a fraction of the quota | `0.60` | in `(0, 1]`, non-decreasing |
| `danger_fraction` | Alert threshold as a fraction of the quota | `0.75` | in `(0, 1]`, non-decreasing |
| `critical_fraction` | Alert threshold as a fraction of the quota | `0.90` | in `(0, 1]`, non-decreasing |
| `window_start` | Billing window start (UTC; RFC 3339 or bare date) | none | required, before `window_end` |
| `window_end` | Billing window end — the **reset instant** (UTC) | none | required, after `window_start` |

Unknown keys are rejected (`KnownFields`), durations must parse, window
instants must be RFC 3339 or `YYYY-MM-DD` (read as midnight UTC), and the
whole policy is validated at load time, so a broken budget change never
reaches a pipeline run.

### Documented planning targets

These are **configurable targets, not provider limits**:

- **Temporary ceiling:** ≤ 2,000,000 billed reads per day — about **41,666
  reads per nominal 30-minute cycle**.
- **Long-term ceiling:** ≤ 100,000,000 reads per 30-day month — about
  **3,333,333 per day** and **69,444 per nominal 30-minute cycle**
  (`Policy.CycleAllowance()` computes `target_per_day × cadence / 24h`,
  truncated).

Set `target_per_day` to the ceiling currently in force; the engine derives the
per-cycle allowance from it.

## The computation

`readbudget.Evaluate(policy, now, consumption, burn)` returns a `Status`
recording, all in UTC:

- **Window and reset time** — the half-open billing window `[window_start,
  window_end)` and the remaining time until the reset instant, clamped to
  zero once the window is over. The window is an operator input; **no reset
  date is hardcoded anywhere in the code**.
- **Remaining allowance** — `allowed = quota − reserve` is the pipeline's
  share; `remaining_allowed = allowed − consumed`. It goes **negative when
  other consumers exhaust the reserve**: the pipeline is over its share even
  though the quota itself may not be spent.
- **Rolling burn** — `readbudget.Tracker` accumulates per-cycle read deltas
  split by consumer (`PipelineReads` vs `OtherReads`) over the rolling
  window, and reports the per-day rate over `min(rolling_window, time since
  the first observation)`, so the rate is never extrapolated across
  unobserved time. Negative deltas (counter resets) clamp to zero instead of
  masquerading as negative burn.
- **Projection** — `consumed + burn_per_day × remaining_time`: what the
  window will cost at the reset instant if the rolling burn persists.
- **Predicted exhaustion** — `remaining_allowed / burn_per_day` from now,
  reported (`ExhaustsBeforeReset`, `ProjectedExhaustion`) only when it falls
  **before the reset instant** — or when the allowance is already spent while
  the window is still open. With no burn, nothing exhausts on its own.
- **Other-consumer accounting** — `consumed`, `pipeline_consumed` and
  `other_consumed = consumed − pipeline_consumed` are recorded on the status
  so #533/#534/#535 can attribute burn without recomputing anything.
- **Alert level** — `consumed / quota` compared against the configured
  thresholds: `ok` / `warn` / `danger` / `critical` (proposed defaults
  60/75/90% of quota).

Window-consumption values arrive from the usage sources of #531:
`readbudget.ReadsFromSnapshot(snapshot)` extracts the `rows_read` metric
together with its confidence, so observed, estimated and stale telemetry stay
distinguishable downstream.

### Edge-case semantics (covered by unit tests)

- **Reserve exhausted:** `consumed ≥ allowed` → `remaining_allowed ≤ 0`,
  exhaustion recorded at the evaluation instant while the window is open.
- **Zero remaining time:** at or past `window_end` the remaining time clamps
  to zero, the projection stays at the observed consumption, and no further
  exhaustion is predicted.
- **Reset boundaries:** `window_start` is contained in the window (full
  remaining time); `window_end` is not (the window is over); remaining time
  is always measured to the reset instant, even before the window opens.

## Verifying the budget without a billing change

The engine is a **pure computation**: it never calls Turso, the platform API
or any network service, so operators can exercise it freely.

1. Copy `conf/read-budget.example.yaml` to `conf/read-budget.yaml` and set
   `target_per_day`, `reserve`, `cadence` and the window to the values in
   force.
2. `huddlescope config` loads and validates the policy at startup; an invalid
   budget fails the load with an error naming the file.
3. Unit tests (`internal/readbudget/`, `internal/config/readbudget_test.go`)
   pin the math — including the documented 69,444-per-cycle figure and the
   reserve-exhausted, zero-remaining-time and reset-boundary cases — so a
   change to targets or thresholds is verified by the suite, not by spending
   quota.

## What is deliberately not here

- **Exposure and alerting** (#533): surfacing `Status` (logs, metrics,
  heartbeat) and wiring the thresholds to alerts.
- **Degradation** (#534): what the pipeline does when the budget runs low —
  cadence changes, scope reduction, pause.
- **Resilience and testing** (#535): stress and failure-mode tests around
  quota exhaustion.

This ticket delivers the configuration, the computation and the documented
targets; the `Status` type is the contract the follow-up tickets consume.