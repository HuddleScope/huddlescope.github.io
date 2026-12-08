// Team directory search and filters (issue #406 / UX-05) on the complete
// team directory: every team of conf/teams.yaml for the NFL, CFL and NCAA
// (FBS and FCS), built by scripts/team-directory-build.sh and served on
// DIRECTORY_PORT (playwright.config.mjs). Covers the no-JavaScript list,
// search, combined and dependent filters, FBS/FCS separation, empty
// groups and results, reset, preserved links, narrow screens,
// accessibility and the filtering time with the full NCAA directory.
import { test, expect } from '@playwright/test';
import AxeBuilder from '@axe-core/playwright';
import { DIRECTORY_PORT } from './playwright.config.mjs';

const BASE = `http://127.0.0.1:${DIRECTORY_PORT}`;
const WCAG_TAGS = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22a', 'wcag22aa'];

const teams = (page) => page.locator('[data-team-directory] [data-team]');
const visibleTeams = (page) => page.locator('[data-team-directory] [data-team]:not([hidden])');
const visibleNames = (page) => visibleTeams(page).locator('.teams-name').allTextContents();
const linkMap = (page) =>
  page.locator('[data-team-directory] [data-team]').evaluateAll((els) =>
    Object.fromEntries(els.map((el) => [el.querySelector('.teams-name').textContent, el.querySelector('a').getAttribute('href')])));

test.describe('without JavaScript', () => {
  test.use({ javaScriptEnabled: false });

  for (const path of ['/teams/', '/ncaa/teams/', '/nfl/teams/', '/cfl/teams/']) {
    test(`${path} lists every team and hides the controls`, async ({ page }) => {
      await page.goto(BASE + path);
      await expect(page.locator('form[data-team-filter]')).toBeHidden();
      await expect(page.locator('[data-team-filter-empty]')).toBeHidden();
      const total = await teams(page).count();
      expect(total).toBeGreaterThan(0);
      await expect(page.locator('[data-team-directory] .teams-link:visible')).toHaveCount(total);
    });
  }
});

