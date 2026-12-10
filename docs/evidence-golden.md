# Evidence and team-role golden regressions (issue #344, EVID-05)

On December 1, 2026, Tom Pelissero (NFL Network) reported that Saints
quarterback Tyler Shough was out indefinitely with an AC joint injury, and
nearly every outlet repeated the report. HuddleScope labelled the story
*Unverified* only because it said "reportedly". It also listed the story on
the Bengals page (the opponent Shough was hurt against) and the Packers page
(the next opponent). EVID-01..04 (#340..#343) fixed both. EVID-05 pins the
fixes with offline golden regressions and records a review of production
before and after them.

## Contents

- [Corpus](#corpus)
- [What runs, and what it asserts](#what-runs-and-what-it-asserts)
- [Fixes found by the golden cases (evidence ruleset 3)](#fixes-found-by-the-golden-cases-evidence-ruleset-3)
- [Diagnostic report (read-only, bounded)](#diagnostic-report-read-only-bounded)
- [Production review, 2026-12-03](#production-review-2026-12-03)
- [Remaining limitations](#remaining-limitations)

## Corpus

`internal/domain/testdata/evidence_golden/` ([README](../internal/domain/testdata/evidence_golden/README.md)):
the incident with recovered production metadata where available and
labelled synthetic metadata elsewhere, plus one case per scenario:

| Scenario | Case | Reviewed outcome |
| --- | --- | --- |
| One reporter repeated by many outlets, reprints | `shough-incident` | `reported`, `single_origin`, `unknown_origin`, `copies_collapsed`. Never corroborated, never a rumor, not demoted |
| Contextual opponent | `shough-incident` | Saints only; the Bengals and Packers never get the injury on their pages |
| Mixed duration | `shough-incident`, `conflicting-duration` | each duration is its own claim; disagreement shows as `claims_differ` instead of becoming corroboration |
| Actual Saints–Bengals game coverage | `shough-incident` (`recap`) | both teams |
| Unrelated article for the same player | `shough-incident` (`statline`) | its own story |
| Independent reporters | `independent-reporters` | `corroborated`, `independent_corroboration` |
| Official statement | `official-statement` | `confirmed` |
| Genuine rumor | `genuine-rumor` | `unverified`, `speculation`, score × 0.80 |
| Negation | `negation` | `unverified` with `negated_confirmation`, never `speculation` |
| Substring collision | `substring-collision` | `unknown` ("Ramsay", "resources", "designed", "unannounced" are not attribution or confirmation) |
| Historical team | `historical-team` | a former team is background, not a subject team |
| Multi-team game and trade | `multi-team-game-and-trade` | both teams |

No case requires an unconfirmed claim to be shown as an official
confirmation: the incident stays `reported`.

## What runs, and what it asserts

All of it runs in `make test` and CI (`Build` job) without network or
secrets. Feeds are fixtures; the E2E serves them from `127.0.0.1`.

| Test | Path | Asserts |
| --- | --- | --- |
| `TestEvidenceGolden_CorpusIsWellFormed` | `internal/application/evidence_golden_test.go` | every scenario covered, unique ids and URLs, provenance stated, summaries bounded, every article expected exactly once |
| `TestEvidenceGolden_Pipeline` | same | per case, fetch → admission → persistence → grouping → evidence and team resolution → scoring → snapshot → story pages. The test ingests on the production schedule and lookback (30 minutes after each publication, 24h). It checks the exact story members, evidence state, reason codes, claims, report and origin counts, and teams on the homepage, story page and team listings. It also checks the evidence score multiplier exactly (published score ÷ the same export with neutral multipliers), the stored set, and that a replayed fetch changes nothing |
| `TestEvidenceGolden_ShuffledAndReprinted` | same | the same outcomes for three shuffled feed orders per case. Reprints are part of the incident case |
| `TestEvidenceGolden_LegacyRowsUpgrade` | same | the incident stored as the pre-EVID pipeline stored it (no byline, no admission record, the opponents as teams) exports exactly the same stories |
| `TestBinaryEvidenceGolden_ShoughIncident` | `internal/e2e/evidence_golden_test.go` | the real binary runs ingest and export twice (identical homepage), then `export audit` against the pre-EVID published state (one rumor label and two team links removed, story pages agree) and a Hugo build from the committed projection documents. The artifact gate (build, `snapshot validate --admission`, re-projection) runs on a league-registered workspace in the SNAP-09 parity e2e, because this workspace carries no league registry on purpose. In the rendered HTML, the Saints page lists the injury, the Bengals page lists the game but not the injury, the Packers page does not list it, and every card of it says *Reported* |
| `cluster eval --gate` | `internal/clustereval/testdata/corpus.json` (`evid05-shough-incident`) | the incident in the labelled clustering corpus |
| Unit tests | `internal/domain/evidence_test.go`, `group_evidence_test.go`, `snapshot_admission_test.go`, `snapshot_audit_test.go` | the rule fixes below |

CI builds the pinned Hugo before the tests, and the E2E fails under CI
without it (the same rule as the reported-leak E2E, #338).

## Fixes found by the golden cases (evidence ruleset 3)

- **Attribution ran across a comma.** "…in Sunday's loss to the Bengals, NFL
  Network's Tom Pelissero reported" named "Bengals NFL Network Tom Pelissero".
  That exported name joined the Bengals to the attribution. Names now stop at
  a comma, colon, dash or parenthesis; the tokens are unchanged.
- **One reporter repeated by many outlets lost its explanation.** When
  unnamed copies were present, a claim whose named reports all trace to one
  journalist was not marked `single_origin`. It now is, alongside
  `unknown_origin`.
- **Unconfirmed was explained as speculation.** A claim that is unverified
  only because nobody confirmed it ("the Bears have not confirmed…") was
  given the `speculation` reason. It now keeps `negated_confirmation`; only
  rumor wording is speculation.
- **"Saints sign QB" had no signing claim.** `sign` is now a signing claim
  phrase.
- **"Shuts down rumors" was a rumor.** `shut down` / `shuts down` now rebut
  a rumor. The production review found two such false labels.
- **A valid snapshot could not be restored.** The restore gate (`export validate --admission`, retired with the Markdown-era archive; now `snapshot validate --admission`)
  checked a latest article from its title and URL only. FOX 8's "Report:
  Shough out indefinitely with shoulder injury" names no team, so ingest had
  admitted it on its summary, but the restore gate refused the snapshot. A
  latest article that is also a story's publisher link is now checked with
  that story's summary, as the story check already did. A latest article in
  no story is still checked from its title alone, so the gate still fails
  closed.

## Diagnostic report (read-only, bounded)

Two read-only commands, both bounded by `--since`:

```bash
# Team links: every stored team the current rules drop or add, with its
# role (opponent, comparison, background) and reason.
huddlescope relevance reclassify --dry-run --since 72h -o json > teams.json

# Groups, origins, claims and before/after scores: the deployed snapshot
# against a candidate export (docs/evidence-recompute.md, step 3).
huddlescope export audit --baseline deployed/site-snapshot.tar.gz \
  --candidate candidate/data/homepage.json --candidate-content candidate/stories \
  --since 72h --limit 50 -o json > audit.json
```

For every changed story, `export audit` reports both sides. Each side gives
the members (source IDs and article URLs), evidence state and reasons,
claims, distinct reports and origins, teams and score. The `review` section
counts rumor labels before and after, rumor labels removed or added, team
links removed or added, and merges and splits. `unverified` lists the
candidate stories still labelled *Unverified*, for review. `--limit` caps
every list; the counts always cover every story.

## Production review, 2026-12-03

Sample: the deployed snapshot from before EVID-01 (`site-snapshot-41cb4611…`,
08:41 UTC, 711 stories) against the one deployed after the EVID-04
recompute (`site-snapshot-926a6c46…`, 11:33 UTC, 736 stories), ruleset 2.
The comparison also includes the news that arrived between the two exports.
Every listed item was reviewed by hand.

| Measure | Before | After | Review |
| --- | --- | --- | --- |
| Stories labelled *Unverified* | 74 | 8 | 68 labels removed. 65 were false rumor labels (transactions, IR moves, official announcements, attributed reports such as the Shough story). 3 are speculative headlines now shown as reported ("Cowboys To Consider Offseason HC Change?", "…Generating Real Trade Interest For 2027?", "…linked with … amid … rumors", which keeps its `speculation` reason) |
| False rumor labels remaining | – | 2 of 8 | "…Shuts Down Rumors…" and "…shut down … speculation": fixed in ruleset 3. The other 6 are genuine speculation |
| Rumor labels added | – | 2 | both genuine ("Colin Cowherd speculates…", "Did viable backup … just become available?") |
| Team links removed / added | – | 97 / 1 | Most removals were opponents of injury, transaction and release news, teams named only in rankings, and former teams. 1 was wrong ("NFL predictions: Rams' defense extends streak against Chiefs": see limitations). 1 is uncertain (a "Patriots vs. Bills" injury report). 3 follow the background-affiliation rule but are editorially debatable (Haloti Ngata, Tony Dungy, Warren Sapp, named as former players or coaches). The one added link is right |
| Merges | – | 3 | 2 are genuine false merges (a Deebo Samuel column with 49ers injury updates; a Malachi Fields award nomination with a draft-trade column). 1 is acceptable (Von Miller's release with a follow-up) |
| Splits | – | 2 | both split a Yahoo reprint from its SB Nation original (missed merges) |

Story evidence is not stored, so ruleset 3 needs no migration: the next
export applies it. Before publishing it, run the audit above against the
deployed snapshot. Expect the two rebuttal stories, if still in the window,
to move from `unverified` to `reported`, and explanations to change
(`single_origin` added, `speculation` removed from unconfirmed claims).

## Remaining limitations

- **Surname-only headlines split.** FOX 8's "Report: Shough out
  indefinitely with shoulder injury" names neither the first name nor the
  team, so its title similarity to the other reports (0.19–0.32) stays under
  the clustering threshold (0.35). It is published as its own story,
  correctly labelled and attributed to the Saints only. The golden case pins
  this with a `limitation` note, and `cluster eval` counts it as a missed
  merge.
- **Unattributed copies are separate origins at story level.** The
  incident's `evidenceOrigins` is 2: Pelissero, plus CBS, whose report names
  nobody. Claims count only identified origins, so this never corroborates.
- **Event cues are words, not meaning.** "extends streak" reads as a
  contract extension (a transaction). In "NFL predictions: Rams' defense
  extends streak against Chiefs" the transaction cue outranks the game cue,
  and the Chiefs become context. Changing event precedence is a
  team-attribution policy change (docs/team-attribution.md). It is out of
  scope here.
- **Two-team injury reports keep only the reporting team.** "X vs. Y injury
  report" is an injury event, so Y is context. That is right for one team's
  report and debatable for a joint one.
- **A stale stored team that the text does not name survives** (it is kept
  as a feed hint) until `relevance reclassify --apply --only retag` rewrites
  it (docs/evidence-recompute.md).
- **Speculative questions without rumor words** ("Cowboys To Consider
  Offseason HC Change?") are reported when they quote someone, and unknown
  otherwise, never unverified.
- **One article, one state.** An official announcement confirms every claim
  its own text makes. A signing announcement that also mentions an injury
  would confirm the injury too. The golden case avoids this on purpose.
