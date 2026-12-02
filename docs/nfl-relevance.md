# NFL relevance gate (issues #177 FEEDS-10, #334 GATE-01)

HuddleScope publishes NFL news only. Mixed-sport publishers (Sports
Illustrated, Bleacher Report, Front Office Sports, Awful Announcing, ...)
expose feeds that mix the NFL with the NBA, MLB, college football, soccer and
business stories. Every entry from such a feed passes a **deterministic**
classifier before it is stored.

## Which sources are gated

Every source (issue #334, GATE-01). Each source declares an explicit
`admission:` policy in `conf/sources.yaml` (`strict`, `nfl_dedicated` or
`team_dedicated`). The policy decides what a classification means for that
source: `strict` admits only `accept_nfl`, and a dedicated feed also admits
entries the classifier cannot confirm unless they carry explicit evidence of
another sport. `category: all-sports` and `verification: requires_nfl_filter`
force `strict`. Unknown sources and legacy fetchers are classified strictly.
See [nfl-admission-policy.md](nfl-admission-policy.md) for the policies, the
fail-closed rules and the audit of every declaration.

## Where the gate runs

`Application.admitEntries` (`internal/application/relevancegate.go`) is the
single choke point. Every ingest path (`RunPipeline`, which `huddlescope ingest`
runs, and `RunIngest` with a registry or with legacy fetchers) calls it right
after fetching and the lookback filter, **before** canonicalization, team
assignment and persistence. Only admitted entries are stored, so grouping,
ranking, the homepage, story pages and exports never see withheld entries.

The gate fails closed: when the ruleset file is missing, no source stores
anything, the run is `partial` with `nfl relevance gate unavailable`, and
`ingest` prints a warning. The sources keep their health (no failure and no
backoff): withholding is not a transport error. A malformed or invalid
ruleset, or a missing or invalid `admission:` policy, fails configuration
loading (`huddlescope config check`).

## The classifier

`domain.RelevanceClassifier` (`internal/domain/relevance.go`) reads only feed
metadata: the title, the first `summary_max_runes` of the summary, the feed
item categories and the URL path. It never fetches article bodies and uses no
model, network, clock or randomness. The same input and ruleset always yield
byte-identical decisions, reason codes and evidence (sorted), whatever the
host, locale, time or order of the input.

Text is normalized before matching: HTML tags and entities removed, Unicode
compatibility decomposition with diacritics dropped, lower case, apostrophes
removed and any other punctuation turned into a space. Terms match on whole
words only (`nfl` never matches `NFLX`).

### Evidence

| Kind | Source | Strength |
| --- | --- | --- |
| `url_nfl_section` / `url_non_nfl_section` | a URL path segment in `nfl_path_segments` / `non_nfl_path_segments` | decisive |
| `tag_nfl` / `tag_non_nfl` | a feed category containing an NFL / non-NFL term or a full team name | explicit |
| `text_nfl_term` / `text_non_nfl_term` | title or summary containing `nfl_terms` / `non_nfl_terms` | explicit |
| `text_nfl_team` | a full team name from `conf/teams.yaml` ("Buffalo Bills") | explicit |
| `weak_team_name` | a team short name or alias ("Bills", "Giants", "Washington"), or an upper-case abbreviation in the title ("NYG") | weak |
| `weak_football_term` | `football_terms` ("football", "quarterback", "draft") | weak |

### Decision rules (first match wins)

| # | Condition | Decision | Outcome code |
| - | --- | --- | --- |
| 1 | no title, summary, tags or URL path | `ambiguous` | `empty_input` |
| 2 | NFL and non-NFL URL sections | `ambiguous` | `conflicting_evidence` |
| 3 | NFL URL section only | `accept_nfl` | `url_section_decides` |
| 4 | non-NFL URL section only | `reject_non_nfl` | `url_section_decides` |
| 5 | explicit NFL and explicit non-NFL evidence | `ambiguous` | `conflicting_evidence` |
| 6 | explicit NFL evidence | `accept_nfl` | `explicit_nfl_evidence` |
| 7 | explicit non-NFL evidence | `reject_non_nfl` | `explicit_non_nfl_evidence` |
| 8 | weak hints only | `ambiguous` | `weak_evidence_only` |
| 9 | nothing NFL | `reject_non_nfl` | `no_nfl_evidence` |

A single shared word therefore never accepts an entry: "Giants walk off in
MLB thriller" is rejected, "Giants rally late" is ambiguous (withheld), and
"Giants name coordinator ahead of NFL season" is accepted. Cross-league stories
("NFL and NBA media rights") are ambiguous. The design favors withholding a
real NFL story over publishing a non-NFL one; 100% accuracy is not possible
from partial RSS metadata.

The reasons of a result are its evidence codes plus the outcome code, sorted.
Reason codes are a stable contract: never rename one, add a new code.

## Observability

Each gated source reports per-run counters, with no article data:

- `web/data/feeds.json`: `feeds[].nfl_gate` =
  `{ruleset_version, classified, accepted, rejected, ambiguous}`, and
  `summary.nfl_gate` with the sum over gated feeds. The counters of the
  latest successful fetch are persisted in `source_health` (migration 014),
  so the export re-projection and `huddlescope ingest sources` show them too.
- The `ingest` run summary: an `NFL relevance gate:` section with one line per
  gated source.
- Diagnosis `filtered` (issue #178): a reachable gated feed whose entries were
  all withheld for longer than `health.quiet_after`. It is counted in
  `summary.filtered`, never as a failure. Fetch, parse and stale-data problems
  keep their own diagnoses.

`classified` counts the entries inside the lookback window; the feed's
`new` and `duplicates` only count admitted entries.

## Changing the rules

1. Edit `conf/nfl_relevance.yaml`, bump `version` and add a changelog line.
2. Copy `internal/domain/testdata/nfl_relevance/ruleset-v<old>.yaml` to
   `ruleset-v<new>.yaml`, set `ruleset_version`, add cases for the change and
   review every expectation that changed.
3. Review the golden corpus (`internal/domain/testdata/nfl_relevance/golden/`,
   issue #178): set its `ruleset_version` and re-review every case whose
   label changes. See its README.
4. `go test ./internal/domain -run Relevance` must pass. The tests refuse a
   ruleset version without fixtures or an unreviewed golden corpus.
5. Shadow-run the live feeds (`huddlescope relevance shadow --items`) and
   compare the result with the last report in
   [nfl-relevance-rollout.md](nfl-relevance-rollout.md).

Shadow mode, the rollout checklist, monitoring and the per-source rollback
are in [nfl-relevance-rollout.md](nfl-relevance-rollout.md).

A term may appear in one list only; a term that is both NFL and non-NFL (or
also a team alias) fails configuration loading.
