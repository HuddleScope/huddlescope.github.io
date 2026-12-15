// WCAG 2.2 AA smoke checks (issue #150 / BRAND-07) for the core flows:
// home, story, sources, About, feed status, the teams index and a team
// page (issue #31). axe-core runs the automated
// WCAG A/AA rules (including colour contrast, in light and dark mode); the
// rest covers what axe cannot judge alone: one <h1>, a single valid <head>,
// the skip link, visible keyboard focus, labelled source links, reduced
// motion, 200% zoom and semantic <time> elements.
import { test, expect } from '@playwright/test';
import AxeBuilder from '@axe-core/playwright';
import { PAGES } from './pages.mjs';

const WCAG_TAGS = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22a', 'wcag22aa'];

const formatViolations = (violations) =>
  violations.map((v) => `${v.id} (${v.impact}): ${v.help}\n    ${v.nodes.slice(0, 5).map((n) => n.target.join(' ')).join('\n    ')}`);

for (const { name, path } of PAGES) {
  test.describe(name, () => {
    for (const scheme of ['light', 'dark']) {
      for (const width of [375, 1440]) {
        test(`axe WCAG 2.2 AA, ${scheme} mode @ ${width}px`, async ({ page }) => {
          await page.emulateMedia({ colorScheme: scheme });
          await page.setViewportSize({ width, height: 900 });
          await page.goto(path);
          const { violations } = await new AxeBuilder({ page }).withTags(WCAG_TAGS).analyze();
          expect(formatViolations(violations)).toEqual([]);
        });
      }
    }

    test('one h1 and a single, well-formed head', async ({ page, request }) => {
      await page.goto(path);
      await expect(page.locator('h1')).toHaveCount(1);
      await expect(page.locator('h1')).toBeVisible();

      // The raw HTML, not the DOM: a browser silently drops a nested <head>.
      const html = await (await request.get(path)).text();
      const heads = html.match(/<head[\s>]/gi) ?? [];
      expect(heads.length, 'exactly one <head> element').toBe(1);
      const bodyAt = html.search(/<body[\s>]/i);
      expect(bodyAt).toBeGreaterThan(html.search(/<\/head>/i));
      expect(html.slice(bodyAt), 'no <head>, <meta> or <title> inside <body>').not.toMatch(/<head[\s>]|<title[\s>]/i);
      expect(await page.locator('html').getAttribute('lang')).toMatch(/^en/);
    });

    test('skip link is the first focus stop and moves focus to main', async ({ page }) => {
      await page.goto(path);
      await page.keyboard.press('Tab');
      const skip = page.locator('.skip-link');
      await expect(skip).toBeFocused();
      await expect(skip).toBeInViewport();
      const target = (await skip.getAttribute('href')).slice(1);
      await expect(page.locator(`#${target}`)).toHaveCount(1);
      await page.keyboard.press('Enter');
      await expect(page.locator(`#${target}`)).toBeFocused();
    });

    test('keyboard focus is always visible', async ({ page }) => {
      // Issue #510: focus stays visible on story pages at mobile and
      // desktop widths, where the source link under the headline is the
      // first content stop.
      const invisible = [];
      for (const width of [375, 1440]) {
        await page.setViewportSize({ width, height: 900 });
        await page.goto(path);
        for (let i = 0; i < 25; i++) {
          await page.keyboard.press('Tab');
          const info = await page.evaluate(() => {
            const el = document.activeElement;
            if (!el || el === document.body) return null;
            const cs = getComputedStyle(el);
            const outline = cs.outlineStyle !== 'none' && parseFloat(cs.outlineWidth) > 0;
            const shadow = cs.boxShadow && cs.boxShadow !== 'none';
            const r = el.getBoundingClientRect();
            return {
              label: `${el.tagName.toLowerCase()} ${el.getAttribute('href') ?? el.id ?? ''}`.trim(),
              visible: outline || shadow,
              sized: r.width > 0 && r.height > 0,
            };
          });
          if (!info) break;
          if (!info.visible || !info.sized) invisible.push(`${width}px: ${info.label}`);
        }
      }
      expect(invisible, 'focused elements without a visible focus indicator').toEqual([]);
    });

    test('links and source labels have accessible names', async ({ page }) => {
      await page.goto(path);
      const unnamed = await page.evaluate(() =>
        [...document.querySelectorAll('a[href]')]
          .filter((a) => {
            const name = (a.getAttribute('aria-label') || a.textContent || '').trim()
              || [...a.querySelectorAll('img[alt]')].map((img) => img.alt.trim()).join('');
            return !name;
          })
          .map((a) => a.getAttribute('href')));
      expect(unnamed).toEqual([]);
    });

    test('dates use semantic <time> with a valid datetime', async ({ page }) => {
      await page.goto(path);
      const bad = await page.evaluate(() =>
        [...document.querySelectorAll('time')]
          .filter((t) => !t.dateTime || Number.isNaN(Date.parse(t.dateTime)))
          .map((t) => t.outerHTML.slice(0, 80)));
      expect(bad).toEqual([]);
      // Visible card/story dates are <time> elements, not bare text.
      const bareDates = await page.evaluate(() =>
        [...document.querySelectorAll('.story-date, .latest-meta')]
          .filter((el) => el.textContent.trim() && !el.matches('time') && !el.querySelector('time'))
          .map((el) => el.textContent.trim()));
      expect(bareDates).toEqual([]);
    });

    test('200% zoom: no horizontal scroll, content still reachable', async ({ page }) => {
      // A 1280px window at 200% browser zoom lays out at 640 CSS px.
      await page.setViewportSize({ width: 640, height: 450 });
      await page.goto(path);
      let { sw, iw } = await page.evaluate(() => ({ sw: document.documentElement.scrollWidth, iw: innerWidth }));
      expect(sw, 'page scrolls horizontally at 200% zoom').toBeLessThanOrEqual(iw);
      // Text-only resize to 200% (WCAG 1.4.4) at a desktop width.
      await page.setViewportSize({ width: 1280, height: 900 });
      await page.evaluate(() => { document.documentElement.style.fontSize = '200%'; });
      ({ sw, iw } = await page.evaluate(() => ({ sw: document.documentElement.scrollWidth, iw: innerWidth })));
      expect(sw, 'page scrolls horizontally with 200% text').toBeLessThanOrEqual(iw);
      await expect(page.locator('h1')).toBeVisible();
    });
  });
}

