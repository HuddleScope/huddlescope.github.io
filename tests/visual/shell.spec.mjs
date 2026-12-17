// Homepage shell geometry regression (issue #558 / HS-RD-01).
// The homepage opens on a centered 93% shell capped at 1536px; the sidebar
// is 284-350px to the right of the feed with a 24-40px gap from 1200px up
// and drops below the feed under it; the feed is an inline-size container
// whose ranked grid follows the view modes of issue #561: List (one
// column) while the automatic default is below 1600px, automatic Grid from
// 1600px up with the sidebar beside the feed: two cards per row, three
// once the feed itself reaches 1080px (issue #571 — the capped shell
// hands the feed at most 1083.6px, so 1920px viewports show three). Geometry
// is asserted at the design-review widths (390, 1024,
// 1440, 1512, 1600, 1920 px) on the visual fixture build; screenshots and
// pixel baselines live in visual.spec.mjs.
import { test, expect } from '@playwright/test';
import { routeLogos } from './pages.mjs';

test.beforeEach(async ({ page }) => { await routeLogos(page); });

const WIDTHS = [390, 1024, 1440, 1512, 1600, 1920];

for (const width of WIDTHS) {
  test(`home @ ${width}px: shell width, sidebar placement and feed container`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto('/');
    await page.evaluate(() => document.fonts.ready);

    // No horizontal page scroll at any width.
    const { scrollWidth, innerWidth } = await page.evaluate(() => ({
      scrollWidth: document.documentElement.scrollWidth,
      innerWidth: window.innerWidth,
    }));
    expect(scrollWidth, `page scrolls horizontally (${scrollWidth} > ${innerWidth})`).toBeLessThanOrEqual(innerWidth);

    const geo = await page.evaluate(() => {
      const rect = (el) => {
        const b = el.getBoundingClientRect();
        return { left: b.left, right: b.right, top: b.top, bottom: b.bottom, width: b.width };
      };
      const feed = document.querySelector('[data-feed-container]');
      const grid = document.querySelector('.ranked-stories .story-grid');
      const thumb = document.querySelector('.story-media-thumb img');
      return {
        shell: rect(document.querySelector('main.container')),
        feed: rect(feed),
        sidebar: rect(document.querySelector('.home-sidebar')),
        containerType: getComputedStyle(feed).containerType,
        gridColumns: grid ? getComputedStyle(grid).gridTemplateColumns.split(' ').length : 0,
        panelRadius: getComputedStyle(document.querySelector('.sidebar-panel')).borderTopLeftRadius,
        cardRadius: getComputedStyle(document.querySelector('.story-card')).borderTopLeftRadius,
        thumbRadius: thumb ? getComputedStyle(thumb).borderTopLeftRadius : null,
      };
    });

    // The shared shell: 93% of the viewport capped at 1536px, centered.
    const expected = Math.min(width * 0.93, 1536);
    expect(geo.shell.width, 'shell width').toBeGreaterThanOrEqual(expected - 2);
    expect(geo.shell.width, 'shell width').toBeLessThanOrEqual(expected + 2);
    const margins = Math.abs(geo.shell.left - (width - geo.shell.right));
    expect(margins, 'shell is not centered').toBeLessThanOrEqual(2);

    // The feed is an inline-size container with the panel/thumbnail radii.
    expect(geo.containerType, 'feed container-type').toBe('inline-size');
    expect(geo.panelRadius, 'panel radius').toBe('16px');
    expect(geo.cardRadius, 'card radius').toBe('16px');
    if (geo.thumbRadius !== null) expect(geo.thumbRadius, 'thumbnail radius').toBe('10px');

    if (width >= 1200) {
      // Sidebar to the right of the feed, 284-350px wide, 24-40px gap.
      expect(geo.sidebar.left, 'sidebar is not right of the feed').toBeGreaterThanOrEqual(geo.feed.right - 1);
      expect(geo.sidebar.top, 'sidebar starts below the feed top').toBeGreaterThanOrEqual(geo.feed.top - 1);
      expect(geo.sidebar.width, 'sidebar below 284px').toBeGreaterThanOrEqual(283);
      expect(geo.sidebar.width, 'sidebar above 350px').toBeLessThanOrEqual(351);
      const gap = geo.sidebar.left - geo.feed.right;
      expect(gap, 'gap below 24px').toBeGreaterThanOrEqual(23);
      expect(gap, 'gap above 40px').toBeLessThanOrEqual(41);
      if (width < 1600) {
        // The automatic default is List below 1600px: one column.
        expect(geo.gridColumns, 'ranked grid columns (automatic List)').toBe(1);
      } else {
        // Automatic Grid with the sidebar: two cards per row, three once
        // the feed itself reaches 1080px (issue #571): 1600px viewports
        // hand the feed ~1042px (two columns), 1920px viewports ~1083.6px
        // (three).
        expect(geo.gridColumns, 'ranked grid columns (automatic Grid)').toBe(geo.feed.width >= 1080 ? 3 : 2);
      }
    } else {
      // Below 1200px the sidebar drops below the feed.
      expect(geo.sidebar.top, 'sidebar is not below the feed').toBeGreaterThanOrEqual(geo.feed.bottom - 1);
      // The ranked grid keeps its narrow, safe shape.
      expect(geo.gridColumns, 'ranked grid columns').toBeLessThanOrEqual(2);
    }
  });
}