// Story search and the date archive (issue #33 / HS-033) against the
// deterministic fixture build (scripts/visual-build.sh): the paginated
// archive and /archive/ are the complete, no-JavaScript experience; the
// search form is a progressive enhancement that reads the precomputed
// public index at /search/index.json. Layout and accessibility coverage of
// both pages lives in visual.spec.mjs and a11y.spec.mjs through the PAGES
// entries, so this spec carries no screenshot baselines.
import { test, expect } from '@playwright/test';
import AxeBuilder from '@axe-core/playwright';

const WCAG_TAGS = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22a', 'wcag22aa'];

const form = (page) => page.locator('form[data-site-search]');
const input = (page) => page.locator('#site-search-input');
const status = (page) => page.locator('[data-site-search-status]');
const results = (page) => page.locator('[data-site-search-results] .site-search-result');
const resultTitles = async (page) => results(page).locator('a').allTextContents();
const storyCards = (page) => page.locator('.list-grid .story-card');

// The fixture has three stories, all published on 2026-11-20: the Cowboys
// trade (09:30), the Chiefs extension report (08:00) and the 49ers kicker
// signing (07:15).
const COWBOYS = 'Cowboys acquire Pro Bowl edge rusher in deadline trade with Jaguars';
const CHIEFS = 'Report: Chiefs and All-Pro quarterback agree to record-breaking five-year, $310 million contract extension that includes a no-trade clause, $250 million guaranteed and an option year — the richest deal in NFL history';

test.describe('without JavaScript', () => {
  test.use({ javaScriptEnabled: false });

  test('/stories/ lists every story and keeps the search form hidden', async ({ page }) => {
    await page.goto('/stories/');
    await expect(form(page)).toBeHidden();
    await expect(storyCards(page)).toHaveCount(10);
    await expect(page.locator('.page-note a[href="/archive/"]')).toHaveText('Browse the archives by month');
  });

  test('/archive/ groups the months and lists the stories without scripts', async ({ page }) => {
    await page.goto('/archive/');
    await expect(page.locator('.archive-year-title')).toHaveText(['2026']);
    await expect(page.locator('.archive-months a[href="/archive/2026-11/"]')).toHaveText('November 2026');
    await expect(page.locator('.archive-count')).toHaveText('10 stories');

    await page.goto('/archive/2026-11/');
    await expect(page.locator('h1')).toHaveText('November 2026');
    await expect(storyCards(page)).toHaveCount(10);
    // Newest first: the injury report (Nov 20) leads the month.
    await expect(storyCards(page).first().locator('.story-title a')).toHaveText('Week 12 injury report: three starters limited, one added to taxi');
  });
});

test.describe('search on /stories/', () => {
  test.beforeEach(async ({ page }) => {
    await page.goto('/stories/');
    // The one-line inline script revealed the form while parsing.
    await expect(form(page)).toBeVisible();
    await expect(results(page)).toHaveCount(0);
    await expect(status(page)).toHaveText('');
  });

  test('finds headlines ignoring case and never injects markup', async ({ page }) => {
    await input(page).fill('KICKER');
    await expect(results(page)).toHaveCount(1);
    const first = results(page).first();
    await expect(first.locator('a')).toHaveText('49ers sign kicker');
    await expect(first.locator('a')).toHaveAttribute('href', '/stories/49ers-sign-kicker/');
    await expect(first.locator('.site-search-result-month')).toHaveText('November 2026');
    await expect(status(page)).toHaveText('1 match for \u201cKICKER\u201d');
  });

  test('ranks word-start matches before substring matches', async ({ page }) => {
    // "pro" starts the word "Pro" in the Cowboys headline and only occurs
    // inside "All-Pro" in the Chiefs report, so the Cowboys rank first.
    await input(page).fill('pro');
    await expect(results(page)).toHaveCount(2);
    expect(await resultTitles(page)).toEqual([COWBOYS, CHIEFS]);
    await expect(status(page)).toHaveText('2 matches for \u201cpro\u201d');
  });

  test('says so when nothing matches and clears on an empty query', async ({ page }) => {
    await input(page).fill('zzz-nothing');
    await expect(status(page)).toHaveText('No matches for \u201czzz-nothing\u201d.');
    await expect(results(page)).toHaveCount(0);

    await input(page).fill('');
    await expect(status(page)).toHaveText('');
    await expect(results(page)).toHaveCount(0);
  });

  test('results stay accessible while shown', async ({ page }) => {
    await input(page).fill('cowboys');
    await expect(results(page)).toHaveCount(1);
    const { violations } = await new AxeBuilder({ page }).withTags(WCAG_TAGS).analyze();
    expect(violations.map((v) => `${v.id}: ${v.help}`)).toEqual([]);
  });
});

test.describe('the precomputed index', () => {
  test('carries public fields only, newest first', async ({ request }) => {
    const response = await request.get('/search/index.json');
    expect(response.ok()).toBeTruthy();
    expect(response.headers()['content-type']).toContain('application/json');
    const doc = await response.json();
    expect(doc.count).toBe(10);
    expect(doc.maxEntries).toBeGreaterThan(0);
    // Newest first: the Week 12 injury report (09:30) leads the month.
    expect(doc.entries.map((e) => e.s)).toEqual([
      'week-12-injury-report-three-starters-limited-one-added-to-taxi',
      'cowboys-acquire-pro-bowl-edge-rusher-in-deadline-trade-with-jaguars',
      'cfl-club-confirms-west-coast-road-trip-after-border-ruling',
      'league-confirms-two-additional-markets-for-the-next-season',
      'semifinal-matchup-sets-up-rematch-of-last-seasons-title-game',
      'report-chiefs-and-all-pro-quarterback-agree-to-record-breaking-five-year-310-million-contract-extension-that-includes-a-no-trade-clause-250-million-guaranteed-and-an-option-year-the-richest-deal-in',
      '49ers-sign-kicker',
      'rookie-rusher-answers-critics-with-career-best-142-yards',
      'trading-week-three-veteran-starters-courted-around-the-league',
      'schedule-note-contenders-face-four-road-games-in-five-weeks',
    ]);
    for (const entry of doc.entries) {
      // Issue #565 (HS-RD-08) adds the dialog chips at (publication
      // time), lg (league) and src (publisher); issue #567 (HS-RD-10)
      // adds i (the snapshot story ID the Saved bookmarks resolve).
      // Public fields only — never credentials or article bodies.
      expect(Object.keys(entry).sort()).toEqual(['at', 'i', 'lg', 'm', 's', 'src', 't']);
      expect(entry.i).toMatch(/^visual-/);
      expect(entry.m).toBe('2026-11');
    }
  });
});