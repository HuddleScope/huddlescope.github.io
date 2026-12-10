# NFL relevance gate (issues #177 FEEDS-10, #334 GATE-01, #335 GATE-02)

HuddleScope publishes NFL news only. Mixed-sport publishers (Sports
Illustrated, Bleacher Report, Front Office Sports, Awful Announcing, ...)
expose feeds that mix the NFL with the NBA, MLB, college football, soccer and
business stories. Every entry from such a feed passes a **deterministic**
classifier before it is stored.

## Contents

- [Which sources are gated](#which-sources-are-gated)
- [Where the gate runs](#where-the-gate-runs)
- [The classifier](#the-classifier)
- [Observability](#observability)
- [Changing the rules](#changing-the-rules)

## Which sources are gated

Every source (issue #334, GATE-01). Each source declares an explicit
`admission:` policy in `conf/sources/` (`strict`, `nfl_dedicated` or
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
compatibility decomposition with diacritics dropped, lower case, a possessive
`'s` dropped ("Colorado State's" -> `colorado state`), other apostrophes
removed ("don't" -> `dont`) and any other punctuation turned into a space. Terms match on whole
words only (`nfl` never matches `NFLX`).

URLs are read only when they are absolute `http`/`https` URLs with a host.
The query and fragment are never read. The path is split on `/` and each
segment is percent-decoded on its own, so `%6E%62%61` is `nba` while an
encoded slash (`news%2Fnba`) never creates a section. Sections match whole
segments, case-insensitively (`/NBA/` is a section, `/nba-draft/` is not). A
URL that fails to parse, has another scheme, has no host or carries invalid
percent-encoding contributes no evidence at all (fail closed).

### Primary subject versus context (ruleset 3, issue #335)

Ruleset 2 let an `/nfl/` URL section decide. Publishers such as
ProFootballTalk file MLB and college stories under `/nfl/` paths, so "Long-
expected MLB lockout is coming tonight" and "Colorado State fires Jim Mora for
cause" were accepted. Ruleset 3 ranks evidence by what it says about the
article's **primary subject**:

| Strength | Where | Meaning |
| --- | --- | --- |
| primary | headline, feed categories | names the subject of the article |
| exclusion | a non-NFL URL section (`/nba/`, `/college/`) | the publisher filed the article under another sport |
| secondary | summary, NFL URL section, URL slug, incidental mentions | context: never proof of the subject on its own |
| weak | team nicknames and abbreviations, generic football words | a hint shared with other sports |

- **Incidental mentions.** An NFL term, team name or nickname right after an
  `incidental_prefixes` word ("former NFL coach", "ex-Atlanta Falcons
  assistant") is background, not the subject. The same applies to other
  sports and colleges ("Former Heisman winner signs with the Denver
  Broncos"). The longest phrase after the prefix is masked, so the `falcons`
  alias inside "former Atlanta Falcons" is background too.
- **College subject.** `college_terms` (programs, conferences, signing day)
  are read in the headline and feed categories only. In a summary they are a
  player's background and are not read.
- **Feed categories and college subjects (ruleset 4, issue #338).** A feed
  category is publisher routing, like a URL section: an `NFL` category on
  "Colorado State fires Jim Mora for cause" no longer accepts it, the entry
  is withheld as `conflicting_primary_topic`. An NFL headline about a college
  prospect ("Ohio State edge rusher tops the NFL Draft big board") is still
  accepted.
- **URL slug.** The path segments that are not a section form the slug. Its
  first 32 tokens are matched against the NFL terms, team names, non-NFL terms
  and `other_sport_teams`. A slug never accepts an entry on its own.

### Evidence

| Code | Source | Strength |
| --- | --- | --- |
| `url_nfl_section` / `url_non_nfl_section` | a URL path segment in `nfl_path_segments` / `non_nfl_path_segments` | NFL: secondary; non-NFL: exclusion |
| `tag_nfl` / `tag_non_nfl` | a feed category containing an NFL / non-NFL term, a full team name or another sport's team | primary |
| `text_nfl_term` / `text_non_nfl_term` | `nfl_terms` / `non_nfl_terms` | primary in the headline, secondary in the summary |
| `text_nfl_team` | a full team name from `conf/teams.yaml` ("Buffalo Bills") | primary in the headline, secondary in the summary |
| `text_other_sport_team` | `other_sport_teams` ("Lakers", "Dodgers") | primary in the headline, secondary in the summary |
| `college_context` | `college_terms` in the headline or a feed category | primary (college subject) |
| `url_slug_nfl` / `url_slug_non_nfl` | an NFL / non-NFL phrase in the URL slug | secondary |
| `incidental_nfl_mention` / `incidental_non_nfl_mention` | a mention introduced by `incidental_prefixes` (evidence field `title-incidental` or `summary-incidental`) | background |
| `weak_team_name` | a team short name or alias ("Bills", "Giants", "Washington"), or an upper-case abbreviation in the title ("NYG") | weak |
| `weak_football_term` | `football_terms` ("football", "quarterback", "draft") | weak |

### Decision rules (first match wins)

| # | Condition | Decision | Outcome code |
| -- | --- | --- | --- |
| 1 | no title, summary, tags or URL path | `ambiguous` | `empty_input` |
| 2 | NFL and non-NFL URL sections | `ambiguous` | `conflicting_evidence` |
| 3 | non-NFL URL section | `reject_non_nfl` | `url_section_decides` |
| 4 | primary NFL and primary non-NFL evidence | `ambiguous` | `conflicting_primary_topic` |
| 5 | primary non-NFL evidence, NFL context (summary, URL, slug, incidental) overruled | `reject_non_nfl` | `primary_non_nfl` |
| 5 | primary non-NFL evidence, no NFL context | `reject_non_nfl` | `explicit_non_nfl_evidence` |
| 6 | college headline subject whose only primary NFL evidence is a feed category (ruleset 4) | `ambiguous` | `conflicting_primary_topic` |
| 6 | primary NFL evidence | `accept_nfl` | `explicit_nfl_evidence` |
| 7 | college subject, with an NFL nickname in the headline or NFL wording in the summary | `ambiguous` | `conflicting_primary_topic` |
| 7 | college subject, NFL context only from the URL, slug, a summary nickname or incidental mentions | `reject_non_nfl` | `primary_non_nfl` |
| 7 | college subject, no NFL context | `reject_non_nfl` | `explicit_non_nfl_evidence` |
| 8 | secondary NFL evidence (summary, or a corroborated URL) and secondary non-NFL evidence | `ambiguous` | `conflicting_evidence` |
| 9 | secondary non-NFL evidence (summary, slug) | `reject_non_nfl` | `explicit_non_nfl_evidence` |
| 10 | the headline mentions the NFL only incidentally | `ambiguous` | `incidental_nfl_context` |
| 11 | explicit NFL wording in the summary | `accept_nfl` | `explicit_nfl_evidence` |
| 12 | an NFL URL section with a team name anywhere, or an explicit NFL slug with an NFL section, a headline nickname or summary NFL wording | `accept_nfl` | `corroborated_nfl_evidence` |
| 13 | incidental NFL mentions only | `ambiguous` | `incidental_nfl_context` |
| 14 | weak hints, or an NFL URL section or slug alone | `ambiguous` | `weak_evidence_only` |
| 15 | nothing NFL | `reject_non_nfl` | `no_nfl_evidence` |

Examples:

- "Giants walk off in MLB thriller" is rejected, "Giants rally late" is
  ambiguous (withheld), and "Giants name coordinator ahead of NFL season" is
  accepted.
- "Long-expected MLB lockout is coming tonight" under
  `/nfl/profootballtalk/` is rejected (`primary_non_nfl`): the path never
  overrides the headline.
- "Colorado State fires Jim Mora for cause" under `/nfl/` is rejected
  (`primary_non_nfl`). It is withheld as ambiguous when the summary names his
  former NFL team without "former".
- "Cowboys rally late" under `/nfl/` is accepted
  (`corroborated_nfl_evidence`), and "Late comeback seals a wild finish" under
  `/nfl/` is withheld (`weak_evidence_only`).
- "Atlanta Falcons sign former Colorado State linebacker" and "Ohio State
  receiver tops the latest NFL Draft big board" are accepted. NFL action stays
  NFL news when a college is mentioned.
- Cross-league stories ("NFL and NBA media rights") are ambiguous
  (`conflicting_primary_topic`).

The design favors withholding a real NFL story over publishing a non-NFL one;
100% accuracy is not possible from partial RSS metadata.

The reasons of a result are its evidence codes plus exactly one outcome code,
sorted. Reason codes are a stable contract: never rename one, add a new code.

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
also a team alias), or an incidental prefix that is also a term, fails
configuration loading.

Teams are attributed only after admission; see
[team-attribution.md](team-attribution.md) (issue #336). `huddlescope
relevance trace` shows one entry's decision and team attribution together.
