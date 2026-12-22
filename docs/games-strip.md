# The league scoreboard strip (HS-045)

Issue #640. Every league page (`/nfl/`, `/cfl/`, `/ncaa/fbs/`, `/ncaa/fcs/`, `/ufl/`)
can show its current or upcoming matchday — a compact scoreboard strip at the top of
the league section, above the league's news — with a 24-hour week-completion grace
period. The strip is **display data only**: it never gates publication, never feeds
the story pipeline, and every page keeps saying the site is not a live dashboard.

## Architecture: a build-time fetch, not a client-side one

The strip is rendered by Hugo from `web/data/games.json`, produced at build time by
`huddlescope games fetch` (`internal/games`, `internal/cli/games.go`):

```
ESPN's unofficial site API  →  games fetch  →  <data-dir>/games.json  →  Hugo data  →  the strip
```

- `scripts/site-build.sh --games none|live|<path>` places the file **after** the
  snapshot projection (`snapshot project`), never inside it:
  - `none` (default): no `games.json`, no strip. A missing file is a valid state.
  - `live`: production (`publish-site.yml` passes `GAMES=live`). Any failure is a
    warning on stderr; the build proceeds with no strip.
  - `<path>`: copies a fixture instead — deterministic and offline, used by
    `scripts/visual-build.sh` and the fixture tests.
- `web/layouts/partials/league/games-strip.html` renders nothing at all unless the
  league has a matchday in `games.json`: **never an empty titled section**.
- The no-JavaScript path is the only path: there is no strip JavaScript at all.

The rejected alternative was a client-side fetch from the browser. It was rejected
because (a) the strip must work without JavaScript (image/static policy), (b) a
runtime cross-origin call to an unofficial API from Pages would add an unbounded
dependency on ESPN's CORS behaviour and bot handling to every page load, and (c) the
publish job is a read-only consumer that must never query external services at
publish time. A build-time fetch keeps the external dependency inside the build,
where it can degrade silently.

## The source

ESPN's unofficial site API (no key, no agreement):

```
https://site.api.espn.com/apis/site/v2/sports/football/<slug>/scoreboard?dates=YYYYMM&limit=100
```

Source and endpoint list: <https://gist.github.com/akeaswaran/b48b02f1c94f873c6655e7129910fc3b>.
Slugs per league (`conf/games.yaml`): `nfl` → `nfl`, `cfl` → `cfl`, `ncaa-fbs` and
`ncaa-fcs` → `college-football` (split locally), `ufl` → `ufl`.

Fetch policy mirrors the feed rules: **one attempt per league-month, no retry**, a
descriptive User-Agent (`HuddleScope/0.1 (+https://huddlescope.github.io)`), a 15-second
bounded timeout, an 8 MiB body cap, and no work-around for error responses (a 403 bot
challenge is a failure, never a puzzle to solve). Each league fetches its previous,
current and next month (`months_ahead: 1`) because a matchday straddles month
boundaries; overlapping month answers are deduplicated by event ID.

### Probe evidence (2026-12-22)

Residential (Camofox) probes and GitHub-hosted-runner probes (`site.api.espn.com`,
HTTP 200 in both, so the build-time fetch is reachable from data-center IPs):

| League | Result |
| --- | --- |
| `nfl` (28) | 200, ~800 kB, 62 events; week parameters work; calendar windows per week |
| `college-football` (23) | 200, ~880 kB, 51 events; `groups=50` (FCS) works as a query filter but the calendar cannot split subdivisions |
| `cfl` (33) | 200 but the calendar is stale at 2023 → no matchday resolvable → no strip |
| `ufl` (37) | 200 with an empty calendar and empty events off-season → no strip |

CORS was verified (`https://cors.dev/tools/cors-tester`: "A page on https://cors.dev
may read this response") — relevant only to the rejected client-side design; the
build-time fetch does not depend on it.

## Matchday resolution and the 24-hour grace period

`internal/games/resolve.go` groups events into matchdays and picks the one to show
at the build instant (`now`, pinnable with `--now` for deterministic tests):

- **Regular/preseason**: one matchday per ESPN `(season type, week)`. ESPN's calendar
  entry label wins when present ("Week 16"); the calendar's window (or the span of
  the matchday's own game dates) bounds it.
- **Postseason** (`season type 3`): one matchday **per day** (label "Saturday · Dec
  20"). NFL playoff rounds are one ESPN week each, but ESPN reports the whole CFB
  bowl season as week 1 ("Bowls"), which would be a 40-game list; per-day matchdays
  keep the strip a scoreboard for every league.
- **Grace**: a matchday stays on screen from its start until `last game end + 24 h`
  (`grace_hours`). The grace uses the estimated **last game end** (start +
  `game_window_hours`, default 4 h), not ESPN's window end: ESPN's calendar windows
  tile the season, so containment on the window end would show a finished week for
  days. In the gap after the grace, the strip rolls to the **next** matchday's
  schedule; with nothing after it, no strip. Before the first matchday of the
  fetched window, it shows that schedule only when it is within 14 days ("upcoming").
- Off-season with nothing resolvable in the fetched window: **no strip** (the page
  keeps its normal layout; nothing stale is shown).

## The FBS/FCS split

ESPN serves college football as one league; the calendar cannot be split. The split
is done with the conf/teams identity registry (`internal/games/project.go`): an event
belongs to a subdivision when at least one competitor matches a registered identity
whose current league is `ncaa-fbs` or `ncaa-fcs`. Cross-division games therefore
appear on both subdivision pages; events with no registered team match are dropped
from both — the strip never guesses a subdivision.

## Team links

A team name links to its team page only when the projection matched a conf/teams
identity by normalized full name or short name (punctuation-, case- and
separator-insensitive). Duplicate registered names link nowhere; unmatched names
(FCS lower divisions, all-star games, transliterated UFL names) stay plain text.

## Per-league degradation

Each league is fetched independently. A failed month keeps the months that answered;
the league fails only when no month answered. Fetch errors go to stderr as warnings
and never to the build result: **every ESPN failure degrades to no strip, never to a
failed site build**. Today that means CFL (stale calendar) and UFL (empty off-season
API answers) render no strip; both start rendering the moment ESPN's data does, with
no code change.

## Configuration (`conf/games.yaml`)

| Key | Meaning |
| --- | --- |
| `enabled` | Master switch; `false` = no league is fetched |
| `grace_hours` | Week-completion grace (default 24) |
| `game_window_hours` | Estimated game length for scheduled games (default 4) |
| `months_ahead` | Months fetched around the build instant (default 1) |
| `leagues[]` | `league` (site league id) → `espn_slug`, optional `division` (`fbs`/`fcs`) |

Leagues missing from the site's active set (`conf/leagues.yaml`) are skipped.

## Tests

- `internal/games/games_test.go`: matchday resolution (grace, roll, calendar
  windows, per-day postseason, off-season), team matching and the division filter,
  the fetcher against an httptest server (parse + non-200 is an error, never a
  retry), config validation, atomic writes.
- `scripts/site-test.sh` (HS-045): the leagues fixture case renders strips with
  links, plain names, week labels and the disclaimer; a league with no matchday
  renders no strip and no empty heading; the site builds clean without
  `games.json`.
- `tests/visual/games-strip.spec.mjs`: layout, states, links, the disclaimer, no
  network request for the strip, the no-JavaScript path.