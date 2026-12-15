# Budget exposure and deduplicated threshold alerts (DB-PERF-07c)

Split from [#431](https://github.com/HuddleScope/huddlescope.github.io/issues/431)
(DB-PERF-07). Implements
[#533](https://github.com/HuddleScope/huddlescope.github.io/issues/533).
Builds on the telemetry model in
[db-perf-07a-turso-usage-sources.md](db-perf-07a-turso-usage-sources.md)
(#531) and the budget engine in
[db-perf-07b-read-consumption-budgets.md](db-perf-07b-read-consumption-budgets.md)
(#532).

This document describes how the computed read-consumption budget is
**exposed** to operators — CLI, run logs, heartbeat/health surface — and how
threshold and predicted-exhaustion **alerts** are emitted and deduplicated so
repeated runs never spam. The computation itself lives in `internal/readbudget`
(#532); alert evaluation, dedup state and message formatting live in
`internal/budgetalert/`; the wiring lives in `internal/runner/` and
`internal/cli/usage.go`.

## Why this exists

DB-PERF-07b (#532) computes the remaining allowance, rolling burn, projection
and predicted exhaustion from the actual remaining time in the billing
window. Without exposure, that computation is invisible: operators still find
out about the budget only after it is gone (the December 2026 incident,
#425). DB-PERF-07c puts the numbers where operators already look — the `usage`
CLI command, the run log, and the heartbeat — and fires alerts at the
configured thresholds, deduplicated so a 30-minute cadence produces one alert
per escalation, not one per run.

The honesty rules from #431 still apply: never fabricate billed counts, never
scrape credentials or the dashboard, and never conflate billed row reads with
storage usage, sync bytes or statement counts. **Alert payloads, the alert
state file, the heartbeat budget section and the JSON run-log budget field
carry budget numbers, times and telemetry provenance only — never
credentials.**

## Configuration

Two new environment keys (also honoured in the `--config` env file), on top
of the #532 budget policy:

| Key | Meaning |
| --- | --- |
| `HSC_READ_BUDGET_FILE` | The budget policy file (#532). Unchanged. |
| `HSC_USAGE_OPERATOR_FILE` | Path to the operator-provided usage snapshot (the #531 operator-file format: `observed_at`, `rows_read`, …). This is the only source that reflects the **billed** window total across all consumers, so it is the source the budget is evaluated against. |
| `HSC_BUDGET_ALERT_FILE` | Path to the deduplicated alert state file. Defaults to `data/budget-alerts.json` when the budget is enabled and nothing is configured. |

Without an enabled policy or without a usage source, **nothing is reported
and no alert can fire** — the surfaces say so instead of inventing numbers:

- `huddlescope usage` prints `read-consumption budget: disabled (…)`, or the
  policy plus `usage source: none configured (…)`.
- Runner surfaces print nothing at all (no `read budget:` line, no heartbeat
  `budget` section, no alerts).

## The `usage` CLI command

`huddlescope usage` is the stateless verification surface. It never evaluates
alerts and never writes the alert state file, so running it cannot perturb
the run's dedup history:

```console
$ huddlescope usage
read-consumption budget policy:
  quota: 100000000 reads per window
  target: 3333333 reads/day
  reserve: 10000000 reads
  cadence: 30m0s
  cycle allowance: 69444 reads
  thresholds: warn 60% / danger 75% / critical 90%
  window: 2026-12-01T00:00:00Z .. 2027-01-01T00:00:00Z (reset)
usage source: none configured (set HSC_USAGE_OPERATOR_FILE or --usage-file to evaluate the budget)
```

With a usage file (either the configured `HSC_USAGE_OPERATOR_FILE` or the
`--usage-file` flag, which wins for one-shot checks):

```console
$ huddlescope usage --usage-file /path/to/usage.json
read-consumption budget policy:
  …
budget status:
read budget: level=warn consumed=62000000/100000000 remaining=28000000 reset=2027-01-01T00:00:00Z burn=0/day projection=62000000 metric=operator@2026-12-20T06:00:00Z(observed)
```

The status line always carries: the level, consumed/quota, the remaining
allowance, the **reset instant** (the window end from the policy — never a
hardcoded date), the rolling burn, the projection, and the metric
provenance (`source@observed_at(confidence)`). When the budget is projected
to exhaust before the reset, an explicit `WARNING:` line follows.

## Run-log and heartbeat exposure

Every ingest run with an enabled policy and a usage source prints one budget
line to the run log (stderr):

```text
read budget: level=warn consumed=62000000/100000000 remaining=28000000 reset=2027-01-01T00:00:00Z burn=2000000/day projection=85000000 metric=operator@2026-12-20T06:00:00Z(observed)
```

The JSON run log (when enabled) carries the same numbers as a `budget`
object. The heartbeat file gains an optional `budget` section with the budget
numbers, window instants, `exhausts_before_reset` and the metric
provenance — again, numbers and provenance only:

```json
"budget": {
  "level": "warn",
  "consumed": 62000000,
  "other_consumed": 61999000,
  "quota": 100000000,
  "remaining_allowed": 28000000,
  "used_fraction": 0.62,
  "burn_per_day": 2000000,
  "projection": 85000000,
  "window_start": "2026-12-01T00:00:00Z",
  "window_end": "2027-01-01T00:00:00Z",
  "exhausts_before_reset": false,
  "metric_source": "operator",
  "metric_observed_at": "2026-12-20T06:00:00Z",
  "metric_confidence": "observed"
}
```

`huddlescope heartbeat check` prints the same section under
`Read-consumption budget:` when the heartbeat carries one, so the health
surface shows remaining budget, reset time and metric source/time/confidence
without opening the JSON.

Budget reporting is strictly best-effort: a usage-source failure or a policy
error prints `Warning: read-consumption budget: …` and the run proceeds. It
never changes the exit code.

## Alerts and deduplication

`internal/budgetalert/` evaluates two alert families after each budget
computation:

| Family | Fires when | Dedup key |
| --- | --- | --- |
| `level` | The used fraction crosses a configured threshold (warn/danger/critical, #532 defaults 60/75/90%) | Once per **escalation** — a higher level than the last fired one. De-escalation never fires; returning to the same level does not re-fire. |
| `exhaustion` | The allowance is already spent (`remaining ≤ 0`), or the projection predicts exhaustion **before the reset instant** | Once per billing window. |

Each alert is one log line, e.g.:

```text
budget alert [level/warn]: read-consumption budget at warn: 62.0% of quota consumed (62.00M of 100.00M reads); 28.00M allowance remaining (metric operator observed 2026-12-20T06:00:00Z, confidence observed)
budget alert [exhaustion/warn]: URGENT read-consumption budget predicted to exhaust before reset: 24.00M allowance remaining at 6000000 reads/day; projected exhaustion 2026-12-24T12:00:00Z; window resets 2027-01-01T00:00:00Z
```

Dedup state is persisted to the alert state file (`HSC_BUDGET_ALERT_FILE`,
default `data/budget-alerts.json`, mode `0600`, parent directory `0750`).
The state records the window start, the last fired level, whether the
exhaustion alert fired, and the previous observation (total reads + instant)
used to compute the rolling burn between runs. A **different window start**
(a provider reset change or a new billing window) resets the state entirely
and re-arms both families — the reset instant is always an operator input
from the policy, never a hardcoded date.

A malformed or unreadable state file is a **warning**, not a failure: the run
proceeds with fresh state (the safe direction — at worst one duplicate alert).
An empty or missing file simply starts from zero state.

## Burn rate honesty

The rolling burn is computed from two actual observations (the previous state
and the current usage snapshot). When there is no previous observation, the
span is zero or unordered, or the total decreased (a provider reset), the
burn is reported as **unavailable** (`burn=0/day`, projection equal to the
consumed total) — never invented, never negative. The metric provenance
(`observed` / `estimated` / `stale` / `unavailable`, #531) travels with every
surface so operators can tell how trustworthy the number is.

## Verification

- `internal/budgetalert/` tests exercise every threshold, exhaustion-once-per-
  window, re-arming on window reset, escalation-only dedup, the burn-rate
  honesty rules, and the payload whitelist (no credential substrings).
- `internal/runner/budget_test.go` exercises the run-log line, the heartbeat
  section, cross-run dedup, the usage-source failure warning and the
  malformed-state restart.
- `internal/cli/usage_test.go` exercises the disabled, policy-only,
  with-file and missing-file paths, and the stateless guarantee.
- `internal/domain/heartbeat_test.go` asserts the budget section marshals,
  round-trips, validates, and is omitted when unset.