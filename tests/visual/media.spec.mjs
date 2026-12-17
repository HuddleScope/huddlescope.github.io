// Optional story photographs: performance, layout stability and
// accessibility safeguards (issue #324 / BRAND-12), on the visual fixture
// build (a mixed home, a story page with a photo and a text-only story page).
//
// Performance is measured, not assumed: every page is loaded at a mobile
// viewport as published and again with every photograph unavailable (the
// text-only baseline the site falls back to), and both are compared with
// the configurable budgets in budgets.json (VISUAL_BUDGETS overrides the
// path). The measurements are written to perf-results/ and printed, so CI
// can report them on every run, passing or not.
import { test, expect } from '@playwright/test';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { PAGES, routeLogos } from './pages.mjs';

const here = dirname(fileURLToPath(import.meta.url));
const budgets = JSON.parse(readFileSync(process.env.VISUAL_BUDGETS ?? join(here, 'budgets.json'), 'utf8'));
const RESULTS_DIR = join(here, 'perf-results');

// Story photographs are served from /media/ (prepared copies) or embedded
// from the publisher (any other origin), like publisher logos on /sources/
// (issue #409); the site's own assets are not.
const isStoryImage = (url) => {
  const u = new URL(url);
  return u.pathname.startsWith('/media/') || (u.origin !== 'http://127.0.0.1:4173' && /\.(jpe?g|png|webp|avif)$/i.test(u.pathname));
};

// measure loads a page at the budget viewport and returns its initial
// (unscrolled) weight, its photograph requests and its cumulative layout
// shift after scrolling to the end (lazy photographs then load).
async function measure(page, path, { blockImages }) {
  if (blockImages) await page.route((url) => isStoryImage(url.href), (route) => route.abort());
  else await routeLogos(page);
  await page.setViewportSize(budgets.viewport);
  await page.addInitScript(() => {
    window.__cls = 0;
    new PerformanceObserver((list) => {
      for (const entry of list.getEntries()) if (!entry.hadRecentInput) window.__cls += entry.value;
    }).observe({ type: 'layout-shift', buffered: true });
  });
  await page.goto(path, { waitUntil: 'load' });
  await page.evaluate(() => document.fonts.ready);
  const initial = await page.evaluate(() => {
    const nav = performance.getEntriesByType('navigation')[0];
    const res = performance.getEntriesByType('resource');
    return {
      documentBytes: nav.encodedBodySize,
      resources: res.map((r) => ({ url: r.name, bytes: r.encodedBodySize, start: r.startTime })),
    };
  });
  // Scroll through the page so every lazy photograph loads and any shift
  // it causes is counted.
  await page.evaluate(async () => {
    for (let y = 0; y <= document.body.scrollHeight; y += innerHeight / 2) {
      scrollTo(0, y);
      await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)));
    }
  });
  await page.waitForLoadState('networkidle');
  const cls = await page.evaluate(() => window.__cls);
  // The text-only baseline makes no photograph request: the aborted ones
  // stand in for photographs that never existed.
  if (blockImages) initial.resources = initial.resources.filter((r) => !isStoryImage(r.url));
  const images = initial.resources.filter((r) => isStoryImage(r.url));
  return {
    bytes: initial.documentBytes + initial.resources.reduce((n, r) => n + r.bytes, 0),
    requests: 1 + initial.resources.length,
    imageRequests: images.length,
    imageBytes: images.reduce((n, r) => n + r.bytes, 0),
    cls: Math.round(cls * 10000) / 10000,
  };
}

test.describe('photograph performance budgets', () => {
  for (const [name, spec] of Object.entries(budgets.pages)) {
    test(`${name}: page weight, image requests and layout stability within budget`, async ({ browser }) => {
      const run = async (blockImages) => {
        const context = await browser.newContext();
        const page = await context.newPage();
        try {
          return await measure(page, spec.path, { blockImages });
        } finally {
          await context.close();
        }
      };
      const withImages = await run(false);
      const textOnly = await run(true);
      const overhead = { bytes: withImages.bytes - textOnly.bytes, requests: withImages.requests - textOnly.requests };
      const result = { page: name, path: spec.path, viewport: budgets.viewport, withImages, textOnly, overhead, budgets: spec, maxCLS: budgets.maxCLS };

      mkdirSync(RESULTS_DIR, { recursive: true });
      writeFileSync(join(RESULTS_DIR, `${name}.json`), `${JSON.stringify(result, null, 2)}\n`);
      console.log(`perf ${name}: ${JSON.stringify({ withImages, textOnly, overhead })}`);

      const w = spec.withImages;
      expect.soft(withImages.bytes, 'page weight (bytes)').toBeLessThanOrEqual(w.maxBytes);
      expect.soft(withImages.requests, 'requests').toBeLessThanOrEqual(w.maxRequests);
      expect.soft(withImages.imageRequests, 'photograph requests').toBeLessThanOrEqual(w.maxImageRequests);
      expect.soft(withImages.imageBytes, 'photograph bytes').toBeLessThanOrEqual(w.maxImageBytes);
      expect.soft(overhead.bytes, 'bytes added by photographs').toBeLessThanOrEqual(spec.imageOverhead.maxBytes);
      expect.soft(overhead.requests, 'requests added by photographs').toBeLessThanOrEqual(spec.imageOverhead.maxRequests);
      expect.soft(withImages.cls, 'CLS with photographs').toBeLessThanOrEqual(budgets.maxCLS);
      expect.soft(textOnly.cls, 'CLS when photographs fail').toBeLessThanOrEqual(budgets.maxCLS);
    });
  }
});

