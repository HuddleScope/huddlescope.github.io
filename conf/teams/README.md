# conf/teams/ — teams by league

Every `*.yaml` file in this directory is loaded by `internal/config`
(issue #515) and merged into one registry in sorted file order. Each file may
contain a `teams:` list; at most one file may set a file-level `league:`
default, and at most one file (only one) holds the global `attribution:`
block. This `README.md` is ignored by the loader. Duplicate team slugs and
duplicate team ids are rejected across files, and the error names the
offending files and identifiers. Valid shared aliases and abbreviations are
kept.

The full identity model and how shared names are disambiguated per story:
[docs/team-identity.md](../../docs/team-identity.md).

## Contents

- [Files](#files)
- [Field reference](#field-reference)
- [File-level keys](#file-level-keys)
- [Adding a team](#adding-a-team)
- [Adding a league](#adding-a-league)

## Files

| File | Contents |
| --- | --- |
| `nfl.yaml` | The 32 NFL clubs, the file-level `league: nfl` default and the global `attribution:` block (issue #336) |
| `cfl.yaml` | The nine CFL clubs (issue #314) |
| `ncaa.yaml` | NCAA Division I FBS and FCS programs, kept together with their subdivisions (issues #315, #316) |
| `ufl.yaml` | The UFL clubs (issue #391) |

The loader also accepts a single file (the legacy `conf/teams.yaml` layout)
through `HSC_TEAMS_FILE` or `--teams-file`. The default is this directory.

## Field reference

### Identity

| Field | Required | Meaning |
|-------|----------|---------|
| `slug` | yes | Unique, stable kebab-case identifier within the registry. Never reuse the slug of a retired team |
| `id` | | Stable team ID. Defaults to `<league>:<slug>`. NCAA programs set it explicitly to `ncaa:<key>` (the NCAA.com school key) so a subdivision or conference move never changes it. **Never rename an id** |
| `league` | | Competition the team belongs to: a league or grouping ID of [`conf/leagues.yaml`](../leagues.yaml) (`nfl`, `cfl`, `ncaa-fbs`, `ncaa-fcs`, `ufl`). Omitted = the file's `league:` default |

### Naming

| Field | Required | Meaning |
|-------|----------|---------|
| `name` | yes | Full display name: "&lt;city&gt; &lt;nickname&gt;" for pro teams, "&lt;school&gt; &lt;mascot&gt;" for NCAA programs |
| `short_name` | yes | The nickname or mascot on its own ("Bills", "Hurricanes") |
| `abbreviation` | | Short code. It never repeats an NFL or CFL abbreviation |
| `aliases` | | Alternative names that attribute the team: nicknames, qualified city names ("miami fl"), common misspellings. A bare city or school name only corroborates unless the league context is clear |
| `other_sport_names` | | Names the same franchise uses in another sport ("new england revolution"), so a story about that team is not misattributed |
| `website` | | The team's official website (an `https://` URL). Shown as an "Official site" link on the team's page; a team without one simply shows no link |

### Structure

| Field | Meaning |
|-------|---------|
| `division` | Division or conference within the league (e.g. `afc east`) |
| `affiliations` | Season memberships for programs that move: `{season, league, conference}`. A move adds an affiliation; it never changes the team's `id` or `league` |

## File-level keys

| Key | Meaning |
|-----|---------|
| `league` | Default league for the teams below that omit `league`. Only `nfl.yaml` sets it; two files declaring different defaults are rejected |
| `attribution` | The global story-attribution block (issue #336): `background_prefixes`, `background_clauses`, `opponent_cues`, `comparison_cues`, `event_cues` (`game`, `injury`, `transaction`), `program_name_leagues` and the `max_clause_gap` / `max_cue_gap` limits. It lives in `nfl.yaml` and is read once; a second definition is rejected. See [docs/team-identity.md](../../docs/team-identity.md) |

## Adding a team

1. Open the league's file (`nfl.yaml`, `cfl.yaml`, `ncaa.yaml` or `ufl.yaml`).
2. Add an entry under `teams:` with a unique `slug`, `name`, `short_name` and
   `abbreviation`. For an NCAA program also set the explicit `id: ncaa:<key>`
   and the season `affiliations`.
3. Make sure the slug and id do not collide with an existing team; the loader
   reports the offending files if they do.
4. Validate the merged registry with `huddlescope config check`.

## Adding a league

1. Declare the competition in [`conf/leagues.yaml`](../leagues.yaml) and its
   classification in [`conf/competition_rules.yaml`](../competition_rules.yaml).
2. Add `conf/teams/<league>.yaml` with a `teams:` list. Set each team's
   `league`, or a file-level `league:` default (only one file may set it).
3. Register the league's feeds in [`conf/sources/`](../sources/).
4. Run `huddlescope config check`. A new competition is configuration, never a
   new fetch implementation.
## Official websites

Every team carries a `website:` URL (verified on 2026-12-15):

- **NFL**: the club's official domain (spot-checked against live sites).
- **CFL**: the club site linked from the [cfl.ca](https://cfl.ca/) footer.
- **UFL**: the club page on [theufl.com](https://www.theufl.com/teams).
- **NCAA**: the school's official athletics site, matched from the
  [college-athletics-directory](https://github.com/chrissabato/college-athletics-directory)
  dataset and individually confirmed where the dataset was stale or missing
  (Liberty, LIU, Houston Christian, St. Thomas).

The URLs are configuration, not fetched: they are carried through the
snapshot (`teams.json` / `homepage.json`) and rendered as an "Official site"
link on each team page. Keep them `https://` — the loader rejects anything
else.
