// The mobile bottom bar (issue #568 / HS-RD-11) against the
// deterministic fixture build (scripts/visual-build.sh). The bar is
// server-rendered and CSS-driven (shown at 700px and below), so it
// works without JavaScript; assets/js/bottom-bar.js only reveals the
// More button and wires its sheet. Coverage: the five destinations and
// their labels, active states from the server-rendered markup, safe-area
// padding, the compact masthead, 320-430px widths, rotation, disabled
// JavaScript, the fixed bar never covering content and the search
// dialog stacking above it.
import { test, expect } from '@playwright/test';

const BAR = '[data-bottom-bar]';

const labelOf = async (page, href) =>
  page.locator(`${BAR} a[href="${href}"] .bottom-bar-label`).textContent();

test.describe('the bottom bar', () => {
  test('is hidden above 700px and shown at the breakpoint and below', async ({ page }) => {
    await page.setViewportSize({ width: 701, height: 900 });
    await page.goto('/');
    await expect(page.locator(BAR)).toBeHidden();
    await page.setViewportSize({ width: 700, height: 900 });
    await expect(page.locator(BAR)).toBeVisible();
    await page.setViewportSize({ width: 375, height: 812 });
    await expect(page.locator(BAR)).toBeVisible();
  });

  test('shows Home, Search, Following, Teams and More with labels', async ({ page }) => {
    await page.setViewportSize({ width: 375, height: 812 });
    await page.goto('/');
    const bar = page.locator(BAR);
    await expect(bar).toBeVisible();
    expect(await labelOf(page, '/')).toBe('Home');
    expect(await labelOf(page, '/stories/')).toBe('Search');
    expect(await labelOf(page, '/following/')).toBe('Following');
    expect(await labelOf(page, '/teams/')).toBe('Teams');
    await expect(bar.locator('[data-bottom-bar-more]')).toBeVisible();
    await expect(bar.locator('[data-bottom-bar-more] .bottom-bar-label')).toHaveText('More');
    // Every item carries an icon glyph (a mask-driven span, issue #625).
    await expect(bar.locator('.bottom-bar-item .bottom-bar-icon[data-icon]')).toHaveCount(5);
  });

  test('the Search tab links to the archive and upgrades to the dialog', async ({ page }) => {
    await page.setViewportSize({ width: 375, height: 812 });
    await page.goto('/');
    const search = page.locator(`${BAR} a[href="/stories/"][data-search-open]`);
    await expect(search).toHaveCount(1);
    // The dialog enhancement binds it: pressing it opens the dialog
    // instead of navigating (global-search.js, issue #565).
    await search.click();
    await expect(page.locator('.search-dialog')).toBeVisible();
  });

  test('marks the active destination from the server-rendered markup', async ({ page }) => {
    await page.setViewportSize({ width: 375, height: 812 });
    await page.goto('/following/');
    await expect(page.locator(`${BAR} a[href="/following/"]`)).toHaveAttribute('aria-current', 'page');
    await expect(page.locator(`${BAR} a[href="/"]`)).not.toHaveAttribute('aria-current');
    await page.goto('/teams/');
    await expect(page.locator(`${BAR} a[href="/teams/"]`)).toHaveAttribute('aria-current', 'page');
  });

  test('the More sheet lists the remaining destinations and closes on Escape', async ({ page }) => {
    await page.setViewportSize({ width: 375, height: 812 });
    await page.goto('/');
    const more = page.locator('[data-bottom-bar-more]');
    const sheet = page.locator('#bottom-bar-sheet');
    await expect(sheet).toBeHidden();
    await more.click();
    await expect(sheet).toBeVisible();
    await expect(more).toHaveAttribute('aria-expanded', 'true');
    for (const href of ['/stories/', '/archive/', '/saved/', '/tags/', '/sources/', '/rss/']) {
      await expect(sheet.locator(`a[href="${href}"]`)).toBeVisible();
    }
    // Following has its own tab, so the sheet does not repeat it.
    await expect(sheet.locator('a[href="/following/"]')).toHaveCount(0);
    await page.keyboard.press('Escape');
    await expect(sheet).toBeHidden();
    await expect(more).toHaveAttribute('aria-expanded', 'false');
  });

  test('the More sheet closes on an outside click', async ({ page }) => {
    await page.setViewportSize({ width: 375, height: 812 });
    await page.goto('/');
    await page.locator('[data-bottom-bar-more]').click();
    await expect(page.locator('#bottom-bar-sheet')).toBeVisible();
    await page.locator('main h1').click();
    await expect(page.locator('#bottom-bar-sheet')).toBeHidden();
  });

  test('without JavaScript the More control stays hidden and the links work', async ({ browser }) => {
    const context = await browser.newContext({
      viewport: { width: 375, height: 812 },
      javaScriptEnabled: false,
    });
    const page = await context.newPage();
    await page.goto('/');
    await expect(page.locator(BAR)).toBeVisible();
    await expect(page.locator('[data-bottom-bar-more-item]')).toBeHidden();
    await expect(page.locator(`${BAR} a[href="/following/"]`)).toBeVisible();
    await page.locator(`${BAR} a[href="/teams/"]`).click();
    await expect(page).toHaveURL(/\/teams\/$/);
    await context.close();
  });

  test('holds at 320px, 375px, 414px and 430px without sideways overflow', async ({ page }) => {
    for (const width of [320, 375, 414, 430]) {
      await page.setViewportSize({ width, height: 800 });
      await page.goto('/');
      const fit = await page.evaluate(() => ({
        sw: document.documentElement.scrollWidth,
        iw: window.innerWidth,
        barRight: document.querySelector('[data-bottom-bar]').getBoundingClientRect().right,
      }));
      expect(fit.sw, `horizontal scroll at ${width}px`).toBeLessThanOrEqual(fit.iw);
      expect(fit.barRight, `bar overflows at ${width}px`).toBeLessThanOrEqual(fit.iw + 1);
      // All five labels are on screen.
      await expect(page.locator(`${BAR} .bottom-bar-label:visible`)).toHaveCount(5);
    }
  });

  test('rotation to a wide viewport hides the bar and closes the sheet', async ({ page }) => {
    await page.setViewportSize({ width: 375, height: 812 });
    await page.goto('/');
    await page.locator('[data-bottom-bar-more]').click();
    await expect(page.locator('#bottom-bar-sheet')).toBeVisible();
    // Rotate to landscape (a tablet-class width past the breakpoint).
    await page.setViewportSize({ width: 812, height: 375 });
    await expect(page.locator(BAR)).toBeHidden();
    // Rotating back keeps the sheet closed rather than stranded open.
    await page.setViewportSize({ width: 375, height: 812 });
    await expect(page.locator('#bottom-bar-sheet')).toBeHidden();
  });

  test('reserves space so the fixed bar never covers the end of the page', async ({ page }) => {
    await page.setViewportSize({ width: 375, height: 812 });
    await page.goto('/');
    const pad = await page.evaluate(() => parseFloat(getComputedStyle(document.body).paddingBottom));
    expect(pad, 'the body reserves no room for the bar').toBeGreaterThanOrEqual(70);
    // The footer clears the bar at the bottom of the document.
    await page.evaluate(() => window.scrollTo({ top: document.body.scrollHeight, behavior: 'instant' }));
    const clear = await page.evaluate(() => {
      const bar = document.querySelector('[data-bottom-bar]').getBoundingClientRect();
      const footer = document.querySelector('.site-footer').getBoundingClientRect();
      return { footerBottom: footer.bottom, barTop: bar.top };
    });
    expect(clear.footerBottom, 'the footer sits under the bar').toBeLessThanOrEqual(clear.barTop + 1);
  });

  test('the search dialog stacks above the bar', async ({ page }) => {
    await page.setViewportSize({ width: 375, height: 812 });
    await page.goto('/');
    await page.locator(`${BAR} a[data-search-open]`).click();
    await expect(page.locator('.search-dialog')).toBeVisible();
    const hit = await page.evaluate(() => {
      const bar = document.querySelector('[data-bottom-bar]').getBoundingClientRect();
      const el = document.elementFromPoint(bar.left + bar.width / 2, bar.top + bar.height / 2);
      return Boolean(el && el.closest('.search-dialog'));
    });
    expect(hit, 'the bar covers the open dialog').toBe(true);
  });

  test('home at 375px with the bar', async ({ page }) => {
    await page.setViewportSize({ width: 375, height: 812 });
    await page.goto('/');
    await expect(page.locator(BAR)).toBeVisible();
    await expect(page).toHaveScreenshot('home-375-bottom-bar.png', { fullPage: true });
  });
});