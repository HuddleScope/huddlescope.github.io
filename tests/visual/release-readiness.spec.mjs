// Release readiness across devices (issue #571 / HS-RD-14): the automated
// sweep the redesign ships with. Deterministic fixture build
// (scripts/visual-build.sh), three engines:
//   - Chromium runs everything (scripts/visual-test.sh default project);
//   - Firefox runs this spec only (the layout matrix and the journeys);
//   - WebKit runs the @release-smoke subset only.
// Covered here: the eight release widths (390, 768, 1024, 1280, 1440,
// 1512, 1600, 1920) with automated screenshots and no horizontal overflow;
// 200% zoom; the view-mode thresholds at the review sizes (1512x982 List by
// default, Grid two columns plus sidebar on request, Compact without
// thumbnails, 1920 three columns, persistence and automatic reset); the
// breakpoint boundaries (700px bottom bar, 1200px sidebar); one journey per
// redesigned surface (theme, search, story dialog, saved, follow, view
// modes, bottom bar); blocked storage; the static deliverables (stable
// URLs, RSS discovery, sitemap, no client-side Turso/API calls). The
// per-feature behaviour lives in the dedicated specs this sweep points at.
// The 200%-zoom widths exercise the sub-272px rules added for issue
// #571 (icon-only view selector and a 64px List thumbnail floor below
// 17rem).
import { test, expect } from '@playwright/test';
import { PAGES, routeLogos } from './pages.mjs';
import { readFileSync, existsSync, readdirSync } from 'node:fs';
import { join, resolve } from 'node:path';

const SITE = resolve(process.env.VISUAL_SITE_DIR ?? '../../dist/visual-site');

test.beforeEach(async ({ page }) => { await routeLogos(page); });

// The eight release widths and the pages that carry the redesign.
const WIDTHS = [390, 768, 1024, 1280, 1440, 1512, 1600, 1920];
const pageByName = (name) => PAGES.find((p) => p.name === name);
const MATRIX_PAGES = [
  { name: 'home', path: pageByName('home').path },
  { name: 'story', path: pageByName('story-multi-source').path },
  { name: 'sources', path: pageByName('sources').path },
  { name: 'team', path: pageByName('team').path },
  { name: 'league-fbs', path: pageByName('league-fbs').path },
];

const noOverflow = (page) => page.evaluate(() => ({
  scrollWidth: document.documentElement.scrollWidth,
  innerWidth: window.innerWidth,
}));

// ---------------------------------------------------------------------------
// 1. The width matrix: no overflow, readable headlines, automated screenshot.
// ---------------------------------------------------------------------------
for (const { name, path } of MATRIX_PAGES) {
  for (const width of WIDTHS) {
    test(`${name} @ ${width}px: no overflow, headline readable, screenshot captured`, async ({ page }, testInfo) => {
      await page.setViewportSize({ width, height: 900 });
      await page.goto(path);
      await page.evaluate(() => document.fonts.ready);

      const { scrollWidth, innerWidth } = await noOverflow(page);
      expect(scrollWidth, `page scrolls horizontally (${scrollWidth} > ${innerWidth})`)
        .toBeLessThanOrEqual(innerWidth);
      await expect(page.locator('.site-brand img')).toBeVisible();
      const clipped = await page.evaluate(() => {
        const vw = window.innerWidth;
        const out = [];
        for (const el of document.querySelectorAll('h1, .story-title a, .section-title')) {
          const r = el.getBoundingClientRect();
          if (r.width === 0) continue;
          if (r.left < -0.5 || r.right > vw + 0.5) out.push(el.textContent.trim().slice(0, 40));
        }
        return out;
      });
      expect(clipped, `headlines outside the viewport: ${clipped.join(', ')}`).toEqual([]);

      // Automated screenshot evidence (attached to the run, not a baseline:
      // pixel baselines stay Chromium-only in visual.spec.mjs because the
      // engines rasterise text differently).
      const shot = await page.screenshot({ fullPage: true });
      await testInfo.attach(`${name}-${width}.png`, { body: shot, contentType: 'image/png' });
    });
  }
}

