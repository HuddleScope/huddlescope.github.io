# Golden NFL relevance corpus (issue #178, FEEDS-11; issue #338, GATE-05)

Reviewed, labelled cases for the NFL relevance gate
(`conf/nfl_relevance.yaml`, `internal/domain/relevance.go`), one file per
mixed-sport publisher that is going to be gated, and one per NFL publisher
that leaked other-sport stories into production (December 2, 2026):

| File | Publisher | `source_id` |
| --- | --- | --- |
| `sports-illustrated.yaml` | Sports Illustrated | `sportsillustrated` |
| `bleacher-report.yaml` | Bleacher Report | `bleacherreport` |
| `front-office-sports.yaml` | Front Office Sports | `frontofficesports` |
| `awful-announcing.yaml` | Awful Announcing | `awfulannouncing` |
| `pro-football-network.yaml` | Pro Football Network | `pfn` |
| `profootballtalk.yaml` | ProFootballTalk / NBC Sports | `pft-nbc` |

`go test ./internal/domain -run RelevanceGolden` runs it offline, in regular
CI (`make test`). It needs no network and makes no upstream request.

## Copyright and data policy

Cases hold **metadata only**: a title, at most a one-sentence summary, the
feed categories and a URL. Unless a case says otherwise, its headline and
summary are **invented**. The URL shapes, category vocabularies and section
names come from a shadow run of each public feed (`huddlescope relevance
shadow`, 2026-12-01). No article text was copied, and no article body is ever
fetched. A case's `provenance` says where its metadata comes from:

| `provenance` | Metadata |
| --- | --- |
| (absent) | invented headline and summary, real URL shape |
| `saved` | verbatim title and URL from the saved feed metadata in `internal/clustereval/testdata/corpus.json` |
| `reported` | the **exact URL** of a reported production leak, with a synthetic title and summary written from its slug (`reported_leak` cases only) |

## Format

```yaml
corpus_version: 3          # bump with every case change (goldenCorpusVersion)
ruleset_version: "4"       # must equal version in conf/nfl_relevance.yaml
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
    provenance: saved      # optional: saved | reported (see above)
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

Optional scenarios (any file, not required in every one):

| Scenario | What it pins |
| --- | --- |
| `reported_leak` | a reported production leak at its exact URL; never accepted |
| `misleading_url` | the URL suggests the wrong sport (an NBA story in a section-less URL, an MLB story under `/nfl/`) |
| `conflicting_tags` | feed categories contradict the subject (an `NFL` category on an `/nba/` or college story) |
| `nickname_on_nfl_section` | a shared nickname corroborated by an `/nfl/` section: a documented trade-off |

## Invariants the tests enforce

- Every case gets exactly its labelled decision and reason codes.
- An `ambiguous_team_name`, `malformed` or `reported_leak` case is never
  labelled `accept_nfl`.
- Every reported leak URL (`reportedLeaks` in the test) is pinned as a
  `reported_leak` case of its publisher, and is withheld under its
  `conf/sources.yaml` policy and under every admission policy, also with an
  `NFL` feed category or "Breaking ... blockbuster" wording added.
- Pre-fix reproducer: with their production labels (`national`,
  `confirmed_xml`), `pfn` and `pft-nbc` were ungated before issue #334, so
  every reported leak was published; under the strict policy every one is
  withheld while the publishers' positive controls are admitted. Across the whole corpus, an accepted entry always rests on
  explicit NFL evidence or a URL hint corroborated by a team name (never
  a URL alone, ruleset 3 and later). Weak, conflicting or empty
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
3. Set `ruleset_version` in every file. When cases were added, removed or
   relabelled, bump `corpus_version` in every file and `goldenCorpusVersion`
   in `internal/domain/relevance_golden_test.go`.
4. Shadow-run the live feeds (`huddlescope relevance shadow --items`) and
   compare the counts with the previous report in
   `docs/nfl-relevance-rollout.md` before enabling or re-enabling a source.
