# Golden NFL relevance corpus (issue #178, FEEDS-11)

Reviewed, labelled cases for the NFL relevance gate
(`conf/nfl_relevance.yaml`, `internal/domain/relevance.go`), one file per
mixed-sport publisher that is going to be gated:

| File | Publisher | `source_id` |
| --- | --- | --- |
| `sports-illustrated.yaml` | Sports Illustrated | `sportsillustrated` |
| `bleacher-report.yaml` | Bleacher Report | `bleacherreport` |
| `front-office-sports.yaml` | Front Office Sports | `frontofficesports` |
| `awful-announcing.yaml` | Awful Announcing | `awfulannouncing` |

`go test ./internal/domain -run RelevanceGolden` runs it offline, in regular
CI (`make test`). It needs no network and makes no upstream request.

## Copyright and data policy

Cases hold **metadata only**: a title, at most a one-sentence summary, the
feed categories and a URL. Every headline and summary is **invented**. The
URL shapes, category vocabularies and section names come from a shadow run
of each public feed (`huddlescope relevance shadow`, 2026-12-01). No article
text was copied, and no article body is ever fetched.

## Format

```yaml
corpus_version: 2          # bump with every case change (goldenCorpusVersion)
ruleset_version: "3"       # must equal version in conf/nfl_relevance.yaml
publisher: Front Office Sports
source_id: frontofficesports
feed_url: https://frontofficesports.com/feed/
cases:
  - id: fos-01             # unique across the corpus
    scenario: clear_nfl    # see below
    title: ...
    summary: ...           # optional
    url: ...               # optional
    tags: [Leagues]        # optional, the feed's <category> values
    decision: accept_nfl   # accept_nfl | reject_non_nfl | ambiguous
    reasons: [explicit_nfl_evidence, text_nfl_term]   # exact, sorted
    note: ...              # optional reviewer note for a non-obvious label
```

Every file must cover every scenario:

| Scenario | What it pins |
| --- | --- |
| `clear_nfl` | unmistakable NFL news is accepted |
| `clear_non_nfl` | other sports, wrestling, business with no NFL link are rejected |
| `nfl_vs_nba_draft` | "draft" alone never decides; the NFL and NBA drafts are told apart |
| `ncaa_vs_nfl` | college football is rejected; college plus NFL is withheld |
| `soccer` | association football ("football" tags, leagues, "soccer") is not NFL |
| `cross_sport_business` | business stories spanning leagues |
| `media_rights` | TV and streaming deals, NFL-only or multi-league |
| `ambiguous_team_name` | shared nicknames ("Giants", "Cardinals", "Panthers", "Washington") |
| `malformed` | empty, whitespace-only, HTML-only or unparsable metadata |

## Invariants the tests enforce

- Every case gets exactly its labelled decision and reason codes.
- An `ambiguous_team_name` or `malformed` case is never labelled
  `accept_nfl`. Across the whole corpus, an accepted entry always rests on
  explicit NFL evidence or a URL hint corroborated by a team name (never
  a URL alone, ruleset 3). Weak, conflicting or empty
  metadata is never accepted silently.
- Results are byte-identical across repeated runs, corpus order (forward,
  reversed, interleaved), tag order, a rebuilt classifier and concurrent use.
- A publisher with a golden file that is listed in `conf/sources.yaml` is
  gated there (`category: all-sports` or `verification: requires_nfl_filter`).

## Changing the ruleset or the corpus

1. Change `conf/nfl_relevance.yaml` and bump its `version` (see
   `docs/nfl-relevance.md`).
2. Run `go test ./internal/domain -run 'Relevance'`. Every golden file fails
   on its `ruleset_version` until it is reviewed. Review each failing case:
   update the label only when the new decision is correct, and add a `note`
   when the label is a deliberate trade-off.
3. Set `ruleset_version` in all four files. When cases were added, removed or
   relabelled, bump `corpus_version` in every file and `goldenCorpusVersion`
   in `internal/domain/relevance_golden_test.go`.
4. Shadow-run the live feeds (`huddlescope relevance shadow --items`) and
   compare the counts with the previous report in
   `docs/nfl-relevance-rollout.md` before enabling or re-enabling a source.
