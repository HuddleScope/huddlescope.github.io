// Story detail dialog (issue #569 / HS-RD-12) against the deterministic
// fixture build (scripts/visual-build.sh). Listing headlines open their
// canonical story page content — league and team labels, date, headline,
// the prominent source link, the permitted photograph, the attributed
// excerpt and the coverage list of real publisher article links — inside
// an accessible modal instead of navigating away. The dialog is pure
// progressive enhancement: without JavaScript every headline is a plain
// link, a directly opened story URL is the canonical detail view, and
// modified clicks keep the browser's own behaviour. This spec carries no
// screenshot baselines; the dialog only exists after a click, and the
// page layouts around it are covered by visual.spec.mjs and a11y.spec.mjs.
import { test, expect } from '@playwright/test';
import AxeBuilder from '@axe-core/playwright';

const WCAG_TAGS = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22a', 'wcag22aa'];

// The fixture stories used here (slug → shape):
//   cowboys-…-jaguars  six publishers, one article each, with a photograph
//   report-chiefs-…    two publishers, one article each, no photograph
//   week-12-injury-…   one publisher, one article, no photograph — listed
//                      straight to its article (issue #511), so it is the
//                      single-source direct-entry case
const MULTI = '/stories/cowboys-acquire-pro-bowl-edge-rusher-in-deadline-trade-with-jaguars/';
const NO_IMAGE = '/stories/report-chiefs-and-all-pro-quarterback-agree-to-record-breaking-five-year-310-million-contract-extension-that-includes-a-no-trade-clause-250-million-guaranteed-and-an-option-year-the-richest-deal-in/';
const SINGLE_SOURCE = '/stories/week-12-injury-report-three-starters-limited-one-added-to-taxi/';

const DIALOG = '[data-story-dialog]';

const openFrom = async (page, href, listing = '/stories/') => {
  await page.goto(listing);
  const link = page.locator(`.story-title a[href="${href}"]`).first();
  await expect(link).toBeVisible();
  await link.click();
  await expect(page.locator(DIALOG)).toBeVisible();
  return link;
};

const openFromListing = (page, href) => openFrom(page, href);

test.describe('without JavaScript', () => {
  test.use({ javaScriptEnabled: false });

  test('every headline stays a plain link to its canonical story page', async ({ page }) => {
    await page.goto('/stories/');
    const link = page.locator(`a[href="${MULTI}"]`).first();
    await expect(link).toHaveAttribute('href', MULTI);
    await link.click();
    await expect(page.locator('article.story-detail')).toBeVisible();
    await expect(page.locator(DIALOG)).toHaveCount(0, 'the dialog is an enhancement, never the page');
  });
});

test.describe('opening the dialog from a listing', () => {
  test('the canonical story content opens in an accessible, labelled modal', async ({ page }) => {
    const link = await openFromListing(page, MULTI);

    const dialog = page.locator(DIALOG);
    await expect(dialog).toHaveAttribute('role', 'dialog');
    await expect(dialog).toHaveAttribute('aria-modal', 'true');
    // Labelled by the story's own headline (league, team, date and the
    // headline itself come from the canonical page).
    const labelledBy = await dialog.getAttribute('aria-labelledby');
    await expect(page.locator(`#${labelledBy}`)).toContainText('Cowboys acquire Pro Bowl edge');
    // Prominent direct source and the coverage count.
    await expect(dialog.locator('a.story-source-link[href^="https://"]')).toBeVisible();
    await expect(dialog).toContainText('Reported by 6 publishers');
    await expect(dialog.locator('#coverage-heading')).toContainText('Coverage');
    // The permitted photograph and its credit.
    await expect(dialog.locator('figure.story-media img')).toBeVisible();
    // Real article links: six distinct publishers, one link each.
    await expect(dialog.locator('a.coverage-headline[href^="https://"]')).toHaveCount(6);
    // Focus moves to the close button.
    await expect(page.locator('[data-story-dialog-close]')).toBeFocused();
    await expect(page.locator('html')).toHaveClass(/story-dialog-open/);

    // Closing restores the list, the focus and the page scroll lock.
    await page.locator('[data-story-dialog-close]').click();
    await expect(dialog).toHaveCount(0);
    await expect(link).toBeFocused();
    await expect(page.locator('html')).not.toHaveClass(/story-dialog-open/);
    await expect(page.locator(`.story-title a[href="${MULTI}"]`).first()).toBeVisible();
  });

  test('Escape closes the dialog and returns focus to the headline', async ({ page }) => {
    const link = await openFromListing(page, MULTI);
    await page.keyboard.press('Escape');
    await expect(page.locator(DIALOG)).toHaveCount(0);
    await expect(link).toBeFocused();
  });

  test('the browser Back button closes the dialog and keeps the list', async ({ page }) => {
    await openFromListing(page, MULTI);
    await page.goBack();
    await expect(page.locator(DIALOG)).toHaveCount(0);
    await expect(page.locator('article.story-card, .story-title').first()).toBeVisible();
    await expect(page).toHaveURL(/\/stories\/$/);
  });

  test('a click outside the panel closes the dialog', async ({ page }) => {
    await openFromListing(page, MULTI);
    // The dialog container lets pointer events through; a click beside
    // the panel lands on the backdrop and closes the dialog.
    await page.locator('.story-dialog-backdrop').click({ position: { x: 5, y: 5 } });
    await expect(page.locator(DIALOG)).toHaveCount(0);
  });

  test('a modified click keeps the browser behaviour and never opens the dialog', async ({ page }) => {
    await page.goto('/stories/');
    await page.locator(`.story-title a[href="${MULTI}"]`).first().click({ modifiers: ['Control'] });
    await page.waitForTimeout(500);
    await expect(page.locator(DIALOG)).toHaveCount(0, 'a modified click never opens the dialog');
    await expect(page).toHaveURL(/\/stories\/$/, 'the listing keeps its place; the browser handles the click itself');
  });

  // Issue #608 (HS-RD-19): the close control must read as the dialog's
  // own — attached to the panel's top-right corner inside the panel
  // bounds at every viewport, never overlapping the story content.
  test('the close control is attached to the panel at every viewport', async ({ page }) => {
    for (const [width, height] of [[1440, 900], [375, 700]]) {
      await page.setViewportSize({ width, height });
      await openFromListing(page, MULTI);
      const geo = await page.evaluate(() => {
        const rect = (el) => {
          const r = el.getBoundingClientRect();
          return { left: r.left, right: r.right, top: r.top, bottom: r.bottom };
        };
        return {
          close: rect(document.querySelector('[data-story-dialog-close]')),
          panel: rect(document.querySelector('.story-dialog-panel')),
          article: rect(document.querySelector('.story-dialog-panel .story-detail')),
          vw: window.innerWidth,
          label: document.querySelector('[data-story-dialog-close]').getAttribute('aria-label'),
        };
      });
      expect(geo.close.left, 'the close button escapes the panel left').toBeGreaterThanOrEqual(geo.panel.left - 1);
      expect(geo.close.right, 'the close button escapes the panel right').toBeLessThanOrEqual(geo.panel.right + 1);
      expect(geo.close.top, 'the close button escapes the panel top').toBeGreaterThanOrEqual(geo.panel.top - 1);
      expect(geo.close.right, 'the close button exceeds the viewport').toBeLessThanOrEqual(geo.vw + 1);
      // It sits in its own row above the story content, never overlapping.
      expect(geo.close.bottom, 'the close button overlaps the story content').toBeLessThanOrEqual(geo.article.top + 1);
      expect(geo.label).toBe('Close story details');
    }
  });
});

