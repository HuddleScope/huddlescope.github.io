// Masthead regression (issue #559 / HS-RD-02). The sticky navy masthead is
// a 72px desktop bar with Home, the enabled leagues, Teams, the Explore
// disclosure, the Search control (and, once they land, Saved and the theme
// toggle) as secondary controls that collapse below 960px. Stories,
// Archives, Topics, Sources and RSS live in Explore; About and Feed status
// are footer-only. Checked: geometry, the active-section marker, keyboard
// opening / Escape / focus return, the no-JavaScript fallback and the
// sticky-header anchor offset. Screenshot baselines live in visual.spec.mjs.
import { test, expect } from '@playwright/test';
import { routeLogos, PAGES } from './pages.mjs';

test.beforeEach(async ({ page }) => { await routeLogos(page); });

const storyPath = PAGES.find((p) => p.name === 'story-long-headline').path;

const EXPLORE_ITEMS = ['Stories', 'Archives', 'Following', 'Saved', 'Topics', 'Sources', 'RSS'];

test('desktop masthead: 72px bar, sticky, primary links and controls', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');

  const geo = await page.evaluate(() => {
    const header = document.querySelector('.site-header');
    const inner = document.querySelector('.header-inner');
    return {
      position: getComputedStyle(header).position,
      innerHeight: inner.getBoundingClientRect().height,
      home: document.querySelector('.nav-primary a')?.textContent?.trim(),
      leagues: document.querySelectorAll('.nav-primary .nav-item-league').length,
      teams: !!document.querySelector('.nav-primary a[href="/teams/"]'),
      about: !!document.querySelector('.site-nav a[href="/about/"]'),
      status: !!document.querySelector('.site-nav a[href="/status/feeds/"]'),
      footerAbout: !!document.querySelector('.site-footer a[href="/about/"]'),
      footerStatus: !!document.querySelector('.site-footer a[href="/status/feeds/"]'),
    };
  });

  expect(geo.position, 'masthead is not sticky').toBe('sticky');
  expect(geo.innerHeight, 'desktop masthead is not 72px').toBeGreaterThanOrEqual(72);
  expect(geo.home, 'the masthead must open on Home').toBeTruthy();
  expect(geo.leagues, 'enabled leagues must be primary links').toBeGreaterThanOrEqual(1);
  expect(geo.teams, 'Teams must be a primary link').toBe(true);
  expect(geo.about, 'About must leave the masthead').toBe(false);
  expect(geo.status, 'Feed status must leave the masthead').toBe(false);
  expect(geo.footerAbout, 'the footer must carry About').toBe(true);
  expect(geo.footerStatus, 'the footer must carry Feed status').toBe(true);

  // Sticky: the bar stays pinned to the top while the page scrolls.
  await page.evaluate(() => window.scrollTo(0, 800));
  await page.waitForTimeout(600); // smooth scrolling settles
  const top = await page.evaluate(() => document.querySelector('.site-header').getBoundingClientRect().top);
  expect(Math.abs(top), 'the masthead does not stay pinned').toBeLessThanOrEqual(1);
});

test('Explore opens by keyboard, arrows move, Escape closes and returns focus', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');

  const btn = page.locator('[data-explore-toggle]');
  const menu = page.locator('#explore-menu');
  await expect(btn, 'the Explore toggle must be revealed by the script').toBeVisible();
  await expect(btn).toHaveAttribute('aria-expanded', 'false');
  await expect(menu).toBeHidden();

  await btn.focus();
  await page.keyboard.press('Enter');
  await expect(btn).toHaveAttribute('aria-expanded', 'true');
  await expect(menu).toBeVisible();
  await expect(page.locator('#explore-menu a').first()).toBeFocused();

  await page.keyboard.press('ArrowDown');
  await expect(page.locator('#explore-menu a').nth(1)).toBeFocused();
  await page.keyboard.press('End');
  // Issue #561: the menu's last item is the "Use automatic layout"
  // button; the last plain link before it stays RSS.
  await expect(page.locator('#explore-menu [data-view-auto]')).toBeFocused();
  await page.keyboard.press('ArrowUp');
  await expect(page.locator('#explore-menu a').last()).toBeFocused();
  await expect(page.locator('#explore-menu a').last()).toHaveText('RSS');

  await page.keyboard.press('Escape');
  await expect(btn).toHaveAttribute('aria-expanded', 'false');
  await expect(menu).toBeHidden();
  await expect(btn, 'Escape must return focus to the toggle').toBeFocused();

  // ArrowDown from the closed toggle opens the menu into the first item.
  await page.keyboard.press('ArrowDown');
  await expect(btn).toHaveAttribute('aria-expanded', 'true');
  await expect(page.locator('#explore-menu a').first()).toBeFocused();

  // A click outside closes it.
  await page.locator('.footer-attribution').click();
  await expect(btn).toHaveAttribute('aria-expanded', 'false');

  // Every browse destination is offered.
  for (const label of EXPLORE_ITEMS) {
    await expect(page.locator('#explore-menu a', { hasText: label })).toHaveCount(1);
  }
});

