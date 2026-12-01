// Visual regression and responsive layout checks (issue #150 / BRAND-07).
// Each core page is rendered at the BRAND viewports from fixed fixture data:
// no horizontal page scroll, the logo is visible, story cards and headlines
// are readable (no clipped or overflowing text), and full-page screenshots
// match the committed baselines in __screenshots__/.
import { test, expect } from '@playwright/test';
import { PAGES, VIEWPORTS, VIEWPORT_HEIGHT } from './pages.mjs';

// The footer copyright year comes from Hugo's `now`; mask it so a new year
// does not fail every screenshot.
const masks = (page) => [page.locator('.footer-copyright')];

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
  await expect(page.locator('.story-card')).toHaveCount(3);
  await expect(page.locator('.story-card-featured .story-title')).toContainText('Cowboys acquire');
  await expect(page.locator('.story-card .story-title', { hasText: 'Report: Chiefs and All-Pro quarterback' })).toBeVisible();
});
