# Publish site duration: the backup-ingest correlation (HS-052)

Why successful `Publish site` runs alternate between roughly 12–13 minutes and
roughly 20–22 minutes, measured over two weeks of production history
(issue #657 / HS-052). The short answer: **the slow runs are exactly the runs
where the backup ingestion supervisor did real work**, the entire delta is the
`Run backup ingest` step itself, and the mechanism is load-bearing redundancy
that should not be optimized away. **Conclusion: no action beyond the added
per-run summary line.**

## The hypothesis this closes

The weekly ops observation (re-raised by issue #650/#651-era failure reports):
successful runs alternate between ~12–13 min and ~20–22 min (last 12
successful runs at the time: avg 15.0 min, max 21.1 min), with the unverified
hypothesis that the slow runs are those where the backup ingestion mechanism
activates. This document is the measurement that confirms or retires it.

## Method

- **Window:** every `publish-site.yml` run created since 2026-12-18T00:00Z
  (the two weeks before the measurement on 2027-01-01): 732 runs, of which
  **645 succeeded** (73 failures, 11 skipped, 1 cancelled, 2 still running at
  measurement time). First success: run 50188349442 (2026-12-18 00:00 UTC);
  last: run 53150371600 (2027-01-01 14:15 UTC).
- **Source:** the GitHub Actions jobs API (`/actions/runs/<id>/jobs`), one
  call per successful run: job wall times plus per-step started/completed
  timestamps. No logs were parsed; nothing here depends on retention.
- **Activation definition:** a run counts as *ingest-activated* when the
  supervisor's conditional step `Run backup ingest (when stale or forced)`
  actually executed (step conclusion `success`); otherwise it *skipped* the
  step (`skipped`), which is the fresh-database no-op path. This is the exact
  activation signal, not a log grep.
- **Duration definition:** per-run total = max(job completed_at) − min(job
  started_at) across the run's jobs; step/stage durations come from the step
  timestamps of the same API payload.

## Result: the hypothesis is confirmed

645 successful runs split into **208 ingest-activated (32%)** and **437
clean-skip (68%)** runs. The two populations barely overlap:

| Wall time (min) | ingest-activated (n=208) | clean-skip (n=437) |
|---|---:|---:|
| Average | **19.6** | **12.4** |
| Median | 19.4 | 12.3 |
| p90 | 22.8 | 13.9 |
| Min | 14.6 | 9.0 |
| Max | 25.4 | 18.8 |

The populations touch only in the 14.6–18.8 min band: 84 of 208
ingest-activated runs fall in it, and only 24 of 437 clean-skip runs (all
within 14.6–16.6 min, plus one 18.8-min outlier). Above 18.8 min, **every
single run** activated the backup ingest (124 of 124); below 14.6 min,
**every run** skipped it (413 of 413). Distribution of the 645 totals in 5-minute
buckets:

| Bucket (min) | Runs |
|---|---:|
| 5–10 | 4 |
| 10–15 | 414 |
| 15–20 | 142 |
| 20–25 | 84 |
| 25–30 | 1 |

## Which step dominates: the ingest step, entirely

Per-stage averages, same two populations (minutes):

| Stage | ingest-activated | clean-skip | Δ |
|---|---:|---:|---:|
| `Run backup ingest` (supervisor) | **7.2** (median 7.0, max 11.0) | — (step skipped) | **+7.2** |
| Export + JSON snapshot artifact (supervisor) | 2.9 | 2.9 | 0.0 |
| Supervisor overhead (checkout, Go setup, build, caches, decide, validate, publish artifact) | 2.5 | 2.4 | 0.1 |
| Supervisor job total | 12.6 | 5.4 | +7.2 |
| Publish job (resolve, fetch, gate, Hugo build, verifications) | 5.9 | 5.9 | 0.0 |
| Hugo render step inside it | 1.6 | 1.6 | 0.0 |
| Deploy job (binding re-check, Pages deploy, binding put, live smoke) | 0.6 | 0.6 | 0.0 |
| **Run total** | **19.6** | **12.4** | **+7.2** |

The average total delta (+7.2 min) equals the average duration of the ingest
step alone. Export, render, verification and deploy are statistically
identical between the two populations — none of them grows when the backup
ingest runs, so none of the slow-run cost lives outside the ingest step.

## Why the mechanism activates ~1 run in 3

- Activation is steady, not episodic: 28–35% of runs per day across all 15
  days of the window, independent of trigger type (all 208 activations were
  `workflow_dispatch` cron runs; the 13 `workflow_run` CI-triggered runs all
  found the database fresh, because a cron run had just refreshed it).
- Median gap between consecutive activations: **90 min** (average 101, max
  1380 = one long window where the mechanism stayed dormant). That matches
  the design exactly: after a backup ingest, `last_successful_ingest_at` is
  fresh for the 75-minute `--stale-after` window, which covers two missed
  30-minute cron cycles, so the next activation is due on the third cycle
  after a refresh (75 + 30 ≈ 90–105 min).
- In other words, activation happens whenever the primary RSS ingest
  (Raspberry Pi/VPS, `ingest run --mode primary`) has missed more than two
  cycles. This is the fail-closed redundancy that issues #650/#651/#652's
  failure paths depend on: without it, a stalled primary would silently
  publish increasingly stale data.

## Decision: no action (and why not)

The slow runs are slow because the backup ingest does real work — fetching,
retrying and committing up to 24 h of lookback against Turso. Options
considered and rejected:

1. **Raise `--stale-after`** (e.g. 75 → 120 min): would cut activations but
   directly weakens the freshness guarantee — the site could publish data up
   to two hours old while the primary is down. The 75-minute window is the
   documented contract ("covers the 30-minute cron cadence with margin for
   two missed cycles").
2. **Run the backup ingest less often** (e.g. every other run): same
   guarantee loss, plus it would queue behind the serialization group more
   predictably.
3. **Optimize the ingest step itself** (7.2 min average): it is dominated by
   external fetches and Turso writes, the same pipeline the primary uses.
   No measured waste inside it justifies a change here; if it ever needs
   work, that is an ingest-performance ticket, not a publication one.

Headroom check: the worst measured run (25.4 min, run 51369506963) still
finishes inside the 30-minute cron cadence, and the supervisor's
`timeout-minutes: 40` is a hang guard with ~2.3× headroom over the observed
max. There is no queueing pressure to relieve.

**The hypothesis is closed:** duration pattern = backup-ingest activation,
confirmed on 645 runs; the cost is intentional and bounded; no workflow
change is proposed.

## What was added so this never needs re-measuring

Issue #657 (option 4): the supervisor now writes a single line to every run's
job summary — `Run summary` → *Backup ingest: ran/skipped* with the
`should_run` decision and its reason — immediately after the ingest step. Any
future duration comparison can split runs by that line without touching logs
or the jobs API. Re-measure with:

```bash
gh run list --repo HuddleScope/huddlescope.github.io --workflow publish-site.yml --limit 100
gh api repos/HuddleScope/huddlescope.github.io/actions/runs/<run-id>/jobs \
  --jq '.jobs[] | {job: .name, steps: [.steps[] | {name, conclusion}]}'
```

The activation signal is the `Run backup ingest (when stale or forced)`
step's conclusion (`success` = activated, `skipped` = fresh).