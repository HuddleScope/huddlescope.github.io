// Following and My teams (issue #566 / HS-RD-09) against the
// deterministic fixture build (scripts/visual-build.sh). The follow stars
// are progressive enhancement: rendered hidden on every team page and
// directory entry, revealed by assets/js/following.js, stored on the
// device through the shared preference helper (no account, no server
// writes). The /following/ page renders its empty state server-side; the
// merged feed reads the bounded public index /following/index.json on
// first use only; since issue #606 (HS-RD-17) it lists the merged
// stories as story cards with the shared List/Grid/Compact selector.
// This spec carries no screenshot baselines — layout and
// accessibility of every page are covered through the PAGES entries of
// visual.spec.mjs and a11y.spec.mjs.
import { test, expect } from '@playwright/test';

const STAR = 'button[data-follow-star]';
const CARDS = '[data-following-feed] article.story-card';
const panel = (page) => page.locator('[data-my-teams-panel]');
const stored = (page) => page.evaluate(() => localStorage.getItem('huddlescope:following:v1'));

const follow = async (page, slug) => {
  await page.goto(`/nfl/teams/${slug}/`);
  const star = page.locator(`${STAR}[data-team-slug="${slug}"]`);
  await expect(star).toBeVisible();
  await star.click();
  await expect(star).toHaveAttribute('aria-pressed', 'true');
};

const seedFollowing = async (page, ids) => {
  await page.goto('/');
  await page.evaluate((list) => localStorage.setItem('huddlescope:following:v1', JSON.stringify(list)), ids);
};

// A crafted index for the shared-story, league-filter and removed-team
// cases: the fixture itself has no story about two teams at once.
const MIXED_INDEX = {
  stories: [
    { i: 'shared', s: 'shared-story', t: 'Cowboys and Chiefs trade picks', at: '2026-12-15T10:00:00Z', lg: 'NFL', ts: ['dallas-cowboys', 'kansas-city-chiefs'] },
    { i: 'fbs', s: 'hurricanes-hire', t: 'Hurricanes hire a new coordinator', at: '2026-12-14T10:00:00Z', lg: 'FBS', ts: ['miami-hurricanes'] },
    { i: 'cw', s: 'cowboys-trade', t: 'Cowboys acquire edge rusher', at: '2026-12-13T10:00:00Z', lg: 'NFL', ts: ['dallas-cowboys'] },
    { i: 'undated', s: 'undated-lookback', t: 'A lookback', at: '', ts: ['dallas-cowboys'] },
  ],
  teams: [
    // The fixture cards resolve chips from these records: Dallas has an
    // abbreviation and a page URL (linked chip), KC has neither (plain
    // full-name chip) — issue #606 pins both branches.
    { s: 'dallas-cowboys', n: 'Dallas Cowboys', a: 'DAL', l: 'NFL', u: '/nfl/teams/dallas-cowboys/' },
    { s: 'kansas-city-chiefs', n: 'Kansas City Chiefs', l: 'NFL' },
    { s: 'miami-hurricanes', n: 'Miami Hurricanes', l: 'FBS' },
  ],
};

const serveIndex = async (page, index) => {
  await page.route('**/following/index.json', (route) =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify(index) }));
};

test.describe('without JavaScript', () => {
  test.use({ javaScriptEnabled: false });

  test('the stars stay hidden and the feed page reads its empty state', async ({ page }) => {
    await page.goto('/nfl/teams/dallas-cowboys/');
    await expect(page.locator(`${STAR}[hidden]`)).toHaveCount(1);

    await page.goto('/teams/');
    await expect(page.locator(`${STAR}[hidden]`)).toHaveCount(314, 'every directory entry carries a hidden star');

    await page.goto('/following/');
    await expect(page.locator('[data-following-empty]')).toBeVisible();
    await expect(page.locator('[data-following-empty]')).toContainText('You are not following any teams yet.');
    await expect(page.locator('[data-following-controls]')).toBeHidden();
  });
});

test.describe('following from the team page and the directory', () => {
  test('the star follows, unfollows and stores the stable team ID', async ({ page }) => {
    await page.goto('/nfl/teams/dallas-cowboys/');
    const star = page.locator(`${STAR}[data-team-slug="dallas-cowboys"]`);
    await expect(star).toBeVisible();
    await expect(star).toHaveAttribute('aria-pressed', 'false');
    await expect(star).toContainText('Follow');

    await star.click();
    await expect(star).toHaveAttribute('aria-pressed', 'true');
    await expect(star).toContainText('Following');
    expect(JSON.parse(await stored(page))).toContain('dallas-cowboys');

    await star.click();
    await expect(star).toHaveAttribute('aria-pressed', 'false');
    await expect(star).toContainText('Follow');
    expect(JSON.parse(await stored(page))).toEqual([]);
  });

  test('every followed team shares its state across team pages and the directory', async ({ page }) => {
    await follow(page, 'dallas-cowboys');

    await page.goto('/nfl/teams/kansas-city-chiefs/');
    await expect(page.locator(`${STAR}[data-team-slug="kansas-city-chiefs"]`)).toHaveAttribute('aria-pressed', 'false');

    await page.goto('/teams/');
    const cowboys = page.locator(`li[data-team] ${STAR}[data-team-slug="dallas-cowboys"]`);
    await expect(cowboys).toBeVisible();
    await expect(cowboys).toHaveAttribute('aria-pressed', 'true');
  });

  test('the star survives a reload', async ({ page }) => {
    await follow(page, 'kansas-city-chiefs');
    await page.reload();
    const star = page.locator(`${STAR}[data-team-slug="kansas-city-chiefs"]`);
    await expect(star).toHaveAttribute('aria-pressed', 'true');
    await expect(star).toContainText('Following');
  });
});

