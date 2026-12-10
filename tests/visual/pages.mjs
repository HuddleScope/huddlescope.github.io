// Pages and viewports exercised by the visual and accessibility suites
// (issue #150 / BRAND-07). Paths are pages of the fixture build in
// web/fixtures/visual (scripts/visual-build.sh).
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));

// Story pages are slugified from their headline by the v1 projection (issue
// #456 / SNAP-07), so the suite resolves the fixture's story paths from the
// committed homepage document instead of pinning slugs (issue #459).
const homepage = JSON.parse(
  readFileSync(join(here, '..', '..', 'web', 'fixtures', 'visual', 'data', 'homepage.json'), 'utf8'),
);
const storyPath = (id) => homepage.stories.find((s) => s.id === id)?.storyPath ?? `/stories/${id}/`;

export const VIEWPORTS = [320, 375, 768, 1024, 1440];

// The core flows: home, story (long headline and multi-source), sources,
// About, feed status, the teams index and a team page (issue #31: ranked
// stories and recent coverage). `screenshots` lists the widths captured as visual
// baselines (every width for the two busiest templates).
export const PAGES = [
  { name: 'home', path: '/', screenshots: VIEWPORTS },
  { name: 'story-long-headline', path: storyPath('visual-long-headline'), screenshots: VIEWPORTS },
  { name: 'story-multi-source', path: storyPath('visual-multi-source-trade'), screenshots: [375, 1440] },
  { name: 'sources', path: '/sources/', screenshots: [375, 1440] },
  { name: 'about', path: '/about/', screenshots: [375, 1440] },
  { name: 'feed-status', path: '/status/feeds/', screenshots: [375, 1440] },
  // Team pages (issue #31): layout and accessibility checks only, no pixel
  // baselines yet (add widths here and refresh with `make visual-test UPDATE=1`).
  { name: 'teams', path: '/teams/', screenshots: [] },
  // Issue #313: team pages live in their league section; the league
  // overview, its team index and a conference page get the same layout and
  // accessibility checks.
  // The team identity is the registry slug (conf/teams.yaml): the fixture
  // projection re-creates the team list from the registry, so the term page
  // lives at the registry slug, not at a hand-written short slug (#459).
  { name: 'team', path: '/nfl/teams/dallas-cowboys/', screenshots: [] },
  { name: 'league', path: '/nfl/', screenshots: [375, 1440] },
  { name: 'league-teams', path: '/nfl/teams/', screenshots: [] },
  // Issue #402: the conference page pairs a team directory with its news;
  // its baselines pin that the two blocks stay visibly separate.
  { name: 'league-conferences', path: '/nfl/conferences/', screenshots: [] },
  { name: 'league-conference', path: '/nfl/conferences/nfc/', screenshots: [375, 1440] },
];

export const VIEWPORT_HEIGHT = 900;

// Issue #409: the fixture's permitted publisher logo lives on a host that
// never resolves (logos.synthetic-news.test). Suites that render /sources/
// serve it locally, so screenshots and budgets never depend on the network
// or on a failed lookup racing the screenshot. The logo is a 144x40 drawing.
export const LOGO_HOST = 'https://logos.synthetic-news.test/';
export const LOGO_SVG =
  '<svg xmlns="http://www.w3.org/2000/svg" width="144" height="40" viewBox="0 0 144 40">' +
  '<rect width="144" height="40" rx="6" fill="#c8102e"/>' +
  '<rect x="10" y="12" width="124" height="16" rx="3" fill="#ffffff"/></svg>';
export const routeLogos = (page) =>
  page.route(`${LOGO_HOST}**`, (route) => route.fulfill({ status: 200, contentType: 'image/svg+xml', body: LOGO_SVG }));
