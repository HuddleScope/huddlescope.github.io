# Article and story evidence (issues #340 EVID-01, #341 EVID-02)

HuddleScope labels each story with an **evidence state** that describes how
well the news is supported. It replaces the old substring heuristics: words
like `say`, `sources`, `reportedly` or `claims` used to turn ordinary,
attributed reporting into rumor warnings. For example, the CBS Sports Tyler
Shough injury update was shown as *Unverified* only because it said
"reportedly".

The classifier is `internal/domain/evidence.go`. Its vocabulary lives in
`conf/evidence.yaml` (`HSC_EVIDENCE_FILE`), and it reports a ruleset version
with every assessment.

## What it reads, and what it never reads

| Read | Never read |
| --- | --- |
| Headline (original feed casing) | The full article (no scraping) |
| Summary (feed description, bounded) | The URL: a `/rumor-mill/` path means nothing |
| Feed byline (RSS `author` / `dc:creator` name) | The publisher or its brand, including team sites |
| | Any network service or model |

Bylines are stored without e-mail addresses (`domain.SanitizeByline`) in the
story's `story_data` JSON as `author`. Rows stored before this change have
no byline and are classified from their text only. A later fetch that omits
the byline keeps the stored one.

## Scope: article, then story

An article assessment describes **one article's own metadata**. One article
can carry several claims; its state applies to all of them.