test('the active section is marked in the masthead and underlined', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });

  // A league section marks its own primary entry.
  await page.goto('/nfl/');
  await expect(page.locator('.nav-primary a[href="/nfl/"]')).toHaveAttribute('aria-current', 'page');
  const leagueShadow = await page.locator('.nav-primary a[href="/nfl/"]').evaluate((el) => getComputedStyle(el).boxShadow);
  expect(leagueShadow, 'the current league entry has no underline').not.toBe('none');

  // An Explore destination marks itself and its trigger.
  await page.goto('/sources/');
  await expect(page.locator('#explore-menu a[href="/sources/"]')).toHaveAttribute('aria-current', 'page');
  await expect(page.locator('[data-explore]')).toHaveAttribute('data-current', 'true');

  // A story page marks the Stories section entry, not Home.
  await page.goto(storyPath);
  await expect(page.locator('#explore-menu a[href="/stories/"]')).toHaveAttribute('aria-current', 'true');
  await expect(page.locator('.nav-primary a[href="/"]')).not.toHaveAttribute('aria-current');
});

for (const [width, visible] of [[1440, true], [1024, true], [960, false], [768, false], [390, false]]) {
  test(`secondary controls: Search and Saved are ${visible ? 'shown' : 'collapsed'} at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto('/');
    // Issue #567: the masthead carries two actions — Search and Saved.
    await expect(page.locator('.nav-action')).toHaveCount(2);
    if (visible) await expect(page.locator('.nav-action:visible')).toHaveCount(2);
    else await expect(page.locator('.nav-action:visible')).toHaveCount(0);
    // Explore stays reachable at every width: it is what keeps the
    // destinations reachable once Search collapses.
    await expect(page.locator('[data-explore-toggle]')).toBeVisible();
  });
}

// Issue #607 (HS-RD-18): the panel anchors to the toggle, not the header's
// right edge. Geometry checked on the three representative page shapes at
// desktop and phone widths.
for (const [label, path, width] of [
  ['home', '/', 1440],
  ['league', '/nfl/', 1440],
  ['story detail', storyPath, 1440],
  ['home', '/', 390],
  ['league', '/nfl/', 390],
]) {
  test(`the Explore panel opens aligned with its toggle (${label} @ ${width}px)`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto(path);
    await page.locator('[data-explore-toggle]').click();
    await expect(page.locator('#explore-menu')).toBeVisible();
    const geo = await page.evaluate(() => {
      const t = document.querySelector('[data-explore-toggle]').getBoundingClientRect();
      const m = document.querySelector('.nav-explore-menu').getBoundingClientRect();
      return { t, m, innerWidth: window.innerWidth };
    });
    // Horizontally under the toggle: the panel's left edge lines up with
    // the toggle's left edge — no offset gap toward the header edge — and
    // the clamp keeps the whole panel on screen.
    expect(Math.abs(geo.m.left - geo.t.left), 'the panel is not aligned with the toggle').toBeLessThanOrEqual(2);
    expect(geo.m.right, 'the panel does not stay under the toggle').toBeLessThanOrEqual(Math.max(geo.t.right, geo.innerWidth) + 2);
    // Vertically it opens below the toggle and stays on screen.
    expect(geo.m.top, 'the panel does not open below the toggle').toBeGreaterThanOrEqual(geo.t.bottom - 2);
    expect(geo.m.right, 'the panel exceeds the viewport').toBeLessThanOrEqual(geo.innerWidth + 1);
    expect(geo.m.left, 'the panel escapes the viewport left').toBeGreaterThanOrEqual(-1);
  });
}

test('the Explore panel never scrolls the page sideways on phones, even with a long label', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 700 });
  await page.goto('/');
  await page.evaluate(() => {
    document.querySelector('[data-explore-toggle]').textContent = 'Explore long destination names';
  });
  await page.locator('[data-explore-toggle]').click();
  await expect(page.locator('#explore-menu')).toBeVisible();
  const fit = await page.evaluate(() => {
    const r = document.querySelector('.nav-explore-menu').getBoundingClientRect();
    return { right: r.right, scrollWidth: document.documentElement.scrollWidth, innerWidth: window.innerWidth };
  });
  expect(fit.right, 'the panel overflows the viewport').toBeLessThanOrEqual(fit.innerWidth + 1);
  expect(fit.scrollWidth, 'the page scrolls horizontally with the panel open').toBeLessThanOrEqual(fit.innerWidth);
});

test('anchored targets scroll clear of the sticky masthead', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/status/feeds/');
  const target = await page.evaluate(() => {
    const el = [...document.querySelectorAll('main [id]')].find(
      (e) => e.id !== 'main-content' && e.offsetParent !== null,
    );
    if (!el) return null;
    el.scrollIntoView();
    return el.id;
  });
  expect(target, 'the feed status page has no visible anchored target').toBeTruthy();
  await page.waitForTimeout(800); // smooth scrolling settles
  const geo = await page.evaluate((id) => {
    const el = document.getElementById(id);
    return {
      top: el.getBoundingClientRect().top,
      header: document.querySelector('.site-header').getBoundingClientRect().height,
    };
  }, target);
  expect(geo.top, 'the sticky masthead covers the anchored target').toBeGreaterThanOrEqual(geo.header - 1);
});

test.describe('no JavaScript', () => {
  test.use({ javaScriptEnabled: false });

  test('the server-rendered Explore list keeps every destination reachable', async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto('/');
    // Without the script the toggle stays hidden and the menu is a plain
    // inline list: no disclosure, no dead ends.
    await expect(page.locator('[data-explore-toggle]')).toBeHidden();
    for (const label of EXPLORE_ITEMS) {
      await expect(page.locator('#explore-menu a', { hasText: label })).toBeVisible();
    }
    await expect(page.locator('.nav-primary a[href="/teams/"]')).toBeVisible();
    await expect(page.locator('.nav-action:visible')).toHaveCount(2);
  });
});