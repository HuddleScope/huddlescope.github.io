# Per-league story freshness validation (issue #652 / HS-047)

A green deployment does **not** prove the content is fresh: a deployment can
republish an older snapshot generation while every check still passes. This
document defines the repeatable per-league freshness validation and records
the findings of the first run (2027-01-01), including the explicit
stale-content statement for the 2026-12-25 – 2027-01-01 window.

## The check

`scripts/freshness-report.sh` is the single repeatable freshness check. It
reads two independent evidence sources and never fails on stale content (an
off-season league legitimately has an old newest story):

```bash
# Per-league newest/oldest story timestamps + retention check from a v1 JSON
# snapshot artifact, and a same-generation comparison against production:
scripts/freshness-report.sh \
  --artifact dist/snapshot.tar.gz \
  --url https://huddlescope.github.io
```

- **Artifact evidence** (`--artifact`): for every enabled league in
  `conf/leagues.yaml`, the story count, the newest story
  (`lastPublishedAt`), the oldest *active* story, and a WARN when an active
  story is older than the retention window (default 14 days — archived and
  closed story pages legitimately reference stories outside the window and
  are excluded). It also prints the generation identity (`generationId`,
  `dataAsOf`, `generatedAt`) from the artifact manifest.
- **Production evidence** (`--url`): fetches the homepage and every enabled
  league's page (`/nfl/`, `/cfl/`, `/ncaa/fbs/`, `/ncaa/fcs/`, `/ufl/`) and
  extracts the served `Data as of` timestamp and `huddlescope-build` meta.
  With an artifact it answers *same generation?*: production older than the
  artifact `generatedAt` → **stale deployment** warning; production newer →
  the artifact is simply older than the live site (not an anomaly).

Exit code is non-zero only on usage or infrastructure errors (missing `jq`,
unreadable artifact, unreachable page); anomalies are WARN lines.

## Automation

The **Freshness report** workflow (`.github/workflows/freshness-report.yml`)
runs the check weekly (Mondays 07:23 UTC, after the daily snapshot publish)
and on demand (`workflow_dispatch`). It downloads the snapshot artifact of
the newest successful `Publish site` run (Actions artifact, 7-day retention
covers the weekly cadence), runs the script against production, and writes
the report to the job summary. No credentials: the workflow is read-only
(`contents: read`, `actions: read`).

Related monitoring: the [Heartbeat health](../.github/workflows/heartbeat-check.yml)
workflow checks ingestion and publication lag every 60 minutes;
`huddlescope status` reports per-league ingest freshness (`league_freshness`,
issue #317). This check adds the *served content* dimension: newest story
per league and generation identity.

## First run — 2027-01-01

Artifact: newest successful `Publish site` run 53129036803
(generation `32845130feddf3ea9cd6375c82b897c1`, `dataAsOf
2027-01-01T10:01:02Z`, `generatedAt 2027-01-01T11:01:25Z`), checked against
production `https://huddlescope.github.io`.

| League | Stories | Newest story | Oldest active story |
| --- | ---: | --- | --- |
| nfl | 4,661 | 2027-01-01T09:50:49Z | 2026-12-25T11:02:51Z |
| cfl | 51 | 2026-12-31T16:20:46Z | 2026-12-25T13:00:28Z |
| ncaa-fbs | 2,880 | 2027-01-01T09:46:12Z | 2026-12-25T11:02:00Z |
| ncaa-fcs | 25 | 2026-12-31T20:14:00Z | 2026-12-25T23:52:14Z |
| ufl | 12 | 2026-12-31T19:45:00Z | 2026-12-27T15:29:00Z |

- **Newest story vs newest ingest**: NFL and NCAA FBS newest stories are
  within ~11 minutes of the generation's `dataAsOf` (ingest is fresh). CFL,
  NCAA FCS and UFL newest stories are from 2026-12-31 — consistent with
  off-season publishing cadence (CFL season ended; UFL and the FCS playoff
  cycle publish intermittently), not a pipeline gap: their sources reported
  `failed: 0` in the same export's coverage summary.
- **Retention window**: no active story is older than the 14-day window
  (oldest active story 2026-12-25, `dataAsOf` 2027-01-01 → 7 days inside
  the window; the supervisor runs a 7-day content window, issue #622).
- **Same generation**: production served `generatedAt
  2027-01-01T11:37:45Z` — a *newer* committed generation than the checked
  artifact (the 11:30 run published after the 11:00 artifact was captured).
  Homepage and all five league pages served the same generation and the same
  build (`b981c6db55454797d0986dc08a39a2bb39ba577e`): no league was serving
  a divergent or stale page at check time.

## Stale-content statement, 2026-12-25 – 2027-01-01

**No production deployment in this window served stale content beyond one
30-minute publication cycle.** Evidence from the run logs:

- The daily **Snapshot publish** workflow failed every day from 2026-12-24
  through 2026-12-31 (working-set bound, issue #650). That workflow feeds
  the *daily backup registry lane*, not the production site: production is
  served exclusively by `Publish site` (issue #457 / SNAP-08), whose
  supervisor exports and publishes a generation every 30 minutes.
- `Publish site` ran ~48 times/day and stayed on a 30-minute cadence. Sampled
  successful runs exported a *new* generation each time, with `dataAsOf`
  within ~30 minutes of the run: run at 2026-12-26T09:00 → data as of
  08:01; 2026-12-27T22:00 → 21:31 (the run immediately after the 21:30
  failure); 2026-12-29T01:00 → 00:31; 2026-12-31T17:00 → 16:01 (immediately
  after the 16:30 failure).
- The 7 failed `Publish site` runs in the window (2026-12-26 ×2, 12-27,
  12-28, 12-29, 12-31) all failed **after** a successful export, at the
  GHCR registry interaction (context-deadline timeouts and manifest
  readback `not found` — issues #651/#655 territory). A failed publish does
  not roll back the committed state; the next run 30 minutes later committed
  and published a newer generation. Worst-case serving lag in the window was
  therefore one missed cycle (~30–60 minutes), not hours or days.
- Backup ingestion stayed fresh throughout: the supervisor's freshness
  decisions log `reason=fresh` with `last_ingest_at` minutes old, and
  `should_run=true` cycles re-ingested under the lease before exporting.

**Caveat**: the daily registry lane (`Snapshot publish`) was stale for the
whole week by design of its own failure — anything consuming that lane
(rather than the production site) saw a 7-day-old snapshot until #650 landed.