// ---------------------------------------------------------------------------
// 2. Zoom and breakpoint boundaries.
// ---------------------------------------------------------------------------
test('200% zoom keeps the layout inside the viewport', async ({ page }) => {
  // Browser zoom halves the CSS viewport; emulate it with the device pixel
  // ratio at half size, which is exactly what the layout engine sees.
  for (const width of [390, 768, 1280, 1512, 1920]) {
    await page.setViewportSize({ width: Math.round(width / 2), height: 450, deviceScaleFactor: 2 });
    await page.goto('/');
    const { scrollWidth, innerWidth } = await noOverflow(page);
    expect(scrollWidth, `200% zoom at ${width}px scrolls horizontally`).toBeLessThanOrEqual(innerWidth);
  }
});

test('Chromium pinch zoom beyond 100% stays inside the page', async ({ page }) => {
  test.skip(test.info().project.name !== 'chromium', 'CDP page zoom is Chromium-only');
  await page.setViewportSize({ width: 1512, height: 982 });
  await page.goto('/');
  const cdp = await page.context().newCDPSession(page);
  await cdp.send('Emulation.setPageScaleFactor', { pageScaleFactor: 2 });
  const zoomed = await page.evaluate(() => ({
    scrollWidth: document.documentElement.scrollWidth,
    innerWidth: window.innerWidth,
  }));
  expect(zoomed.scrollWidth).toBeLessThanOrEqual(zoomed.innerWidth);
  await cdp.send('Emulation.setPageScaleFactor', { pageScaleFactor: 1 });
});

test('the bottom bar hands over to the masthead at the 700px boundary', async ({ page }) => {
  // 43.75rem = 700px: the bar shows at 700 and below, the masthead
  // carries the navigation above it.
  await page.setViewportSize({ width: 700, height: 900 });
  await page.goto('/');
  await expect(page.locator('.bottom-bar')).toBeVisible();
  await page.setViewportSize({ width: 701, height: 900 });
  await expect(page.locator('.bottom-bar')).toBeHidden();
});

test('the sidebar drops below the feed at the 1200px boundary', async ({ page }) => {
  // The stacking query is max-width: 75rem, so 1200px still stacks and
  // the sidebar sits beside the feed from 1201px.
  await page.setViewportSize({ width: 1201, height: 900 });
  await page.goto('/');
  const wide = await page.evaluate(() => {
    const feed = document.querySelector('.home-primary').getBoundingClientRect();
    const side = document.querySelector('.home-sidebar').getBoundingClientRect();
    return { feedRight: feed.right, sideLeft: side.left };
  });
  expect(wide.sideLeft).toBeGreaterThanOrEqual(wide.feedRight - 0.5); // side by side
  await page.setViewportSize({ width: 1200, height: 900 });
  const narrow = await page.evaluate(() => {
    const feed = document.querySelector('.home-primary').getBoundingClientRect();
    const side = document.querySelector('.home-sidebar').getBoundingClientRect();
    return { feedBottom: feed.bottom, sideTop: side.top };
  });
  expect(narrow.sideTop).toBeGreaterThanOrEqual(narrow.feedBottom - 0.5); // stacked
});

// ---------------------------------------------------------------------------
// 3. View modes at the design-review sizes (issue #561 behaviour, pinned
//    here at the exact review viewports; per-feature detail in
//    tests/visual/views.spec.mjs).
// ---------------------------------------------------------------------------
const columnCount = (page) => page.evaluate(() =>
  getComputedStyle(document.querySelector('.home-primary .story-grid')).gridTemplateColumns.split(' ').length);

