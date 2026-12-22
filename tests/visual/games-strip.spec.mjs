// The league scoreboard strip (issue #640 / HS-045) against the
// deterministic fixture build (scripts/visual-build.sh). The strip is
// server-rendered from web/fixtures/games.json (the same shape
// `huddlescope games fetch` writes), so it works without JavaScript and
// no request is made for it at runtime. Coverage: the strip sits above the
// league's own content, its matchday label, the game states (scheduled /
// final / in) with scores and winner emphasis, registered teams linking to
// their team pages while unmatched names stay plain text, the
// not-a-live-dashboard note, no strip (never an empty titled section) on
// leagues the fixture has no matchday for, and the no-JavaScript path.
import { test, expect } from '@playwright/test';

const STRIP = '.games-strip';

test.describe('the league scoreboard strip', () => {
  test('renders above the league content with its matchday label', async ({ page }) => {
    await page.goto('/nfl/');
    const strip = page.locator(STRIP);
    await expect(strip).toHaveCount(1);
    await expect(strip).toHaveAttribute('data-league', 'nfl');
    await expect(strip.locator('.games-strip-week')).toHaveText('Week 16');
    await expect(strip.locator('h2')).toContainText('scoreboard');
    // The strip comes before the league's story sections in the flow: the
    // strip's own heading is the first on the page, the league news heading
    // the second.
    const stripBox = await strip.boundingBox();
    const news = page.locator('main .section-heading').nth(1);
    const newsBox = await news.boundingBox();
    expect(stripBox.y).toBeLessThan(newsBox.y);
  });

  test('shows the three game states with scores and the winner', async ({ page }) => {
    await page.goto('/nfl/');
    const rows = page.locator(`${STRIP} .game-row`);
    await expect(rows).toHaveCount(3);
    // Scheduled: no score, an explicit "vs" placeholder.
    const scheduled = page.locator('.game-row[data-game-state="scheduled"]');
    await expect(scheduled.locator('.game-score-vs')).toHaveText('vs');
    await expect(scheduled.locator('time')).toContainText('UTC');
    // Final: linked teams, both scores, the winner emphasized.
    const final = page.locator('.game-row[data-game-state="final"]');
    await expect(final.locator('.game-score')).toContainText('24');
    await expect(final.locator('.game-score')).toContainText('17');
    await expect(final.locator('.game-side-winner')).toHaveCount(1);
    // In progress: the detail line replaces the date.
    const live = page.locator('.game-row[data-game-state="in"]');
    await expect(live.locator('time')).toContainText('4th & 7');
  });

  test('links registered teams and leaves unmatched names plain', async ({ page }) => {
    await page.goto('/nfl/');
    const strip = page.locator(STRIP);
    // The fixture build ships the full team registry, so the projection's
    // registry slugs resolve: Detroit Lions, Kansas City Chiefs, 49ers and
    // Broncos link; Las Vegas Raiders and Buffalo Bills have no slug.
    await expect(strip.locator('a[href="/nfl/teams/detroit-lions/"]')).toHaveText('Detroit Lions');
    await expect(strip.locator('a[href="/nfl/teams/kansas-city-chiefs/"]')).toHaveText('Kansas City Chiefs');
    await expect(strip.locator('a[href="/nfl/teams/san-francisco-49ers/"]')).toHaveText('San Francisco 49ers');
    await expect(strip.locator('a[href="/nfl/teams/denver-broncos/"]')).toHaveText('Denver Broncos');
    await expect(strip.locator('.game-side', { hasText: 'Buffalo Bills' }).locator('a')).toHaveCount(0);
    await expect(strip.locator('.game-side', { hasText: 'Las Vegas Raiders' }).locator('a')).toHaveCount(0);
  });

  test('carries the source note and the not-a-live-dashboard disclaimer', async ({ page }) => {
    await page.goto('/nfl/');
    const note = page.locator(`${STRIP} .games-strip-note`);
    await expect(note).toContainText('ESPN (unofficial API)');
    await expect(note).toContainText('This is not a live or real-time dashboard.');
    await expect(note.locator('time')).toHaveAttribute('datetime', /T09:00:00Z/);
  });

  test('renders on the NCAA subdivision pages from the same file', async ({ page }) => {
    for (const [path, league] of [['/ncaa/fbs/', 'ncaa-fbs'], ['/ncaa/fcs/', 'ncaa-fcs']]) {
      await page.goto(path);
      const strip = page.locator(STRIP);
      await expect(strip).toHaveAttribute('data-league', league);
      await expect(strip.locator('.game-row').first()).toBeVisible();
    }
  });

  test('makes no request for the strip: it is server-rendered', async ({ page }) => {
    const external = [];
    page.on('request', (r) => {
      if (!r.url().startsWith('http://127.0.0.1') && !r.url().startsWith('data:')) external.push(r.url());
    });
    await page.goto('/nfl/');
    await expect(page.locator(STRIP)).toBeVisible();
    expect(external).toEqual([]);
  });

  test('renders without JavaScript', async ({ browser }) => {
    const context = await browser.newContext({ javaScriptEnabled: false });
    const page = await context.newPage();
    await page.goto('/nfl/');
    await expect(page.locator(STRIP)).toBeVisible();
    await expect(page.locator(`${STRIP} .game-row`)).toHaveCount(3);
    await context.close();
  });

  test('a league with no matchday renders no strip and no empty heading', async ({ page }) => {
    // The fixture's CFL entry has no matchday (production is in the same
    // state today: ESPN's CFL calendar is stale).
    await page.goto('/cfl/');
    await expect(page.locator(STRIP)).toHaveCount(0);
    await expect(page.locator('text=/scoreboard/i')).toHaveCount(0);
  });
});