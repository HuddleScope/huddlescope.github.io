// Global search dialog (issue #565 / HS-RD-08) against the deterministic
// fixture build (scripts/visual-build.sh). The dialog is a progressive
// enhancement: it is rendered hidden on every page, opened from the
// masthead's Search control and the Cmd/Ctrl+K shortcut, and reads the
// public index at /search/index.json on first use. Without JavaScript the
// control stays a plain link to the story archive, so this spec carries
// no screenshot baselines — layout and accessibility of every page are
// covered through the PAGES entries of visual.spec.mjs and a11y.spec.mjs.
import { test, expect } from '@playwright/test';

const dialog = (page) => page.locator('[data-search-dialog]');
const input = (page) => page.locator('[data-search-input]');
const status = (page) => page.locator('[data-search-status]');
const groups = (page) => page.locator('.search-dialog-group');
const results = (page) => page.locator('.search-dialog-result');

const openWithShortcut = async (page) => {
  await page.keyboard.press('Control+k');
  await expect(dialog(page)).toBeVisible();
};

test.describe('without JavaScript', () => {
  test.use({ javaScriptEnabled: false });

  test('the dialog stays hidden and Search is a link to the story archive', async ({ page }) => {
    await page.goto('/');
    await expect(dialog(page)).toBeAttached();
    await expect(dialog(page)).toBeHidden();
    // Issue #568: the masthead action and the mobile bottom bar tab are
    // both search entry points; each is a plain archive link without JS.
    const actions = page.locator('a[data-search-open]');
    await expect(actions).toHaveCount(2);
    for (let i = 0; i < 2; i++) {
      await expect(actions.nth(i)).toHaveAttribute('href', '/stories/');
    }
    await expect(page.locator('.nav-action[data-search-open]')).toHaveText('Search');
  });
});

test.describe('opening and closing', () => {
  test('Cmd/Ctrl+K opens the dialog from any page and Escape closes it', async ({ page }) => {
    await page.goto('/');
    await expect(dialog(page)).toBeHidden();
    await openWithShortcut(page);
    await expect(input(page)).toBeFocused();
    await expect(page.locator('[role="dialog"]')).toHaveAttribute('aria-modal', 'true');
    await page.keyboard.press('Escape');
    await expect(dialog(page)).toBeHidden();
  });

  test('the masthead Search control opens the dialog; Escape returns focus', async ({ page }) => {
    await page.goto('/');
    // Issue #568: scoped to the masthead action — the bottom bar tab is
    // covered by tests/visual/bottom-bar.spec.mjs.
    const action = page.locator('.nav-action[data-search-open]');
    await action.click();
    await expect(dialog(page)).toBeVisible();
    await expect(input(page)).toBeFocused();
    await page.keyboard.press('Escape');
    await expect(dialog(page)).toBeHidden();
    // Focus returns to the control that opened the dialog.
    await expect(action).toBeFocused();
  });

  test('the index is fetched on first use only, not on page load or first open', async ({ page }) => {
    let fetches = 0;
    await page.route('**/search/index.json', async (route) => {
      fetches += 1;
      await route.continue();
    });
    await page.goto('/');
    await expect(dialog(page)).toBeHidden();
    expect(fetches).toBe(0); // rendered hidden: no download on page load
    await openWithShortcut(page);
    await expect(status(page)).toHaveText('');
    expect(fetches).toBe(0); // opening empty costs nothing
    await input(page).fill('chiefs');
    await expect(results(page).first()).toBeVisible();
    expect(fetches).toBe(1); // the first query triggers the single fetch
    await input(page).fill('cowboys');
    await expect(results(page).first()).toBeVisible();
    expect(fetches).toBe(1); // later queries reuse the cached index
  });
});