test.describe('the canonical page stays authoritative', () => {
  test('a directly opened story URL is the detail view with no dialog', async ({ page }) => {
    await page.goto(MULTI);
    await expect(page.locator('article.story-detail')).toBeVisible();
    await expect(page.locator(DIALOG)).toHaveCount(0);
    // The script must not intercept anything on the story page itself:
    // its league chip is a plain link.
    await page.locator('a.league-label').first().click();
    await expect(page).toHaveURL(/\/nfl\/$/);
  });

  test('a single-source story is the canonical page on direct entry, with no dialog', async ({ page }) => {
    // Single-publisher stories are listed straight to their article
    // (issue #511); their story page is reached by direct URL and stays
    // the canonical detail view.
    await page.goto(SINGLE_SOURCE);
    await expect(page.locator('article.story-detail')).toBeVisible();
    await expect(page.locator(DIALOG)).toHaveCount(0);
    await expect(page.locator('article.story-detail')).toContainText('Reported by');
    await expect(page.locator('article.story-detail a.coverage-headline')).toHaveCount(1);
    await expect(page.locator('article.story-detail figure.story-media')).toHaveCount(0);
  });

  test('a story without a photograph opens without an image frame', async ({ page }) => {
    const dialog = await openFrom(page, NO_IMAGE).then(() => page.locator(DIALOG));
    await expect(dialog.locator('figure.story-media')).toHaveCount(0);
    await expect(dialog.locator('a.coverage-headline')).toHaveCount(2);
    await expect(dialog).toContainText('Chiefs and All-Pro quarterback');
  });
});

test.describe('accessibility of the open dialog', () => {
  for (const width of [375, 1440]) {
    test(`axe WCAG 2.2 AA with the dialog open @ ${width}px`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await openFromListing(page, MULTI);
      const { violations } = await new AxeBuilder({ page }).withTags(WCAG_TAGS).analyze();
      expect(
        violations.map((v) => `${v.id} (${v.impact}): ${v.help}\n    ${v.nodes.slice(0, 5).map((n) => n.target.join(' ')).join('\n    ')}`),
      ).toEqual([]);
    });
  }

  test('Tab stays inside the dialog while it is open', async ({ page }) => {
    await openFromListing(page, MULTI);
    // The close button is the first focusable; shift+Tab wraps to the
    // last one inside the dialog instead of escaping to the page.
    await page.keyboard.press('Shift+Tab');
    const inside = await page.evaluate(() => Boolean(document.activeElement?.closest('[data-story-dialog]')));
    expect(inside).toBe(true);
    await page.keyboard.press('Tab');
    await expect(page.locator('[data-story-dialog-close]')).toBeFocused();
  });
});