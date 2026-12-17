// Story view modes (issue #561 / HS-RD-04). The ranked story feed offers
// List, Grid and Compact through one labeled three-icon selector with
// pressed states; the automatic default is List below 1600px and Grid at
// or above it, re-evaluated on resize only in automatic mode. Grid
// columns follow the feed's real width: one below 740px, two from 740px,
// three at most from 1080px (issue #571 lowered it from 1160px so the
// three-column state is reachable inside the capped shell). Explicit choices persist under the
// versioned key huddlescope:view-mode:v1 and survive blocked storage as
// session-only preferences; "Use automatic layout" in Explore clears
// them. One DOM list is reused across modes, so sort, focus, loaded
// items and the scroll position survive a switch. Without JavaScript the
// selector stays hidden and the automatic defaults still apply.
import { test, expect } from '@playwright/test';
import { routeLogos } from './pages.mjs';

test.beforeEach(async ({ page }) => { await routeLogos(page); });

const KEY = 'huddlescope:view-mode:v1';

const columnCount = (page) => page.evaluate(() =>
  getComputedStyle(document.querySelector('.home-primary .story-grid')).gridTemplateColumns.split(' ').length);

async function setMode(page, mode) {
  await page.click(`[data-view-mode-button="${mode}"]`);
}

test('automatic default: List below 1600px, Grid at or above', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  await expect(page.locator('[data-view-selector]')).toBeVisible();
  await expect(page.locator('body')).toHaveAttribute('data-view-mode', 'auto');
  expect(await columnCount(page)).toBe(1);
  await expect(page.locator('[data-view-mode-button="list"]')).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('[data-view-mode-button="grid"]')).toHaveAttribute('aria-pressed', 'false');

  await page.setViewportSize({ width: 1680, height: 900 });
  expect(await columnCount(page)).toBeGreaterThanOrEqual(2);
  await expect(page.locator('[data-view-mode-button="grid"]')).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('[data-view-mode-button="list"]')).toHaveAttribute('aria-pressed', 'false');
});

test('resize re-evaluates the automatic mode only while it is active', async ({ page }) => {
  await page.setViewportSize({ width: 1680, height: 900 });
  await page.goto('/');
  expect(await columnCount(page)).toBeGreaterThanOrEqual(2);

  // An explicit choice ignores the viewport width.
  await setMode(page, 'compact');
  await page.setViewportSize({ width: 1200, height: 900 });
  await expect(page.locator('body')).toHaveAttribute('data-view-mode', 'compact');
  await expect(page.locator('[data-view-mode-button="list"]')).toHaveAttribute('aria-pressed', 'false');

  // Back to automatic: the resize now re-evaluates.
  await page.click('[data-explore-toggle]');
  await page.click('[data-view-auto]');
  await expect(page.locator('body')).toHaveAttribute('data-view-mode', 'auto');
  expect(await columnCount(page)).toBe(1);
});

test('Grid columns follow the feed width at the 740px and 1080px boundaries', async ({ page }) => {
  await page.setViewportSize({ width: 850, height: 900 });
  await page.goto('/');
  await setMode(page, 'grid');
  // Below 1200px the sidebar drops below the feed, so the feed is the
  // shell minus its padding: 850px -> ~740px feed. Just under 740px the
  // grid runs one column, from 740px two.
  const feedNarrow = await page.evaluate(() => document.querySelector('.home-primary').getBoundingClientRect().width);
  expect(feedNarrow).toBeLessThan(740);
  expect(await columnCount(page)).toBe(1);

  await page.setViewportSize({ width: 851, height: 900 });
  const feedWide = await page.evaluate(() => document.querySelector('.home-primary').getBoundingClientRect().width);
  expect(feedWide).toBeGreaterThanOrEqual(740);
  expect(await columnCount(page)).toBe(2); // two columns from 740px

  // With the sidebar, 1440px and 1512px keep two cards per row at most.
  await page.setViewportSize({ width: 1440, height: 900 });
  expect(await columnCount(page)).toBeLessThanOrEqual(2);
  await page.setViewportSize({ width: 1512, height: 900 });
  expect(await columnCount(page)).toBeLessThanOrEqual(2);
});

