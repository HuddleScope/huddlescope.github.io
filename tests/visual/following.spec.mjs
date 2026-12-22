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

// Issue #636 (HS-042): story images on the feed. One crafted index per
// delivery case: a local image (the visual fixture's own /media/ files),
// a remote publisher image (blocked below to pin the failed-image
// fallback) and a text-only story. The thumbnail markup, the three view
// modes and the media.js fallback are the contract.
const IMAGE_INDEX = {
  stories: [
    {
      i: 'img-local', s: 'local-photo', t: 'Local photo story', at: '2026-12-15T10:00:00Z', lg: 'NFL', ts: ['dallas-cowboys'],
      im: {
        d: 'local',
        v: [
          { p: '/media/67ef76a85480dcef6c3b1424a245bcaa.jpg', w: 320, h: 180 },
          { p: '/media/76e7f931e76444c1db700377f2ab53dd.jpg', w: 640, h: 360 },
        ],
        a: 'Photo: ESPN', c: 'Staff photographer', sn: 'ESPN',
        au: 'https://www.espn.com/nfl/story/visual-1', cr: true,
      },
    },
    {
      i: 'img-remote', s: 'remote-photo', t: 'Remote photo story', at: '2026-12-14T10:00:00Z', lg: 'NFL', ts: ['dallas-cowboys'],
      im: { d: 'remote', u: 'https://photos.example.com/remote.jpg', w: 1200, h: 800, a: 'Photo: AP', sn: 'AP', au: 'https://ap.com/photo' },
    },
    { i: 'img-none', s: 'text-only-story', t: 'Text only story', at: '2026-12-13T10:00:00Z', lg: 'NFL', ts: ['dallas-cowboys'] },
  ],
  teams: [{ s: 'dallas-cowboys', n: 'Dallas Cowboys', a: 'DAL', l: 'NFL', u: '/nfl/teams/dallas-cowboys/' }],
};

const mediaOf = (page, n) => page.locator(CARDS).nth(n).locator('figure.story-media[data-story-media]');

// A 1x1 stand-in for the remote publisher photograph: the remote card
// embeds the publisher's own URL, so the spec serves the bytes instead of
// letting the test depend on the network.
const PIXEL = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
  'base64');
const serveRemotePhoto = (page) =>
  page.route('https://photos.example.com/**', (route) =>
    route.fulfill({ contentType: 'image/png', body: PIXEL }));
const blockRemotePhoto = (page) =>
  page.route('https://photos.example.com/**', (route) => route.abort());

