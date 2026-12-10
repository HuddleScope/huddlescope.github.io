# League sections of the static site

Issue #313 (ML-08). One Hugo build publishes all football and one section per competition of `conf/leagues.yaml`.
No template or Go code names a competition: routes, labels, conferences and states come from the snapshot the export
writes. Adding or switching on a league is a `conf/leagues.yaml` change.

## Contents

- [Routes](#routes)
- [Snapshot contract](#snapshot-contract)
- [States](#states)
- [Publication guard](#publication-guard)
- [Tests](#tests)

## Routes

| Route | Page |
|---|---|
| `/` | All football: every story ranked together, a league overview (count or state of each top-level section), latest updates |
| `/<league>/` (`/nfl/`, `/cfl/`, `/ncaa/`, `/ncaa/fbs/`, `/ncaa/fcs/`) | Section overview: the section's ranked stories, its latest news, people and topics, state note |
| `/<league>/stories/` | Every story page of the section, newest first, paginated |
| `/<league>/teams/` | The section's teams, grouped by the conferences and divisions of `conf/leagues.yaml` |
| `/<league>/teams/<slug>/` | A team: its top-ranked stories, then its coverage (RSS at `index.xml`) |
| `/<league>/conferences/`, `/<league>/conferences/<id>/` | A league's conferences; one conference with its teams and stories |
| `/stories/<slug>/` | The one canonical page of a story, whatever the number of leagues it concerns |
| `/teams/`, `/stories/`, `/tags/`, `/people/` | All-football indexes |

A section route is its parent's route followed by its own ID without the parent prefix (`ncaa-fbs` under `ncaa` is
`/ncaa/fbs/`). Snapshot validation rejects a route that would shadow a site route (`/stories/`, `/teams/`, ...) or a
section sub-route (`teams`, `stories`, `conferences`).

The primary navigation lists the top-level sections after "All football" (NFL, CFL, NCAA). Sub-sections (FBS, FCS) and a
section's stories, teams and conferences pages are linked from the section navigation. Breadcrumbs follow the section
(Home › NCAA › FBS › Teams › Alabama).

The site was not public before this change, so the earlier `/teams/<slug>/` routes were moved without redirects. A
snapshot without competitions index (no `conf/leagues.yaml`, legacy single-league mode) keeps `/teams/<slug>/` and
renders no section.

## Snapshot contract

`homepage.json` gains (all `omitempty`, so a snapshot built without a registry is unchanged):

- `competitions[]`: every registry competition in registry order, with `id`, `name`, `shortName`, `kind`
  (`league`/`grouping`), `parent`, `path`, `section` (the site builds the section), `leagues` (the leagues it covers),
  `active`, `inSeason`, `state`, `stories`, `teams`, `lastPublishedAt`, `conferences` (with divisions), and its
  most-covered `people` and `tags` (at most 12 each).
- `leagues[]`: the ranked story IDs and latest articles of every section (issue #311). A grouping (NCAA) gets a
  section over all its leagues, built from theirs.
- `teams[].league`, `teams[].conference`, `teams[].divisionId`: where each team plays. A season affiliation in
  `conf/teams.yaml` wins over the division label.
- `stories[].leagues`: the leagues a story concerns, primary first. Story pages carry the same list as `leagues:` front
  matter.

A story is listed in a section when one of its leagues is covered by the section. A cross-league story (a CFL player
signing with an NFL team) is one story with one page, listed in both sections and on both teams' pages.

## States

Every section says why it is short or empty. It is never padded with other leagues' stories. The state note is shown
on the section overview, stories, teams, conferences, conference and team pages (issue #410).

| State | Meaning | Shown as |
|---|---|---|
| `active` | The section has current stories | Its stories; "No recent update" when its newest article is older than `[params.league] stalehours` (default 12) before the snapshot time |
| `quiet` | Enabled and in season, no current story | "Quiet right now" |
| `off-season` | Enabled, out of `season_months`, no current story | "Off-season" |
| `disabled` | Switched off in `conf/leagues.yaml` | "Coverage paused" while it still has stories; no section (and no team pages) once it has none |

### Homepage overview and parent sections

The homepage overview lists the same top-level sections as the primary navigation (issue #394): NFL, CFL, NCAA, and any
new top-level competition once the registry gives it a section. A grouping is one entry linking to its own page
(`/ncaa/`); its subdivisions (FBS, FCS) are reached from there and have no homepage entry. Each entry shows the
`stories` and `state` the export computed for that section.

For a parent (grouping) the export aggregates its **enabled** children, deterministically:

- `stories` counts unique story IDs: a story listed in both FBS and FCS counts once. Stories that concern only a
  switched-off child are not counted (they stay listed on the parent page, like a paused league's).
- `inSeason` is true when at least one enabled child is in season.
- `state` follows the usual rules on those values: `active` with stories, otherwise `quiet` when an enabled child is in
  season, otherwise `off-season`. Mixed children resolve to the most active: one active child makes the parent active,
  one quiet child keeps it quiet. With every child switched off the parent is `disabled` and counts all its stories;
  it keeps its section while it has any.

A league (no children) is unchanged by these rules.

Section sizes are `[params.league]` in `web/hugo.toml` (`featured`, `ranked`, `latest`, `stalehours`).

## Publication guard

Production still has one path, `publish-site.yml`: export on the fly, package and validate the site snapshot, gate,
build, verify the rendered HTML, deploy. Generated `web/data` and HTML stay out of Git.

> **Not enforced since SNAP-08.** The production workflow now gates against
> the deploy binding in GHCR and no longer runs `publish gate`, so the
> empty-section guard below is not applied in production today. See
> [Publication safety contract](ops-runbook.md#publication-safety-contract).

- The deployed manifest (Turso, migration 020) records the story count of every section (`leagues`), and so does the
  v1 snapshot manifest. `snapshot validate` rejects an artifact whose manifest counts disagree with its committed
  documents.
- `publish gate` denies a candidate that **empties a section the deployed manifest recorded with at least 3 stories**
  (`LeagueLossMinStories`) while the league is still enabled and in season: an export failure or an unexpected coverage
  loss cannot wipe that section of the last-known-good site. The verdict JSON lists `candidate_leagues` and
  `deployed_leagues`.
- Allowed on purpose: a league in its **initial** state (not in the deployed manifest yet), a **disabled** or
  **off-season** league, a league removed from the registry, and a **quiet** league whose last stories aged out of a
  smaller section (fewer than 3). Stories leave a section a few at a time, so a populated section emptying at once is
  not a league going quiet. The rendered section then explains the state.
- The gate's content hash covers the sections and the competitions index, so a section changing state (quiet to
  off-season) is published even when no story changed.
- `publish verify-html` also checks that the homepage overview lists each top-level section once with its exported
  state and story count (`data-league-stories`), that every section page exists at its route, that a section page shows only the
  stories of its section (each card carries `data-story="<id>"`), that a section with stories renders cards, and that
  no internal link of any rendered page is broken.

## Tests

- `scripts/site-test.sh` (CI, fixtures only): the main sample is an NFL-only snapshot with the production registry
  states; `web/fixtures/cases/leagues/` builds NFL, CFL, NCAA, FBS and FCS with a cross-league story, two teams sharing
  the short name "Lions", conference pages, off-season, quiet, paused and stale variants, no out-of-league cards and
  no broken internal links. Homepage overview variants (issue #394): a story in both subdivisions, a switched-off
  subdivision, both subdivisions quiet or off-season, a synthetic new top-level league and a snapshot without
  competitions index.
- Go: `internal/domain/snapshot_competitions_test.go` (routes, placement, states, grouping sections, validation),
  `internal/application/publishgate_leagues_test.go` (guard), `htmlverify_leagues_test.go` (rendered checks).
- `tests/visual/pages.mjs` adds the NFL section, its team index and a conference page.