test('List puts the thumbnail left of the text; Compact hides photos, excerpts and secondary metadata', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  await setMode(page, 'list');

  const list = await page.evaluate(() => {
    const card = document.querySelector('.story-grid .story-card[data-has-media]');
    if (!card) return null;
    const media = card.querySelector('.story-media').getBoundingClientRect();
    const header = card.querySelector('.story-header').getBoundingClientRect();
    return { mediaRight: media.right, headerLeft: header.left };
  });
  expect(list, 'the visual fixture feed has a card with an image').not.toBeNull();
  expect(list.headerLeft).toBeGreaterThan(list.mediaRight);

  await setMode(page, 'compact');
  const compact = await page.evaluate(() => {
    const shown = (sel) => {
      const el = document.querySelector(`.story-grid ${sel}`);
      return el ? getComputedStyle(el).display !== 'none' : null;
    };
    return {
      media: shown('.story-media'),
      summary: shown('.story-summary'),
      meta: shown('.story-meta'),
      headlines: document.querySelectorAll('.story-grid .story-title a').length,
      sources: document.querySelectorAll('.story-grid .story-source a').length,
      bookmarkSlot: document.querySelectorAll('.story-grid [data-story-bookmark]').length
    };
  });
  expect(compact.media).toBe(false);
  expect(compact.summary).toBe(false);
  expect(compact.meta).toBe(false);
  expect(compact.headlines).toBeGreaterThan(0);
  expect(compact.sources).toBeGreaterThan(0);
  expect(compact.bookmarkSlot).toBeGreaterThan(0);
});

test('mode switches reuse one DOM list: node identity and scroll position survive', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 2400 });
  await page.goto('/');
  await page.evaluate(() => {
    window.__firstCard = document.querySelector('.story-grid .story-card');
  });
  // Wait until the page is genuinely scrollable: layout settles (fonts,
  // lazy media) after first paint, and an early scrollTo would clamp to 0.
  await page.waitForFunction(
    () => {
      window.scrollTo(0, 300);
      return window.scrollY === 300;
    },
    null,
    { timeout: 5000 }
  );
  const before = await page.evaluate(() => window.scrollY);
  await setMode(page, 'compact');
  await setMode(page, 'grid');
  await setMode(page, 'list');
  const after = await page.evaluate(() => ({
    same: document.querySelector('.story-grid .story-card') === window.__firstCard,
    scrollY: window.scrollY
  }));
  expect(after.same).toBe(true);
  expect(Math.abs(after.scrollY - before)).toBeLessThanOrEqual(Math.max(50, before));
});

test('explicit choices persist under the versioned key and "Use automatic layout" clears them', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  await setMode(page, 'grid');
  expect(await page.evaluate((k) => localStorage.getItem(k), KEY)).toBe('grid');
  await page.reload();
  await expect(page.locator('body')).toHaveAttribute('data-view-mode', 'grid');
  await expect(page.locator('[data-view-mode-button="grid"]')).toHaveAttribute('aria-pressed', 'true');

  // An invalid stored value falls back to the automatic default.
  await page.evaluate((k) => localStorage.setItem(k, 'carousel'), KEY);
  await page.reload();
  await expect(page.locator('body')).toHaveAttribute('data-view-mode', 'auto');

  await setMode(page, 'compact');
  await page.click('[data-explore-toggle]');
  await expect(page.locator('[data-view-auto]')).toBeVisible();
  await page.click('[data-view-auto]');
  await expect(page.locator('body')).toHaveAttribute('data-view-mode', 'auto');
  expect(await page.evaluate((k) => localStorage.getItem(k), KEY)).toBeNull();
});

test('blocked storage degrades to a session-only preference', async ({ browser }) => {
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
  await context.addInitScript(() => {
    Object.defineProperty(window, 'localStorage', {
      get() { throw new Error('blocked'); }
    });
  });
  const page = await context.newPage();
  await page.goto('/');
  await expect(page.locator('[data-view-selector]')).toBeVisible();
  await setMode(page, 'grid');
  await expect(page.locator('body')).toHaveAttribute('data-view-mode', 'grid');
  expect(await page.evaluate(() => window.HSPrefs.persistent)).toBe(false);
  await context.close();
});

test('without JavaScript the selector stays hidden and the automatic default applies', async ({ browser }) => {
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, javaScriptEnabled: false });
  const page = await context.newPage();
  await page.goto('/');
  await expect(page.locator('[data-view-selector]')).toBeHidden();
  await expect(page.locator('[data-view-auto]')).toBeHidden();
  expect(await columnCount(page)).toBe(1); // automatic List
  await expect(page.locator('.story-grid .story-title a').first()).toBeVisible();
  await context.close();
});

test('the feed in List, Grid and Compact at 1440px', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  await expect(page.locator('[data-view-selector]')).toBeVisible(); // settle the reveal
  await page.evaluate(() => document.fonts.ready); // fonts must not shift the full-page capture
  await page.evaluate(() => window.scrollTo(0, 0));
  const masks = [page.locator('.footer-copyright')];

  await expect(page).toHaveScreenshot('home-1440-view-list.png', { fullPage: true, mask: masks });

  await setMode(page, 'grid');
  await expect(page).toHaveScreenshot('home-1440-view-grid.png', { fullPage: true, mask: masks });

  await setMode(page, 'compact');
  await expect(page).toHaveScreenshot('home-1440-view-compact.png', { fullPage: true, mask: masks });
});