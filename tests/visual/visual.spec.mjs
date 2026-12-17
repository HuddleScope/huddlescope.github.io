// Visual regression and responsive layout checks (issue #150 / BRAND-07).
// Each core page is rendered at the BRAND viewports from fixed fixture data:
// no horizontal page scroll, the logo is visible, story cards and headlines
// are readable (no clipped or overflowing text), and full-page screenshots
// match the committed baselines in __screenshots__/.
import { test, expect } from '@playwright/test';
import { PAGES, VIEWPORTS, VIEWPORT_HEIGHT, routeLogos } from './pages.mjs';

// The footer copyright year comes from Hugo's `now`; mask it so a new year
// does not fail every screenshot.
const masks = (page) => [page.locator('.footer-copyright')];

// Issue #409: the publisher logo on /sources/ is served locally.
test.beforeEach(async ({ page }) => { await routeLogos(page); });

for (const { name, path, screenshots } of PAGES) {
  for (const width of VIEWPORTS) {
    test(`${name} @ ${width}px: no overflow, logo and headlines readable`, async ({ page }) => {
      await page.setViewportSize({ width, height: VIEWPORT_HEIGHT });
      await page.goto(path);
      await page.evaluate(() => document.fonts.ready);

      // No horizontal page scroll at any width.
      const { scrollWidth, innerWidth } = await page.evaluate(() => ({
        scrollWidth: document.documentElement.scrollWidth,
        innerWidth: window.innerWidth,
      }));
      expect(scrollWidth, `page scrolls horizontally (${scrollWidth} > ${innerWidth})`).toBeLessThanOrEqual(innerWidth);

      // The header logo is loaded, visible and inside the viewport.
      const logo = page.locator('.site-brand img');
      await expect(logo).toBeVisible();
      const logoState = await logo.evaluate((img) => {
        const r = img.getBoundingClientRect();
        return { loaded: img.complete && img.naturalWidth > 0, left: r.left, right: r.right, height: r.height };
      });
      expect(logoState.loaded, 'logo image failed to load').toBe(true);
      expect(logoState.height).toBeGreaterThanOrEqual(24);
      expect(logoState.left).toBeGreaterThanOrEqual(0);
      expect(logoState.right).toBeLessThanOrEqual(width);

      // Headlines (h1, card titles) and cards fit their box and the viewport,
      // and headline text is at least 16px.
      const problems = await page.evaluate((vw) => {
        const out = [];
        const nodes = document.querySelectorAll('h1, .story-title, .story-card, .latest-item, .story-summary');
        for (const el of nodes) {
          const r = el.getBoundingClientRect();
          if (r.width === 0 && r.height === 0) continue;
          const label = `${el.tagName.toLowerCase()}.${el.className || ''}`.slice(0, 60);
          if (r.left < -0.5 || r.right > vw + 0.5) out.push(`${label} outside viewport (${Math.round(r.left)}..${Math.round(r.right)})`);
          if (el.scrollWidth > el.clientWidth + 1) out.push(`${label} text overflows its box (${el.scrollWidth} > ${el.clientWidth})`);
          if (el.matches('h1, .story-title')) {
            const size = parseFloat(getComputedStyle(el).fontSize);
            if (size < 16) out.push(`${label} font-size ${size}px < 16px`);
          }
        }
        return out;
      }, width);
      expect(problems).toEqual([]);

      if (screenshots.includes(width)) {
        await expect(page).toHaveScreenshot(`${name}-${width}.png`, { fullPage: true, mask: masks(page) });
      }
    });
  }
}

test('home renders the expected story cards from the fixture', async ({ page }) => {
  await page.goto('/');
  // Issue #562/#593: the ten fixture stories split into four rotator
  // slides (one per league) and a ranked feed of six.
  await expect(page.locator('.story-card')).toHaveCount(10);
  // Four rotator slides in canonical league order (issue #593): NFL,
  // NCAA, CFL, UFL, each the league's highest-ranked story.
  const slideLeagues = await page
    .locator('[data-featured-slide]')
    .evaluateAll((els) => els.map((el) => el.dataset.featuredLeague));
  expect(slideLeagues).toEqual(['nfl', 'ncaa', 'cfl', 'ufl']);
  await expect(page.locator('.featured-split .featured-title').first()).toContainText('Cowboys acquire');
  await expect(page.locator('.featured-split .featured-title').nth(1)).toContainText('Semifinal matchup');
  await expect(page.locator('.story-card:not(.featured-split)')).toHaveCount(6);
});

// Issue #323 (BRAND-11): optional article photography. The fixture mixes a
// rotator slide with a photo, a ranked card with a thumbnail and
// text-only stories.
test('home mixes real photos with text-only cards, without broken images', async ({ page }) => {
  await page.goto('/');
  await expect(page.locator('.story-card[data-has-media]')).toHaveCount(2);
  await expect(page.locator('.featured-split .story-media-split img')).toBeVisible();
  const textOnly = page.locator('.story-card', { hasText: 'Report: Chiefs and All-Pro quarterback' });
  await expect(textOnly.locator('figure, img')).toHaveCount(0);
  await expect(textOnly).not.toHaveAttribute('data-has-media');
  // Every photo loads; only the lead one eagerly.
  await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight));
  await expect.poll(() => page.evaluate(() =>
    [...document.querySelectorAll('[data-story-media] img')].every((img) => img.complete && img.naturalWidth > 0))).toBe(true);
  await expect(page.locator('img[loading="eager"]')).toHaveCount(1);
  // Latest updates stay text based.
  await expect(page.locator('.home-sidebar img')).toHaveCount(0);
});

test('a photo that fails to load is removed and its card reflows as text', async ({ page }) => {
  await page.route('**/media/*.jpg', (route) => route.abort());
  await page.goto('/');
  await expect(page.locator('[data-story-media]')).toHaveCount(0);
  await expect(page.locator('[data-has-media]')).toHaveCount(0);
  await expect(page.locator('.story-card')).toHaveCount(10);
  await expect(page.locator('.featured-split .featured-title a').first()).toBeVisible();
});

// Issue #402 (UX-01): interior pages are built from page blocks (page header,
// local navigation, directory, news, empty state). Every block is visibly
// separate from the one before it: no overlap and at least the phone
// section gap (24px) at 375 px, and at least 48px on desktop.
const BLOCK_PAGES = PAGES.filter(({ name }) => /^(league|team|teams|sources)/.test(name));
for (const { name, path } of BLOCK_PAGES) {
  for (const [width, min] of [[375, 24], [1440, 48]]) {
    test(`${name} @ ${width}px: page blocks are separated by the section gap`, async ({ page }) => {
      await page.setViewportSize({ width, height: VIEWPORT_HEIGHT });
      await page.goto(path);
      const gaps = await page.evaluate(() => [...document.querySelectorAll('.page-block')].map((el) => {
        let prev = el.previousElementSibling;
        while (prev && prev.getBoundingClientRect().height === 0) prev = prev.previousElementSibling;
        if (!prev) return null;
        return { block: el.className, gap: el.getBoundingClientRect().top - prev.getBoundingClientRect().bottom };
      }).filter(Boolean));
      expect(gaps.length, 'page has no page blocks').toBeGreaterThan(0);
      for (const { block, gap } of gaps) {
        expect(gap, `${block} is ${Math.round(gap)}px from the block above`).toBeGreaterThanOrEqual(min);
      }
    });
  }
}
