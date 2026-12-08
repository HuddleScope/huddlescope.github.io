// Pages and viewports exercised by the visual and accessibility suites
// (issue #150 / BRAND-07). Paths are pages of the fixture build in
// web/fixtures/visual (scripts/visual-build.sh).

export const VIEWPORTS = [320, 375, 768, 1024, 1440];

// The core flows: home, story (long headline and multi-source), sources,
// About, feed status, the teams index and a team page (issue #31: ranked
// stories and recent coverage). `screenshots` lists the widths captured as visual
// baselines (every width for the two busiest templates).
export const PAGES = [
  { name: 'home', path: '/', screenshots: VIEWPORTS },
  { name: 'story-long-headline', path: '/stories/visual-long-headline/', screenshots: VIEWPORTS },
  { name: 'story-multi-source', path: '/stories/visual-multi-source-trade/', screenshots: [375, 1440] },
  { name: 'sources', path: '/sources/', screenshots: [375, 1440] },
  { name: 'about', path: '/about/', screenshots: [375, 1440] },
  { name: 'feed-status', path: '/status/feeds/', screenshots: [375, 1440] },
  // Team pages (issue #31): layout and accessibility checks only, no pixel
  // baselines yet (add widths here and refresh with `make visual-test UPDATE=1`).
  { name: 'teams', path: '/teams/', screenshots: [] },
  // Issue #313: team pages live in their league section; the league
  // overview, its team index and a conference page get the same layout and
  // accessibility checks.
  { name: 'team', path: '/nfl/teams/cowboys/', screenshots: [] },
  { name: 'league', path: '/nfl/', screenshots: [375, 1440] },
  { name: 'league-teams', path: '/nfl/teams/', screenshots: [] },
  // Issue #402: the conference page pairs a team directory with its news;
  // its baselines pin that the two blocks stay visibly separate.
  { name: 'league-conferences', path: '/nfl/conferences/', screenshots: [] },
  { name: 'league-conference', path: '/nfl/conferences/nfc/', screenshots: [375, 1440] },
];

export const VIEWPORT_HEIGHT = 900;
