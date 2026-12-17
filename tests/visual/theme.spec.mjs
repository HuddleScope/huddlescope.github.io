// Light and dark themes (issue #570 / HS-RD-13) against the deterministic
// fixture build (scripts/visual-build.sh). One masthead switch forces the
// opposite explicit theme; a press on an explicit choice resets to the
// system. The choice persists through HSPrefs and is
// applied before first paint by the inline bootstrap. The dark theme is a
// complete token redefinition (html[data-theme="dark"]) covering feeds,
// dialogs, directories, status, footer and article pages. This spec
// carries no screenshot baselines — it asserts resolved colours, not
// pixels; the page layouts around it are covered by visual.spec.mjs.
import { test, expect } from '@playwright/test';
import AxeBuilder from '@axe-core/playwright';

const WCAG_TAGS = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22a', 'wcag22aa'];

const SWITCH = '[data-theme-toggle]';
const LIGHT_CANVAS = 'rgb(244, 246, 248)'; // --hs-canvas #f4f6f8
const DARK_CANVAS = 'rgb(8, 20, 33)'; // --hs-canvas #081421
const DARK_SURFACE = 'rgb(16, 34, 53)'; // --hs-surface #102235

const canvasBg = (page) => page.evaluate(() => getComputedStyle(document.body).backgroundColor);
const isDark = (page) => page.evaluate(() => document.documentElement.hasAttribute('data-theme'));

test.describe('theme switch (issue #570)', () => {
  test('is hidden and inert without JavaScript', async ({ browser }) => {
    const context = await browser.newContext({ javaScriptEnabled: false });
    const page = await context.newPage();
    await page.goto('/');
    await expect(page.locator(SWITCH)).toBeHidden();
    await expect(page.locator('html')).not.toHaveAttribute('data-theme');
    expect(await canvasBg(page)).toBe(LIGHT_CANVAS);
    await context.close();
  });

  test('reveals the switch on the system default and follows a light system', async ({ page }) => {
    await page.goto('/');
    await expect(page.locator(SWITCH)).toBeVisible();
    await expect(page.locator(SWITCH)).toHaveAttribute('data-theme-mode', 'auto');
    await expect(page.locator('html')).not.toHaveAttribute('data-theme');
    expect(await canvasBg(page)).toBe(LIGHT_CANVAS);
  });

  test('applies the dark theme before the next paint and persists across pages', async ({ page }) => {
    await page.goto('/');
    await page.locator(SWITCH).click(); // light -> dark
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
    await expect(page.locator(SWITCH)).toHaveAttribute('data-theme-mode', 'dark');
    expect(await canvasBg(page)).toBe(DARK_CANVAS);
    // The masthead keeps its navy; the switch stays legible on it.
    await expect(page.locator('.site-header')).toBeVisible();
    // A full navigation keeps the theme: the bootstrap applies it pre-paint.
    await page.goto('/stories/');
    expect(await canvasBg(page)).toBe(DARK_CANVAS);
    await page.reload();
    expect(await canvasBg(page)).toBe(DARK_CANVAS);
  });

  test('a second press resets to the system and clears the stored preference', async ({ page }) => {
    await page.goto('/');
    await page.locator(SWITCH).click(); // dark
    await expect(page.locator(SWITCH)).toHaveAttribute('data-theme-mode', 'dark');
    await page.locator(SWITCH).click(); // system
    await expect(page.locator(SWITCH)).toHaveAttribute('data-theme-mode', 'auto');
    await expect(page.locator('html')).not.toHaveAttribute('data-theme');
    const stored = await page.evaluate(() => localStorage.getItem('huddlescope:theme:v1'));
    expect(stored).toBeNull();
    // One more press forces the opposite of the resolved theme: dark.
    await page.locator(SWITCH).click();
    await expect(page.locator(SWITCH)).toHaveAttribute('data-theme-mode', 'dark');
    expect(await page.evaluate(() => localStorage.getItem('huddlescope:theme:v1'))).toBe('dark');
  });

  test('follows system changes while on the system default', async ({ page }) => {
    await page.goto('/');
    await page.emulateMedia({ colorScheme: 'dark' });
    await expect.poll(() => isDark(page)).toBe(true);
    expect(await canvasBg(page)).toBe(DARK_CANVAS);
    await page.emulateMedia({ colorScheme: 'light' });
    await expect.poll(() => isDark(page)).toBe(false);
    expect(await canvasBg(page)).toBe(LIGHT_CANVAS);
  });

  test('an explicit choice wins over the system', async ({ page }) => {
    await page.emulateMedia({ colorScheme: 'dark' });
    await page.goto('/');
    expect(await canvasBg(page)).toBe(DARK_CANVAS); // system default: dark
    await page.locator(SWITCH).click(); // light
    await expect(page.locator('html')).not.toHaveAttribute('data-theme');
    expect(await canvasBg(page)).toBe(LIGHT_CANVAS);
    // Reloading keeps the explicit light on a dark device.
    await page.reload();
    expect(await canvasBg(page)).toBe(LIGHT_CANVAS);
  });

  test('the pre-paint bootstrap applies a stored dark theme with no flash', async ({ page }) => {
    await page.addInitScript(() => {
      try { localStorage.setItem('huddlescope:theme:v1', 'dark'); } catch (e) { /* ignore */ }
    });
    await page.emulateMedia({ colorScheme: 'light' });
    await page.goto('/');
    // The attribute is set by the inline bootstrap, synchronously before
    // the stylesheet: the first paint is already dark.
    expect(await canvasBg(page)).toBe(DARK_CANVAS);
    await expect(page.locator(SWITCH)).toHaveAttribute('data-theme-mode', 'dark');
  });

  test('tolerates blocked storage', async ({ page }) => {
    const errors = [];
    page.on('pageerror', (err) => errors.push(String(err)));
    await page.addInitScript(() => {
      Object.defineProperty(window, 'localStorage', {
        get() { throw new DOMException('blocked', 'SecurityError'); },
      });
    });
    await page.goto('/');
    await expect(page.locator(SWITCH)).toBeVisible();
    await page.locator(SWITCH).click(); // dark, session-only
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
    expect(await canvasBg(page)).toBe(DARK_CANVAS);
    // Reloading loses the choice (blocked storage) and follows the system.
    await page.reload();
    expect(await canvasBg(page)).toBe(LIGHT_CANVAS);
    expect(errors).toEqual([]);
  });
});

