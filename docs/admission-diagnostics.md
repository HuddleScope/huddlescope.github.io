# Admission diagnostics and production rollout checks (issue #339, GATE-06)

This runbook answers one question for any source or article: **why was it
admitted, rejected or withheld, and did an older record bypass the policy that
applies today?** It also covers the export invariant that keeps records
without a valid admission decision off the site, the live checks for the six
reported URLs, rollback, disabling a source, and safe re-enabling.

Supported scope today is the **NFL only**. The regression corpus of this
incident (`internal/domain/testdata/nfl_relevance/golden/`, the GATE-05
end-to-end tests) is metadata-only and keyed by reason codes, so a future
multi-league classifier (#309) can reuse it as negative/positive examples per
league instead of rewriting it.

Related: [nfl-admission-policy.md](nfl-admission-policy.md) (policies),
[nfl-relevance.md](nfl-relevance.md) (classifier and reason codes),
[nfl-relevance-rollout.md](nfl-relevance-rollout.md) (shadow mode),
[reclassify.md](reclassify.md) (stored records, quarantine, rollback).

## Contents

- [Diagnostic commands](#diagnostic-commands)
- [Export invariant: no valid admission, no publication](#export-invariant-no-valid-admission-no-publication)
- [Production rollout](#production-rollout)
- [Disable a source](#disable-a-source)
- [Safe re-enable](#safe-re-enable)
- [Audit record, 2026-12-02 (ruleset 4)](#audit-record-2026-12-02-ruleset-4)

## Diagnostic commands

None of these commands writes to the database, the site data or feed-health
state. `explain` and `trace` do not touch the network; `shadow` fetches each
named feed once. Output is deterministic for the same input, configuration and
ruleset, and every report carries the ruleset version.

| Question | Command | Network | Storage |
| --- | --- | --- | --- |
| Why would this one article be admitted? | `huddlescope relevance explain --source <id> --url <url> --title <title> [--summary ...] [--tag ...] [-o json]` | none | none |
| ...and which team pages would it reach? | `huddlescope relevance trace --source <id> --title ... --summary ...` | none | none |
| What would production do with a feed's current entries? | `huddlescope relevance shadow --source pfn,pft-nbc --items -o json` | one fetch per feed | none |
| Why is a **stored** story visible, and did it bypass today's policy? | `huddlescope relevance reclassify --dry-run -o json [--check-url <url>]` | none | read only |
| What did the last export withhold? | the export summary → `admission_eligibility` (written by `export run --summary <file>`) | — | — |
| Per-source gate counters of real ingests | `huddlescope ingest sources --output json` → `nfl_gate` | — | read only |

`--source` takes a comma-separated list or repeats (`--source pfn --source
pft-nbc`, or `--source pfn,pft-nbc`). In zsh, do not build the flags in one
unquoted string: zsh does not word-split it.

### `relevance explain`

Metadata only: nothing is fetched (not even the article), stored or
published. It reports:

| Field | Meaning |
| --- | --- |
| `mode` | Always `explain`; `production_write` is always `false`. It is the verdict of the **current** configuration, never a record of what production stored. |
| `source` | `known`, `enabled`, `category`, `requires_nfl_filter`, `declared_policy`, `effective_policy`, and `policy_override` when they differ: `category_all_sports`, `requires_nfl_filter`, `missing_or_invalid_policy`, `unknown_source` (all mean strict). |
| `ruleset_version` | The `conf/nfl_relevance.yaml` version used. |
| `classifier` | Decision, every reason code and the evidence strings (`title:lakers`, `url:nba`, ...). `outcome_reason` is the one code that decided it. |
| `admission`, `admitted` | The decision under the effective policy. |
| `basis` | Why: `classifier_accept`, `dedicated_policy_trust`, `strict_requires_accept`, `dedicated_negative_content`, `empty_input`, `gate_unavailable`. |
| `anomaly` | Admitted content to review: `admitted_on_policy_trust` (dedicated feed, classifier did not confirm) or `admitted_with_non_nfl_evidence` (accepted despite other-sport or college evidence). |
| `input` | Title, URL and bounded tags echoed back; the summary is reported by length only. |

```bash
huddlescope relevance explain --source pfn \
  --title "Breaking: Luka Doncic sparks fan debate with stance on Lakers future" \
  --url https://www.profootballnetwork.com/nba/luka-doncic-lakers-future-fans-react/ \
  --tag NFL --tag News
# mode        explain (current configuration; nothing fetched, stored or published)
# source      pfn (known true, enabled true, category national, requires_nfl_filter false)
# policy      strict
# ruleset     4
# classifier  reject_non_nfl (url_section_decides)
# reasons     tag_nfl text_other_sport_team url_non_nfl_section url_section_decides url_slug_non_nfl
# evidence    slug:lakers tag:nfl title:lakers url:nba
# admission   reject_non_nfl (admitted false, basis strict_requires_accept)
```

### `relevance shadow`

The JSON report is marked `"mode": "shadow"`, `"production_write": false`:
these are shadow verdicts for the entries fetched now, distinct from what
production stored. Per source it reports `category`, `declared_policy`, the
effective `policy`, `ruleset_version`, `fetched`, `classified`, `accepted`,
`rejected`, `ambiguous`, `withheld`, counts per `outcomes` code, per `bases`
code and per `anomalies` code. With `--items`, every entry carries its
decision, admission, reasons, evidence, `basis` and `anomaly`. Without
`--items`, a bounded `samples` list keeps at most 3 entries per admission
decision and per anomaly. Titles are sanitised and capped. URLs are redacted,
and summaries are never printed.

### `relevance reclassify --dry-run`: history of stored records

Each item now carries `history`, the stored admission record compared with
the current gate:

| `history` | Meaning |
| --- | --- |
| `unrecorded` | Stored before decisions were recorded (legacy row); only the current gate speaks for it. |
| `invalid_record` | A record exists but is not a valid accept (missing ruleset, unknown policy, non-accept decision). |
| `recorded_admitted_now_withheld` | Recorded as admitted, but the current gate withholds it: **it bypassed today's policy**. |
| `policy_changed` | Still admitted, under a different source policy than recorded. |
| `ruleset_changed` | Still admitted, recorded under an older ruleset. |
| `consistent` | The record matches the current gate. |

## Export invariant: no valid admission, no publication

Every publication path reads the catalogue through one eligibility check
(`domain.EligibilityGate`) **before** clustering and scoring: the snapshot
(`homepage.json`, latest, team/person/tag indexes), story pages, grouping,
scoring and `RebuildRanking`. Because ranking runs only on eligible stories, no
editorial score can promote an ineligible one (pinned by
`TestExportEligibility_RankingCannotPromoteIneligible`).

A stored story is eligible when:

1. it has a **valid** admission record (accept, known policy, named ruleset)
   taken under the source's **current** effective policy
   (`eligible_recorded`), or
2. otherwise (legacy row, invalid record, or a policy that changed since),
   the current gate admits it from the stored title, summary, URL and stored
   feed categories (`eligible_reevaluated`).

Anything else is withheld (`no_valid_admission`). Without a ruleset only
case 1 is eligible (fail closed).

Coordination with GATE-04: legacy rows are re-evaluated rather than dropped,
so legitimate NFL stories stored before decisions were recorded stay
published. This is the same verdict `relevance reclassify` computes. A ruleset
change does not silently drop recorded stories: it is applied to stored rows
through a reviewed reclassification. The publish gate still denies a zero-story
snapshot over a populated deployment, and the last-known-good site stays live
on any failed export.

Every export reports the pass in its summary (`export run --summary <file>`):

```json
"admission_eligibility": {
  "considered": 1520, "eligible_recorded": 610, "eligible_reevaluated": 880,
  "withheld": 30, "by_history": {"consistent": 610, "unrecorded": 905, "invalid_record": 5},
  "samples": [{"story_id": "...", "source_id": "pfn", "url": "...", "decision": "reject_non_nfl",
               "history": "unrecorded", "reasons": ["url_non_nfl_section", "..."]}]
}
```

`samples` is capped at 20. The export log also prints `Warning: N of M stored
stories withheld from export without a valid admission decision`. A sudden
rise in `withheld` after a configuration change means a policy was tightened
or a ruleset is missing. Check it with `relevance explain` on a sample.
Export loads the same ruleset as ingest (`HSC_RELEVANCE_FILE`, default
`conf/nfl_relevance.yaml`). When it is missing, export logs `no NFL relevance
ruleset is loaded` and withholds every story without a valid recorded decision
(reason `gate_unavailable`). An invalid ruleset fails the export, so the
last-known-good site stays live.

## Production rollout

1. **Offline gates (CI):** golden corpus, GATE-05 reported-leak regression
   tests, the eligibility tests, `make e2e`.
2. **Shadow every source you will (re-)enable,** reviewing every `anomaly`
   and every accepted item from `strict` sources by hand:
   `huddlescope relevance shadow --source <ids> --max-entries 50 --items -o json`.
   Stop the rollout if clear non-NFL content is admitted.
3. **Reclassify stored rows** (dry run, review `history`, then apply), as in
   [reclassify.md](reclassify.md).
4. **Fresh deployment:** `gh workflow run publish-site.yml --ref main -f publish=true`.
   Check `admission_eligibility` in the run's export summary.
5. **Verify the live site** (below), including legitimate NFL coverage.

### Verify the six reported URLs on the live site

Check story pages by slug (a story page outlives its homepage slot) as well as
the sitemap, homepage and the Falcons page. Each check must print nothing:

```bash
SITE=https://huddlescope.github.io
curl -fsSL "$SITE/sitemap.xml" -o /tmp/sitemap.xml
for slug in luka-doncic lebron-james-2011-finals whitlock chalamet \
            long-expected-mlb-lockout colorado-state-fires-jim-mora; do
  grep -o "<loc>[^<]*${slug}[^<]*</loc>" /tmp/sitemap.xml | sed 's/<[^>]*>//g' |
    while read -r u; do echo "STILL LISTED ($(curl -s -o /dev/null -w '%{http_code}' "$u")): $u"; done
done
curl -fsSL "$SITE/nfl/teams/atlanta-falcons/" | grep -i "jim mora" && echo "MORA STILL ON FALCONS"
```

Then check that legitimate coverage is intact: the homepage has stories from
several publishers, team pages are populated, and `admission_eligibility`
shows only the expected withheld rows. The slug fragments match the reported
titles. Some legitimate stories share words ("lebron" in an NFL fan-reaction
headline), so review each hit before you treat it as a leak.

## Disable a source

Set `enabled: false` on the source in `conf/sources/` and merge it (ingest
stops at the next run). Its already-admitted stories stay published. To remove
them too, run `relevance reclassify --source <id>` (dry run, then `--apply`
with a backup) and republish. To roll back a ruleset, revert
`conf/nfl_relevance.yaml`. The ruleset version is recorded with every decision
and every report, so earlier records remain explainable.

## Safe re-enable

Re-enable a source only when all of these hold:

1. `relevance shadow --source <id> --items` over at least one full feed page
   shows **no** admitted non-NFL item after manual review. Anomalies have been
   reviewed, and withheld NFL items are an accepted cost.
2. Its policy is explicit and right (`strict` for mixed-content publishers).
3. The reported-leak regression tests pass.

Then set `enabled: true`. After the next ingest and deployment, check the
source's `nfl_gate` counters (`ingest sources --output json`) and the export
`admission_eligibility`.

## Audit record, 2026-12-02 (ruleset 4)

This was a read-only shadow run of every enabled non-team source, plus PFN,
PFT (disabled) and a sample of team and team-blog feeds. It used one fetch
per feed and up to 50 entries.

| Source | Category | Policy | Enabled | Fetched | Accepted | Rejected | Ambiguous | Anomalies |
| --- | --- | --- | --- | ---: | ---: | ---: | ---: | --- |
| pfn | national | strict | yes | 50 | 32 | 17 | 1 | – |
| pft-nbc | national | strict | **no** | 30 | 22 | 2 | 6 | – |
| walterfootball | draft | strict | yes | 10 | 10 | 0 | 0 | 1 non-NFL evidence |
| espn-nfl | national | nfl_dedicated | yes | 24 | 23 | 1 | 0 | 5 policy trust |
| cbs-nfl | national | nfl_dedicated | yes | 36 | 33 | 2 | 1 | 1 policy trust |
| awfulannouncing | all-sports | strict | yes | 15 | 10 | 5 | 0 | – |
| yahoo-sports-nfl | national | nfl_dedicated | yes | 50 | 50 | 0 | 0 | 3 policy trust |
| pfrumors | aggregator | nfl_dedicated | yes | 15 | 15 | 0 | 0 | – |
| nfltraderrumors | aggregator | nfl_dedicated | yes | 10 | 10 | 0 | 0 | – |
| yardbarker-nfl | aggregator | strict | yes | 20 | 19 | 0 | 1 | – |
| pff | national | strict | yes | 25 | 23 | 0 | 2 | – |
| theguardian-nfl | national | nfl_dedicated | yes | 20 | 20 | 0 | 0 | – |
| skysports-nfl | national | nfl_dedicated | yes | 20 | 20 | 0 | 0 | 2 policy trust |
| bbc-american-football | national | strict | yes | 48 | 47 | 1 | 0 | – |
| thephinsider, arrowheadpride, bigblueview | team-official | team_dedicated | yes | 30 | 30 | 0 | 0 | – |
| official-kc, official-mia | team-official | team_dedicated | yes | 32 | 32 | 0 | 0 | 20 policy trust |

Manual review:

- **Admitted:** every anomaly was NFL content: team game recaps (including
  the Chiefs' Spanish and German recaps), Haloti Ngata, Warren Sapp, coaching
  and roster stories. Every accepted PFN and PFT item was NFL. PFN's NBA,
  WNBA and college fan-reaction items, including the current Doncic, Whitlock,
  LeBron James and Chalamet stories, were rejected.
- **Borderline (follow-up):** `bbc-american-football` admitted "Brady ends
  association with Birmingham City" (an association-football club story) on a
  summary `nfl` mention (`explicit_nfl_evidence`, URL `/sport/football/`).
  It is not one of the reported leaks, and it is about an NFL figure. Its
  primary subject is soccer, though, so it should become a GATE-02 ruleset
  case.
- **Withheld NFL coverage (accepted cost):** PFT ambiguous on stories without
  explicit NFL wording (Ngata, Sapp, Shough, Crosby). CBS withheld one
  NFL-and-college roundup. BBC rejected a Kaepernick retrospective.
- **Re-enable verdict for `pft-nbc`:** no non-NFL item admitted (the MLB
  lockout and Colorado State/Mora items were rejected), so it meets the
  re-enable criteria on content. Enabling it is a separate, reviewed config
  change.

### Live site, 2026-12-02 (build `d33caf1`, data as of 15:09 UTC)

The homepage did not show any of the six URLs. The sitemap still listed the
reported story pages, which all served HTTP 200, among many other legacy
NBA/WNBA story pages. The Falcons page still mentioned Mora. That deployment
ran before any `relevance reclassify --apply` had taken effect on these rows.
Unrecorded legacy rows the gate rejects are withheld by the export invariant
at the next export even before reclassification, and story pages absent from
the export are pruned. After the next fresh deployment, rerun the
verification above and record the result here.
