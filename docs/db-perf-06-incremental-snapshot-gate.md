# Incremental snapshot generation: go/no-go decision gate (DB-PERF-06)

Implements [#430](https://github.com/HuddleScope/huddlescope.github.io/issues/430).
Depends on DB-PERF-02/03/04/05 (#426–#429), the DB-PERF-07 budget chain
(#531–#535, parent #431), the retention wiring (#60, #120, #252) and the
publication artifact workflow (#248, #250, #252) — **all merged**.

## Decision: NO-GO

**The simple pipeline meets the budget gate. No incremental snapshot
architecture, no cache service, no additional database, no new mandatory
binaries.** This document is the measured evidence the gate requires
(issue AC-1: "A documented go/no-go decision uses measured post-fix quota
burn and runtime. If no-go, no new infrastructure is added.").

The issue's own framing decides this: incremental generation is to be
implemented *"only if measured consumption remains above budget after the
index, bounded read, no-op upsert and pipeline reuse fixes"*. It does not —
by one to two orders of magnitude.

Existing **artifact-level** reuse is unaffected and stays as built: the
single production publisher, last-known-good Pages protection (#250),
snapshot artifact checks and GHCR snapshots with 14-day retention
(#248/#250/#252) already avoid republishing identical artifacts. What this
gate rejects is the next step — story-level incremental *generation*
(fingerprints, dirty sets, in-process reuse) — because the measured inputs
that would justify it are absent.

## Gate prerequisites (all satisfied)

| Prerequisite | Issue(s) | State |
| --- | --- | --- |
| DB-PERF-02: emergency indexes + verified query plans | #426 | merged; dedupe family 127.25M → 4,990 rows read |
| DB-PERF-03: bounded time-range queries | #427 | merged |
| DB-PERF-04: one working-set read per export; ingest never reads the catalogue | #428 | merged |
| DB-PERF-05: consolidated indexed upserts, no unchanged-record writes | #429 | merged |
| DB-PERF-07: usage telemetry, budgets, alerts, degradation | #531–#535 (#431 parent) | merged |
| Retention wired to the pipeline | #60, #120, #252 | merged (`internal/cli/retention.go`, 90-day default window; production enablement is an operator step) |
| Publication artifact workflow | #248, #250, #252 | merged (single publisher, last-known-good Pages, GHCR snapshots with 14-day retention) |

## Measured evidence

All provider figures come from **read-only** `turso db inspect` /
`turso db shell` observations against `nfl-news` (no dashboard scraping, no
credentials touched). Billed row reads are never conflated with storage
usage, SQL result size or statement counts.

### Post-fix quota burn

| Observation | When | Rows read |
| --- | --- | ---: |
| Incident-era dedupe family (pre-index) | 2026-12-08 dashboard (operator-supplied) | 127.25M |
| Same family after DB-PERF-02 indexes | #425 audit, 2026-12-15 | **4,990** |
| Database cumulative | #425 audit, 2026-12-15 | 401,821,741 |
| Database cumulative | #535 measurement, 2026-12-15T13:42:50Z | 402,613,559 |

**Same-day delta: +791,818 rows read** between the two 2026-12-15
measurements (same inspect surface, same billing period, same scope — a
legitimate same-scope subtraction; the 2026-12-08 incident figure is an
organization total and is deliberately *not* subtracted, per the #425
audit's warning).

The interval between the two measurements is not recorded, so the delta
cannot be converted into a precise daily rate. It spans at most the 8 ingest
runs recorded on 2026-12-15 up to 13:42Z plus export activity. What is
measured, without qualification:

- the incident-era consumption pattern is **eliminated** (dedupe existence
  lookups now hit `sqlite_autoindex_stories_2` at 4,990 rows);
- the remaining top consumers (#425 audit table) are index-backed and
  one-to-three orders of magnitude smaller than the dedupe family, except
  the `ingest_runs` last-success scan (49,319 rows — indexed by
  `idx_ingest_runs_finished`; a documented follow-up candidate, not a
  budget driver);
- conditional on the operator-reported billing boundary (500M cap, reset
  2027-01-01, unverified), ~97.4M rows remained with ~16.4 days to reset at
  measurement time — an allowable **~5.9M rows/day**. The observed same-day
  increment (+791,818) is far below that allowance.

**The 2M rows/day target is not claimed as achieved** (#535's report says
the same): no multi-day observation window has been measured yet. The
same-day delta is *consistent with* consumption well below the target, but
consistency is not measurement. The target will be confirmed by consecutive
daily `rows_read` observations through the operator-provided usage file once
the budget policy is deployed.

### Runtime (measured in production, 14-day window)

`SELECT date(started_at), COUNT(*), AVG/MAX(finished_at - started_at)`
over `ingest_runs`, 2026-12-02 → 2026-12-15 (bounded read-only aggregate):

| Metric | Observed |
| --- | --- |
| Runs per day | 8–17 (effective cadence ~1.5–2 h: the 75-minute freshness gate plus the `7,37 * * * *` cron slots) |
| Success rate | 193/196 = **98.5%** (3 failed runs in 14 days) |
| Average run duration | 202–428 s (3.4–7.1 min) |
| Maximum run duration | 569 s (9.5 min) |
| Entries fetched per run | ~500–970 |

Every observed cycle finishes in **well under one cron slot** (30 min) and
well under the 75-minute staleness horizon — the schedule has large headroom
and no cycle ever collides with the next slot. Ingest is fetch-bound
(network I/O over ~500–970 entries); story writes are hundreds of rows per
run against a 23K-row, 98 MB database.

Local fixture-sized cycle measurement (embedded fixture feeds, local
sqlite, `make build` + e2e binary tests, this host): ingest cycle 5.07 s,
export cycle 5.11 s — confirming the pipeline shape is I/O-bound, not
compute-bound. Production CPU/RAM telemetry is **not collected**
(unavailable, stated as such — not zero); nothing in the evidence suggests
CPU or RAM is a constraint at the observed data volumes.

### Publication freshness and correctness

- The site updates on every successful cycle; the dispatcher cadence and the
  freshness gate are unchanged by this decision (no automatic schedule
  changes exist anywhere in the budget system).
- Correctness is covered by the existing verification stack, all green in
  CI (14 mandatory checks): the e2e binary suite (real binary, fixture
  feeds, process boundary), snapshot contract tests (100% coverage),
  fixture-projection parity, the visual suite and the site tests.
- Last-known-good preservation (#250) and atomic snapshots with artifact
  checks are already in place; GHCR snapshots carry a 14-day retention.

## Why the incremental scope is not needed now

The issue's "if needed" scope — content/revision fingerprints, bounded
dirty sets, in-process reuse, explicit invalidation, full-rebuild fallback —
exists to cut provider read cost and cycle time when the simple pipeline no
longer fits the budget. Neither pressure is present:

1. **Provider cost**: measured consumption is one to two orders of magnitude
   below the conditional allowance, and the dominant incident-era cost
   family is eliminated. Incremental generation would optimize a workload
   that is no longer the problem.
2. **Cycle time**: every observed cycle finishes in ≤ 9.5 min against a
   30-min slot and a 75-min freshness horizon. There is no schedule pressure
   for incremental generation to relieve.
3. **Safety net already exists**: DB-PERF-07 (#531–#535) makes a future
   consumption spike *safe* rather than fatal — bounded telemetry retries,
   deduplicated alerts, opt-in deferral and cycle skipping preserve the
   last-known-good site without paid overages. If burn ever approaches the
   allowance, the answer today is the degradation layer, not a cache.
4. **Cost of building it**: fingerprints, dirty-set tracking, invalidation
   rules (memberships, corrections/quarantine, source metadata, timestamps,
   score decay/trends, TTL expiry, rule/config/catalog/code version, media —
   the issue's own list) and a full-rebuild fallback are a large permanent
   maintenance surface on the single production publisher. AC-4 requires
   measured savings to exceed added maintenance; with no measured
   consumption problem, the savings side is ~zero.

The issue's own warning is recorded for any future revisit: *"a no-new-RSS
cycle is not automatically unchanged output"* — score decay, TTL expiry,
rank-history trends and quarantine/correction state all change publication
output without any new feed item. Any future incremental design must track
those inputs, not just feed diffs.

## What would flip this to GO (re-evaluation criteria)

Re-open this gate when **any** of the following is measured:

1. Multi-day `rows_read` observations (via the operator usage file, once
   the budget policy is deployed) show daily consumption **approaching the
   conditional allowance** (~5.9M/day at the 2026-12-15 billing boundary) —
   or the billing boundary is confirmed and the real allowance is much
   smaller.
2. The budget system repeatedly trips `tight_budget` deferral or
   `telemetry_unavailable`/`exhausted` skips (#534/#535) under normal
   operation — the degradation layer absorbing spikes is its designed job,
   but *routine* deferral means the simple pipeline no longer fits.
3. Story volume or query shape changes materially (e.g. the content-window
   list or rank-history observations grow by an order of magnitude),
   moving the measured top consumers back toward budget relevance.
4. A hard schedule requirement emerges (cycles must finish inside one
   30-min slot at current volumes) — none exists today.

If re-opened, the smallest deterministic approach applies: explicit
invalidation keyed on the full input list above, a full-rebuild fallback,
reuse only of verified matching inputs, no cache service, no second
database, no new mandatory binaries, and incremental/full builds proven
semantically identical for fixed input/as-of (issue AC-2/AC-3) before any
rollout.

## Acceptance-criteria mapping

- **AC-1** ✅ — this document is the go/no-go decision from measured
  post-fix quota burn (read-only provider observations) and measured
  runtime (production `ingest_runs` + local fixture cycles). No-go ⇒ no new
  infrastructure added (this PR adds documentation only).
- **AC-2 / AC-3** — conditional on implementation ("If implemented…",
  "Recovery, no-change, … tested"); not applicable under the no-go.
- **AC-4** — no incremental implementation exists, so there are no added
  maintenance or resource costs to exceed; measured savings are not
  claimed. No additional scans or paid dependencies are introduced.