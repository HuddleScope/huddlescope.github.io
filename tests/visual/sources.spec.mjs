// Publisher directory (issue #409 / UX-08) on the visual fixture build
// (web/fixtures/visual/data/sources.json: five publishers, nine feeds, one
// permitted logo, a four-feed publisher with mixed, paused, failed and
// never-checked feeds, and a withheld feed URL). Covers the no-JavaScript
// directory, search and filters together (mixed feeds, the NCAA parent
// scope, paused feeds), reset and the empty state, folded feed lists and
// their anchors, logos (shown, absent, broken), keyboard use, narrow
// screens and link integrity. Accessibility (axe) and screenshots of the
// page are in a11y.spec.mjs and visual.spec.mjs; its weight budget is in
// budgets.json (media.spec.mjs).
import { test, expect } from '@playwright/test';
import { LOGO_HOST, routeLogos } from './pages.mjs';

const PATH = '/sources/';
const cards = (page) => page.locator('[data-source-publisher]');
const visibleCards = (page) => page.locator('[data-source-publisher]:not([hidden])');
const visibleFeedIds = (page) =>
  page.locator('[data-source-publisher]:not([hidden]) [data-source-feed]:not([hidden])').evaluateAll((els) => els.map((el) => el.id.replace(/^source-/, '')));
const count = (page) => page.locator('[data-source-filter-count]');

test.beforeEach(async ({ page }) => { await routeLogos(page); });

test.describe('without JavaScript', () => {
  test.use({ javaScriptEnabled: false });

  test('every publisher and feed is listed, the controls stay hidden', async ({ page }) => {
    await page.goto(PATH);
    await expect(page.locator('form[data-source-filter]')).toBeHidden();
    await expect(page.locator('[data-source-filter-empty]')).toBeHidden();
    await expect(cards(page)).toHaveCount(5);
    await expect(page.locator('[data-source-feed]')).toHaveCount(9);
    // The folded list opens natively, with the keyboard.
    const more = page.locator('details[data-source-more] summary');
    await more.focus();
    await page.keyboard.press('Enter');
    await expect(page.locator('#source-test-paused-cfl')).toBeVisible();
  });
});

test.describe('filters', () => {
  test.beforeEach(async ({ page }) => {
    await page.goto(PATH);
    await expect(page.locator('form[data-source-filter]')).toBeVisible();
  });

  test('the count keeps publishers and feeds apart', async ({ page }) => {
    await expect(count(page)).toHaveText('5 publishers · 9 feeds');
    await page.getByLabel('Search sources', { exact: true }).fill('yahoo');
    await expect(count(page)).toHaveText('Showing 1 of 5 publishers · 2 of 9 feeds');
    expect(await visibleFeedIds(page)).toEqual(['yahoo-college-football', 'yahoo-nfl']);
  });

  test('search ignores case and punctuation, and matches feed names', async ({ page }) => {
    const search = page.getByLabel('Search sources', { exact: true });
    await search.fill('NFL.COM');
    expect(await visibleFeedIds(page)).toEqual(['nfl-com']);
    await search.fill('error feed');
    expect(await visibleFeedIds(page)).toEqual(['test-error']);
    // The card stays one card, with only the matching feed visible, and its
    // folded list is opened.
    await expect(visibleCards(page)).toHaveCount(1);
    await expect(page.locator('#publisher-test-publisher details')).toHaveAttribute('open', '');
  });

  test('the NCAA option covers FBS and FCS; mixed feeds match each league once', async ({ page }) => {
    const league = page.getByLabel('League', { exact: true });
    await league.selectOption({ label: 'NCAA' });
    expect(await visibleFeedIds(page)).toEqual(['test-fcs-feed', 'yahoo-college-football']);
    await league.selectOption({ label: 'NCAA FBS' });
    expect(await visibleFeedIds(page)).toEqual(['yahoo-college-football']);
    await league.selectOption({ label: 'NCAA FCS' });
    expect(await visibleFeedIds(page)).toEqual(['test-fcs-feed', 'yahoo-college-football']);
    // test-error covers CFL and NFL: found under both, listed once.
    await league.selectOption({ label: 'CFL' });
    expect(await visibleFeedIds(page)).toEqual(['test-not-checked', 'test-error', 'test-paused-cfl']);
    await league.selectOption({ label: 'NFL' });
    const nfl = await visibleFeedIds(page);
    expect(nfl.filter((id) => id === 'test-error')).toHaveLength(1);
    expect(nfl).not.toContain('test-fcs-feed');
  });

  test('status filters: paused, failed, never checked; combined with league and search', async ({ page }) => {
    const status = page.getByLabel('Feed status', { exact: true });
    await status.selectOption('paused');
    expect(await visibleFeedIds(page)).toEqual(['test-disabled', 'test-paused-cfl']);
    await page.getByLabel('League', { exact: true }).selectOption({ label: 'CFL' });
    expect(await visibleFeedIds(page)).toEqual(['test-paused-cfl']);
    await page.getByLabel('League', { exact: true }).selectOption('');
    // Issue #459 / SNAP-10: health is committed snapshot state, so a feed
    // without a committed row is never checked.
    await status.selectOption('not_checked');
    expect(await visibleFeedIds(page)).toEqual(['test-not-checked', 'yahoo-college-football']);
    await page.getByLabel('League', { exact: true }).selectOption('');
    await status.selectOption('failed');
    expect(await visibleFeedIds(page)).toEqual(['test-error']);
    await page.getByLabel('Search sources', { exact: true }).fill('yahoo');
    await expect(visibleCards(page)).toHaveCount(0);
  });

  test('empty state and reset', async ({ page }) => {
    await page.getByLabel('Search sources', { exact: true }).fill('no such publisher');
    await expect(page.locator('[data-source-filter-empty]')).toBeVisible();
    await expect(count(page)).toHaveText('Showing 0 of 5 publishers · 0 of 9 feeds');
    await page.getByRole('button', { name: 'Clear' }).click();
    await expect(page.locator('[data-source-filter-empty]')).toBeHidden();
    await expect(visibleCards(page)).toHaveCount(5);
    await expect(count(page)).toHaveText('5 publishers · 9 feeds');
    // The folded list is folded again.
    await expect(page.locator('#publisher-test-publisher details')).not.toHaveAttribute('open', '');
  });

  test('keyboard: the controls are reachable and usable in order', async ({ page }) => {
    await page.getByLabel('Search sources', { exact: true }).focus();
    await page.keyboard.type('espn');
    await expect(visibleCards(page)).toHaveCount(1);
    await page.keyboard.press('Tab');
    await expect(page.getByLabel('League', { exact: true })).toBeFocused();
    await page.keyboard.press('Tab');
    await expect(page.getByLabel('Feed status', { exact: true })).toBeFocused();
    await page.keyboard.press('Tab');
    await expect(page.getByRole('button', { name: 'Clear' })).toBeFocused();
    await page.keyboard.press('Enter');
    await expect(visibleCards(page)).toHaveCount(5);
  });
});