What the site shows is the **story-level** result (see
[Story evidence](#story-evidence-issue-341)): every article of the story is
assessed, and the states are aggregated claim by claim across independent
reports. The first article no longer decides the story's label.

## States

The stable strings are exported as `evidenceLevel` / `evidenceLevelCSS` in
`homepage.json`. The first rule that matches decides the state:

| # | State | Meaning | Example |
| --- | --- | --- | --- |
| 1 | `unknown` (`no_metadata`) | No usable headline, summary or byline | empty or malformed input |
| 2 | `confirmed` | An official actor confirms or announces the news, without negation | "Saints announce Shough will start", "the team confirmed", "was confirmed by the Saints" |
| 3 | `unverified` | The article presents its news as rumor or speculation | "Trade rumors: Bills linked to…", "Saints rumored to…" |
| 4 | `corroborated` | The article itself cites independent corroboration | "Multiple reports say…", "ESPN independently confirmed the report" |
| 5 | `reported` | The news is attributed | a person's byline, "per Ian Rapoport", "sources said", "reportedly", "Moore said" |
| 6 | `unverified` | An official has not confirmed, and nobody is named as the source | "The Saints have not confirmed the injury." |
| 7 | `unknown` (`no_evidence_signal`) | Nothing says where the news comes from | "Saints beat Falcons 24-17" |

Without a ruleset, every story is `unknown` (`no_ruleset`). A missing file
never produces rumor warnings.

**Official actors** are the configured `official_actors` (team, league, NFL,
head coach, spokesperson, …) and the team names and short names from
`conf/teams.yaml`. The actor must be the subject of the confirmation verb.
The following are never official:

- A source ("a team source confirmed")
- A journalist ("NFL Network's Ian Rapoport confirmed" is `reported`)
- A media brand containing an actor word (`non_official_phrases`: "NFL Network", "team reporter")
- The publisher, even an official outlet: a team site that publishes attributed reporting is attributed reporting

## Reason codes

Every assessment lists all reasons found, sorted, even those that did not
decide the state. Codes are stable: they are only ever added, never
renamed.

| Code | Meaning |
| --- | --- |
| `no_ruleset` | No evidence ruleset is loaded |
| `no_metadata` | No usable headline, summary or byline |
| `no_evidence_signal` | Metadata present, but no evidence signal |
| `official_confirmation` | Official actor + non-negated confirmation verb |
| `negated_confirmation` | "has not confirmed", "declined to confirm", "has yet to announce", or negated corroboration |
| `explicit_corroboration` | "multiple reports", "independently confirmed", … |
| `speculation` | rumor/speculation wording outside quotes, not rebutted |
| `refuted_speculation` | A rumor mentioned only to be denied or addressed ("shot down rumors") |
| `named_attribution` | "per X", "according to X", "X reported", "X confirmed" (X capitalized, not official) |
| `source_attribution` | Unnamed sources with a verb of saying, reporting or confirming |
| `hedged_attribution` | "reportedly", "allegedly", "is said to", "per reports" |
| `report_prefix` | A "Report:" or "Sources:" headline prefix |
| `quoted_statement` | A verb of saying with a quote or a named speaker |
| `byline` | The feed byline names a person (not "CBS Sports Staff") |
| `retraction` | The article corrects or retracts earlier reporting ("retracted", "walked back", "denied the report"). It never changes the article's own state |

The export also carries `evidenceRuleset` and up to four
`evidenceAttribution` entries (`{"kind": "byline"|"named", "name": …}`) as
provenance.

## Matching rules

- **Whole words only.** Text is split into sentences and normalized (lower
  case, accents and punctuation removed, possessive `'s` dropped). Phrases
  match on whole tokens: "Ramsay" is not "say", "resources" is not
  "sources", "unconfirmed" is not "confirmed", "designed" is not "signed".
- **Quotes.** Words inside quotation marks are someone else's words. They
  never classify the article (`"That's just a rumor," Allen said` is a
  quoted statement, not a rumor).
- **Negation.** A negation within three tokens before a confirmation verb
  negates it, and within five tokens before a corroboration phrase.
- **Rebuttal.** A rebuttal term (`denied`, `shot down`, `addressed`, …)
  within six tokens before a speculation term turns the rumor into reported
  news.
- **Subject.** An official actor must end within four tokens before the
  confirmation verb, or follow "by" in the passive. An unnamed source
  between them ("a team source confirmed") makes it attribution.
- **Clauses.** A named attribution never runs across a comma, colon, dash
  or parenthesis: "…loss to the Bengals, NFL Network's Tom Pelissero
  reported" names "NFL Network Tom Pelissero" (ruleset 3, #344).
- **"per"** is an attribution only when it isn't followed by a `per_units`
  word ("yards per game", "Yards Per Carry").
- **"reports"** counts only with a named subject or "reports that". "Injury
  reports" is not attribution.
- **Unnamed sources** need a verb of saying, reporting or confirming in the
  same sentence ("revenue sources" is not attribution).

Inputs with invalid UTF-8, control characters, HTML or unbalanced quotes
produce fewer signals, never an error. Each assessment depends only on the
metadata and the ruleset version. Phrase lists are sorted at load time, so
YAML order never changes a result.


## Story evidence (issue #341)

`internal/domain/group_evidence.go` resolves a story's evidence from all of
its articles. It is deterministic: articles are sorted by publication time
and stable identifiers before anything is computed, and every output is
sorted, so the same article set always gives the same state, reasons and
score, whatever the insertion order or host.

### Claims

Each article carries the claim kinds whose phrases it contains
(`claim_kinds` in `conf/evidence.yaml`: `injury`, `absence_weeks`,
`absence_season`, `replacement_starter`, `prognosis`, `trade`, `signing`,
`release`). An article without one carries the generic `event` claim.
Evidence is resolved **per claim**: an official confirming an injury does
not confirm a season-ending absence, and "multiple weeks" never corroborates
"out for the season". Quoted words never carry a claim.

The story's state is the **most cautious** state of its *lead claims*, the
claims of its earliest article (order: unverified, unknown, reported,
corroborated, confirmed). `claims_differ` says the lead claims disagree.

### Reports and origins

- **Reports.** Articles that share a canonical URL (`CanonicalURL`, so
  tracking parameters don't matter) or an identical headline of four or more
  words are one report: syndicated copies and reprints count once
  (`copies_collapsed`).
- **Origins.** Reports are joined when they come from one outlet (the
  configured `publication` of their feed, or the feed ID) or name the same
  journalist or outlet (byline or "per …"; "ESPN's Adam Schefter" and "Adam
  Schefter" are one). Different feed IDs or domains alone never make reports
  independent.
- An origin is **identified** only when someone is named (a person byline,
  a named attribution) or an official confirms. Reports that name nobody are
  `unknown_origin` and never count as independent.

### Claim states

For each claim, in order:

| State | When |
| --- | --- |
| `unverified` (`claim_disputed`) | A retraction or denial came after the latest official confirmation. It disputes only what an earlier article said: a story that starts with a denial is reporting the denial |
| `confirmed` (`official_confirmation`) | An official confirmed this claim; `dispute_superseded` if it came after a dispute |
| `corroborated` (`independent_corroboration`) | Two or more identified, independent origins report it |
| `corroborated` (`explicit_corroboration`) | An article itself cites independent corroboration |
| `reported` | At least one attributed, non-rumor report (`single_origin` when several reports share one origin, or when several named reports share one origin beside unnamed copies) |
| `unverified` (`speculation`) | Only rumor or speculation |
| `unverified` | Only articles that are unverified because nobody confirmed them ("the team has not confirmed"); they keep `negated_confirmation` and are never explained as speculation (ruleset 3) |
| `unknown` (`no_evidence_signal`) | Nothing says where it comes from |

So a rumor followed by two independent attributed reports escalates to
`corroborated`; one attributed report plus any number of reprints stays
`reported`.

### Story reason codes

| Code | Meaning |
| --- | --- |
| `independent_corroboration` | Two or more identified independent origins report a lead claim |
| `single_origin` | Several reports of a claim trace back to one origin |
| `copies_collapsed` | Syndicated copies or reprints were counted once |
| `unknown_origin` | A report names nobody, so it is not counted as independent |
| `claim_disputed` | The latest word on a claim is a retraction or denial |
| `dispute_superseded` | An official confirmed a claim after a dispute |
| `claims_differ` | The lead claims have different states |

The story's `evidenceReasons` are these codes plus the article reason codes
of the articles bearing on the lead claims.

### Recomputation

Nothing is stored: story evidence is recomputed on every export from the
current article set, after clustering and after stored correction rules
(split, merge, lifecycle) are applied. A new article, a merge or split, or
a later correction changes the result on the next export, upward or
downward. The homepage snapshot and the story pages use the same groups and
the same result.

### Export

`homepage.json` stories carry, all optional:

- `evidenceLevel` / `evidenceLevelCSS`: the story state.
- `evidenceReasons`, `evidenceRuleset`, `evidenceAttribution`: as above.
- `evidenceClaims`: `[{"claim", "state", "reports", "origins", "reasons"}]`
  sorted by claim (at most 16).
- `evidenceReports`, `evidenceOrigins`: distinct reports and origins.

Only codes, counts and the attribution names already in feed metadata are
exported, never article text. Story pages carry `evidence` (the state) and
`evidenceReasons` in their front matter and show the same badge as the card.

## Scoring

Only `unverified` (including a disputed claim) is demoted (multiplier
0.80). `reported`, `corroborated`, `confirmed` and `unknown` keep full
weight: attributed reporting is not a rumor, and confidence is not a ranking
bonus, so corroboration never raises a score. Source diversity and momentum
count origins and reports, not articles (see [scoring.md](scoring.md)), so
copies gain neither confidence nor rank.

## Site

One partial (`web/layouts/partials/evidence-badge.html`, issue #343) labels
the homepage card, the story page and every archive, team, person and topic
listing the same way. Only `unverified` shows the cautionary *Unverified*
badge, plus the rumor disclaimer on the homepage card. `reported`,
`corroborated` and `confirmed` show a quiet *Reported*, *Corroborated* or
*Confirmed* note. `unknown` shows nothing, because missing evidence is not a
rumor. Every card carries `data-evidence="<state>"`.

## Compatibility

- `homepage.json` keeps version 2. The new fields (`evidenceReasons`,
  `evidenceRuleset`, `evidenceAttribution`) are omitted when empty.
- Older exports that only carry `evidenceLevel` and `evidenceLevelCSS` still
  load and validate. Decoding is lenient: unrecognized strings, `null` and
  legacy integers (0 unknown, 1 unverified, 2 confirmed) become a valid
  state (unknown when unrecognized) instead of failing.
- Validation rejects an `evidenceLevelCSS` that is not one of the five
  states or disagrees with `evidenceLevel`. It also rejects empty or
  oversized reasons and malformed attribution.
- Stored stories are re-assessed on every export. To correct stories already
  published, recompute their team links and audit and republish the export:
  see [evidence-recompute.md](evidence-recompute.md) (EVID-04, #343).
- The story-level fields (`evidenceClaims`, `evidenceReports`,
  `evidenceOrigins`) are omitted when empty; validation rejects unsorted or
  invalid claims and more origins than reports.

## Changing the ruleset

1. Edit `conf/evidence.yaml`, bump `version` and add a changelog line. Bump
   the version for changes to the Go rules too.
2. Add or adjust cases in `internal/domain/evidence_test.go`, then run
   `go test ./internal/domain/ -run Evidence`.
3. Run the golden regressions (`go test ./internal/application -run
   EvidenceGolden`, `go test ./internal/e2e -run EvidenceGolden`): every
   reviewed outcome of the Tyler Shough incident and its scenarios must
   hold. See [evidence-golden.md](evidence-golden.md) (EVID-05, #344).
4. Configuration loading rejects a phrase that appears in two lists, an
   empty entry, a multi-word entry in a one-word list, and unknown keys.
   Claim kinds must be lower-case slugs (not `event`), each with at least
   one phrase, and a phrase may belong to one claim kind only. Story-level
   tests are in `internal/domain/group_evidence_test.go`.
