# Adding a league

Issue #317 (ML-12). A new competition (UFL, U Sports, another college division) is configuration. It needs no Go code,
no new pipeline, no new binary and no schema change. The same `huddlescope` binary ingests, classifies, stores, ranks,
exports and publishes it. `TestBinaryMultiLeague_SyntheticCompetition` (`internal/e2e/multi_league_test.go`) proves it
on every pull request. It adds a fictional Harbor Football League to copies of the committed configuration, publishes
its stories in its own `/hfl/` section and changes nothing else.

Do not enable a league in the same change that registers it. Register it disabled, review the classifier evidence,
then enable it in its own pull request: that pull request is the rollout flag, and reverting it is the rollback.

## Steps

### 1. Registry (`conf/leagues.yaml`)

Add an entry under `competitions:` with a stable `id` (lowercase, hyphenated, never renamed), `name`, `short_name`,
`kind: league`, an optional `parent` grouping, `enabled: false`, `seasons`, `season_months` and its `conferences`
(with `divisions`). See [leagues.md](leagues.md#registry). `huddlescope config check` validates it.

The site section, its route (`/<id>/`, or `/<parent>/<suffix>/` under a grouping), the team and conference pages and
the publish-gate accounting come from this entry ([site-sections.md](site-sections.md)).

### 2. Classifier vocabulary (`conf/competition_rules.yaml`)

Add a `competitions:` entry with the league's explicit `terms` (its name, abbreviation, championship and awards),
`path_segments` (publisher URL sections), `weak_terms` (multi-sport or shared names) and, for college programs,
`weak_team_names: true` and `team_sport_qualifiers: [football]`. Bump `version` and add a changelog line.

A term may belong to one competition only. If the new league's vocabulary is listed as `unsupported` (U Sports is
today) or in the NFL ruleset's other-sport lists (`ufl` is in `conf/nfl_relevance.yaml`), move it. Loading fails on
overlaps rather than guessing. Enabling the league releases its terms from the NFL other-sport lists automatically,
but not its URL sections ([competition-classifier.md](competition-classifier.md#evidence)).

### 3. Reference data (`conf/teams/`)

Add a `conf/teams/<id>.yaml` file for the league (one file per league, issue #515) and add each team with `slug`,
`name`, `short_name`, `abbreviation`, `league: <id>`, `aliases` and its `division` or season `affiliations`
([team-identity.md](team-identity.md), [conf/teams/README.md](../conf/teams/README.md)). A team's full name becomes
explicit evidence; its short name and aliases stay weak, so a shared nickname ("Lions") never decides a league.

Build and verify the league's reference catalog with `huddlescope catalog build --league <id>` and `catalog verify`
([reference-catalogs.md](reference-catalogs.md)). It is published as a release asset by `catalog-release.yml`, never
committed.

### 4. Sources (`conf/sources/`)

Register each feed with `leagues: [<id>]`, `scope` (`dedicated` or `mixed`), `admission` (`strict` unless the feed is
scoped by the publisher) and the onboarding evidence of [source-onboarding.md](source-onboarding.md). A mixed outlet
already registered for another league gets the new league added to its `leagues:` list: one endpoint, one source.
Register them `enabled: true`. They are only polled once the league is enabled.

### 5. Classifier fixtures (`internal/domain/testdata/competition/golden.yaml`)

Add reviewed cases for the league: its own news, trades, championships and off-season news, cross-league stories,
shared nicknames, other sports at the same outlets, and any language variant. Add scenario names to
`competitionScenarios` in `competition_classifier_test.go`. Label withheld real stories with `truth: [<id>]`. Update
`corpus_version`, `ruleset_version` and `catalog_digest` (the test prints the new digest), and add the league to
`quality_budgets` with `min_precision: 1.0` and the measured recall, rounded down. Run:

```bash
HSC_DUMP_COMPETITION_LABELS=1 go test ./internal/domain -run TestCompetitionGolden_Labels   # draft labels
HSC_DUMP_COMPETITION_QUALITY=1 go test ./internal/domain -run TestCompetitionGolden_Quality # measure
```

### 6. Shadow review, then enable

A disabled league's vocabulary counts as unsupported evidence, so review real entries of its sources with the league
enabled only in a local copy of the registry: `HSC_LEAGUES_FILE=/tmp/leagues.yaml huddlescope relevance shadow
--source <id> --items` (see [admission-diagnostics.md](admission-diagnostics.md)). It stores nothing. Then set `enabled: true` in its own pull request
and follow the per-phase checks of [multi-league-release.md](multi-league-release.md#rollout-by-league-flag): two
consecutive publications, a code-only deploy, an outage drill and a stale-catalog drill. `huddlescope ingest status`
must show the league `fresh` and `huddlescope ingest sources --league <id>` must show it `healthy`.

## What not to change

- Go code, templates and workflows: no file names a competition. If a step above seems to need a code change, the
  model is missing a configuration point. Raise it as its own issue instead of special-casing a league.
- The schema: memberships, indexes and run outcomes are keyed by league ID ([league-storage.md](league-storage.md)).
- Other leagues' vocabularies: a new league never widens another's terms.

## Not in this milestone

U Sports is a candidate and is not registered: it is `unsupported` evidence today, so CFL feeds keep U Sports stories
out of the CFL section. The UFL is registered disabled by issue #391 and its sources by issue #392
([ufl-coverage.md](ufl-coverage.md)). Its enabling pull request follows step 6.
