// Directory regression checks (issue #411 / UX-10): the redesigned league,
// conference, division and team directories on the deterministic fixture
// build (scripts/visual-build.sh). The screenshot baselines live in
// visual.spec.mjs (PAGES in pages.mjs); this spec pairs them with the
// semantic checks the issue asks for: conference cards, division layout and
// anchors, the FBS/FCS hierarchy, directory completeness, breadcrumbs,
// focus states, the no-news and paused states, and a sweep of every internal
// link and fragment on the directory pages. No live network: the fixture
// build is fully offline.
import { test, expect } from '@playwright/test';

// Directory pages under the semantic review. Each is screenshotted through
// the PAGES loop; these are the DOM invariants behind the pixels.
const DIRECTORY_PAGES = [
  '/nfl/',
  '/nfl/conferences/',
  '/nfl/conferences/nfc/',
  '/nfl/teams/',
  '/nfl/teams/dallas-cowboys/',
  '/ncaa/fbs/',
  '/ncaa/fcs/',
  '/ufl/',
];

test('every directory internal link and division anchor resolves', async ({ page }) => {
  const seen = new Set();
  for (const path of DIRECTORY_PAGES) {
    await page.goto(path);
    const siteOrigin = new URL(page.url()).origin;
    const hrefs = await page.$$eval('a[href]', (els) =>
      els.map((el) => el.getAttribute('href')).filter((h) => h && !h.startsWith('mailto:')));
    for (const href of hrefs) {
      const url = new URL(href, siteOrigin + '/');
      if (url.origin !== siteOrigin) continue; // off-site by design (publishers)
      const key = url.pathname + url.hash;
      if (seen.has(key)) continue;
      seen.add(key);
      const resp = await page.request.get(url.href);
      expect(resp.status(), `${path} links to ${url.pathname}`).toBe(200);
      const body = await resp.text();
      if (url.hash) {
        expect(body, `${url.pathname} has no element id ${url.hash.slice(1)}`).toContain(
          `id="${url.hash.slice(1)}"`,
        );
      }
    }
  }
});

test.describe('conference cards', () => {
  test('one card per conference with its team count, division count and anchors', async ({ page }) => {
    await page.goto('/nfl/conferences/');
    const cards = page.locator('.conference-cards > li.conference-card');
    const count = await cards.count();
    expect(count).toBeGreaterThan(0);
    await expect(page.locator('.conference-cards')).toHaveAttribute('data-cards', String(count));

    let totalTeams = 0;
    for (let i = 0; i < count; i++) {
      const card = cards.nth(i);
      const conf = await card.getAttribute('data-conference');
      const teams = Number(await card.getAttribute('data-teams'));
      expect(conf, `card ${i} has no conference identity`).toBeTruthy();
      expect(teams, `card ${i} has no team count`).toBeGreaterThan(0);
      totalTeams += teams;
      await expect(card.locator('.conference-card-name a')).toHaveAttribute(
        'href',
        `/nfl/conferences/${conf}/`,
      );
      const meta = await card.locator('.conference-card-meta span').allTextContents();
      expect(meta[0]).toBe(`${teams} teams`);
      const divisions = Number(meta[1].match(/\d+/)?.[0] ?? Number.NaN);
      const divisionLinks = card.locator('.conference-card-divisions li a');
      expect(await divisionLinks.count(), `card ${conf} division count`).toBe(divisions);
      for (let d = 0; d < divisions; d++) {
        await expect(divisionLinks.nth(d)).toHaveAttribute(
          'href',
          new RegExp(`^/nfl/conferences/${conf}/#`),
        );
      }
    }

    // The cards account for the whole league directory.
    await page.goto('/nfl/teams/');
    const listed = await page.locator('[data-team-directory] .teams-link:visible').count();
    expect(totalTeams, 'conference cards do not account for every NFL team').toBe(listed);
  });

  test('card links receive a visible focus indicator', async ({ page }) => {
    await page.goto('/nfl/conferences/');
    const link = page.locator('.conference-card-name a').first();
    await link.focus();
    const outline = await link.evaluate((el) => {
      const s = getComputedStyle(el);
      return { width: parseFloat(s.outlineWidth), style: s.outlineStyle };
    });
    expect(outline.style).not.toBe('none');
    expect(outline.width).toBeGreaterThan(0);
  });
});

