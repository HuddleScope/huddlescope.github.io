# Rolling out mixed-sport feeds behind the NFL gate (issue #178, FEEDS-11)

This is how the four mixed-sport publishers (Sports Illustrated, Bleacher
Report, Front Office Sports, Awful Announcing) are validated, enabled one at a
time (#175, FEEDS-08), monitored, and rolled back. The classifier and its
rules are described in [nfl-relevance.md](nfl-relevance.md).

## Contents

- [1. Offline checks (every CI run)](#1-offline-checks-every-ci-run)
- [2. Shadow mode (before enabling a source)](#2-shadow-mode-before-enabling-a-source)
- [3. Enabling a source (FEEDS-08)](#3-enabling-a-source-feeds-08)
- [4. Monitoring after rollout](#4-monitoring-after-rollout)
- [5. Rollback](#5-rollback)

## 1. Offline checks (every CI run)

| Check | Where | What it proves |
| --- | --- | --- |
| Golden corpus | `internal/domain/testdata/nfl_relevance/golden/` ([README](../internal/domain/testdata/nfl_relevance/golden/README.md)), `relevance_golden_test.go` | 64 reviewed, metadata-only cases (16 per publisher on average) across 9 scenarios get their exact decision and reason codes. Ambiguous or malformed metadata is never accepted. Results are byte-identical across runs, input order, tag order, rebuilds and concurrent use. |
| Ruleset fixtures | `internal/domain/testdata/nfl_relevance/ruleset-v<N>.yaml` | Rule-level cases for the current ruleset version. |
| Integration | `internal/e2e/relevance_gate_test.go` | Through the real binary, `fetch -> normalize -> classify -> persist -> export` never writes a rejected or ambiguous entry to the database, `homepage.json`, story pages or any other file. A team-dedicated feed exports exactly what it exports without the mixed source. Disabling the mixed source keeps its published stories and URLs. `relevance shadow` writes nothing. A `national`/`confirmed_xml` source under the strict policy never publishes the reported PFN NBA/WNBA stories, and a sources file without `admission:` fails closed (issue #334). |

All of them run offline in `make test` with no network access.

## 2. Shadow mode (before enabling a source)

```bash
# Every strict-policy source in conf/sources/ (enabled or not); --source
# evaluates any source under its own admission policy (issue #334):
huddlescope relevance shadow
# A publisher not registered yet, with every decision listed for review:
huddlescope relevance shadow --url https://frontofficesports.com/feed/ --items
# JSON for diffing two runs or two ruleset versions:
huddlescope relevance shadow --source bleacherreport --items -o json > shadow.json
```

The command fetches each feed once, classifies up to `--max-entries`
(default 200) entries with the configured ruleset, and prints per-publisher
fetched / classified / accepted / rejected / ambiguous counts plus counts per
outcome code. It writes **nothing**: no database row, site data, feed-health
state or story page. Fetch failures (HTTP, parse) are reported per feed,
apart from the gate counters, and make it exit 1 after the report.

Every report is marked `"mode": "shadow"`. It also carries per-source
withheld counts, admission bases, anomalies and bounded samples (issue #339).
To explain a single article offline, use `huddlescope relevance explain`. See
[admission-diagnostics.md](admission-diagnostics.md).

Review with `--items`:

- **False positives** (accepted, but not NFL news) are the blocker. Fix the
  ruleset before enabling the source.
- **Withheld NFL stories** (ambiguous) are the accepted cost of a
  conservative gate. Look for patterns worth a rule, but never accept on
  weak evidence.

### Shadow report, 2026-12-08 (ruleset 4/5, issue #412 FEEDS-12)

Re-run of the gated candidates before their staged enablement. One fetch per
feed, strict policy, `--items` review of every accepted entry.

| Publisher | Fetched | Accepted | Rejected | Ambiguous (withheld) |
| --- | ---: | ---: | ---: | ---: |
| ProFootballTalk (`pft-nbc`, was disabled) | 30 | 29 | 0 | 1 |
| Bleacher Report (was disabled) | 200 | 112 | 84 | 4 |
| Sports Illustrated (was disabled) | 89 | 30 | 58 | 1 |
| Front Office Sports (was disabled) | 50 | 8 | 33 | 9 |

Review findings:

- **False positives: none found.** Every accepted entry was read; two entries
  flagged by the anomaly scan ("admitted_with_non_nfl_evidence") were both
  NFL stories (a Jaguars piece, an NFL-draft scouting piece) whose summaries
  incidentally name college terms.
- **Action:** `pft-nbc`, `bleacherreport`, `sportsillustrated` and
  `frontofficesports` enabled 2026-12-08 in `conf/sources/nfl.yaml` (dated
  probes in the file report healthy/valid_feed).

### Shadow report, 2026-12-02 (ruleset v3, GATE-02)

Ruleset 3 (issue #335) stops an `/nfl/` URL section from deciding on its own
and ranks the headline and feed categories above the summary, URL and slug.
One fetch per feed, up to 200 entries, strict policy.

| Publisher | Fetched | Accepted | Rejected | Ambiguous (withheld) |
| --- | ---: | ---: | ---: | ---: |
| Sports Illustrated | 82 | 15 | 67 | 0 |
| Bleacher Report | 200 | 63 | 132 | 5 |
| Front Office Sports | 50 | 10 | 32 | 8 |
| Awful Announcing | 15 | 12 | 3 | 0 |
| ProFootballTalk (`pft-nbc`, disabled) | 30 | 23 | 2 | 5 |
| Pro Football Network | 50 | 36 | 14 | 0 |

Review findings:

- **False positives: none found.** Every accepted entry with a corroborated
  URL, a college or other-sport signal, or an incidental mention was read.
- **Reported leaks:** PFT's "Long-expected MLB lockout is coming tonight" and
  "Colorado State fires Jim Mora for cause" are rejected
  (`primary_non_nfl`). The four reported PFN NBA/WNBA URLs stay rejected by
  their sections.
- **Possessives:** a later PFT item, "Jim Mora strongly denies Colorado
  State's allegations", was accepted at first. Normalization turned "State's"
  into `states`, so the college term never matched, and the summary's NFL
  wording accepted it. Normalization now drops a possessive `'s` (contractions
  such as "don't" are unchanged). The item is withheld as ambiguous: the
  headline subject is a college, and the summary names his NFL past.
- **Accepted that were withheld before:** an NFL headline with a former
  college or NBA career in the background ("Former Heisman winner signs
  with the Denver Broncos practice squad").
- **Withheld by design:** an `/nfl/` story whose headline names no team or
  NFL term ("Jauan Jennings clears waivers, free to sign with any team").
  SI's `/nfl/<team>/` stories are still accepted, because the team segment
  corroborates the section.
- **Dedicated feeds** (`espn-nfl`, `cbs-nfl`, `yahoo-sports-nfl`, Guardian,
  Sky, `pfrumors`, `nfltraderrumors`, `official-atl`, `bigblueview`): only
  multi-sport betting promos, a `/college-football/` story and a cross-sport
  newsletter are withheld. "Golden Nuggets: We're on the New York Giants"
  showed that everyday words must stay off `other_sport_teams`. "Nuggets",
  "Rockies" and "Islanders" were removed before release.

### Shadow report, 2026-12-01 (ruleset v2)

Counts only. Up to 1,000 entries per feed, one fetch each.

| Publisher | Feed | Fetched | Accepted | Rejected | Ambiguous (withheld) |
| --- | --- | ---: | ---: | ---: | ---: |
| Sports Illustrated | `https://www.si.com/feed` | 87 | 17 | 66 | 4 |
| Bleacher Report | `https://feeds.bleacherreport.com/articles` | 662 | 280 | 367 | 15 |
| Front Office Sports | `https://frontofficesports.com/feed/` | 50 | 9 | 33 | 8 |
| Awful Announcing | `https://awfulannouncing.com/feed` | 15 | 8 | 6 | 1 |

Review findings:

- **False positives: none found.** All 314 accepted entries were read. Each
  rests on an NFL URL section (SI, Awful Announcing), an NFL category
  (Bleacher Report, Awful Announcing), or "NFL" or a full team name in the
  title or summary. Accepted NFL-adjacent stories, such as an NFL draft
  scouting report on a college player or a newspaper laying off its Bucs
  beat reporter, are in scope.
- **Withheld NFL stories (by design):**
  - SI fantasy-football pieces published outside `/nfl/`, which carry only
    generic football words.
  - Front Office Sports stories that name a team by nickname only
    ("Steelers", "Browns", "Falcons"). Front Office Sports categories never
    name the league.
  - Bleacher Report NFL draft prospect stories tagged "College Football"
    (conflicting evidence).
- **Rejections:** checked by section and category: NBA, MLB, NHL, college
  football and basketball, WWE, golf, tennis and boxing. No NFL story was
  rejected outright.
- **Per-publisher shape:** SI decides almost everything by URL section (75 of
  87). Bleacher Report relies on its league categories and also lists author
  names as categories, which never match. Front Office Sports has neither
  sections nor league categories, so it has the highest withheld share
  (16%). Enable it last and watch its counters.

Ruleset changes made from this review (v1 to v2):

- `soccer` is a non-NFL term. Four Bleacher Report soccer stories whose only
  signal was the category "Football" moved from ambiguous to rejected. No
  accepted entry changed.
- `fbs` and `fcs` were tried and dropped. They withheld two genuine NFL
  stories, an obituary for a Broncos assistant who had won FCS titles and an
  NFL feud story using "FBS" as slang, and caught nothing the rules did not
  already reject.

Re-run the shadow report and compare it with this table before enabling each
source, and after every ruleset change.

## 3. Enabling a source (FEEDS-08)

One publisher at a time:

1. The source is in `conf/sources/` with `category: all-sports` and
   `verification: requires_nfl_filter`, `enabled: false`. All four
   publishers are registered this way (#175), under the ids of their golden
   files: `sportsillustrated`, `bleacherreport`, `frontofficesports` and
   `awfulannouncing`. The golden test fails if a golden publisher is missing,
   registered twice, registered under another feed URL or ungated.
   `TestRepoMixedSportSourcesAreBounded` fails if a `requires_nfl_filter`
   source is described as an NFL-only feed or lacks `poll_interval`,
   `max_entries`, a publisher label or license notes.
2. Shadow-run it (`--source <id> --items`) and review it as above.
3. Set `enabled: true`, then commit and deploy. The registrations already
   carry the conservative settings: `priority: 30` (polled after the
   national NFL feeds), `poll_interval: 1h` (fetched at most hourly
   although ingest runs every 30 minutes) and `max_entries` (200 for
   Bleacher Report, which serves about 700 items, 100 for the others; the
   newest items are kept). Requests to one host stay at least 1 s apart and
   the response body is capped at 10 MiB.
4. Watch the next runs (see section 4). Enable the next publisher only after
   one day without false positives.

Stored entries keep the publisher's canonical link (tracking parameters
removed) and its `publication` label, and carry only the headline and a
sanitized summary of at most 1,024 characters: readers follow the link to the
publisher for the article. A story carried by several feeds (the publisher's
own feed, a syndicated copy under the same headline on another source, or
another feed linking the same canonical URL) is clustered into one story and
counted once (`TestCluster_MixedSportSyndicationCountsOnce`). A re-fetched
entry is deduplicated by its GUID or canonical URL.

## 4. Monitoring after rollout

Gate counters are kept apart from feed health. Filtered-out content is never
counted as a failure:

| Signal | Where | Meaning |
| --- | --- | --- |
| `feeds[].nfl_gate` | `web/data/feeds.json`, written by ingest and by the export re-projection | `{ruleset_version, classified, accepted, rejected, ambiguous}` of the source's latest successful fetch, persisted in `source_health` (migration 014) |
| `summary.nfl_gate` | `web/data/feeds.json` | the same counters summed over gated feeds |
| diagnosis `filtered` / `summary.filtered` | `feeds.json`, `/status/feeds/`, `huddlescope ingest sources` | reachable and serving entries, but nothing new for `health.quiet_after` because the gate withheld everything. A content decision, not an outage |
| `outage`, `backing_off`, `degraded`, `unchanged`, `stale` | same | real feed health problems (HTTP, parse, malformed items, 304s, no successful fetch for 24 h). A failing gated feed is an outage, never `filtered` |
| `NFL relevance gate:` section | `huddlescope ingest run` summary | per-source counters for this run |
| `Not due (poll_interval):` section | `huddlescope ingest run` summary | sources skipped this run because their `poll_interval` has not elapsed. Not an attempt: health history, gate counters and diagnosis are unchanged |
| `nfl_gate` | `huddlescope ingest sources --output json` | persisted counters per source |

What to watch for:

- A **sudden rise in `accepted`** or an accepted share far above the shadow
  report means the feed changed shape. Shadow-run it with `--items` and look
  for false positives.
- A **gated feed stuck at `filtered`** means the publisher stopped carrying
  NFL news, or its URLs or categories changed. Shadow-run it.
- **`nfl relevance gate unavailable`** errors mean the ruleset file is
  missing. Every gated feed then withholds everything and is reported as
  failed (fail closed).

## 5. Rollback

Each source rolls back on its own, with no code change:

1. In `conf/sources/`, set `enabled: false` on that source only. Do
   **not** delete the entry or change its `id`. The id ties existing stories,
   publisher labels and feed-health history to the source.
2. Commit and deploy. The next scheduled run stops polling the feed.

What is kept: every story already ingested from the source stays in the
database, on the homepage while it ranks, and on its story page at the same
public URL. Disabling only stops new fetches. Stories age out through the
normal retention policy, like any other story. The integration test
`TestBinaryRelevanceGate_EndToEnd` proves this, homepage URLs and story pages
included. Other sources, gated or not, are unaffected.

To roll back a **ruleset change** instead, revert `conf/nfl_relevance.yaml`
to the previous version together with its fixture and golden labels. Already
stored stories are not re-classified: the gate decides at ingest time only.

To take down a story that should never have been published (a false
positive), archive it with a correction rule ("Correction rules" in
[ops-runbook.md](ops-runbook.md)). Then add the case to the golden corpus
before changing the rules.