test.describe('the My teams sidebar panel', () => {
  test('the panel is reserved and hidden while nothing is followed', async ({ page }) => {
    await page.goto('/');
    await expect(panel(page)).toBeAttached();
    await expect(panel(page)).toBeHidden();
  });

  test('following reveals the panel with the count, Manage and View my feed', async ({ page }) => {
    await seedFollowing(page, ['dallas-cowboys', 'kansas-city-chiefs']);
    await page.goto('/');
    await expect(panel(page)).toBeVisible();
    await expect(panel(page)).toContainText('You follow 2 teams.');
    // Issue #605: base-path-aware, site-root-relative section links.
    await expect(panel(page).locator('a', { hasText: 'Manage' })).toHaveAttribute('href', '/teams/');
    await expect(panel(page).locator('a', { hasText: 'View my feed' })).toHaveAttribute('href', '/following/');

    await page.locator('[data-my-teams-panel] [data-following-clear]').click();
    await expect(panel(page)).toBeHidden();
  });
});

test.describe('the /following/ feed', () => {
  test('a fresh browser sees the server-rendered empty state', async ({ page }) => {
    await page.goto('/following/');
    await expect(page.locator('[data-following-empty]')).toBeVisible();
    await expect(page.locator('[data-following-empty] a')).toHaveAttribute('href', '/teams/');
    await expect(page.locator(CARDS)).toHaveCount(0);
  });

  test('the index is fetched on the feed page only when teams are followed', async ({ page }) => {
    let fetched = 0;
    page.on('request', (r) => {
      if (new URL(r.url()).pathname === '/following/index.json') fetched += 1;
    });

    await page.goto('/following/');
    await expect(page.locator('[data-following-empty]')).toBeVisible();
    expect(fetched, 'an empty browser must not fetch the index').toBe(0);

    await seedFollowing(page, ['dallas-cowboys']);
    await page.goto('/following/');
    await expect(page.locator(CARDS).first()).toBeVisible();
    expect(fetched, 'the feed fetches once, on first use').toBe(1);
  });

  test('merges the followed teams newest first, undated last', async ({ page }) => {
    await serveIndex(page, MIXED_INDEX);
    await seedFollowing(page, ['dallas-cowboys', 'kansas-city-chiefs', 'miami-hurricanes']);
    await page.goto('/following/');

    const items = page.locator(`${CARDS} .story-title a`);
    await expect(items).toHaveText([
      'Cowboys and Chiefs trade picks',
      'Hurricanes hire a new coordinator',
      'Cowboys acquire edge rusher',
      'A lookback',
    ]);
    // Issue #606 (HS-RD-17): the card carries the league label and the
    // relative-age line; the chips come from the index teams array.
    await expect(page.locator(CARDS).first().locator('.league-label')).toHaveText('NFL');
    await expect(page.locator(CARDS).nth(1).locator('.league-label')).toHaveText('FBS');
    const shared = page.locator(CARDS).first();
    await expect(shared.locator('.team-chips a.team-chip, .team-chips span.team-chip')).toHaveText(['DAL', 'Kansas City Chiefs']);
    await expect(shared.locator('.team-chips a.team-chip')).toHaveAttribute('href', '/nfl/teams/dallas-cowboys/');
    // Issue #605: feed links are site-root-relative — /stories/<slug>/,
    // never /following/stories/<slug>/ (the 404 this ticket fixed).
    await expect(items.first()).toHaveAttribute('href', '/stories/shared-story/');
    await expect(items.nth(3)).toHaveAttribute('href', '/stories/undated-lookback/');
  });

  test('the feed page offers the List/Grid/Compact selector', async ({ page }) => {
    await serveIndex(page, MIXED_INDEX);
    await seedFollowing(page, ['dallas-cowboys']);
    await page.goto('/following/');
    const selector = page.locator('[data-view-selector]');
    await expect(selector).toBeVisible();
    const compact = selector.locator('[data-view-mode-button="compact"]');
    await compact.click();
    await expect(page.locator('body')).toHaveAttribute('data-view-mode', 'compact');
    await expect(compact).toHaveAttribute('aria-pressed', 'true');
  });

  test('a story about two followed teams appears once', async ({ page }) => {
    await serveIndex(page, MIXED_INDEX);
    await seedFollowing(page, ['dallas-cowboys', 'kansas-city-chiefs']);
    await page.goto('/following/');
    await expect(page.locator(CARDS, { hasText: 'Cowboys and Chiefs trade picks' })).toHaveCount(1);
  });

  test('the league filter narrows the merged feed', async ({ page }) => {
    await serveIndex(page, MIXED_INDEX);
    await seedFollowing(page, ['dallas-cowboys', 'miami-hurricanes']);
    await page.goto('/following/');

    const filter = page.locator('[data-following-league]');
    await expect(page.locator('[data-following-league-filter]')).toBeVisible();
    await filter.selectOption('FBS');
    await expect(page.locator(`${CARDS} .story-title a`)).toHaveText(['Hurricanes hire a new coordinator']);
    await filter.selectOption('All');
    await expect(page.locator(CARDS)).toHaveCount(4, 'shared, FBS hire, trade and the undated lookback');
  });

  test('a removed team is reported, not silently dropped', async ({ page }) => {
    await serveIndex(page, MIXED_INDEX);
    await seedFollowing(page, ['dallas-cowboys', 'ghost-team']);
    await page.goto('/following/');
    await expect(page.locator('[data-following-status]')).toContainText('One followed team no longer publishes coverage here.');
    await expect(page.locator(CARDS)).toHaveCount(3, 'the ghost team shares nothing; the other three still merge');
  });

  test('a failed fetch shows the error state and retries', async ({ page }) => {
    let serve = false;
    await page.route('**/following/index.json', (route) => {
      if (serve) return route.fulfill({ contentType: 'application/json', body: JSON.stringify(MIXED_INDEX) });
      return route.abort();
    });
    await seedFollowing(page, ['dallas-cowboys']);
    await page.goto('/following/');
    await expect(page.locator('[data-following-status]')).toContainText('The feed could not be loaded.');

    serve = true;
    await page.locator('[data-following-status]').click();
    await expect(page.locator(CARDS).first()).toBeVisible();
  });

  test('hostile index text renders as text, never as markup', async ({ page }) => {
    await serveIndex(page, {
      stories: [{ i: 'x', s: 'x', t: '<script>window.__pwned = 1</script> Cowboys trade', at: '2026-12-15T10:00:00Z', lg: 'NFL', ts: ['dallas-cowboys'] }],
      teams: [{ s: 'dallas-cowboys', n: 'Dallas Cowboys', l: 'NFL' }],
    });
    await seedFollowing(page, ['dallas-cowboys']);
    await page.goto('/following/');
    await expect(page.locator(`${CARDS} .story-title a`)).toHaveText('<script>window.__pwned = 1</script> Cowboys trade');
    expect(await page.evaluate(() => window.__pwned)).toBeUndefined();
    await expect(page.locator(`${CARDS} script, ${CARDS} img`)).toHaveCount(0);
  });

  test('the feed reacts to the stored list on every load', async ({ page }) => {
    await serveIndex(page, MIXED_INDEX);
    await page.goto('/following/');
    await expect(page.locator('[data-following-empty]')).toBeVisible();
    // The stars live on team pages; seeding the stored list then loading
    // the feed is the realistic path — the page always renders from the
    // stored IDs, never from a stale in-memory state.
    await seedFollowing(page, ['dallas-cowboys']);
    await page.goto('/following/');
    await expect(page.locator(CARDS)).toHaveCount(3, 'shared, trade and the undated lookback');
  });
});

