# Competition classifier

Issue #309 (ML-04). The NFL relevance gate ([nfl-relevance.md](nfl-relevance.md)) only answers whether an entry is NFL
news. With several football competitions ([leagues.md](leagues.md)), the competition classifier decides which supported
competitions an entry is about before it is stored. Entries about unrelated sports stay out.

It reads the same bounded feed metadata as the NFL gate: the title, the first `summary_max_runes` of the summary, the
feed categories and the URL path. It uses no model, no network call, no clock and no randomness, and never reads full
text. Identical input, ruleset and catalog always give byte-identical results, whatever the host or the input order.

## Contents

- [Configuration](#configuration)
- [Evidence](#evidence)
- [Decision](#decision)
- [Result](#result)
- [Admission](#admission)
- [NFL-only mode](#nfl-only-mode)
- [Golden corpus](#golden-corpus)
- [Not covered yet](#not-covered-yet)
- [Quality budgets](#quality-budgets)

## Configuration

`conf/competition_rules.yaml` (`HSC_COMPETITION_RULES_FILE`) is a versioned ruleset. It is validated by
`huddlescope config check` against the competition registry (`conf/leagues.yaml`), the NFL ruleset and the teams.

| Field | Meaning |
|---|---|
| `version` | Ruleset version. Bump it on every change. It is reported with every decision. |
| `relevance_league` | The league decided by `conf/nfl_relevance.yaml` and the source admission policies (`nfl`). |
| `incidental_prefixes` | Words that make the next competition mention background ("former CFL star"). |
| `unsupported` | `terms` and `path_segments` of sports and competitions that are never covered: other sports, NCAA basketball and baseball, U Sports. |
| `competitions` | Per competition (`id` from the registry, league or grouping): explicit `terms`, URL `path_segments`, `weak_terms`, `weak_team_names` and `team_sport_qualifiers` (leagues only). |

Team names come from `conf/teams/` by league. A team's full name is an explicit term, while its short name and aliases
are weak. With `weak_team_names: true` (FBS, FCS) the full name is weak too, because "Kentucky Wildcats" also names a
basketball team. The ruleset holds vocabulary only. Rosters stay in `conf/teams/`.

Loading fails on: an unknown competition, vocabulary for the relevance league, a term or segment claimed twice or claimed
from the NFL ruleset's `nfl_terms` and `nfl_path_segments`, a weak term that is explicit elsewhere or unsupported, and
unknown keys.

Without the file, without the registry (legacy single-league mode) or without the NFL ruleset, the NFL relevance gate
decides alone, exactly as before #309.

## Evidence

| Strength | Where |
|---|---|
| primary | a term or explicit team name in the headline or a feed category: it names the subject |
| secondary | a term in the summary or URL slug, or a URL section: context |
| weak | a weak term or team nickname: never accepts on its own |

A competition is **active** when the registry enables it, and a grouping is active when one of its leagues is. The
following count as **unsupported** evidence: the vocabulary of inactive competitions, the `unsupported` lists and the
other-sport lists of `conf/nfl_relevance.yaml`.

Enabling a competition releases its terms from the NFL ruleset's other-sport term lists. "Buffalo Bills sign CFL star"
is then NFL and CFL news instead of an NFL/CFL conflict. URL sections are never released, so a `/cfl/` URL still
rejects the NFL. A weak term of an active competition ("Big Ten") remains other-sport evidence for the NFL, but is not
unsupported evidence for the other competitions.

The source's leagues (feed scope) are hints, never proof. They only choose the primary league among the accepted ones.

With `team_sport_qualifiers: [football]` (FBS, issue #315; FCS, issue #316) a team's full name or one of its aliases followed by the
qualifier is an explicit term: "Nebraska football" names the football program, while "Nebraska" alone stays weak because
it also names the basketball team. The short name is never qualified, so "Eagles football" in an NFL story can never
become FBS evidence.

## Decision

The rules are applied in order, and the first match wins:

1. No metadata: `ambiguous` (`empty_input`).
2. The relevance league is admitted under the source policy, and/or other active leagues have primary evidence:
   `accepted` for all of them (`league_evidence`, or `multi_league` with more than one). A league whose team the headline
   names, and whose summary or URL confirms it, joins them; this covers draft, signing and transfer stories. Unsupported
   primary evidence withholds the other leagues (`conflicting_primary_topic`), and with no league left the entry is
   `ambiguous`. A dedicated feed's policy trust is overridden when the relevance league has no evidence of its own and another
   active competition or grouping has primary evidence (`relevance_league_policy_overridden`, issue #315), or when the
   source's configured leagues exclude the relevance league (issue #665): a college team feed is never trusted toward the
   NFL on absence of evidence. When such a feed's hints resolve to exactly one active league, that league joins as
   feed-scope evidence (`feed_scope_trusted`); hints resolving to no single active league (a grouping spanning FBS and
   FCS, or several leagues) grant no trust. Enabling a
   competition releases its terms from the NFL ruleset, so without this rule "Heisman Trophy finalists announced" in an
   NFL section feed would pass the dedicated policy's negative check and be NFL news. The relevance league then falls
   back to its strict decision.
3. The relevance league is ambiguous: `ambiguous` (`competition_withheld`). This does not apply when the ambiguity comes
   only from generic football words ("football", "quarterback"), which name no competition.
4. Unsupported primary evidence: `unsupported` (`explicit_unsupported_evidence`).
5. Secondary evidence of one active league, from its summary or from a URL section or slug confirmed by one of its weak
   hints: `accepted` (`corroborated_league_evidence`). It is `ambiguous` (`conflicting_evidence`) when there is also
   unsupported evidence or a second league.
6. Evidence of an active grouping (NCAA): `accepted` for its league when weak hints point to exactly one of its active
   leagues (`grouping_corroborated`), otherwise `ambiguous` (`grouping_only`) with `groupings: [ncaa]`. A weak hint that
   several of those leagues match does not count (issue #316): "Bulldogs" names Georgia (FBS) and Yale (FCS), so it never
   picks a division, while "Georgia" or "Georgia Bulldogs" in the same entry still points to FBS.
7. Weak hints only, or a URL section or slug that nothing confirms: `ambiguous` (`weak_evidence_only`).
8. Otherwise: `unsupported` (`explicit_unsupported_evidence` or `no_supported_evidence`).

**College-only state.** Step 6 never assigns FBS or FCS arbitrarily. "College football coaching carousel heats up" is
NCAA news without a division. It is withheld as `ambiguous` with `groupings: [ncaa]` and counted per grouping.

## Result

```json
{
  "outcome": "accepted",
  "leagues": ["nfl", "cfl"],
  "primary": "nfl",
  "reasons": ["league_primary_evidence", "multi_league", "relevance_league_admitted"],
  "evidence": ["cfl/title:cfl"],
  "ruleset_version": "1",
  "catalog_digest": "…",
  "relevance": { "decision": "accept_nfl", "…": "…" },
  "relevance_admission": "accept_nfl"
}
```

- `leagues` are listed strongest first, then in registry order. They are empty unless the entry is accepted.
- `primary` is the strongest league the source is configured for, otherwise the strongest league.
- `catalog_digest` fingerprints the compiled catalog: the active competitions, their vocabularies and team names. A
  decision is reproducible from the input, `ruleset_version` and `catalog_digest`.
- Reason codes are stable. Never rename one; add a new code instead.

## Admission

The classifier is the ingest gate (`admitEntries`). Only `accepted` entries are stored. Ambiguous entries are withheld
and counted as ambiguous, and unsupported entries are dropped and counted as rejected. Each stored entry gets:

- `competitions`: its membership (hints, classified leagues, primary, related; see [leagues.md](leagues.md)). Only
  accepted leagues are assigned, so no ambiguous or unsupported item can reach a league section, and a multi-league
  item appears only in the sections its own evidence justifies.
- `admission.competition`: the competition decision, ruleset version and catalog digest. `admission.decision` remains
  the relevance league's own decision. An entry admitted for the CFL alone therefore records `reject_non_nfl` there
  together with a competition `accepted`, which is a valid admission.

`huddlescope relevance shadow` adds per-source `competitions` counters: accepted entries per league, primary leagues,
grouping-only (college-only) withholdings and outcome codes.

## NFL-only mode

With only the NFL enabled (the committed `conf/leagues.yaml` before the CFL was enabled by issue #314, ML-09), no term
is released, no other competition is active, and the outcome maps exactly to the NFL gate under every admission policy:
`accepted` ↔ `accept_nfl`, `ambiguous` ↔ `ambiguous`, `unsupported` ↔ `reject_non_nfl`. An admitted entry is NFL only.
`TestCompetition_NFLOnlyMatchesRelevanceGate` pins this over the NFL golden corpus and the competition corpus, with the
committed rulesets and teams and the registry forced to NFL-only.

Only the relevance league's teams are NFL evidence. The competition classifier passes the NFL gate the NFL's teams, and
so does `config.RelevanceClassifier` (export, `relevance trace`, `relevance reclassify`): "Toronto Argonauts" is CFL
evidence, never an NFL team name (issue #314).

## Golden corpus

`internal/domain/testdata/competition/golden.yaml` contains reviewed cases with every competition enabled:

- **NFL**, including NFL section feeds carrying college stories.
- **CFL** (issue #314): trades, Grey Cup, Canadian draft, off-season roster moves, French-language items.
- **NCAA FBS** (issue #315): conference feeds, "<school> football", 2026 realignment, independents, bowls and the CFP,
  coaching changes, the transfer portal, recruiting, NFL draft prospects.
- **NCAA FCS** (issue #316): playoffs and championship, the Celebration Bowl, conference feeds, transfers, FBS/FCS
  crossover games, schools named like people, NFL nicknames shared with FCS programs, Division II HBCUs.
- **UFL** (issue #391): draft, expansion, transactions, games, NFL stories naming former UFL players or UFL nicknames,
  real moves between leagues, XFL/USFL history, nicknames and cities without a league, other sports' Kings, Storm and
  UFL.
- **Edge cases**: the college-only state, mixed-league stories, ambiguous aliases, NCAA basketball and baseball,
  soccer, hockey, U Sports, unrelated stories and malformed input.

It pins `ruleset_version` and `catalog_digest`, so a ruleset or team change is always a reviewed, visible change.

```sh
go test ./internal/domain -run Competition        # run offline
HSC_DUMP_COMPETITION_LABELS=1 go test ./internal/domain -run TestCompetitionGolden_Labels -v   # print labels for review
```

## Not covered yet

- Export eligibility, `relevance reclassify`, `trace` and `explain` still re-evaluate stories with the NFL gate. A story
  admitted for another league keeps its valid admission record at export. While other competitions are disabled
  (the committed configuration), nothing changes.
- Persisted feed-health counters keep the accepted, rejected and ambiguous totals. League-aware feed health is ML-05.
- Reclassifying stored `review` memberships ([league-storage.md](league-storage.md)) with this classifier is a
  follow-up.

## Quality budgets

Issue #317 (ML-12). `TestCompetitionGolden_Quality` measures precision and recall per league on the golden corpus
against each case's truth (the reviewed `truth` of a withheld real story, otherwise its expected leagues). It fails
below the `quality_budgets` of the corpus. Precision is held at 1.00 and recall at the measured floor. Measurements and
budgets: [multi-league-release.md](multi-league-release.md#classifier-quality).
