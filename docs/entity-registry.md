# Controlled entity registry (issue #32 / HS-032)

HuddleScope publishes people without a commercial sports data feed. Two
layers do the work, and both are deterministic:

1. **The controlled entity registry** (`registry:` in `conf/entities.yaml`)
   — roster players and coaching staff the project knows with certainty.
   Names, aliases, team associations and their temporal changes are modelled
   explicitly, so identity is stable and ambiguity is resolved by evidence,
   never guessed.
2. **Dynamic extraction** (issue #264, `people:` tuning in the same file) —
   capitalised mentions in sentence-cased text, published when the evidence
   rule (role prefix, team possessive, quote, or `min_sources` distinct
   sources) is met.

Entity pages (`/people/<slug>/`) are generated **only for confidently
identified entities**: a registry match, or a dynamic candidate that met the
publication rule. An ambiguous mention is never attached, so a name never
becomes an entity by accident.

## Configuring the registry

```yaml
registry:
  - name: Patrick Mahomes        # canonical display name (required)
    kind: player                 # player | coach (required)
    slug: patrick-mahomes        # stable URL slug; derived from the name if empty
    aliases:                     # alternative spellings that resolve here
      - Mahomes
      - P. Mahomes
    teams:                       # temporal team associations
      - team: kansas-city-chiefs # team slug, namespaced team ID (issue #308)
                                 # ("nfl:detroit-lions", "ncaa:alabama"),
                                 # display name or alias from conf/teams/
        from: 2017               # first season/year; omit for no lower bound
        # to: 2025               # last season/year; omit for "to this day"
```

Identity rules (validated at load; a malformed registry fails the run):

- Slugs are unique and are **never reused**: people are global identities
  (issue #376). A player who moves NCAA → NFL or CFL keeps one identity: the
  move is a new `teams` span (a namespaced team ID such as `ncaa:alabama`
  keeps its identity across FBS↔FCS reclassification), never a new entity.
- Two entities **may share an alias** (e.g. two coaches known as "Smith",
  or a player and a coach in different competitions). The alias alone is
  then ambiguous — see disambiguation below.
- Team spans reference teams from `conf/teams/` by slug, namespaced team ID,
  display name or alias; a span that points nowhere is rejected, because it
  would silently break disambiguation.

## Resolution and disambiguation

Resolution accepts **only the configured aliases**, matched on whole word
boundaries — arbitrary capitalised names in titles are never matched against
the registry. Matching normalises both sides of the comparison (issue
#376): accents are folded ("Hénin" = "Henin"), case is folded, punctuation
and initials are unified ("A.J. Smith" = "AJ Smith", "Ja'Marr" = "JaMarr"),
and a generational suffix on a mention ("Jr.", "III") matches the entry
without the suffix when no entry carries it — an entry that does carry the
suffix always wins, so "John Smith II" never falls back to "John Smith".
The normalisation is only for matching; display names are never rewritten.

- A **unique alias** match resolves to the entity: its canonical name and
  slug, kind, and the registry-backed `strong` signal. Registry-backed
  entities publish from a single mention (title-cased or not): the registry
  identity, not capitalisation, is the evidence.
- A **shared alias** — two people who are homonyms — is resolved by the
  story evidence (issue #376): the teams attributed to the story by the team
  resolver (issue #308), the competitions the story concerns (issue #306)
  and its publication time. An entity whose team span covers one of the
  story's teams at that time, or whose team plays in one of the story's
  leagues in that season, is evidence. Exactly one affiliated entity wins;
  zero or several means the mention is **unresolved** — dropped, never
  attached, never published, and never merged into either identity.
- Everything outside the registry keeps the dynamic rules (`min_sources`,
  role prefixes, blocked names, stopwords).

News storage keeps only the story reference (the stable slug) and the
canonical display name per person (`EntityRef`); affiliations live in the
registry and are never duplicated into story rows.

## Where it applies

- `huddlescope people` (and `people --output json`) prints every decision
  with its evidence; registry-backed rows are marked `registry` (JSON field
  `registry`).
- Ingest and export attach the resolved people to stories via the same
  extractor (`Config.PersonExtractor`), so story pages, the people index and
  the static entity pages all carry the canonical identity.
- The CLI and the export fail closed on a malformed registry rather than
  silently losing disambiguation.

## Tests

- `internal/domain/entityregistry_test.go`: validation failures, unique and
  shared-alias resolution, team-context and temporal spans, canonical
  identity across aliases, ambiguous mentions never attached, idempotency.
- `internal/domain/entityregistry_identity_test.go` and
  `internal/domain/people_identity_test.go` (issue #376): one identity
  across NCAA → NFL and CFL moves, homonyms separated by team and league
  evidence, unresolved mentions never attached, accent/initial/suffix/
  punctuation variants resolving to one identity.
- `internal/domain/person_identity_test.go`: the name normalisation and the
  whole-word mention matching it feeds.
- `internal/config/config_test.go`: registry parsing, load-time rejection of
  unknown kinds and reversed spans, and the dynamic-only fallback.