test('a #source-<feed> link opens the folded list at that feed', async ({ page }) => {
  await page.goto(`${PATH}#source-test-paused-cfl`);
  await expect(page.locator('#source-test-paused-cfl')).toBeVisible();
  await expect(page.locator('#source-test-paused-cfl')).toBeInViewport();
});

test('links: one RSS link per public feed, status rows only where they exist, accessible names', async ({ page }) => {
  await page.goto(PATH);
  // Folded feeds have their accessible names once the list is open.
  await page.locator('details[data-source-more] summary').click();
  const rss = page.locator('a.source-feed-link[rel="noopener nofollow"]');
  await expect(rss).toHaveCount(8);
  for (const link of await rss.all()) {
    await expect(link).toHaveAttribute('href', /^https:\/\//);
    await expect(link).toHaveAttribute('rel', 'noopener nofollow');
    await expect(link).toHaveAccessibleName(/^RSS feed of /);
  }
  await expect(page.locator('#source-test-not-checked')).toContainText('Feed address not published');
  // A feed with a hand-written page links it.
  await expect(page.getByRole('link', { name: /^About this source.*ESPN NFL$/ })).toHaveAttribute('href', '/sources/espn-nfl/');
  // The committed snapshot carries health rows for six feeds; the feeds
  // without a row render as never checked and are not linked to a missing
  // anchor.
  const status = page.locator('a.status-pill[href^="/status/feeds/#feed-"]');
  await expect(status).toHaveCount(6);
  // A linked pill carries its feed name in visually-hidden text, so match
  // the label prefix.
  await expect(page.locator('#source-test-fcs-feed a.status-pill')).toHaveCount(1);
  await expect(page.locator('#source-test-fcs-feed .status-pill')).toHaveText(/^Healthy/);
  await expect(page.locator('#source-yahoo-college-football a.status-pill')).toHaveCount(0);
  await expect(page.locator('#source-yahoo-college-football .status-pill')).toHaveText('Never checked');
  await expect(page.getByRole('link', { name: 'Healthy — feed health for ESPN NFL' })).toBeVisible();
});

test.describe('logos', () => {
  test('a permitted logo sits beside its name, bounded and undistorted; others have none', async ({ page }) => {
    await page.goto(PATH);
    const img = page.locator('#publisher-espn [data-publisher-logo] img');
    await expect(img).toHaveAttribute('alt', '');
    await expect.poll(() => img.evaluate((el) => el.complete && el.naturalWidth > 0)).toBe(true);
    const box = await img.boundingBox();
    const name = await page.locator('#publisher-espn .source-name').boundingBox();
    expect(box.height).toBeGreaterThanOrEqual(36);
    expect(box.height).toBeLessThanOrEqual(48);
    expect(Math.abs(box.width / box.height - 144 / 40)).toBeLessThan(0.05);
    expect(box.x + box.width).toBeLessThanOrEqual(name.x);
    await expect(page.locator('[data-publisher-logo]')).toHaveCount(1);
    await expect(page.locator('#publisher-nfl-com img')).toHaveCount(0);
  });

  test('a broken logo is removed and the name reflows', async ({ page }) => {
    await page.unrouteAll();
    await page.route(`${LOGO_HOST}**`, (route) => route.fulfill({ status: 404, body: '' }));
    await page.goto(PATH);
    await expect(page.locator('[data-publisher-logo]')).toHaveCount(0);
    await expect(page.locator('#publisher-espn .source-name')).toHaveText('ESPN');
    const header = await page.locator('#publisher-espn .source-header').boundingBox();
    const name = await page.locator('#publisher-espn .source-name').boundingBox();
    expect(name.x - header.x).toBeLessThan(1);
  });
});

test('narrow screens: no horizontal overflow, filters stack', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 800 });
  await page.goto(PATH);
  await page.locator('details[data-source-more]').evaluate((d) => { d.open = true; });
  const { scrollWidth, innerWidth } = await page.evaluate(() => ({ scrollWidth: document.documentElement.scrollWidth, innerWidth }));
  expect(scrollWidth).toBeLessThanOrEqual(innerWidth);
  const overflowing = await page.locator('.source-card, .source-feed, .team-filter').evaluateAll((els) =>
    els.filter((el) => el.scrollWidth > el.clientWidth + 1).map((el) => el.id || el.className));
  expect(overflowing).toEqual([]);
});
