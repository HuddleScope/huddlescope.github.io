# Release Gate Runbook: Production End-to-End Verification

This document describes how to execute the production release gate for verifying Cloudflare → GitHub Pages deployments (HS-058).

## Contents

- [Overview](#overview)
- [Prerequisites](#prerequisites)
- [Execute the Release Gate](#execute-the-release-gate)
- [Evidence Template for Issue #110](#evidence-template-for-issue-110)
- [Failure Scenario Matrix](#failure-scenario-matrix)
- [publish-site.yml step graph (current, issue #457 / SNAP-08)](#publish-siteyml-step-graph-current-issue-457--snap-08)
- [Quarterly Re-run Instructions](#quarterly-re-run-instructions)
- [Exit Codes](#exit-codes)

## Overview

The release gate verifies:
- **AC-1**: Cloudflare cron is observed firing and each dispatched run is discoverable in Actions
- **AC-2**: Two scheduled consecutive runs complete without manual intervention and publish a fresh nonempty snapshot
- **AC-3**: The live homepage and `/status/feeds/` are consistent with Turso and the workflow log
- **AC-4**: Failure scenarios keep the last-good site and produce a visible failure signal
- **AC-5**: Verification evidence (timestamps, counts, run links, deployed commit) is attached to the issue

## Prerequisites

Before running the release gate, ensure:

1. **GitHub CLI is authenticated** with the `HuddleScope/huddlescope.github.io` repository:
   ```bash
   gh auth login
   gh repo view HuddleScope/huddlescope.github.io
   ```

2. **Required tools installed**: `bash` (>=5.0), `jq`, `curl`, `gh`

3. **Repository access**: Read access to GitHub Actions runs and Pages, write access to trigger workflows

## Execute the Release Gate

### Section G1: Discover Recent Runs

```bash
gh run list -R HuddleScope/huddlescope.github.io --workflow publish-site.yml \
  --json databaseId,displayTitle,runNumber,runName,event,createdAt,status,conclusion,headSha,url \
  --limit 20
```

Look for at least two completed runs with `workflow_dispatch` events or cron-triggered runs (7,37 UTC pattern) spaced at least 30 minutes apart.

Record the URLs and artifact IDs from the run list output.

### Section G2: Manual Dispatch and Wait

```bash
# Dispatch a manual run
gh workflow run publish-site.yml -R HuddleScope/huddlescope.github.io --field publish=true

# Poll until complete (bounded timeout)
gh run wait --run-id <RUN_ID> -R HuddleScope/huddlescope.github.io --timeout 15m
```

Record the conclusion (`success`, `failure`, `cancelled`) and the deployed commit SHA from the run log.

### Section G3: Live Site Verification

```bash
# Fetch live homepage
curl -s https://huddlescope.github.io/ | grep -o 'data-articles="[0-9]*"' | cut -d'"' -f2

# Fetch live feeds status page
curl -s https://huddlescope.github.io/status/feeds/ | grep -o 'data-articles="[0-9]*"' | cut -d'"' -f2

# Compare against the deploy binding (GHCR) and the live heartbeat;
# news data is never committed to Git
huddlescope snapshot binding get | jq .
curl -s https://huddlescope.github.io/data/heartbeat.json | jq -r '.ingested_at, .published_at'
```

Verify that the live story counts and timestamps match the deploy binding and the run's `snapshot-<runId>` artifact.

### Section G4: Local Failure Drills (Offline)

```bash
# Test empty database behavior
HSC_STORAGE_BACKEND=sqlite-file HSC_DATA_DIR=/tmp/test-data HSC_DATA_FILE=/tmp/test-data/data.json \
  bash -c 'sqlite3 /tmp/test-data/test.db "DELETE FROM stories;" && rm -f /tmp/test-data/data.json'

# Test invalid Turso credentials
HSC_STORAGE_BACKEND=turso TURSO_DATABASE_URL=invalid-url TURSO_AUTH_TOKEN=invalid-token \
  make test

# Test partial failure with timeout
HSC_REQUEST_TIMEOUT=1ms \
  make test
```

### Section G5: Generate Evidence

```bash
HSC_EVIDENCE_DIR=$HOME/.pi/huddlescope/evidence-$(date +%Y%m%dT%H%M%SZ) \
  bash scripts/release-gate.sh --local-only
```

The evidence directory contains:
- `evidence.json`: Machine-readable evidence with timestamps, counts, run links, artifact IDs, deployed commit, and per-AC PASS/FAIL status
- `evidence.md`: Human-readable summary ready to paste into GitHub issue comments

## Evidence Template for Issue #110

When posting evidence to GitHub issue #110, include:

```markdown
### Release Gate Evidence
**Date**: 2026-11-19
**Evidence path**: $HOME/.pi/huddlescope/evidence-20261119T120000Z/

**Summary**:
- **AC-1**: PASS - Two cron-triggered runs observed
- **AC-2**: PASS - Fresh snapshot with generatedAt: 2026-11-19T12:00:00Z
- **AC-3**: PASS - Live site consistent with the deploy binding
- **AC-4**: PASS - All failure scenarios preserve last-good state
- **AC-5**: PASS - Evidence generated

**Run Links**:
1. https://github.com/HuddleScope/huddlescope.github.io/actions/runs/12345
2. https://github.com/HuddleScope/huddlescope.github.io/actions/runs/12346

**Artifacts**: artifact-1, artifact-2

**Deployed Commit**: de9265f23a9e273c89bb45302dc6214beddc36a9
```

## Failure Scenario Matrix

| Scenario | Covered By | External Observation |
|----------|------------|---------------------|
| Expired Cloudflare Worker token | G4 (local drills), docs | Cloudflare `wrangler logs` 401 error, no new Actions run |
| Turso outage | Go tests (TestReleaseGateStorageOutageKeepsLastGood) | Workflow skips deploy, last-good site preserved |
| RSS feed total failure | Go tests (TestReleaseGateFeedTotalFailureKeepsLastGood) | Run fails, heartbeat status `failed`/`partial` |
| Pages upload failure | Go tests (publish-decision table) | Actions log shows `upload-pages-artifact` failure, deploy skipped |
| Empty export | Go tests (publish-decision table), G4 | Homepage shows labeled empty state, `generatedAt` truthful |

## publish-site.yml step graph (current, issue #457 / SNAP-08)

```
resolve job: trusted-event guard (cron/manual dispatch on main, or a green CI push to main) → pin main HEAD SHA → publish intent
supervisor job (privileged: the only job with Turso credentials; packages: write):
  checkout pinned SHA → setup-go → build CLI
  → **Decide whether backup ingest should run** (ingest should-run --stale-after 75m; fail closed on DB error)
  → **Run backup ingest (when stale or forced)** (ingest run --mode backup [--force]; lease enforced)
  → **Export + build the v1 JSON snapshot artifact** (export run --json-artifact; always runs)
  → **snapshot validate** → **snapshot publish** to GHCR (immutable generation tags) → upload snapshot-<runId>
deploy-less consumer job `publish` (NO Turso credentials; packages: read):
  checkout pinned SHA → setup-go → build CLI
  → **snapshot resolve** (newest compatible, non-expired committed generation; pinned digest + archive sha256)
  → **snapshot fetch --expected-sha256** (download exactly the pinned bytes)
  → **snapshot inspect** (generation id, data-as-of)
  → **Publish gate vs the durable deploy-binding** (older data denied; identical data + newer site commit allowed; identical + same commit skips; unreadable binding fails closed)
  → set up pinned Hugo → **snapshot validate + make site-build** (re-projects the committed state into a clean workspace; no storage)
  → **Verify no demo markers** → **Verify rendered HTML against a fresh projection**
  → binding manifest artifact → configure-pages → upload-pages-artifact (when the gate allows)
deploy job (pages: write, id-token: write, packages: write; github-pages environment):
  **Re-check the durable binding immediately before deploy** (same gate; skip a candidate superseded since the build)
  → deploy-pages → **Record the last-deployed binding** (snapshot binding put: monotonic, write-verified; a failed put does not undo the deploy, the next run re-deploys and records) → **Verify live site serves this release** (scripts/live-smoke.sh: build marker = deployed SHA, header/hero, assets; retries with backoff, fails the run; see docs/visual-testing.md)
```

### force_ingest input (issue #163 / AC-6)

`force_ingest` is a **maintenance-only** workflow_dispatch input (boolean, default
`false`). When true, the ingest step runs even if Turso is fresh — but it
**skips only the staleness pre-check, never the distributed lease**. A held
lease still produces `skipped_locked`. The Cloudflare Worker dispatch body
must **NOT** include `force_ingest` (enforced by `scheduler/src/index.test.js`).

### heartbeat-check.yml (issue #163 / AC-9)

The heartbeat check is split into two independent checks:

1. **Ingest freshness (Turso)** — `huddlescope ingest should-run --stale-after 90m --output json`.
   Fail-closed on DB error. Answers "did any host successfully ingest recently?"
2. **Publication freshness (deployed site)** — HTTP `curl` of
   `https://huddlescope.github.io/data/heartbeat.json`, then a **lag check**
   (issue #580 / SNAP-11): the deployed `ingested_at` (the committed data
   anchor the artifact carries) must not be older than Turso's
   `committed_as_of`. Answers "does the live site reflect the newest committed
   state?"

Publication quiesces by design: a cycle that changes nothing produces the same
generation and deploys nothing, so the live `published_at` legitimately stays
at the last content change. It is reported for context, never used as a
wall-clock gate.

Neither check reads the checkout's `web/data/heartbeat.json` (a historical
repo file) as a remote signal.

## Quarterly Re-run Instructions

To re-run the release gate quarterly:

```bash
# 1. Verify gh is authenticated
gh auth status

# 2. Run the gate
bash scripts/release-gate.sh --local-only  # For offline drills

# 3. For production evidence
bash scripts/release-gate.sh --live

# 4. Post evidence to issue #110 as a comment
```

## Exit Codes

- **0**: All AC pass
- **1**: One or more AC fail

---

**Last Updated**: 2026-11-19