test.describe('the dark theme covers every surface', () => {
  test('dialogs, directories, status and the footer all go dark', async ({ page }) => {
    await page.goto('/');
    await page.locator(SWITCH).click(); // dark
    // The story dialog reuses the tokens.
    await page.goto('/stories/');
    await page.locator(`.story-title a[href="/stories/cowboys-acquire-pro-bowl-edge-rusher-in-deadline-trade-with-jaguars/"]`).first().click();
    await expect(page.locator('[data-story-dialog]')).toBeVisible();
    const panelBg = await page.evaluate(() => getComputedStyle(document.querySelector('.story-dialog-panel')).backgroundColor);
    expect(panelBg).toBe(DARK_SURFACE);
    // The global search dialog too.
    await page.keyboard.press('Escape');
    await page.locator('[data-search-open]').first().click();
    await expect(page.locator('[data-search-dialog]')).toBeVisible();
    const searchBg = await page.evaluate(() => getComputedStyle(document.querySelector('.search-dialog-panel')).backgroundColor);
    expect(searchBg).toBe(DARK_SURFACE);
    await page.keyboard.press('Escape');
    // Directories, the feed status page and article pages carry the same
    // canvas and surface tokens (no light-mode islands).
    for (const path of ['/sources/', '/status/feeds/', '/nfl/teams/', '/stories/']) {
      await page.goto(path);
      expect(await canvasBg(page), `canvas on ${path}`).toBe(DARK_CANVAS);
    }
  });

  test('keeps the logo and the selected controls legible on the navy masthead', async ({ page }) => {
    await page.goto('/');
    await page.locator(SWITCH).click(); // dark
    await page.mouse.move(5, 400); // off the button, so :hover does not tint it
    const colors = await page.evaluate(() => ({
      navLink: getComputedStyle(document.querySelector('.nav-action-saved')).color,
      logo: !!document.querySelector('.site-brand img'),
      switch: getComputedStyle(document.querySelector('[data-theme-toggle]')).color,
    }));
    expect(colors.logo).toBe(true);
    // The masthead keeps its navy, so its text colours are unchanged.
    expect(colors.navLink).toBe('rgb(201, 214, 227)'); // --hs-on-navy-muted #c9d6e3
    expect(colors.switch).toBe(colors.navLink);
  });
});

test.describe('accessibility of both themes', () => {
  for (const width of [375, 1440]) {
    test(`axe WCAG 2.2 AA in the dark theme @ ${width}px`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.goto('/');
      await page.locator(SWITCH).click(); // dark
      await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
      const results = await new AxeBuilder({ page }).withTags(WCAG_TAGS).analyze();
      expect(results.violations).toEqual([]);
    });

    test(`axe WCAG 2.2 AA in the light theme @ ${width}px`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.goto('/stories/cowboys-acquire-pro-bowl-edge-rusher-in-deadline-trade-with-jaguars/');
      const results = await new AxeBuilder({ page }).withTags(WCAG_TAGS).analyze();
      expect(results.violations).toEqual([]);
    });
  }

  test('focus stays visible in the dark theme', async ({ page }) => {
    await page.goto('/');
    await page.locator(SWITCH).click(); // dark
    await page.keyboard.press('Tab');
    const outline = await page.evaluate(() => {
      const el = document.activeElement;
      const style = getComputedStyle(el);
      return { tag: el.tagName, width: style.outlineWidth, style: style.outlineStyle };
    });
    expect(outline.width).not.toBe('0px');
    expect(outline.style).not.toBe('none');
  });

  test('the switch announces its changes through the status region', async ({ page }) => {
    await page.goto('/');
    await page.locator(SWITCH).click();
    await expect(page.locator('[data-theme-status]')).toHaveText('Dark theme');
    await expect(page.locator(SWITCH)).toHaveAttribute('aria-label', /dark/i);
    await page.locator(SWITCH).click();
    await expect(page.locator('[data-theme-status]')).toHaveText('Using the system theme');
  });
});