test.describe('blocked storage', () => {
  test('the stars still work, and the page says following is session-only', async ({ browser }) => {
    const context = await browser.newContext();
    await context.addInitScript(() => {
      Object.defineProperty(window, 'localStorage', {
        get() { throw new Error('storage blocked'); },
      });
    });
    const page = await context.newPage();

    await page.goto('/nfl/teams/dallas-cowboys/');
    const star = page.locator(`${STAR}[data-team-slug="dallas-cowboys"]`);
    await star.click();
    await expect(star).toHaveAttribute('aria-pressed', 'true');
    await expect(star).toContainText('Following');

    // The in-memory fallback serves the page, not the browser: a reload
    // starts empty again instead of crashing or half-applying.
    await page.reload();
    await expect(star).toHaveAttribute('aria-pressed', 'false');

    await page.goto('/following/');
    await expect(page.locator('[data-following-empty]')).toBeVisible();
    await context.close();
  });
});

test.describe('no account, no server writes', () => {
  test('following only ever issues GET requests for static files', async ({ page }) => {
    const methods = [];
    page.on('request', (r) => methods.push(r.method()));

    await follow(page, 'dallas-cowboys');
    await page.goto('/');
    await expect(panel(page)).toBeVisible();
    await page.goto('/following/');
    await expect(page.locator(CARDS).first()).toBeVisible();

    expect(methods.every((m) => m === 'GET'), `unexpected methods: ${methods.filter((m) => m !== 'GET').join(',')}`).toBe(true);
  });
});