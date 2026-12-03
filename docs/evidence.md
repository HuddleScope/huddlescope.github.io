# Article evidence (issue #340, EVID-01)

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

## Scope: article-level

An assessment describes **one article's own metadata**. It is not
claim-level: one article can carry several claims, and the classifier does
not split them. It is not story-level either: a story is represented by its
first article, as before. EVID-02 (#341) will aggregate evidence across a
story's independent reports.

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

## Scoring

Only `unverified` is demoted (multiplier 0.80). `reported`, `corroborated`,
`confirmed` and `unknown` keep full weight (see [scoring.md](scoring.md)).

## Site

The homepage card shows the cautionary *Unverified* badge and disclaimer
only for `unverified`, and a quiet *Confirmed* note for `confirmed`. Other
states show nothing. Every card carries `data-evidence="<state>"`.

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
- Stored stories are re-assessed on every export. EVID-04 (#343) covers
  recomputing and republishing existing snapshots.

## Changing the ruleset

1. Edit `conf/evidence.yaml`, bump `version` and add a changelog line. Bump
   the version for changes to the Go rules too.
2. Add or adjust cases in `internal/domain/evidence_test.go`, then run
   `go test ./internal/domain/ -run Evidence`.
3. Configuration loading rejects a phrase that appears in two lists, an
   empty entry, a multi-word entry in a one-word list, and unknown keys.
