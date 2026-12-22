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

// The core flows: home, story (long headline, multi-source and
// single-publisher), sources, About, feed status, the teams index and a
// team page (issue #31: ranked stories and recent coverage). `screenshots`
// lists the widths captured as visual baselines (every width for the two
// busiest templates).
export const PAGES = [
  { name: 'home', path: '/', screenshots: VIEWPORTS },
  { name: 'story-long-headline', path: storyPath('visual-long-headline'), screenshots: VIEWPORTS },
  { name: 'story-multi-source', path: storyPath('visual-multi-source-trade'), screenshots: [375, 1440] },
  // Issue #510: the single-publisher story page carries the "Source ·
  // <publisher>" link below the headline; it gets mobile and desktop
  // baselines and the full accessibility checks of the PAGES loop.
  { name: 'story-single-publisher', path: storyPath('visual-short-story'), screenshots: [375, 1440] },
  { name: 'sources', path: '/sources/', screenshots: [375, 1440] },
  { name: 'about', path: '/about/', screenshots: [375, 1440] },
  { name: 'feed-status', path: '/status/feeds/', screenshots: [375, 1440] },
  // Team index of the whole registry: layout and accessibility checks only;
  // its search, filters and completeness live in team-directory.spec.mjs
  // against the complete directory build.
  { name: 'teams', path: '/teams/', screenshots: [] },
  // Issue #33 (HS-033): the story archive with the search form. Layout
  // and accessibility checks only — its behaviour (pagination, search
  // results, no-JavaScript fallback) lives in search.spec.mjs. Issue
  // #637 (HS-043): the monthly date archive is retired — /archive/ is a
  // redirect stub (its contract is pinned in scripts/site-test.sh) and
  // the undated listing keeps the layout and accessibility coverage; the
  // fixture has no undated stories, so it renders the empty state.
  { name: 'undated', path: '/stories/undated/', screenshots: [] },
  { name: 'stories', path: '/stories/', screenshots: [] },
  // Issue #411 (UX-10): every redesigned directory gets desktop, tablet and
  // mobile baselines, on top of the overflow and section-gap checks the
  // PAGES loop already runs at every width.
  { name: 'league-teams', path: '/nfl/teams/', screenshots: [375, 768, 1440] },
  { name: 'team', path: '/nfl/teams/dallas-cowboys/', screenshots: [375, 768, 1440] },
  { name: 'league-conferences', path: '/nfl/conferences/', screenshots: [375, 768, 1440] },
  { name: 'league-fbs', path: '/ncaa/fbs/', screenshots: [375, 768, 1440] },
  { name: 'league-fcs', path: '/ncaa/fcs/', screenshots: [375, 768, 1440] },
  // Issue #313: team pages live in their league section; the league
  // overview gets the same layout and accessibility checks. The team
  // identity is the registry slug (conf/teams/): the fixture
  // projection re-creates the team list from the registry, so the term page
  // lives at the registry slug, not at a hand-written short slug (#459).
  { name: 'league', path: '/nfl/', screenshots: [375, 1440] },
  // Issue #402: the conference page pairs a team directory with its news;
  // its baselines pin that the two blocks stay visibly separate, and the
  // division grid (issue #403) is reviewed at all three directory widths.
  { name: 'league-conference', path: '/nfl/conferences/nfc/', screenshots: [375, 768, 1440] },
  // Issue #566 (HS-RD-09): the merged Following feed. Its behaviour (stars,
  // deduplication, league filter, blocked storage) lives in
  // following.spec.mjs; here the page gets the shared overflow and
  // accessibility checks. No screenshot baselines: the fixture follows no
  // teams, so a static empty state would pin nothing.
  { name: 'following', path: '/following/', screenshots: [] },
  // Saved stories and reading history (issue #567): the behaviour lives
  // in saved.spec.mjs; here the page gets the shared overflow and
  // accessibility checks. No screenshot baselines: the fixture saves no
  // stories, so a static empty state would pin nothing.
  { name: 'saved', path: '/saved/', screenshots: [] },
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
