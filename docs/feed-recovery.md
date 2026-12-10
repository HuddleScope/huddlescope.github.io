# Re-enabling audited RSS feeds (issue #330, RSS-ACCESS-05)

This is the ledger for bringing back feeds that the
[access audit](feed-access-audit.md) (#327) found usable. Feeds come back in
small waves. Each wave is watched over repeated normal production runs before
the next one starts. A feed is **recovered** only when the observation ledger
below shows it working in production. A clean probe or a merged config change
is not enough.

Concluding that zero feeds are recovered is a valid outcome. A feed that fails
in production is rolled back and recorded as failed, not retried.

## Rules

1. **Permission first.** Only feeds with a documented basis for access are
   enabled ([Permission basis](#permission-basis)). Feeds the audit found
   `restricted` or `retired` stay disabled.
   `TestRepoEnabledSourcesAreNotRestricted` fails the build if one is
   enabled.
2. **No forcing.** Recovered feeds use the ordinary ingestion request (the
   built-in or global profile, no per-source `http:` block). They get no
   extra retries and no other identity or route, and a denial is never
   retried ([ops-runbook.md](ops-runbook.md#reason-codes-retry-after-and-retries-issue-329)).
3. **Conservative polling.** Every recovered feed has `poll_interval: 1h`
   (`TestRepoRecoveredFeedsArePolledConservatively`), even though ingest
   runs every 30 minutes. The existing protections stay in place:
   conditional requests, the shared per-host limiter (1 request/second),
   per-source backoff and `Retry-After` cooldowns. Do not shorten the
   interval to prove a feed works.
4. **Gate unchanged.** Mixed-sport feeds go through the deterministic NFL
   relevance gate (#177/#178, ruleset v2). Nothing in this rollout changes
   the ruleset, clustering or deduplication.
5. **Isolation.** A failing feed makes the run `partial`, never `failed`.
   Other sources, ingest and valid Pages deployments carry on
   (ops-runbook "Publication safety contract").
6. **One wave at a time.** The next wave starts only after the current one
   meets [Recovered: exit criteria](#recovered-exit-criteria) or has been
   rolled back.

## Baseline (before wave 1)

Read from Turso on 2026-12-02 with `huddlescope ingest status` and
`huddlescope ingest sources` (read-only):

| Metric | Value |
| --- | --- |
| Latest run | `gm0naWm7akwWS-P6nfUuaQ==`, 10:07:54–10:12:16 UTC, origin `github-backup`, status `ok` |
| Sources checked / succeeded | 54 / 54 |
| Entries fetched | 404 |
| Stories created / updated | 7 / 5 |
| Diagnoses (82 configured) | 47 `healthy`, 7 `quiet`, 28 `disabled`, 0 `outage`, 0 `backing_off` |
| `espn-nfl`, `awfulannouncing` | `disabled`, never attempted |

The baseline run came from the GitHub Actions backup (`publish-site.yml`,
`HSC_RUNNER_ORIGIN=github-backup`). The primary is the Pi/VPS
(`--mode primary`). The ledger records which origin each observation came
from.

## Wave 1 (enabled 2026-12-02): `espn-nfl`, `awfulannouncing`

### Pre-enable evidence

Probes ran from the developer workstation (macOS, residential EU network) on
2026-12-02. That is the same environment as the audit, **not** a deployment
host. Each was one request with `huddlescope ingest sources check
--include-disabled` (no `--record`), using the global profile
`huddlescope-local/0.1 (+dev)`.

| Source | Time (UTC) | Status | Reason | Items | Newest entry | Latency | Redirects |
| --- | --- | --- | --- | ---: | --- | ---: | ---: |
| `espn-nfl` | ≈10:55 | 200 `text/xml;charset=UTF-8` | `valid_feed` | 24 | 01:38 (9.3 h) | 258 ms | 0 |
| `pff-mia-team` | ≈10:56 | 200 `text/xml; charset=utf-8` | `valid_feed` | 25 | 10:30 (0.4 h) | 3318 ms | 0 |
| `pff-kc-team` (corrected `/feed/teams/16`) | ≈10:56 | 200 `text/xml; charset=utf-8` | `valid_feed` | 25 | 10:30 (0.4 h) | 3482 ms | 0 |

`huddlescope relevance shadow` (ruleset v2, `max_entries` 200), same
environment and time:

| Source | Fetched | Accepted | Rejected | Ambiguous | vs. 2026-12-01 shadow report |
| --- | ---: | ---: | ---: | ---: | --- |
| `awfulannouncing` | 15 | 12 | 3 | 0 | consistent (8 / 6 / 1) |
| `bleacherreport` | 200 | 63 | 128 | 9 | consistent once the 200-entry cap is taken into account |
| `frontofficesports` | 50 | 9 | 32 | 9 | consistent (9 / 33 / 8) |
| `sportsillustrated` | 89 | **1** | 87 | 1 | **anomaly**: 17 accepted the day before. Investigate before wave 2 |
| `espn-fantasy` | – | – | – | – | HTTP 404 (`retired`), as audited |

ESPN item shape, checked once from the same environment at ≈11:00 UTC: none
of the 24 item links has a query string, so tracking-parameter
canonicalization leaves ESPN URLs unchanged. The longest description is 221
characters, below the 1,024-character summary cap. Headlines, summaries and
links are therefore stored as ESPN serves them, as ESPN's terms require.

### Permission basis

| Source | Basis | Gaps |
| --- | --- | --- |
| `espn-nfl` | ESPN's RSS FAQ lists this exact feed and permits display with a link to espn.com, provided the content is unmodified and no advertising is placed in ESPN RSS content ([audit](feed-access-audit.md#permission-evidence)). robots.txt allows the path. The site has no advertising: no ad network scripts in `web/` (checked 2026-12-02). | Recheck the no-advertising condition if ads are ever introduced. |
| `awfulannouncing` | The publisher advertises `https://awfulannouncing.com/feed` as "Link to RSS" in its own header and footer. robots.txt allows it ([audit](feed-access-audit.md#permission-evidence)). The site's Disclaimer and Privacy Policy (read 2026-12-02, undated) say nothing about RSS, scraping or automated access. HuddleScope shows only the headline, a sanitized summary and a link. | No terms-of-use page exists (`/terms-of-use/` and `/terms-of-service/` are 404). The parent company's "Legal Information" link (`thecomeback.com/legal-disclaimer.html`) redirects to the homepage and was not read. The basis is a publisher-advertised feed with no restriction found, **not** an explicit licence. Disable it if a restriction turns up. |

### Settings

| Source | Category | Gate | `poll_interval` | `max_entries` | Priority | Profile |
| --- | --- | --- | --- | --- | --- | --- |
| `espn-nfl` | national (NFL-only) | no | 1h | all (≈24) | 1 | built-in / global |
| `awfulannouncing` | all-sports | NFL gate v2 | 1h | 100 | 30 | built-in / global |

## Recovered: exit criteria

A wave-1 feed is **recovered** when all of these hold. Until then it is
"enabled, under observation".

1. At least **6 scheduled production attempts** over at least **24 hours**,
   with no `forbidden`, `auth_required`, `payment_required`, `bot_challenge`
   or `rate_limited` reason, and a failure rate below 20 %.
2. At least one successful attempt from **each origin that runs ingest**
   (Pi/VPS `primary` and `github-backup`). If an origin never fetches it
   (for example the backup skips because the primary is fresh), write that
   down rather than counting it as success. If an origin fails, write that
   down as well.
3. **New entries reach the site:** `last_new_items_at` is set, and stories
   carrying the publisher label appear on `/sources/` or in the homepage data.
4. **Relevance:** no off-topic story is published. For
   `awfulannouncing`, the `nfl_gate` accepted share stays close to the shadow
   report, and a sample of published items is reviewed for false positives.
5. **Deduplication:** a story also carried by another feed is clustered into
   one story (check a story page that lists several publishers). There are no
   duplicate cards for the same canonical URL.
6. **No regression** against the baseline: other sources keep their diagnoses,
   runs stay `ok`/`partial` with no new `failed` runs, and publication keeps
   deploying.

A wave-1 feed is **not recovered** and is rolled back (see
[Rollback](#rollback)) on any of these:

- a denial reason, or an HTTP 429, from any origin;
- `backing_off` for more than 24 h;
- a false positive that the gate let through;
- a publisher restriction found later.

### Observation ledger

Append one row per check. Read it from the shared DB (any host with the
production config, read-only):

```bash
huddlescope ingest status  --config <prod.env> --output json   # last attempt, origin
huddlescope ingest sources --config <prod.env> --output json \
  | jq '.sources[] | select(.source_id=="espn-nfl" or .source_id=="awfulannouncing")'
```

`/status/feeds/` shows the same per-feed data, and `feeds.json` holds
`nfl_gate`.

| Checked (UTC) | Source | Origin(s) seen | Attempts | Failure rate | Last status / reason | Last new items | `nfl_gate` (acc/rej/amb) | Notes |
| --- | --- | --- | ---: | ---: | --- | --- | --- | --- |
| _pending first scheduled runs after merge_ | `espn-nfl` | | | | | | n/a | |
| _pending first scheduled runs after merge_ | `awfulannouncing` | | | | | | | |

**Verdict:** pending. Issue #330 is closed only after this ledger shows the
exit criteria met, or after the feeds are rolled back and recorded as not
recovered.

## Later waves (not enabled)

| Wave | Source(s) | Blocker before enabling |
| --- | --- | --- |
| 2 | `bleacherreport` | Terms review (the audit could not read its `robots.txt`: HTTP 401). Shadow-run again. |
| 2 | `sportsillustrated` | Explain the shadow anomaly (1 of 89 accepted on 2026-12-02 vs 17 of 87 on 2026-12-01) with `relevance shadow --source sportsillustrated --items`. Terms review. |
| 3 | `frontofficesports` | Terms review. Highest withheld share, so it goes last of the gated publishers ([rollout](nfl-relevance-rollout.md)). |
| 4 | PFF team feeds | Review PFF's terms. Decide on team attribution, since team feeds carry league-wide articles ([audit](feed-access-audit.md#pff-team-feeds)). Enable one team first. |
| – | `fox-nfl`, `nfl-com`, `nfl-com-boxscore`, `reddit-r-nfl`, `the-athletic-nfl` | `restricted`: stay disabled until the publisher grants written permission or publishes an open feed. |
| – | `usa-today-nfl` | `restricted` (HTTP 402) from the tested environment, policy unknown. Stays disabled. |
| – | `espn-fantasy`, `the-score` | `retired`: no official replacement feed exists. |

Every later wave repeats this document's steps: permission basis, pre-enable
probe from an authorized environment, settings, ledger and exit criteria.

## Rollback

Each feed rolls back on its own and needs no code change:

1. In `conf/sources/`, set `enabled: false` on that source only. Never
   delete the entry or change its `id`.
2. For a feed whose disposition changed, also set `verification` to
   `restricted` or `retired` (and `acceptable_use: restricted` for a
   restriction). The guard test then keeps it disabled.
3. Commit and deploy. The next scheduled run stops polling it.
4. If a request-profile change caused the problem, revert the source's
   `http:` block (or the `HSC_USER_AGENT` / `HSC_FEED_ACCEPT` change)
   instead. No recovered feed has one today.

Stories already ingested stay published at their URLs and age out through
retention ([rollout](nfl-relevance-rollout.md#5-rollback)). A false positive
that reached the site is archived with a correction rule. To restart a feed's
health history after fixing it, delete its `source_health` row
(ops-runbook "Feed quality and self-diagnostics").

## Reassessing a disabled feed

1. Re-read the publisher's RSS directory, terms and `robots.txt`
   ([audit procedure](feed-access-audit.md#procedure-for-repeat-audits-and-new-sources-cfl-ncaa)).
   Stop if the feed is restricted.
2. From an authorized deployment host, send one
   `huddlescope ingest sources check --source <id> --include-disabled`.
   Exit code 3 means a cooldown is still running: wait for it, do not clear
   it. On a denial, stop: do not try another identity or retry.
3. For a mixed-sport feed, run `huddlescope relevance shadow --source <id>
   --items` and review it.
4. Add a wave section here and enable it with `poll_interval: 1h`.