test.describe('NCAA directory', () => {
  test.beforeEach(async ({ page }) => {
    await page.goto(BASE + '/ncaa/teams/');
    await expect(page.locator('form[data-team-filter]')).toBeVisible();
  });

  test('search finds names and abbreviations, ignoring case, accents and punctuation', async ({ page }) => {
    const total = await teams(page).count();
    await expect(page.locator('[data-team-filter-count]')).toHaveText(`${total} teams`);
    const search = page.getByLabel('Search teams', { exact: true });

    await search.fill('TEXAS Á&M');
    expect(await visibleNames(page)).toContain('Texas A&M Aggies');
    await search.fill('texas am');
    expect(await visibleNames(page)).toContain('Texas A&M Aggies');
    await search.fill('william and mary');
    expect(await visibleNames(page)).toEqual(['William & Mary Tribe']);
    await search.fill('tamu');
    const abbr = await visibleTeams(page).locator('.teams-abbr').allTextContents();
    expect(abbr.length).toBeGreaterThan(0);
    abbr.forEach((a) => expect(a.toLowerCase()).toContain('tamu'));
    await expect(page.locator('[data-team-filter-count]')).toHaveText(`Showing ${abbr.length} of ${total} teams`);
  });

  test('FBS and FCS filters never leak into each other', async ({ page }) => {
    const fbs = await page.locator('#ncaa-fbs-teams [data-team]').count();
    const fcs = await page.locator('#ncaa-fcs-teams [data-team]').count();
    const league = page.getByLabel('Subdivision', { exact: true });
    const conference = page.getByLabel('Conference', { exact: true });

    await league.selectOption({ label: 'FBS' });
    await expect(visibleTeams(page)).toHaveCount(fbs);
    await expect(page.locator('#ncaa-fcs-teams')).toBeHidden();
    await expect(page.locator('.subdivision-nav a[href="#ncaa-fcs-teams"]')).toBeHidden();
    // Dependent options: FBS conferences only.
    const fbsValues = await conference.locator('option').evaluateAll((os) => os.map((o) => o.value).filter(Boolean));
    expect(fbsValues.length).toBeGreaterThan(1);
    fbsValues.forEach((v) => expect(v).toMatch(/^ncaa-fbs\//));

    // Both subdivisions have independents with the same conference ID.
    await conference.selectOption('ncaa-fbs/independent');
    const independents = await page.locator('[data-team][data-conference="ncaa-fbs/independent"]').count();
    await expect(visibleTeams(page)).toHaveCount(independents);
    for (const el of await visibleTeams(page).all()) await expect(el).toHaveAttribute('data-league', 'ncaa-fbs');

    // Switching to FCS drops the FBS conference instead of leaking it.
    await league.selectOption({ label: 'FCS' });
    await expect(conference).toHaveValue('');
    await expect(visibleTeams(page)).toHaveCount(fcs);
    await expect(page.locator('#ncaa-fbs-teams')).toBeHidden();
    const fcsValues = await conference.locator('option').evaluateAll((os) => os.map((o) => o.value).filter(Boolean));
    fcsValues.forEach((v) => expect(v).toMatch(/^ncaa-fcs\//));
  });

  test('combined filters hide empty groups; reset restores every team', async ({ page }) => {
    const total = await teams(page).count();
    const before = await linkMap(page);
    const groups = await page.locator('[data-team-group]').count();

    await page.getByLabel('Conference', { exact: true }).selectOption({ label: 'Southeastern Conference' });
    await page.getByLabel('Search teams', { exact: true }).fill('tigers');
    const names = await visibleNames(page);
    expect(names.length).toBeGreaterThan(0);
    names.forEach((n) => expect(n).toMatch(/Tigers/));
    // Only the SEC block and its parents stay visible.
    for (const group of await page.locator('[data-team-group]:visible').all()) {
      expect(await group.locator('[data-team]:not([hidden])').count()).toBeGreaterThan(0);
    }
    await expect(page.locator('#ncaa-fcs-teams')).toBeHidden();
    // Destination links are unchanged.
    for (const el of await visibleTeams(page).all()) {
      const name = await el.locator('.teams-name').textContent();
      await expect(el.locator('a')).toHaveAttribute('href', before[name]);
    }

    await page.getByRole('button', { name: 'Clear' }).click();
    await expect(page.getByLabel('Search teams', { exact: true })).toHaveValue('');
    await expect(page.getByLabel('Conference', { exact: true })).toHaveValue('');
    await expect(visibleTeams(page)).toHaveCount(total);
    await expect(page.locator('[data-team-group]:visible')).toHaveCount(groups);
    await expect(page.locator('[data-team-filter-count]')).toHaveText(`${total} teams`);
    expect(await linkMap(page)).toEqual(before);
  });

  test('no results: an announced count and a visible empty state', async ({ page }) => {
    const total = await teams(page).count();
    await page.getByLabel('Search teams', { exact: true }).fill('zzzz no such team');
    await expect(visibleTeams(page)).toHaveCount(0);
    await expect(page.locator('[data-team-group]:visible')).toHaveCount(0);
    await expect(page.locator('[data-team-filter-empty]')).toBeVisible();
    await expect(page.getByRole('status')).toHaveText(`Showing 0 of ${total} teams`);
    const { violations } = await new AxeBuilder({ page }).withTags(WCAG_TAGS).analyze();
    expect(violations.map((v) => v.id)).toEqual([]);
  });

  test('keyboard: every control is reachable and usable', async ({ page }) => {
    await page.getByLabel('Search teams', { exact: true }).focus();
    await page.keyboard.type('montana');
    await expect(visibleTeams(page)).not.toHaveCount(0);
    await page.keyboard.press('Tab');
    await expect(page.getByLabel('Subdivision', { exact: true })).toBeFocused();
    await page.keyboard.press('Tab');
    await expect(page.getByLabel('Conference', { exact: true })).toBeFocused();
    await page.keyboard.press('Tab');
    await expect(page.getByRole('button', { name: 'Clear' })).toBeFocused();
    await page.keyboard.press('Enter');
    await expect(page.getByLabel('Search teams', { exact: true })).toHaveValue('');
    await expect(visibleTeams(page)).toHaveCount(await teams(page).count());
  });
});

test('all-football directory: league and conference filters stay scoped', async ({ page }) => {
  await page.goto(BASE + '/teams/');
  const league = page.getByLabel('League', { exact: true });
  const conference = page.getByLabel('Conference', { exact: true });

  await league.selectOption({ label: 'NCAA' });
  const ncaa = await page.locator('[data-team][data-league^="ncaa-"]').count();
  await expect(visibleTeams(page)).toHaveCount(ncaa);
  const groups = await conference.locator('optgroup').evaluateAll((gs) => gs.map((g) => g.label));
  expect(groups).toEqual(['NCAA FBS', 'NCAA FCS']);

  await league.selectOption({ label: 'CFL' });
  const cfl = await page.locator('[data-team][data-league="cfl"]').count();
  await expect(visibleTeams(page)).toHaveCount(cfl);
  // The CFL teams have no conference to choose.
  await expect(conference).toBeDisabled();

  await league.selectOption({ label: 'NFL' });
  await conference.selectOption({ label: 'American Football Conference' });
  await expect(visibleTeams(page)).toHaveCount(await page.locator('[data-team][data-conference="nfl/afc"]').count());
  await page.getByLabel('Search teams', { exact: true }).fill('KC');
  expect(await visibleNames(page)).toEqual(['Kansas City Chiefs']);
});

test('single-league directories: NFL conferences, CFL search only', async ({ page }) => {
  await page.goto(BASE + '/nfl/teams/');
  await expect(page.locator('[data-team-filter-league]')).toHaveCount(0);
  await page.getByLabel('Conference', { exact: true }).selectOption({ label: 'National Football Conference' });
  await expect(visibleTeams(page)).toHaveCount(16);
  await expect(page.locator('#nfl-afc')).toBeHidden();

  await page.goto(BASE + '/cfl/teams/');
  await expect(page.locator('select')).toHaveCount(0);
  await page.getByLabel('Search teams', { exact: true }).fill('lions');
  expect(await visibleNames(page)).toEqual(['BC Lions']);
});

test('narrow screens: controls fit and stay usable at 320px', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 800 });
  await page.goto(BASE + '/teams/');
  await page.getByLabel('Search teams', { exact: true }).fill('state');
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect(overflow).toBeLessThanOrEqual(0);
  for (const control of await page.locator('form[data-team-filter] input, form[data-team-filter] select, form[data-team-filter] button').all()) {
    const box = await control.boundingBox();
    expect(box.x).toBeGreaterThanOrEqual(0);
    expect(box.x + box.width).toBeLessThanOrEqual(320);
    expect(box.height).toBeGreaterThanOrEqual(24);
  }
});

for (const scheme of ['light', 'dark']) {
  test(`axe WCAG 2.2 AA with the controls shown, ${scheme} mode`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: scheme });
    for (const path of ['/teams/', '/ncaa/teams/']) {
      await page.goto(BASE + path);
      await page.getByLabel('Search teams', { exact: true }).fill('state');
      const { violations } = await new AxeBuilder({ page }).withTags(WCAG_TAGS).analyze();
      expect(violations.map((v) => `${path}: ${v.id}`)).toEqual([]);
    }
  });
}

test('responsiveness: filtering the complete directory stays fast', async ({ page }) => {
  await page.goto(BASE + '/teams/');
  const total = await teams(page).count();
  expect(total).toBeGreaterThan(250);
  // Time from the input event to the updated DOM (synchronous apply()),
  // worst of a few typical keystrokes and filter changes.
  const worst = await page.evaluate(() => {
    const search = document.querySelector('[data-team-filter-search]');
    const league = document.querySelector('[data-team-filter-league]');
    const times = [];
    const time = (fn) => { const t = performance.now(); fn(); document.body.offsetHeight; times.push(performance.now() - t); };
    for (const q of ['s', 'st', 'sta', 'stat', 'state', '']) {
      time(() => { search.value = q; search.dispatchEvent(new Event('input', { bubbles: true })); });
    }
    for (const v of ['ncaa', 'ncaa-fbs', 'ncaa-fcs', '']) {
      time(() => { league.value = v; league.dispatchEvent(new Event('change', { bubbles: true })); });
    }
    return Math.max(...times);
  });
  console.log(`team directory: ${total} teams, worst filter update ${worst.toFixed(1)} ms`);
  expect(worst).toBeLessThan(100);
});