test.describe('division layout', () => {
  test('the conference page renders one anchored grid per division', async ({ page }) => {
    await page.goto('/nfl/conferences/nfc/');
    const groups = page.locator('.teams-division[data-team-group]');
    const count = await groups.count();
    expect(count).toBeGreaterThan(0);
    await expect(page.locator('.teams-divisions')).toHaveAttribute('data-divisions', String(count));
    for (let i = 0; i < count; i++) {
      const group = groups.nth(i);
      const id = await group.getAttribute('id');
      expect(id, `division group ${i} has no anchor`).toBeTruthy();
      const name = group.locator('.teams-division-name');
      await expect(name).toHaveCount(1);
      await expect(name).toHaveAttribute('id', `${id}-name`);
      await expect(group).toHaveAttribute('aria-labelledby', `${id}-name`);
      expect(await group.locator('a[href^="/nfl/teams/"]').count()).toBeGreaterThan(0);
    }
  });
});

test.describe('FBS and FCS hierarchy', () => {
  test('each subdivision directory lists only its own conferences', async ({ page }) => {
    await page.goto('/ncaa/fbs/');
    expect(await page.locator('a[href^="/ncaa/fbs/conferences/"]').count()).toBeGreaterThan(0);
    expect(await page.locator('a[href^="/ncaa/fcs/conferences/"]').count()).toBe(0);

    await page.goto('/ncaa/fcs/');
    expect(await page.locator('a[href^="/ncaa/fcs/conferences/"]').count()).toBeGreaterThan(0);
    expect(await page.locator('a[href^="/ncaa/fbs/conferences/"]').count()).toBe(0);

    // The umbrella page points at both subdivisions.
    await page.goto('/ncaa/');
    await expect(page.locator('a[href="/ncaa/fbs/"]').first()).toBeVisible();
    await expect(page.locator('a[href="/ncaa/fcs/"]').first()).toBeVisible();
  });

  test('a league without stories says so instead of rendering an empty grid', async ({ page }) => {
    // The visual fixture (issue #593) carries one story in most leagues;
    // FCS stays story-less, so its directory reads its reviewed empty
    // state while the leagues with stories render their grids.
    await page.goto('/ncaa/fcs/');
    await expect(page.locator('h2[id$="-empty-heading"]').first()).toBeVisible();
    for (const path of ['/ncaa/', '/ncaa/fbs/', '/ufl/']) {
      await page.goto(path);
      await expect(page.locator('h2[id$="-empty-heading"]').first()).toBeHidden();
    }
  });
});

test.describe('breadcrumbs', () => {
  for (const path of ['/nfl/', '/nfl/conferences/nfc/', '/nfl/teams/', '/nfl/teams/dallas-cowboys/']) {
    test(`${path} says where it sits`, async ({ page }) => {
      await page.goto(path);
      const trail = page.locator('nav[aria-label="Breadcrumb"] ol');
      await expect(trail).toHaveCount(1);
      await expect(trail.locator('a').first()).toHaveAttribute('href', '/');
      const current = trail.locator('li[aria-current="page"]');
      await expect(current).toHaveCount(1);
      expect((await current.textContent()).trim().length).toBeGreaterThan(0);
    });
  }
});

test('the feed status directory accounts for disabled and quiet feeds', async ({ page }) => {
  // The fixture carries a disabled feed and a quiet one; both states must
  // stay visible in the status directory table (issue #407 / UX-08
  // counterpart; the /sources/ directory words the same state "Paused").
  await page.goto('/status/feeds/');
  await expect(page.getByText('Disabled').first()).toBeVisible();
  await expect(page.getByText('No updates').first()).toBeVisible();
});