test('1512x982: List by default, Grid two columns plus the sidebar on request, Compact without thumbnails', async ({ page }) => {
  await page.setViewportSize({ width: 1512, height: 982 });
  await page.goto('/');
  // Automatic default at 1512px: List.
  await expect(page.locator('body')).toHaveAttribute('data-view-mode', 'auto');
  await expect(page.locator('[data-view-mode-button="list"]')).toHaveAttribute('aria-pressed', 'true');
  expect(await columnCount(page)).toBe(1);
  // On request: Grid keeps two columns and the sidebar beside the feed.
  await page.click('[data-view-mode-button="grid"]');
  expect(await columnCount(page)).toBe(2);
  const placement = await page.evaluate(() => {
    const feed = document.querySelector('.home-primary').getBoundingClientRect();
    const side = document.querySelector('.home-sidebar').getBoundingClientRect();
    return side.left >= feed.right - 0.5 && side.width > 0;
  });
  expect(placement, 'Grid at 1512px keeps the sidebar beside the feed').toBe(true);
  // Compact: one column, no thumbnails.
  await page.click('[data-view-mode-button="compact"]');
  expect(await columnCount(page)).toBe(1);
  const thumbnails = await page.evaluate(() =>
    [...document.querySelectorAll('.story-grid .story-card .story-media')]
      .every((el) => getComputedStyle(el).display === 'none'));
  expect(thumbnails, 'Compact shows no thumbnails').toBe(true);
});

test('1920x982: the automatic default is Grid with three columns', async ({ page }) => {
  await page.setViewportSize({ width: 1920, height: 982 });
  await page.goto('/');
  await expect(page.locator('body')).toHaveAttribute('data-view-mode', 'auto');
  await expect(page.locator('[data-view-mode-button="grid"]')).toHaveAttribute('aria-pressed', 'true');
  expect(await columnCount(page)).toBe(3);
});

test('a manual view choice survives reload; Use automatic layout resets it', async ({ page }) => {
  await page.setViewportSize({ width: 1512, height: 982 });
  await page.goto('/');
  await page.click('[data-view-mode-button="compact"]');
  await page.reload();
  await expect(page.locator('body')).toHaveAttribute('data-view-mode', 'compact');
  expect(await page.evaluate(() => localStorage.getItem('huddlescope:view-mode:v1'))).toBe('compact');
  // The Explore menu's reset clears the stored choice.
  await page.click('[data-explore-toggle]');
  await page.click('[data-view-auto]');
  await expect(page.locator('body')).toHaveAttribute('data-view-mode', 'auto');
  expect(await page.evaluate(() => localStorage.getItem('huddlescope:view-mode:v1'))).toBeNull();
});

// ---------------------------------------------------------------------------
// 4. One journey per redesigned surface (@release-smoke: WebKit subset).
// ---------------------------------------------------------------------------
test('smoke @release-smoke: core pages render with the masthead and no overflow', async ({ page }) => {
  for (const width of [390, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    for (const { path } of [pageByName('home'), pageByName('story-multi-source'), pageByName('sources')]) {
      await page.goto(path);
      await page.evaluate(() => document.fonts.ready);
      await expect(page.locator('.site-header')).toBeVisible();
      const { scrollWidth, innerWidth } = await noOverflow(page);
      expect(scrollWidth, `${path} @ ${width}px scrolls horizontally`).toBeLessThanOrEqual(innerWidth);
    }
  }
});

test('journey @release-smoke: theme, search, story dialog, saved and follow', async ({ page }) => {
  const story = pageByName('story-multi-source').path;

  // Theme: the switch applies dark and announces it.
  await page.goto('/');
  await page.locator('[data-theme-toggle]').click();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
  await expect(page.locator('[data-theme-status]')).toHaveText('Dark theme');
  await page.locator('[data-theme-toggle]').click(); // back to the system
  await expect(page.locator('html')).not.toHaveAttribute('data-theme');

  // Search: the masthead control opens the dialog.
  await page.locator('.nav-action[data-search-open]').click();
  await expect(page.locator('[data-search-dialog]')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.locator('[data-search-dialog]')).toBeHidden();

  // Story dialog: the listing opens the canonical page in a modal, Back
  // closes it.
  await page.goto('/stories/');
  await page.locator(`.story-title a[href="${story}"]`).first().click();
  await expect(page.locator('[data-story-dialog]')).toBeVisible();
  await expect(page.locator('[data-story-dialog] .story-detail')).toBeVisible();
  await page.goBack();
  await expect(page.locator('[data-story-dialog]')).toBeHidden();

  // Saved: a bookmark toggle persists under the versioned key.
  await page.goto('/');
  const bookmark = page.locator('button[data-bookmark]:not([hidden])').first();
  await bookmark.click();
  await expect(page.locator('.nav-action-saved [data-saved-count]')).toHaveText('1');
  await page.reload();
  await expect(page.locator('button[data-bookmark][aria-pressed="true"]')).toHaveCount(1);

  // Follow: the star on a team page persists too.
  await page.goto(pageByName('team').path);
  const star = page.locator('button[data-follow-star]').first();
  await expect(star).toBeVisible();
  await star.click();
  await page.reload();
  await expect(page.locator('button[data-follow-star][aria-pressed="true"]')).toHaveCount(1);
});

test('journey @390px: the bottom bar and its More sheet', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/');
  await expect(page.locator('.bottom-bar')).toBeVisible();
  await page.locator('[data-bottom-bar-more]').click();
  await expect(page.locator('#bottom-bar-sheet')).toBeVisible();
  await expect(page.locator('#bottom-bar-sheet a[href="/sources/"]')).toBeVisible();
});

