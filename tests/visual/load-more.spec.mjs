// Load more on paginated HTML (issue #568 / HS-RD-11). The visual
// fixture is too small to paginate, so this spec serves crafted pages
// through route interception and loads the real assets/js/load-more.js
// into them. Coverage: the button replacing the pager's next link, the
// appended entries and status text, the history states (Back truncates
// and restores the reading position, Forward re-appends), the exhausted
// state and the fallback link when a fetch fails. Without JavaScript
// the server-rendered pager links keep working untouched.
import { test, expect } from '@playwright/test';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';

const HERE = dirname(fileURLToPath(import.meta.url));
const SCRIPT = readFileSync(join(HERE, '..', '..', 'web', 'assets', 'js', 'load-more.js'), 'utf8');

const pageHtml = (items, { next, page, total }) => `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><title>Pager fixture</title>
<style>body { margin: 0; } .story-card { height: 220px; }</style>
</head>
<body>
<main>
  <h1>Fixture list</h1>
  <div class="list-grid">
    ${items.map((t) => `<article class="story-card" data-story="${t}"><h2 class="story-title"><a href="/stories/${t}/">${t}</a></h2></article>`).join('\n    ')}
  </div>
  <nav class="pager" aria-label="Fixture pages">
    <span class="pager-status">Page ${page} of ${total}</span>
    ${next ? `<a class="pager-link" href="${next}" rel="next">Older stories</a>` : ''}
  </nav>
</main>
</body></html>`;

const PAGES = {
  '/fixture-list/': pageHtml(['one', 'two', 'three', 'four'], { next: '/fixture-page-2/', page: 1, total: 9 }),
  '/fixture-page-2/': pageHtml(['five', 'six', 'seven'], { next: '/fixture-page-3/', page: 2, total: 9 }),
  '/fixture-page-3/': pageHtml(['eight', 'nine'], { page: 3, total: 9 }),
};

// serve the crafted pages, optionally failing one fetch
async function setup(page, { failNext = null } = {}) {
  await page.route('**/fixture-list/', (route) => route.fulfill({ contentType: 'text/html', body: PAGES['/fixture-list/'] }));
  await page.route('**/fixture-page-2/', (route) => {
    if (failNext === '/fixture-page-2/') return route.abort();
    return route.fulfill({ contentType: 'text/html', body: PAGES['/fixture-page-2/'] });
  });
  await page.route('**/fixture-page-3/', (route) => route.fulfill({ contentType: 'text/html', body: PAGES['/fixture-page-3/'] }));
  await page.goto('http://127.0.0.1:4173/fixture-list/');
  if (failNext) await page.reload();
  await page.addScriptTag({ content: SCRIPT });
}

const titles = (page) => page.locator('.list-grid .story-title a').allTextContents();
const status = (page) => page.locator('.pager-status').textContent();
// dispatchEvent, not click(): a real click would first scroll the button
// into view, which moves the very scroll position under test.
const press = (page) => page.locator('button[data-load-more]').dispatchEvent('click');

test.describe('Load more', () => {
  test('replaces the next link with a button and appends the next page', async ({ page }) => {
    await setup(page);
    const button = page.locator('button[data-load-more]');
    await expect(button).toBeVisible();
    await expect(button).toHaveText('Load more');
    await expect(page.locator('a[rel="next"]')).toHaveCount(0);
    await press(page);
    await expect(button).toHaveText('Load more');
    expect(await titles(page)).toEqual(['one', 'two', 'three', 'four', 'five', 'six', 'seven']);
    expect(await status(page)).toContain('Showing 7 of 9 stories');
  });

  test('reaching the last page exhausts the button', async ({ page }) => {
    await setup(page);
    const button = page.locator('button[data-load-more]');
    await press(page);
    await press(page);
    await expect(button).toBeDisabled();
    await expect(button).toHaveText("That's everything");
    expect(await titles(page)).toEqual(['one', 'two', 'three', 'four', 'five', 'six', 'seven', 'eight', 'nine']);
  });

  test('Back truncates the appended pages and restores the reading position', async ({ page }) => {
    await setup(page);
    const button = page.locator('button[data-load-more]');
    await press(page);
    await expect(page).toHaveURL(/fixture-page-2/);
    // The reader scrolls while looking at the appended stories...
    await page.evaluate(() => window.scrollTo({ top: 400, behavior: 'instant' }));
    await press(page);
    await expect(page).toHaveURL(/fixture-page-3/);
    expect((await titles(page)).length).toBe(9);
    // ...then goes Back twice: the feed and the scroll position follow.
    await page.goBack();
    await expect(button).toBeEnabled();
    expect(await titles(page)).toEqual(['one', 'two', 'three', 'four', 'five', 'six', 'seven']);
    expect(await status(page)).toContain('Showing 7 of 9 stories');
    await expect.poll(() => page.evaluate(() => window.scrollY)).toBe(400);
    await page.goBack();
    expect(await titles(page)).toEqual(['one', 'two', 'three', 'four']);
    expect(await status(page)).toContain('Showing 4 of 9 stories');
  });

  test('Forward re-appends the pages without losing order', async ({ page }) => {
    await setup(page);
    const button = page.locator('button[data-load-more]');
    // Each press appends asynchronously and pushes a history entry only
    // once the fetch resolves: wait for the resulting URL before the next
    // press, and for the truncation before the next goBack. Back-to-back
    // presses or goBacks race the pending fetch/pushState and can reload
    // the document (dropping the injected script), which is not what this
    // test exercises.
    await press(page);
    await expect(page).toHaveURL(/fixture-page-2/);
    await press(page);
    await expect(page).toHaveURL(/fixture-page-3/);
    await page.goBack();
    await expect.poll(async () => (await titles(page)).length).toBe(7);
    await page.goBack();
    await expect(button).toBeEnabled();
    // Both appended blocks are gone: the feed is back to the server page.
    expect(await titles(page)).toEqual(['one', 'two', 'three', 'four']);
    await page.goForward();
    await expect(button).toBeEnabled();
    await expect.poll(async () => (await titles(page)).length).toBe(7);
    await page.goForward();
    await expect.poll(async () => (await titles(page)).length).toBe(9);
    expect((await titles(page)).slice(-2)).toEqual(['eight', 'nine']);
  });

  test('a failed fetch leaves a working page link', async ({ page }) => {
    await setup(page, { failNext: '/fixture-page-2/' });
    const button = page.locator('button[data-load-more]');
    await press(page);
    await expect(page.locator('a[rel="next"]')).toBeVisible();
    await expect(page.locator('a[rel="next"]')).toHaveText('Older stories');
    expect(await status(page)).toContain('Could not load more');
    // The fallback link still leads to the real page.
    await expect(page.locator('a[rel="next"]')).toHaveAttribute('href', '/fixture-page-2/');
  });

  test('without the script the server-rendered pager keeps working', async ({ browser }) => {
    const context = await browser.newContext({ javaScriptEnabled: false });
    const page = await context.newPage();
    await page.route('**/fixture-list/', (route) => route.fulfill({ contentType: 'text/html', body: PAGES['/fixture-list/'] }));
    await page.goto('http://127.0.0.1:4173/fixture-list/');
    const link = page.locator('a[rel="next"]');
    await expect(link).toHaveText('Older stories');
    await expect(link).toHaveAttribute('href', '/fixture-page-2/');
    await context.close();
  });
});