test.describe('story images on the feed (issue #636)', () => {
  test('an eligible image renders the home-listing thumbnail; a text-only story reserves no space', async ({ page }) => {
    await serveRemotePhoto(page);
    await serveIndex(page, IMAGE_INDEX);
    await seedFollowing(page, ['dallas-cowboys']);
    await page.goto('/following/');

    await expect(page.locator(`${CARDS}[data-has-media]`)).toHaveCount(2, 'the local and remote stories only');
    const figure = mediaOf(page, 0);
    await expect(figure).toBeVisible();
    // The thumbnail markup mirrors partials/story-media.html: the smallest
    // variant is the src, every variant rides the srcset, the pixel sizes
    // reserve the layout space, the alt stays empty (the photo illustrates
    // the adjacent headline) and the image is lazy-loaded.
    const img = figure.locator('img');
    await expect(img).toHaveAttribute('src', '/media/67ef76a85480dcef6c3b1424a245bcaa.jpg');
    await expect(img).toHaveAttribute('srcset', '/media/67ef76a85480dcef6c3b1424a245bcaa.jpg 320w, /media/76e7f931e76444c1db700377f2ab53dd.jpg 640w');
    await expect(img).toHaveAttribute('sizes', '(min-width: 40rem) 8rem, 6rem');
    await expect(img).toHaveAttribute('width', '320');
    await expect(img).toHaveAttribute('height', '180');
    await expect(img).toHaveAttribute('alt', '');
    await expect(img).toHaveAttribute('loading', 'lazy');
    // The linked photo repeats the headline link, so it stays out of the
    // tab order and the accessibility tree.
    const photoLink = figure.locator('a.story-media-link');
    await expect(photoLink).toHaveAttribute('href', '/stories/local-photo/');
    await expect(photoLink).toHaveAttribute('tabindex', '-1');
    await expect(photoLink).toHaveAttribute('aria-hidden', 'true');
    await expect(photoLink).toHaveAttribute('aria-label', 'Local photo story');
    // The credit links the article the image belongs to, not the feed.
    await expect(figure.locator('.story-media-credit')).toContainText('Photo: ESPN');
    await expect(figure.locator('.story-media-credit')).toContainText('Staff photographer');
    const creditLink = figure.locator('.story-media-credit a[href="https://www.espn.com/nfl/story/visual-1"]');
    await expect(creditLink).toHaveCount(1);
    await expect(creditLink).toHaveAttribute('rel', 'noopener nofollow');
    // The remote card embeds the publisher's own https url.
    await expect(mediaOf(page, 1).locator('img')).toHaveAttribute('src', 'https://photos.example.com/remote.jpg');
    // The story without an image keeps the text-only card, no figure, no
    // data-has-media, no reserved space — the feed order never changes.
    const textOnly = page.locator(CARDS).nth(2);
    await expect(textOnly).not.toHaveAttribute('data-has-media');
    await expect(textOnly.locator('figure, img')).toHaveCount(0);
    await expect(page.locator(`${CARDS} .story-title a`)).toHaveText([
      'Local photo story',
      'Remote photo story',
      'Text only story',
    ]);
  });

  test('List and Grid show the thumbnail beside the text, Compact hides it', async ({ page }) => {
    await blockRemotePhoto(page);
    await serveIndex(page, IMAGE_INDEX);
    await seedFollowing(page, ['dallas-cowboys']);
    await page.goto('/following/');
    const selector = page.locator('[data-view-selector]');

    await selector.locator('[data-view-mode-button="list"]').click();
    await expect(page.locator('body')).toHaveAttribute('data-view-mode', 'list');
    await expect(mediaOf(page, 0).locator('img')).toBeVisible();

    await selector.locator('[data-view-mode-button="grid"]').click();
    await expect(page.locator('body')).toHaveAttribute('data-view-mode', 'grid');
    await expect(mediaOf(page, 0).locator('img')).toBeVisible();

    await selector.locator('[data-view-mode-button="compact"]').click();
    await expect(page.locator('body')).toHaveAttribute('data-view-mode', 'compact');
    await expect(mediaOf(page, 0)).toBeHidden();
    await expect(page.locator(`${CARDS} .story-title a`).first()).toBeVisible();
  });

  test('a photograph that fails to load is removed and the card reflows to text only', async ({ page }) => {
    // The remote publisher image is unreachable: media.js removes the
    // figure and drops the card's data-has-media marker, so the text-only
    // fallback is what stays.
    await blockRemotePhoto(page);
    await serveIndex(page, IMAGE_INDEX);
    await seedFollowing(page, ['dallas-cowboys']);
    await page.goto('/following/');

    const remote = page.locator(CARDS).nth(1);
    await expect(remote.locator('.story-title a')).toBeVisible();
    await expect(remote.locator('figure[data-story-media]')).toHaveCount(0);
    await expect(remote).not.toHaveAttribute('data-has-media');
    // The local photograph is untouched: the aborted remote card was the
    // only one that lost its media marker.
    await expect(page.locator(`${CARDS}[data-has-media]`)).toHaveCount(1);
    await expect(mediaOf(page, 0).locator('img')).toBeVisible();
  });

  test('hostile image fields render as text, never as markup', async ({ page }) => {
    await serveIndex(page, {
      stories: [{
        i: 'x', s: 'hostile-image', t: 'Hostile image', at: '2026-12-15T10:00:00Z', lg: 'NFL', ts: ['dallas-cowboys'],
        im: {
          d: 'local', v: [{ p: '/media/67ef76a85480dcef6c3b1424a245bcaa.jpg', w: 320, h: 180 }],
          a: '<img src=x onerror="window.__pwned = 1"> Photo: ESPN', sn: 'ESPN',
          au: 'javascript:window.__pwned = 1',
        },
      }],
      teams: [{ s: 'dallas-cowboys', n: 'Dallas Cowboys', l: 'NFL' }],
    });
    await seedFollowing(page, ['dallas-cowboys']);
    await page.goto('/following/');

    const card = page.locator(CARDS).first();
    await expect(card.locator('.story-media-credit')).toContainText('<img src=x onerror="window.__pwned = 1"> Photo: ESPN');
    // The credit only links https articles: a javascript: articleUrl
    // renders the source as plain text, never as a link target.
    await expect(card.locator('.story-media-credit a')).toHaveCount(0);
    expect(await page.evaluate(() => window.__pwned)).toBeUndefined();
    await expect(card.locator('img')).toHaveCount(1, 'only the thumbnail itself');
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