test('the lead photograph is eager and requested before any lazy one', async ({ page }) => {
  await page.setViewportSize(budgets.viewport);
  await page.goto('/', { waitUntil: 'load' });
  const lead = page.locator('.featured-split [data-story-media] img').first();
  await expect(lead).toHaveAttribute('loading', 'eager');
  await expect(lead).toHaveAttribute('fetchpriority', 'high');
  // Loaded at the load event, without any scrolling.
  expect(await lead.evaluate((img) => img.complete && img.naturalWidth > 0)).toBe(true);
  const order = await page.evaluate(() => {
    const leadSrc = document.querySelector('.featured-split [data-story-media] img').currentSrc;
    const entries = performance.getEntriesByType('resource');
    const leadEntry = entries.find((e) => e.name === leadSrc);
    const lazy = [...document.querySelectorAll('[data-story-media] img[loading="lazy"]')].map((img) => img.currentSrc).filter(Boolean);
    return { lead: leadEntry?.startTime ?? null, lazy: entries.filter((e) => lazy.includes(e.name)).map((e) => e.startTime) };
  });
  expect(order.lead, 'the lead photograph was requested').not.toBeNull();
  for (const start of order.lazy) expect(order.lead).toBeLessThanOrEqual(start);
});

test('no reserved blank space: figures wrap their photograph exactly', async ({ page }) => {
  for (const width of [320, 768, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    await page.goto('/');
    await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight));
    await expect.poll(() => page.evaluate(() =>
      [...document.querySelectorAll('[data-story-media] img')].every((img) => img.complete && img.naturalWidth > 0))).toBe(true);
    const problems = await page.evaluate(() => {
      const out = [];
      for (const fig of document.querySelectorAll('[data-story-media]')) {
        const img = fig.querySelector('img');
        const cap = fig.querySelector('figcaption');
        const f = fig.getBoundingClientRect();
        const i = img.getBoundingClientRect();
        const c = cap ? cap.getBoundingClientRect().height : 0;
        if (i.height < 16 || i.width < 16) out.push(`image collapsed (${i.width}x${i.height})`);
        // The figure is the photograph plus its credit, never a taller frame.
        if (f.height - i.height - c > 24) out.push(`figure ${Math.round(f.height)}px tall around a ${Math.round(i.height)}px photo`);
      }
      // A card without a photograph has no figure, image or media marker.
      for (const card of document.querySelectorAll('.story-card:not([data-has-media])')) {
        if (card.querySelector('figure, img')) out.push('text-only card holds a media element');
      }
      return out;
    });
    expect(problems, `at ${width}px`).toEqual([]);
  }
});

test('photographs are decorative, credited and link to their original article', async ({ page }) => {
  for (const path of ['/', PAGES.find((p) => p.name === 'story-multi-source').path]) {
    await page.goto(path);
    const figures = await page.evaluate(() => [...document.querySelectorAll('[data-story-media]')].map((fig) => ({
      alt: fig.querySelector('img').getAttribute('alt'),
      caption: fig.querySelector('figcaption')?.textContent.trim() ?? '',
      links: [...fig.querySelectorAll('figcaption a')].map((a) => ({ href: a.href, rel: a.rel, name: a.textContent.trim() })),
    })));
    expect(figures.length, `${path} has photographs`).toBeGreaterThan(0);
    for (const f of figures) {
      // No description in the feed metadata, so never an invented one.
      expect(f.alt).toBe('');
      expect(f.caption, 'every photograph is credited').not.toBe('');
      for (const l of f.links) {
        expect(l.href).toMatch(/^https:\/\//);
        expect(l.rel).toContain('noopener');
        expect(l.name, 'credit link names its target').toContain('image source article');
      }
    }
  }
});

test('credit links are keyboard reachable with a visible focus indicator', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  const total = await page.locator('[data-story-media] figcaption a').count();
  expect(total).toBeGreaterThan(0);
  for (let i = 0; i < 120; i++) {
    await page.keyboard.press('Tab');
    const info = await page.evaluate(() => {
      const el = document.activeElement;
      if (!el || el === document.body) return { done: true };
      if (!el.closest('[data-story-media]')) return null;
      el.dataset.focusSeen = '1';
      const cs = getComputedStyle(el);
      return {
        href: el.href,
        visible: (cs.outlineStyle !== 'none' && parseFloat(cs.outlineWidth) > 0) || (cs.boxShadow && cs.boxShadow !== 'none'),
      };
    });
    if (info?.done) break;
    if (info) expect(info.visible, `focus on ${info.href} is visible`).toBe(true);
  }
  await expect(page.locator('[data-story-media] figcaption a[data-focus-seen]'), 'every credit link is a tab stop').toHaveCount(total);
});

test('a media-host outage leaves every story readable on every page', async ({ page }) => {
  await page.route((url) => isStoryImage(url.href), (route) => route.abort());
  for (const path of ['/', PAGES.find((p) => p.name === 'story-multi-source').path, '/stories/']) {
    await page.setViewportSize({ width: 375, height: 812 });
    await page.goto(path);
    await expect(page.locator('[data-story-media]')).toHaveCount(0);
    await expect(page.locator('[data-has-media]')).toHaveCount(0);
    await expect(page.locator('h1')).toBeVisible();
    const { sw, iw } = await page.evaluate(() => ({ sw: document.documentElement.scrollWidth, iw: innerWidth }));
    expect(sw).toBeLessThanOrEqual(iw);
  }
  await page.goto('/');
  await expect(page.locator('.story-card')).toHaveCount(10);
  for (const title of await page.locator('.story-card .story-title a:visible, .featured-split .featured-title a:visible').all()) await expect(title).toBeVisible();
});
