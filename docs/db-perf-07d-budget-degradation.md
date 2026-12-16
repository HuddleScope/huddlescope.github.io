# Opt-in budget degradation and schedule coordination (DB-PERF-07d)

Split from [#431](https://github.com/HuddleScope/huddlescope.github.io/issues/431)
(DB-PERF-07). Implements
[#534](https://github.com/HuddleScope/huddlescope.github.io/issues/534).
Builds on the telemetry model in
[db-perf-07a-turso-usage-sources.md](db-perf-07a-turso-usage-sources.md)
(#531), the budget engine in
[db-perf-07b-read-consumption-budgets.md](db-perf-07b-read-consumption-budgets.md)
(#532) and the exposure/alerts in
[db-perf-07c-budget-exposure-alerts.md](db-perf-07c-budget-exposure-alerts.md)
(#533).

This document describes the **opt-in** degradation layer: when the
read-consumption budget is constrained, non-essential work is deferred and,
once the allowance is spent, cycles are skipped so the last-known-good static
site is preserved — **without enabling paid overages, auto-upgrading the plan
or disabling any safety mechanism**. The decision itself is a pure function
(`internal/readbudget.DegradationFor`); the wiring lives in `internal/runner/`.

## Why this exists

The December 2026 incident (#425) showed what happens when the billed budget
runs out with no graceful exit: cycles keep spending row reads that the plan
will not cover, and the site ages while the pipeline burns quota. DB-PERF-07b
(#532) computes the remaining allowance and DB-PERF-07c (#533) exposes it and
alerts on it. DB-PERF-07d adds the **action**: a constrained budget must
change what the pipeline does, safely and visibly, and a healthy budget must
change nothing.

## Configuration

Degradation is a nested, **opt-in** block inside the same budget policy file
(`HSC_READ_BUDGET_FILE`, `conf/read-budget.yaml`, template in
`conf/read-budget.example.yaml`). There is no new file and no new environment
key:

```yaml
degradation:
  enabled: true        # default false: nothing is deferred without opt-in
  defer_fraction: 0.90 # defer at 90% of the allowance; must be in (0, 1]
  skip_when_exhausted: true # skip cycles once the allowance is spent
```

The block is inert unless **both** the budget policy (`enabled: true`) and
the degradation block (`enabled: true`) are set. A malformed fraction (outside
`(0, 1]`) fails at config load time, even when the block is not enabled yet,
so a typo never stays latent. An explicit `defer_fraction: 0` keeps the
default (zero means "unset"), consistent with the other fraction keys.

## The degradation decision

`Policy.DegradationFor(status)` is a **pure function** of the policy and the
computed budget status — no I/O, no state, no provider calls, no network. It
is computed once per cycle (`computeBudget`) so the run log, the heartbeat,
the export and the ingest all see the same decision from the same status.
Precedence:

| Condition | Decision | Reason |
| --- | --- | --- |
| Budget policy, degradation block or status disabled | none (normal cadence) | — |
| `remaining_allowed <= 0` and `skip_when_exhausted` | **skip** the cycle | `exhausted` |
| consumed >= `defer_fraction` × allowance, **or** exhaustion projected before the reset | **defer** non-essential work | `tight_budget` |

An exhausted allowance **without** `skip_when_exhausted` falls through to the
defer branch: the operator can choose "defer, do not skip" — the cycle still
ingests but spends nothing on non-essential work.

`defer_fraction` is measured against the **allowance** (quota − reserve), not
the quota: a defer trigger tied to the quota would only fire once the
allowance was already spent (whenever a reserve exists), leaving no deferral
band before the skip. With the documented defaults (100M quota, 10M reserve,
0.90 fraction) the pipeline defers media work from 81M consumed and skips
cycles at 90M.

## What is deferred, what never is

**Deferred under `tight_budget`:**

- **Export image preparation** (`RunExportWithMedia`): the preparer is not
  built, so no images are downloaded or processed. Omitted images never fail
  an export (the pre-existing media contract, #322). The snapshot artifact
  itself is **essential** — it is what Pages deploys — so it is always built.

**Skipped under `exhausted` (with `skip_when_exhausted`):**

- The whole ingest cycle, **before** the freshness DB read, the lease, the RSS
  fetch, the commit and the publish. A skipped cycle spends **no story reads**
  and touches nothing durable.

**Never deferred or disabled by degradation** (the safety mechanisms stay
intact):

- Story quarantine, admission gates, title/evidence validation and the
  relevance classifier.
- The distributed lease (a forced run still acquires it).
- Feed validation and the source-health ruleset.
- The publish gate and its last-known-good binding (`skip-identical` /
  `deny` verdicts, unchanged).
- Truthful freshness: a skipped cycle never updates
  `last_successful_ingest_at`.

And no code path can **enable paid overages** or **auto-upgrade the plan**:
the decision performs no I/O at all, the skip path performs no fetch, and the
only lever degradation has is to do *less* work.

## Status and health output (distinguishing skipped runs)

A budget-skipped cycle is recorded as a **`skipped_budget`** ingest run
(`domain.IngestRunSkippedBudget`), a non-success status by construction:
invisible to `LastSuccess` / `DecideShouldRun`, never updating
`last_successful_ingest_at` — exactly like the existing `skipped_locked` and
`skipped_fresh` precedents. The surfaces:

- **Run log (stdout):**
  `Ingest skipped (budget): allowance exhausted (consumed 95000000 of 100000000 reads, reset 2027-01-01T00:00:00Z); last-known-good site preserved, no overage enabled`
- **Run log (stderr):** the usual budget line plus
  `budget degradation: active (exhausted): skip the cycle; preserve the last-known-good site`
  (or `… (tight_budget): defer non-essential work`), and the deduplicated
  #533 alerts — including the exhaustion alert, which still fires on a
  skipped cycle.
- **Heartbeat file:** the optional `budget` section gains
  `degraded` / `degradation_reason` markers, **omitted** when the budget is
  healthy, so an undegraded heartbeat stays byte-identical to the pre-#534
  shape. `huddlescope heartbeat check` prints
  `Budget degradation: active (<reason>)` under the budget section.
- **JSON run log:** the same markers inside the `budget` object.
- **Export summary:** `budget_degraded: "tight_budget" | "exhausted"` when
  the export deferred media work; omitted otherwise.
- **`usage` CLI:** the policy lines print the degradation settings and the
  status block prints `budget degradation: active (<reason>)`.

As always, these surfaces carry budget numbers, times and telemetry
provenance only — never credentials. Tests assert the absence of
`token`/`secret`/`password`/`auth`/`dsn` substrings in alert payloads, alert
state, heartbeat JSON and run logs.

A budget evaluation failure on any of these paths is a **warning**
(`Warning: read-consumption budget: …`) and the run proceeds normally —
degradation must never brick ingestion.

## Schedule coordination

Degradation coordinates with the existing schedule machinery instead of
replacing it:

- **Cloudflare dispatcher** (`scheduler/`, cron `7,37 * * * *`): unchanged.
  It keeps dispatching every cycle; a skipped cycle is cheap (no fetch, no
  commit) and `204 Accepted ≠ Completed` still holds. Because a skipped run
  does not update the freshness anchor, the dispatcher's next tick still sees
  stale data and retries — which is exactly the desired behaviour while the
  budget is exhausted, and automatic resumption the moment it is not.
- **Backup freshness threshold** (`ingest should-run --stale-after 75m`):
  unchanged. The budget pre-check runs **before** the freshness check, so an
  exhausted budget never even reads the ingest-run table.
- **Redundant exports**: the CI publish gate (`publish-site.yml`) suppresses
  the *deployment* of a candidate whose `generationId` + `sourceCommit` match
  the durable binding (`skip-identical`, no deploy), and a superseded one is
  `deny` (last-known-good retained). Degradation does not duplicate that
  logic. Note the gate suppresses deployment, not the export itself: the
  supervisor still exports and publishes a generation every cycle. Since
  issue #580 / SNAP-11 the candidate identity is anchored to the committed
  state, so an unchanged news cycle produces the same `generationId` and the
  gate can actually report `skip-identical`; skipping the export working-set
  read itself is the follow-up (compare the committed anchor against the
  binding's `dataAsOf` before exporting).
- **`--force`** is the explicit recovery: it bypasses the budget skip with a
  visible warning (`Warning: --force overrides budget degradation: …`) and
  the cycle runs normally — lease included.

## Recovery

Recovery is **automatic and non-sticky**: the decision is recomputed from
live telemetry (the usage file) every cycle. When the usage source reports a
healthy budget again — a provider reset, a corrected reading, or simply a new
window — the very next cycle runs at normal cadence; no operator action and
no state reset is required. The alert state de-escalates on its own (a lower
level never re-fires) and a new window start re-arms both alert families
(#533). The only manual lever is `--force` for an operator who knowingly
wants to spend past an exhausted budget.

## Verification

- `internal/readbudget/degrade_test.go` exercises the precedence (skip
  outranks defer), the opt-in inertness (disabled policy/block/status), the
  allowance-based defer band preceding the skip, the validation range and the
  purity/determinism of the decision.
- `internal/config/readbudget_test.go` exercises the block parsing (full,
  absent, empty, partial), the load-time rejection of malformed fractions and
  the inertness under a disabled policy.
- `internal/domain/ingestrun_test.go` pins `skipped_budget` (string, parse,
  JSON round-trip, non-success).
- `internal/runner/degradation_test.go` exercises the end-to-end contract:
  the exhausted skip (no fetch, `skipped_budget` row, no freshness update,
  alert fires, no credential substrings), `--force` recovery, healthy normal
  cadence, disabled-block inertness, automatic resumption after a corrected
  usage reading, media deferral on tight/exhausted budgets with the essential
  artifact still built, and the heartbeat/run-log/summary markers.
- `internal/cli/export_summary_test.go` asserts the `budget_degraded` field
  (present when degraded, omitted otherwise).