test.describe('prefers-reduced-motion', () => {
  test.use({ reducedMotion: 'reduce' });

  for (const { name, path } of PAGES) {
    test(`${name}: no animation or transition longer than 10ms`, async ({ page }) => {
      await page.goto(path);
      const moving = await page.evaluate(() => {
        const ms = (v) => Math.max(...v.split(',').map((s) => (s.trim().endsWith('ms') ? parseFloat(s) : parseFloat(s) * 1000)));
        return [...document.querySelectorAll('*')]
          .filter((el) => {
            const cs = getComputedStyle(el);
            return ms(cs.transitionDuration) > 10 || (cs.animationName !== 'none' && ms(cs.animationDuration) > 10);
          })
          .map((el) => `${el.tagName.toLowerCase()}.${el.className}`.slice(0, 60));
      });
      expect(moving).toEqual([]);
    });
  }

  test('skip link jumps without smooth scrolling', async ({ page }) => {
    await page.setViewportSize({ width: 375, height: 400 });
    await page.goto(PAGES.find((p) => p.name === 'story-long-headline').path);
    await page.keyboard.press('Tab');
    await page.keyboard.press('Enter');
    // With smooth scrolling the position is still changing on the next frame.
    const [a, b] = await page.evaluate(async () => {
      const first = window.scrollY;
      await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)));
      return [first, window.scrollY];
    });
    expect(b).toBe(a);
  });
});
