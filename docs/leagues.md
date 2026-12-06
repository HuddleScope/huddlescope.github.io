# Competitions (multi-league domain model)

Issue #306 (ML-01). HuddleScope started out covering only the NFL. The football competitions it knows are now data in
`conf/leagues.yaml` (`HSC_LEAGUES_FILE`). The same single `huddlescope` binary, pipelines and provider interfaces serve
every competition. No code names a competition, so adding one is a new YAML entry, not a code or schema change.

## Registry

| Field | Meaning |
|---|---|
| `id` | Stable ID (`nfl`, `cfl`, `ncaa-fbs`, `ncaa-fcs`, `ufl`): lowercase words joined by hyphens. Never rename one. |
| `kind` | `league` (a competition articles and stories belong to) or `grouping` (a parent only: `ncaa`). |
| `parent` | The grouping a node belongs to. Only groupings can be parents. |
| `enabled` | Required. A league is **active** only when it and every ancestor grouping are enabled. |
| `seasons` | Optional season labels (`2026`, `2026-27`). |
| `conferences` | Optional conferences of a league, each with optional `divisions`. |

`default` lists the competitions a source covers when it does not declare any.

NCAA is a grouping, never a competition. Articles and stories are assigned FBS or FCS. Naming `ncaa` in a source's
`leagues:` means every NCAA league.

`huddlescope config check` rejects the following: malformed or unknown IDs, duplicate definitions, an unknown parent, a
league used as a parent, parent cycles, a hierarchy deeper than four levels, a grouping without leagues, conferences on a
grouping, duplicate conference or division IDs, unknown keys, an omitted `enabled`, and a registry where no league is
active.

## Site sections

Each competition with news (or enabled) gets a section of the static site at a route derived from the registry
(`/nfl/`, `/ncaa/fbs/`), with its teams, conferences and states. See [site-sections.md](site-sections.md).

## Sources

A source's optional `leagues:` (in `conf/sources.yaml`) lists the competitions it may cover. Groupings expand to their
leagues, and an omitted list takes the registry default. An enabled source is polled only while at least one of its
leagues is active. Switching a competition on or off in `conf/leagues.yaml` therefore starts or stops its sources without
editing them.

A source also declares its `scope:` (`dedicated` to one competition, or `mixed`), an optional `team:` and `language:`,
and per-league polling priorities (`league_priority:`). An endpoint is registered once, whatever the number of leagues
it covers. `huddlescope ingest run --league <id>` polls one league's sources without counting as a full ingest. A
league's optional `season_months:` lets `ingest sources` tell off-season quiet apart from errors. Registration rules and
the onboarding checklist: [source-onboarding.md](source-onboarding.md).

## Membership of articles and stories

`domain.CompetitionMembership` keeps apart what was configured and what was found:

- **hints**: the source's leagues. They are a prior, never a classification.
- **classified**: the competitions the content shows evidence of, strongest first, as decided by the competition
  classifier ([competition-classifier.md](competition-classifier.md), ML-04).
- **primary**: the competition the item is mainly about. This is the strongest classified competition the source is
  configured for, otherwise the strongest classified one. With no classification at all, a single-league source gives its
  league.
- **related**: every other competition the item explicitly concerns.

A story's membership merges its articles' memberships (`MergeMemberships`). A story about several competitions stays one
story with one primary and several related competitions. It is never copied per competition, so its canonical articles
are never duplicated. Stories persist it as `competitions` (omitted when empty). Rows stored before #306 have none.
How memberships are stored, indexed, backfilled for existing records and queried by league is described in
[league-storage.md](league-storage.md) (ML-02).
Teams carry league-namespaced identities and seasonal affiliations, and aliases shared across competitions are resolved
per story: see [team-identity.md](team-identity.md) (ML-03).

## Compatibility

Without `conf/leagues.yaml` the engine runs in legacy single-league mode, exactly as before. There is no registry and no
source hints, and every enabled source is polled. In that mode a source that lists `leagues:` is rejected. The committed
registry enables the NFL, since issue #314 (ML-09) the CFL ([cfl-coverage.md](cfl-coverage.md)) and since issue #315
(ML-10) NCAA FBS ([ncaa-fbs-coverage.md](ncaa-fbs-coverage.md)) and since issue #316 (ML-11) NCAA FCS
([ncaa-fcs-coverage.md](ncaa-fcs-coverage.md)). The UFL was registered disabled by issue #391, with
its sources by issue #392, and is enabled since issue #393 (ML-15) ([ufl-coverage.md](ufl-coverage.md)).
Persistence (ML-02), classification (ML-04) and
league-aware feed health (ML-05) build on this model.

## Release gate and new leagues

Measurements, regression budgets, per-league health reporting, rollout and rollback by flag (ML-12, #317):
[multi-league-release.md](multi-league-release.md). Adding a competition: [adding-a-league.md](adding-a-league.md).