test.describe('searching teams and stories', () => {
  test.beforeEach(async ({ page }) => {
    await page.goto('/');
    await openWithShortcut(page);
  });

  test('teams and recent headlines are grouped, with league, source and age', async ({ page }) => {
    await input(page).fill('trade');
    await expect(groups(page)).toHaveCount(1);
    await expect(groups(page).first().locator('.search-dialog-group-heading')).toHaveText('Recent headlines');
    const first = results(page).first();
    await expect(first.locator('.search-dialog-result-name')).toContainText('trade');
    // The meta chip carries league, source and age of the story.
    await expect(first.locator('.search-dialog-result-meta')).toHaveText(/NFL · .* · \d+d ago|\d+h ago|\d+m ago/);

    await input(page).fill('stamps');
    await expect(groups(page).first().locator('.search-dialog-group-heading')).toHaveText('Teams');
    await expect(results(page).first().locator('.search-dialog-result-name')).toHaveText('Calgary Stampeders');
    await expect(results(page).first().locator('.search-dialog-result-meta')).toHaveText('CFL');
  });

  test('Miami matches the Dolphins and the Hurricanes with their own links', async ({ page }) => {
    await input(page).fill('miami');
    await expect(results(page).first()).toBeVisible();
    const names = await results(page).locator('.search-dialog-result-name').allTextContents();
    expect(names).toContain('Miami Dolphins');
    expect(names).toContain('Miami Hurricanes');
    const hrefs = await results(page).evaluateAll((els) => els.map((el) => el.getAttribute('href')));
    expect(hrefs).toContain('/nfl/teams/miami-dolphins/');
    expect(hrefs).toContain('/ncaa/fbs/teams/miami-hurricanes/');
    // Every team result carries its league chip.
    const metas = await results(page).locator('.search-dialog-result-meta').allTextContents();
    expect(metas).toContain('NFL');
    expect(metas).toContain('FBS');
  });

  test('ArrowDown highlights a result and Enter follows it', async ({ page }) => {
    await input(page).fill('stamps');
    await expect(results(page)).toHaveCount(1);
    await page.keyboard.press('ArrowDown');
    await expect(input(page)).toHaveAttribute('aria-activedescendant', /search-dialog-result-\d+/);
    await expect(results(page).first()).toHaveAttribute('aria-current', 'true');
    await page.keyboard.press('Enter');
    await page.waitForURL('**/cfl/teams/calgary-stampeders/');
    await expect(page.locator('h1')).toContainText('Calgary Stampeders');
  });

  test('an empty query shows no matches and the directory fallback', async ({ page }) => {
    await input(page).fill('zzz-nothing');
    await expect(status(page)).toHaveText('No matches for “zzz-nothing”.');
    await expect(results(page)).toHaveCount(0);
    // The fallback stays available in every state.
    const fallback = page.locator('.search-dialog-fallback');
    await expect(fallback.locator('a[href="/teams/"]')).toBeVisible();
    await expect(fallback.locator('a[href="/stories/"]')).toBeVisible();
  });

  test('a failed index fetch shows the error state with working fallbacks', async ({ page }) => {
    await page.route('**/search/index.json', (route) => route.abort());
    await input(page).fill('chiefs');
    await expect(status(page)).toHaveText('Search is unavailable right now.');
    await expect(results(page)).toHaveCount(0);
    await expect(page.locator('.search-dialog-fallback a[href="/teams/"]')).toBeVisible();
    // The failure is not cached: retrying after the route recovers works.
    await page.unroute('**/search/index.json');
    await input(page).fill('');
    await input(page).fill('stamps');
    await expect(results(page).first().locator('.search-dialog-result-name')).toHaveText('Calgary Stampeders');
  });

  test('hostile feed text is rendered as text, never as markup', async ({ page }) => {
    const hostile = {
      maxEntries: 10,
      maxTeams: 10,
      count: 2,
      teamCount: 1,
      generatedAt: '2026-11-20T12:00:00Z',
      entries: [
        {
          t: '<img src=x onerror="window.__xss=1"> & "Chiefs" trade <script>window.__xss=2</script>',
          s: 'hostile-story',
          m: '2026-11',
          at: '2026-11-20T10:00:00Z',
          lg: 'NFL',
          src: 'Evil & Co <b>news</b>',
        },
      ],
      teams: [{ n: '<script>window.__xss=3</script> Miami Dolphins', u: '/nfl/teams/miami-dolphins/', a: 'MIA', l: 'NFL' }],
    };
    await page.route('**/search/index.json', (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(hostile) })
    );
    await input(page).fill('miami');
    await expect(results(page).first()).toBeVisible();
    // The injected markup is inert text: no img/script elements from the
    // index ever reach the DOM, and nothing executed.
    await expect(page.locator('.search-dialog-result img, .search-dialog-result script')).toHaveCount(0);
    expect(await page.evaluate(() => window.__xss)).toBeUndefined();
    await expect(results(page).first().locator('.search-dialog-result-name')).toHaveText('<script>window.__xss=3</script> Miami Dolphins');
    // A story whose source name carries markup renders it as text too.
    await input(page).fill('trade');
    await expect(results(page).first().locator('.search-dialog-result-name')).toHaveText('<img src=x onerror="window.__xss=1"> & "Chiefs" trade <script>window.__xss=2</script>');
    expect(await page.evaluate(() => window.__xss)).toBeUndefined();
  });
});