test('blocked storage degrades every device preference to session-only', async ({ page }) => {
  const errors = [];
  page.on('pageerror', (err) => errors.push(String(err)));
  await page.addInitScript(() => {
    Object.defineProperty(window, 'localStorage', {
      get() { throw new DOMException('blocked', 'SecurityError'); },
    });
  });
  await page.goto('/');
  // Theme switch, view mode and the bookmark toggle all still work.
  await page.locator('[data-theme-toggle]').click();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
  await page.click('[data-view-mode-button="grid"]');
  await expect(page.locator('body')).toHaveAttribute('data-view-mode', 'grid');
  await page.locator('button[data-bookmark]:not([hidden])').first().click();
  await expect(page.locator('.nav-action-saved [data-saved-count]')).toHaveText('1');
  expect(errors, 'no uncaught errors with storage blocked').toEqual([]);
});

test('with JavaScript disabled the site is fully usable', async ({ browser }) => {
  const context = await browser.newContext({ javaScriptEnabled: false });
  const page = await context.newPage();
  await page.goto('/');
  await expect(page.locator('.site-header')).toBeVisible();
  await expect(page.locator('[data-theme-toggle]')).toBeHidden();
  await expect(page.locator('[data-view-selector]')).toBeHidden();
  const { scrollWidth, innerWidth } = await noOverflow(page);
  expect(scrollWidth).toBeLessThanOrEqual(innerWidth);
  // Server-rendered navigation: the story archive is a real link.
  await expect(page.locator('a[href="/stories/"]').first()).toBeVisible();
  await context.close();
});

// ---------------------------------------------------------------------------
// 5. Static deliverables: stable URLs, RSS discovery, sitemap, no client
//    Turso/API calls (issue #571 criterion 4). The URL/feed/sitemap
//    regression details live in scripts/site-test.sh; this pins the shipped
//    fixture build itself.
// ---------------------------------------------------------------------------
test('the build carries stable URLs, RSS discovery, a sitemap and no client API calls', () => {
  for (const file of ['index.html', 'sitemap.xml', 'robots.txt', 'index.xml', 'rss/index.html']) {
    expect(existsSync(join(SITE, file)), `${file} missing from the build`).toBe(true);
  }
  const home = readFileSync(join(SITE, 'index.html'), 'utf8');
  expect(home).toContain('rel="canonical" href="https://huddlescope.github.io/"');
  expect(home).toContain('<link rel="alternate"');
  expect(home).toMatch(/type="application\/(rss|atom)\+xml"/);

  // No page or asset talks to Turso or any API host: the site is fully
  // static, so page visits cannot add server reads.
  const offenders = [];
  const walk = (dir) => readdirSync(dir, { withFileTypes: true }).flatMap((e) => {
    const p = join(dir, e.name);
    return e.isDirectory() ? walk(p) : [p];
  });
  for (const file of walk(join(SITE, 'js')).concat(walk(join(SITE, 'css')))) {
    const body = readFileSync(file, 'utf8');
    if (/turso|chql|\/api\/|graphql/i.test(body)) offenders.push(file);
  }
  expect(offenders, `client assets referencing an API: ${offenders.join(', ')}`).toEqual([]);
});