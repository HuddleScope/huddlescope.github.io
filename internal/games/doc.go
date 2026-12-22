// Package games resolves the current/upcoming matchday for each enabled
// league from ESPN's unofficial scoreboard API and projects it into the
// site's display data (web/data/games.json), which the league page layout
// renders as the scoreboard strip (issue #640 / HS-045).
//
// Data source: ESPN's unofficial site API
// (https://site.api.espn.com/apis/site/v2/sports/football/<slug>/scoreboard),
// documented by the community reference
// https://gist.github.com/akeaswaran/b48b02f1c94f873c6655e7129910fc3b.
// It is unofficial: it can change or disappear without notice, so every
// failure path here degrades silently — a league with no resolvable
// matchday simply gets no entry in games.json, and the site layout hides
// the strip when its league is absent. The strip is display data only: it
// never gates publication, never feeds the story pipeline, and the
// rendered pages keep saying the site is not a live dashboard.
//
// Fetch policy (mirrors the feed rules): one request per league per
// calendar month in the fetch window, a descriptive User-Agent, a bounded
// timeout, a single attempt with no retry, and no work-around for any
// error response. Reachability from GitHub-hosted runners (the production
// build environment) and from a residential browser (CORS, for the
// rejected client-side design) was probed on 2026-12-22; see
// docs/games-strip.md for the evidence.
//
// Matchday resolution (the "24 h week-completion grace period"): a matchday
// stays on screen until 24 hours have passed since the last scheduled game
// of that matchday ended (game start plus the league's configured game
// window; scheduled games count, postponed games keep their slot). After
// the grace period the strip rolls to the next matchday's schedule; with no
// next matchday scheduled (off-season) it shows the last completed
// matchday's results. Playoffs are ordinary matchdays: ESPN reports them as
// season type 3 and the same grace rules apply round by round.
package games
