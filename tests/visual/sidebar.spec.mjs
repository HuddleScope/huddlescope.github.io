// Sidebar Trending / Latest tabs (issue #563 / HS-RD-06). One sidebar panel
// holds two server-rendered lists behind two tabs: Trending now (numbered,
// ranked by recent coverage, never repeating a rotator story) is the
// default; Latest updates lists stories in descending publication time.
// Both lists carry league and team context. Without JavaScript the tab
// strip stays hidden and both lists stack, so no content is lost. A My
// teams panel is reserved below and keeps taking no space until #567.
import { test, expect } from '@playwright/test';
import { routeLogos } from './pages.mjs';

test.beforeEach(async ({ page }) => { await routeLogos(page); });

const TRENDING = '[data-sidebar-tab-panel="trending"]';
const LATEST = '[data-sidebar-tab-panel="latest"]';

test('the tab strip reveals itself and opens on Trending now', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');

  await expect(page.locator('[data-sidebar-tabs]')).toBeVisible();
  await expect(page.locator('[data-sidebar-tab="trending"]')).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('[data-sidebar-tab="latest"]')).toHaveAttribute('aria-pressed', 'false');
  await expect(page.locator(TRENDING)).toBeVisible();
  await expect(page.locator(LATEST)).toBeHidden();
  await expect(page.locator('[data-sidebar-tabs]')).toContainText('Trending now');
  await expect(page.locator('[data-sidebar-tabs]')).toContainText('Latest updates');
});

test('switching tabs shows one list at a time and keeps both in the DOM', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');

  await page.click('[data-sidebar-tab="latest"]');
  await expect(page.locator(LATEST)).toBeVisible();
  await expect(page.locator(TRENDING)).toBeHidden();
  await expect(page.locator('[data-sidebar-tab="latest"]')).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('[data-sidebar-tab="trending"]')).toHaveAttribute('aria-pressed', 'false');

  // Keyboard activation on the focused button works the same way.
  await page.focus('[data-sidebar-tab="trending"]');
  await page.keyboard.press('Enter');
  await expect(page.locator(TRENDING)).toBeVisible();
  await expect(page.locator(LATEST)).toBeHidden();

  // Switching never re-renders or removes the lists.
  const ids = await page.locator(`${TRENDING} .trending-item`).evaluateAll((els) => els.map((el) => el.dataset.story));
  await page.click('[data-sidebar-tab="latest"]');
  await page.click('[data-sidebar-tab="trending"]');
  expect(await page.locator(`${TRENDING} .trending-item`).evaluateAll((els) => els.map((el) => el.dataset.story))).toEqual(ids);
});

test('Trending now lists at most five numbered items with league and team context', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');

  const items = page.locator(`${TRENDING} .trending-item`);
  const count = await items.count();
  // Issue #593: ten fixture stories, four on the rotator, so the six
  // remaining stories fill the capped five-item list.
  expect(count, 'the rotator stories stay out and the list fills its cap').toBe(5);
  expect(count, 'the trending list is capped at five').toBeLessThanOrEqual(5);

  // Numbered via the CSS counter on the ordered list.
  const numbering = await items.first().evaluate((el) => getComputedStyle(el, '::before').content);
  expect(numbering).toMatch(/counter/);

  // League label, outlet count and a team link travel with each item.
  await expect(items.first()).toContainText('NFL');
  await expect(items.first()).toContainText(/outlets?/);
  await expect(items.first().locator('a[href^="/nfl/teams/"]')).toHaveCount(1);
  await expect(page.locator(TRENDING)).toContainText('Ranked by how many outlets');

  // The rotator's stories never repeat in Trending.
  const rotator = await page.locator('[data-featured-slide]').evaluateAll((els) => els.map((el) => el.dataset.story));
  const trending = await items.evaluateAll((els) => els.map((el) => el.dataset.story));
  expect(trending.filter((id) => rotator.includes(id))).toEqual([]);
});

test('Latest updates keeps its own contract: recency order and league context', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  await page.click('[data-sidebar-tab="latest"]');

  const items = page.locator(`${LATEST} .latest-item`);
  // Issue #593: four rotator stories leave six candidates, so the
  // latest list fills its five slots.
  expect(await items.count()).toBe(5);
  await expect(items.first()).toContainText('NFL');
  await expect(items.first().locator('time')).toHaveCount(1);
});

test('the My teams panel stays reserved and hidden', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  await expect(page.locator('[data-my-teams-panel]')).toBeHidden();
});

test.describe('no JavaScript', () => {
  test.use({ javaScriptEnabled: false });

  test('the tab strip stays hidden and both lists stack', async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto('/');

    const state = await page.evaluate(() => {
      const tabs = document.querySelector('[data-sidebar-tabs]');
      const trending = document.querySelector('[data-sidebar-tab-panel="trending"]');
      const latest = document.querySelector('[data-sidebar-tab-panel="latest"]');
      const myTeams = document.querySelector('[data-my-teams-panel]');
      const shown = (el) => !!el && !el.hidden && el.offsetParent !== null;
      return {
        tabsShown: shown(tabs),
        trendingShown: shown(trending),
        latestShown: shown(latest),
        myTeamsShown: shown(myTeams),
        trendingItems: trending.querySelectorAll('.trending-item').length,
      };
    });
    expect(state.tabsShown, 'a hidden strip must stay hidden').toBe(false);
    expect(state.trendingShown, 'without tabs the Trending list still reads').toBe(true);
    expect(state.latestShown, 'without tabs the Latest list still reads').toBe(true);
    expect(state.myTeamsShown, 'the reserved panel must not take space').toBe(false);
    expect(state.trendingItems, 'the server-rendered list is complete').toBe(5);
  });
});