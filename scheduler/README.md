# Cloudflare Worker Cron Dispatcher — HS-019

This Cloudflare Worker triggers GitHub Actions workflows on a 30-minute cadence for the HuddleScope repository.

## Contents

- [Architecture](#architecture)
- [Installation & Deployment](#installation--deployment)
- [Quotas and Limits (Cloudflare Workers Free)](#quotas-and-limits-cloudflare-workers-free)
- [Publication dispatch semantics](#publication-dispatch-semantics)
- [204 Accepted ≠ Completed](#204-accepted--completed)
- [Operations runbook](#operations-runbook)
- [Development](#development)
- [Security](#security)
- [License](#license)

## Architecture

```
┌─────────────────────────────────────────────────────────────────────────────────────┐
│                              Cloudflare Workers Free                                 │
│                                                                                      │
│  ┌───────────────────────────────────────────────────────────────────────────────┐ │
│  │                            huddlescope-dispatcher                              │ │
│  │                                                                                │ │
│  │  scheduled(entry): cron("7,37 * * * *") UTC → POST /actions/workflows/...    │ │
│  │     │                                                                          │ │
│  │     └─► 10s timeout + exponential backoff (3 attempts)                       │ │
│  │               │                                                                │ │
│  │               └─► GitHub REST API dispatch endpoint                          │ │
│  │                      (204 Accepted = queued, not completed)                  │ │
│  └───────────────────────────────────────────────────────────────────────────────┘ │
│                                                                                      │
└─────────────────────────────────────────────────────────────────────────────────────┘
                                      │
                                      ▼
┌─────────────────────────────────────────────────────────────────────────────────────┐
│                              GitHub Actions (Publish site)                         │
│                                                                                      │
│  ┌───────────────────────────────────────────────────────────────────────────────┐ │
│  │                        publish-site.yml workflow                               │ │
│  │                                                                                │ │
│  │  workflow_dispatch trigger ──► ingress ──► concurrency (cancel-in-progress)  │ │
│  │     │                                                                          │ │
│  │     └─► build job: ingest → export → Hugo build                              │ │
│  │     └─► deploy job (optional): Pages artifact upload                        │ │
│  └───────────────────────────────────────────────────────────────────────────────┘ │
│                                                                                      │
└─────────────────────────────────────────────────────────────────────────────────────┘
```

### Why Cloudflare Workers?
- **Cost**: Free tier covers 100k requests/day and 50 scheduled events/day. Our cron runs 48 times/day.
- **Reliability**: Native cron triggers with exponential backoff and bounded retries.
- **Isolation**: No Go runtime dependencies; keeps the Go engine hosting-independent.

### Why a separate Worker instead of GitHub Actions cron?
GitHub Actions itself does not support native cron scheduling — it must be triggered externally (e.g., GitHub's own Actions Schedule, third-party cron, or Cloudflare Workers). This approach avoids the overhead of managing multiple GitHub Actions workflows and ensures a single, authoritative scheduler.

## Installation & Deployment

### Prerequisites
- Node.js 20+ (`node --version`)
- Wrangler CLI (`npm install -g wrangler`)
- GitHub fine-grained personal access token (Actions: Read and write)

### Authentication

Before deploying, log in to Cloudflare:

```bash
cd scheduler
npx wrangler login
```

This opens a browser window. Authorize with your Cloudflare account.

Verify your account details:

```bash
npx wrangler whoami
```

### Token creation (fine-grained)

> **Tip**: For first-time deployment and diagnostics, see `docs/worker-deployment.md` for a complete step-by-step guide including free Cloudflare account setup, `wrangler login`, and verification tests.

1. Go to GitHub → Settings → Developer settings → Personal access tokens → **Fine-grained tokens** → **Generate new token**.
2. Set:
   - **Note**: `huddlescope-cf-worker`
   - **Expiration**: 90 days (rotate quarterly)
   - **Repository access**: Only select repositories → `huddlescope.github.io`
   - **Permissions** → **Repository permissions** → **Actions** → **Read and write**
   - **Organization approvals**: If your account is part of a GitHub organization, request approval.
3. Click **Generate token** and copy it immediately (shown only once).

> **Security note**: Never commit the token to Git, store it in workflow YAML, or add it to `.env.example`. The worker stores it as a Cloudflare secret.

### Deployment steps

```bash
cd scheduler

# Install dependencies
npm install

# Set the GitHub token as a secret (never commit this)
npx wrangler secret put GITHUB_TOKEN

# Deploy to Cloudflare Workers
npx wrangler deploy
```

The deployment outputs the Workers URL (e.g., `https://huddlescope-dispatcher.<your-subdomain>.workers.dev`).

### Re-deploys via GitHub Actions

After first-time bootstrap, future deploys are automated by
`.github/workflows/deploy-cloudflare-worker.yml` (manual `workflow_dispatch`
only; `validate_only` defaults to true). It requires the repo secrets
`CLOUDFLARE_API_TOKEN` (account-scoped, Workers Scripts — Edit only) and
`CLOUDFLARE_ACCOUNT_ID`, and runs `npm ci` + `npm test` + `wrangler` validation
before any upload. See `docs/worker-deployment.md` → "Deployment via GitHub
Actions" for the runbook.

### Verify deployment

```bash
# Health check (soft validation of token presence)
curl -H "Authorization: Bearer YOUR_TOKEN" \
  https://huddlescope-dispatcher.<your-subdomain>.workers.dev/ping
```

`hasToken` echoes whether the request carried a `Bearer` header. It does not
reflect the Worker's `GITHUB_TOKEN` secret (`npx wrangler secret list` checks
that). A plain `curl …/ping` returns `"status":"ok"` with `"hasToken":false`.

Expected response:
```json
{
  "status": "ok",
  "timestamp": "2026-11-12T10:00:00.000Z",
  "hasToken": true
}
```

## Quotas and Limits (Cloudflare Workers Free)

| Resource | Free Tier Limit | Our Usage | Status |
|----------|-----------------|-----------|--------|
| Daily requests | 100,000 | ~48 dispatches + health checks | ✓ OK |
| CPU per request | 10 ms | ~1–2 ms per dispatch | ✓ OK |
| Scheduled events/day | 50 | 48 (7,37 * * * *) | ✓ OK |
| Scheduled payload | 128 KiB | ~200 bytes (dispatch JSON) | ✓ OK |

Reference: [Cloudflare Workerslimits](https://developers.cloudflare.com/workers/platform/limits/)

## Publication dispatch semantics

- **Cron**: `7,37 * * * *` UTC — runs at :07 and :37 past every hour (48 runs/day)
- **Latency**: Actual trigger time may vary by seconds due to Cloudflare's scheduling queue
- **Idempotency**: The GitHub Actions workflow uses `concurrency: cancel-in-progress` to prevent overlapping runs

## 204 Accepted ≠ Completed

The GitHub REST API returns **HTTP 204 No Content** when a workflow dispatch request is accepted and queued. This means:

- ✅ 204: Dispatch queued successfully
- ❌ 204 does NOT mean the workflow completed
- ❌ 204 does NOT indicate success or failure of the underlying run

To monitor actual workflow status:

1. Inspect the `workflow_dispatch` event in GitHub Actions UI
2. Check the workflow run status in `https://github.com/HuddleScope/huddlescope.github.io/actions`
3. Use the GitHub REST API to poll the run status:
   ```bash
   gh api repos/HuddleScope/huddlescope.github.io/actions/runs \
     --jq '.workflow_runs[] | select(.name=="Publish site")'
   ```

See `docs/ops-runbook.md` for real-time status and known issues.

## Operations runbook

### View trigger logs

```bash
# Latest worker logs
wrangler logs

# Filter for publication dispatch events
wrangler logs --level=info --event=publication_dispatch
```

### Troubleshooting

| Symptom | Likely cause | Action |
|---------|--------------|--------|
| 401 Unauthorized | Token expired or revoked | Regenerate token with `wrangler secret put GITHUB_TOKEN` |
| 403 Forbidden | Token lacks Actions:write scope | Create new token with Actions:write permission |
| 404 Not Found | Workflow name or repo incorrect | Verify `WORKFLOW_NAME` and `REPO_*` constants in `src/index.js` |
| 5xx errors | GitHub API transient issues | Worker will retry up to 3 times; check worker logs for details |
| 429 Too Many Requests | GitHub rate limit exceeded | Worker honors `Retry-After` header; check logs for delay duration |
| Cron missing trigger | Worker not deployed or config invalid | Deploy again: `wrangler deploy`; verify `triggers.crons` in `wrangler.toml` |
| 204 returned but no workflow run | GitHub queue delay | Wait 1–2 minutes; check GitHub Actions UI for dispatched run |

### Redeploy

```bash
cd scheduler
wrangler deploy
```

The new version is deployed atomically. Current in-flight dispatches continue on the previous version.

### Rollback

If the current version is broken:

```bash
# List deployments
wrangler deployments list

# Rollback to previous version
wrangler deployments rollback
```

## Development

```bash
# Local dev server (HTTP handler only; scheduled events not available)
npm run dev

# Run tests
npm test

# Format
npx prettier --write src/*.js
```

## Security

- The `GITHUB_TOKEN` is stored as a Cloudflare secret, never in source or logs
- All logs are structured JSON; the code explicitly omits the token from log output
- The worker runs on Cloudflare's edge — no IP exposure
- Token rotation: quarterly, as per best practices

## License

MIT — see `LICENSE` in the root repository.