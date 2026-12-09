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
      - team: kansas-city-chiefs # team slug (or name/alias) from conf/teams.yaml
        from: 2017               # first season/year; omit for no lower bound
        # to: 2025               # last season/year; omit for "to this day"
```

Identity rules (validated at load; a malformed registry fails the run):

- Slugs are unique and are **never reused**: a renamed or re-signed person
  keeps one identity; temporal changes are modelled by the `teams` spans,
  not by new entities.
- Two entities **may share an alias** (e.g. two coaches known as "Smith").
  The alias alone is then ambiguous — see disambiguation below.
- Team spans reference teams from `conf/teams.yaml` by slug, display name or
  alias; a span that points nowhere is rejected, because it would silently
  break disambiguation.

## Resolution and disambiguation

Resolution accepts **only the configured aliases**, matched on whole word
boundaries (case-insensitive) — arbitrary capitalised names in titles are
never matched against the registry.

- A **unique alias** match resolves to the entity: its canonical name and
  slug, kind, and the registry-backed `strong` signal. Registry-backed
  entities publish from a single mention (title-cased or not): the registry
  identity, not capitalisation, is the evidence.
- A **shared alias** is resolved by the story context: the entity whose team
  span covers the story's team at the story's publication time. Exactly one
  affiliated entity wins; zero or several means the mention is **dropped**
  (never attached, never published).
- Everything outside the registry keeps the dynamic rules (`min_sources`,
  role prefixes, blocked names, stopwords).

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
- `internal/config/config_test.go`: registry parsing, load-time rejection of
  unknown kinds and reversed spans, and the dynamic-only fallback.