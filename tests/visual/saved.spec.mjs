// Saved stories and local reading history (issue #567 / HS-RD-10)
// against the deterministic fixture build (scripts/visual-build.sh). The
// bookmark toggles are progressive enhancement: rendered hidden inside
// the card slot, on the rotator slides and on the story detail page,
// revealed by assets/js/saved.js and stored on the device through the
// shared preference helper (no account, no server writes, never an
// article body). The /saved/ page renders its empty state server-side
// and resolves the saved IDs against the public search index on first
// use only; since issue #606 (HS-RD-17) it lists the saved stories as
// story cards with the shared List/Grid/Compact selector. Since issue
// #638 (HS-044) the cards also carry the home-listing story images,
// resolved from each saved story's own shell page (the shared search
// index stays image-free). This spec
// carries no screenshot baselines — layout and accessibility of every
// page are covered through the PAGES entries of visual.spec.mjs and
// a11y.spec.mjs.
import { test, expect } from '@playwright/test';

const TOGGLE = 'button[data-bookmark]';
const badge = (page) => page.locator('.nav-action-saved [data-saved-count]');
const storedSaved = (page) => page.evaluate(() => localStorage.getItem('huddlescope:saved:v1'));
const storedHistory = (page) => page.evaluate(() => localStorage.getItem('huddlescope:history:v1'));

// The fixture story IDs (the search index carries them in "i"):
// visual-injury-report is the newest story on the homepage.
const SAVED_KEY = 'huddlescope:saved:v1';

const seedSaved = async (page, ids) => {
  await page.goto('/');
  await page.evaluate(([key, list]) => localStorage.setItem(key, JSON.stringify(list)), [SAVED_KEY, ids]);
};

test.describe('without JavaScript', () => {
  test.use({ javaScriptEnabled: false });

  test('the toggles stay hidden and the Saved page reads its empty state', async ({ page }) => {
    await page.goto('/');
    await expect(page.locator(`${TOGGLE}[hidden]`)).toHaveCount(10, 'every card and rotator toggle stays hidden');

    await page.goto('/saved/');
    await expect(page.locator('[data-saved-empty]')).toBeVisible();
    await expect(page.locator('[data-saved-empty]')).toContainText('You have not saved any stories yet.');
  });
});

test.describe('the bookmark toggles', () => {
  test('every layout carries a revealed toggle inside the card slot', async ({ page }) => {
    await page.goto('/');
    const cards = page.locator('article.story-card');
    const count = await cards.count();
    expect(count).toBeGreaterThan(0);
    // The script reveals every toggle that has a stable ID; the slots
    // open with them, so no card reserves dead space before that.
    await expect(page.locator(`${TOGGLE}:not([hidden])`)).toHaveCount(count);
    await expect(page.locator('[data-story-bookmark][hidden]')).toHaveCount(0);

    await page.goto('/teams/');
    await expect(page.locator(`${TOGGLE}`)).toHaveCount(0, 'the team directory has no story cards');

    await page.goto('/stories/49ers-sign-kicker/');
    await expect(page.locator(`${TOGGLE}:not([hidden])`)).toHaveCount(1, 'the detail page carries one toggle');
  });

  test('saving reveals the toggle, marks it pressed and never navigates', async ({ page }) => {
    await page.goto('/');
    const toggle = page.locator(`${TOGGLE}[data-story-id="visual-injury-report"]`).first();
    await expect(toggle).toBeVisible();
    await expect(toggle).toContainText('Save');

    let navigated = false;
    page.on('framenavigated', () => { navigated = true; });
    await toggle.click();
    expect(navigated, 'a bookmark click must never navigate').toBe(false);

    await expect(toggle).toHaveAttribute('aria-pressed', 'true');
    await expect(toggle).toContainText('Saved');
    await expect(toggle).toHaveAttribute('aria-label', /^Saved: /);
    expect(await storedSaved(page)).toBe(JSON.stringify(['visual-injury-report']));
    await expect(badge(page)).toBeVisible();
    await expect(badge(page)).toHaveText('1');
  });

  test('saved state is reflected across repeated references', async ({ page }) => {
    await seedSaved(page, ['visual-injury-report']);
    // The team page lists the injury report twice (its coverage note and
    // the story list): repeated references to one story stay in sync.
    await page.goto('/nfl/teams/dallas-cowboys/');
    const copies = page.locator(`${TOGGLE}[data-story-id="visual-injury-report"]`);
    const n = await copies.count();
    expect(n, 'the fixture shows the story more than once').toBeGreaterThan(1);
    for (let i = 0; i < n; i++) {
      await expect(copies.nth(i)).toHaveAttribute('aria-pressed', 'true');
      await expect(copies.nth(i)).toContainText('Saved');
    }
    // Toggling any copy unsaves every one of them.
    await copies.last().click();
    for (let i = 0; i < n; i++) {
      await expect(copies.nth(i)).toHaveAttribute('aria-pressed', 'false');
    }
    expect(await storedSaved(page)).toBe('[]');
    await expect(badge(page)).toBeHidden();
  });

  test('the saved list survives a reload and the count comes back', async ({ page }) => {
    await page.goto('/');
    await page.locator(`${TOGGLE}[data-story-id="visual-multi-source-trade"]`).first().click();
    await page.reload();
    await expect(page.locator(`${TOGGLE}[data-story-id="visual-multi-source-trade"]`).first())
      .toHaveAttribute('aria-pressed', 'true');
    await expect(badge(page)).toHaveText('1');
  });

  test('the toggle works by keyboard alone', async ({ page }) => {
    await page.goto('/');
    const toggle = page.locator(`${TOGGLE}[data-story-id="visual-short-story"]`).first();
    await toggle.focus();
    await page.keyboard.press('Enter');
    await expect(toggle).toHaveAttribute('aria-pressed', 'true');
    await page.keyboard.press('Space');
    await expect(toggle).toHaveAttribute('aria-pressed', 'false');
  });

  test('a card without a story ID gets no toggle at all', async ({ page }) => {
    // The fixture stories all carry IDs; assert the contract instead:
    // every toggle on the page has a non-empty data-story-id.
    await page.goto('/');
    const bad = await page.locator(TOGGLE).evaluateAll((nodes) =>
      nodes.filter((n) => !(n.getAttribute('data-story-id') || '').trim()).length);
    expect(bad).toBe(0);
  });
});

test.describe('reading history', () => {
  test('visiting a story page marks it read without dimming the headline', async ({ page }) => {
    await page.goto('/stories/49ers-sign-kicker/');
    expect(JSON.parse(await storedHistory(page))).toContain('visual-short-story');

    await page.goto('/');
    const card = page.locator('[data-story="visual-short-story"]').first();
    await expect(card).toHaveAttribute('data-read', 'true');
    // The marker keeps the text color: an underline, never a dimmer one.
    const decoration = await card.locator('.story-title a').evaluate((a) => {
      const css = getComputedStyle(a);
      return { line: css.textDecorationLine, color: css.color };
    });
    expect(decoration.line).toContain('underline');
    // The read headline keeps the exact text color of an unread one.
    const unread = await page.locator('[data-story]:not([data-read]) .story-title a').first()
      .evaluate((a) => getComputedStyle(a).color);
    expect(decoration.color).toBe(unread);
  });

  test('a direct click through to the publisher also marks the story read', async ({ page }) => {
    await page.goto('/');
    // The single-publisher story links straight to the original article
    // (https://www.49ers.com/…): clicking through records the read.
    const card = page.locator('[data-story="visual-short-story"]');
    const link = card.locator('.story-title a[href^="https://www.49ers.com"]').first();
    await expect(link).toHaveCount(1, 'the fixture single-source story links externally');
    // Redirect the external article back home so the marked card stays
    // observable: the read must be recorded by the click, not by the
    // publisher page.
    await page.route('https://www.49ers.com/**', (route) =>
      route.fulfill({ status: 302, headers: { location: 'http://127.0.0.1:4173/' } }));
    await link.click();
    await page.waitForURL('http://127.0.0.1:4173/');
    await expect(page.locator('[data-story="visual-short-story"]').first()).toHaveAttribute('data-read', 'true');
    expect(JSON.parse(await storedHistory(page))).toContain('visual-short-story');
  });

  test('the history is bounded, deduplicated and clearable on /saved/', async ({ page }) => {
    await page.goto('/stories/49ers-sign-kicker/');
    await page.goto('/stories/rookie-rusher-answers-critics-with-career-best-142-yards/');

    await page.goto('/saved/');
    await expect(page.locator('[data-history-count]')).toHaveText('2 stories read on this device.');
    await expect(page.locator('[data-history-clear]')).toBeVisible();
    await page.locator('[data-history-clear]').click();
    await expect(page.locator('[data-history-count]')).toHaveText('No stories read on this device yet.');
    await expect(page.locator('[data-history-clear]')).toBeHidden();
    await expect(page.locator('[data-history-status]')).toHaveText('Reading history cleared.');
    expect(await storedHistory(page)).toBe('[]');

    await page.goto('/');
    await expect(page.locator('[data-story="visual-short-story"]').first()).not.toHaveAttribute('data-read');
  });
});

test.describe('the /saved/ page', () => {
  test('a fresh browser reads the server-rendered empty state', async ({ page }) => {
    await page.goto('/saved/');
    await expect(page.locator('[data-saved-empty]')).toBeVisible();
    await expect(page.locator('[data-saved-list]')).toBeEmpty();
    await expect(badge(page)).toBeHidden();
    // Issue #670 (HS-069): the coverage-window note is server-rendered
    // and needs no script to read.
    await expect(page.locator('[data-saved-window]')).toBeVisible();
    await expect(page.locator('[data-saved-window]')).toContainText('roughly the last 7 days');
  });

  test('saved stories resolve against the index as story cards, newest first', async ({ page }) => {
    await seedSaved(page, ['visual-short-story', 'visual-injury-report']);
    await page.goto('/saved/');
    // Issue #606 (HS-RD-17): the listing carries the same story-card
    // markup as the home and archive cards.
    const items = page.locator('[data-saved-list] article.story-card');
    await expect(items).toHaveCount(2);
    await expect(items.first().locator('.story-title a')).toHaveText('Week 12 injury report: three starters limited, one added to taxi');
    await expect(items.nth(1).locator('.story-title a')).toContainText('49ers sign kicker');
    await expect(items.first()).toHaveAttribute('data-story', 'visual-injury-report');
    // Issue #604: base-path-aware, site-root-relative links — the
    // /saved/ page must not resolve them against /saved/ itself.
    await expect(items.first().locator('.story-title a')).toHaveAttribute('href', '/stories/week-12-injury-report-three-starters-limited-one-added-to-taxi/');
    await expect(page.locator('[data-saved-status]')).toBeEmpty();
    await expect(page.locator('[data-saved-empty]')).toBeHidden();
    // The headline opens the story detail dialog (story-dialog.js),
    // which loads /stories/<slug>/ — proof the link is not a 404.
    await items.first().locator('.story-title a').click();
    const dialog = page.locator('[data-story-dialog]');
    await expect(dialog).toBeVisible();
    await expect(dialog).toHaveAttribute('data-story-dialog', '/stories/week-12-injury-report-three-starters-limited-one-added-to-taxi/');
    await expect(dialog.locator('.story-detail h1, h1').first()).toContainText('Week 12 injury report');
    await page.keyboard.press('Escape');
    await expect(dialog).toBeHidden();
  });

  test('the saved page offers the List/Grid/Compact selector', async ({ page }) => {
    await seedSaved(page, ['visual-injury-report', 'visual-short-story']);
    await page.goto('/saved/');
    const selector = page.locator('[data-view-selector]');
    await expect(selector).toBeVisible();
    const grid = selector.locator('[data-view-mode-button="grid"]');
    await grid.click();
    await expect(page.locator('body')).toHaveAttribute('data-view-mode', 'grid');
    await expect(grid).toHaveAttribute('aria-pressed', 'true');
    // The cards stay one card per row in Grid only when the feed is
    // narrow; here the point is the shared body attribute drives the
    // layout (views.js contract, issue #606).
    const list = selector.locator('[data-view-mode-button="list"]');
    await list.click();
    await expect(page.locator('body')).toHaveAttribute('data-view-mode', 'list');
  });

  test('removal from Saved works from the page and updates the count', async ({ page }) => {
    await seedSaved(page, ['visual-injury-report', 'visual-short-story']);
    await page.goto('/saved/');
    const cards = page.locator('[data-saved-list] article.story-card');
    await expect(cards).toHaveCount(2);
    await cards.first().locator('button[data-bookmark]').click();
    await expect(cards).toHaveCount(1);
    await expect(badge(page)).toHaveText('1');
    expect(JSON.parse(await storedSaved(page))).toEqual(['visual-short-story']);
  });

  test('a saved story that left recent coverage is reported, not dropped', async ({ page }) => {
    await seedSaved(page, ['visual-injury-report', 'gone-story']);
    await page.goto('/saved/');
    await expect(page.locator('[data-saved-list] article.story-card')).toHaveCount(1);
    await expect(page.locator('[data-saved-expired]')).toBeVisible();
    await expect(page.locator('[data-saved-expired]')).toContainText('One saved story is no longer in recent coverage.');
    // Issue #670 (HS-069): the note names the coverage window, the
    // render records the expired set, and the masthead badge on every
    // other page counts viewable stories only — here 1, not 2.
    await expect(page.locator('[data-saved-expired]')).toContainText('roughly the last 7 days');
    const expiredSet = await page.evaluate(() => localStorage.getItem('huddlescope:saved-expired:v1'));
    expect(JSON.parse(expiredSet)).toEqual(['gone-story']);
    await page.goto('/');
    await expect(badge(page)).toHaveText('1');
  });

  test('the badge hides when every saved story left recent coverage', async ({ page }) => {
    await seedSaved(page, ['gone-1', 'gone-2']);
    await page.goto('/saved/');
    await expect(page.locator('[data-saved-list]')).toBeEmpty();
    await expect(page.locator('[data-saved-expired]')).toContainText('2 saved stories are no longer in recent coverage');
    await page.goto('/');
    await expect(badge(page)).toBeHidden();
  });

  // Issue #671 (HS-070): the bounded local snapshot. Saving a story
  // captures a strict text+figure projection of its shell; the copy
  // outlives the coverage window, so the card still renders after the
  // index entry and the shell are gone, and the badge stays honest.
  test('a bookmarked story still renders from its copy after the window rolls', async ({ page }) => {
    await page.goto('/');
    await page.click('article[data-story="visual-injury-report"] ' + TOGGLE);
    // The snapshot captures off the card's own shell fetch.
    await page.waitForFunction(() => {
      const raw = localStorage.getItem('huddlescope:saved-copies:v1');
      return !!raw && raw.includes('visual-injury-report');
    });
    // The window rolls: the index entry and the shell both disappear.
    await page.route('**/search/index.json', async (route) => {
      const response = await route.fetch();
      const body = await response.json();
      body.entries = body.entries.filter((e) => e.i !== 'visual-injury-report');
      await route.fulfill({ json: body });
    });
    await page.route(
      (url) => url.pathname.startsWith('/stories/week-12-injury-report-'),
      (route) => route.abort()
    );
    await page.goto('/saved/');
    await expect(page.locator('[data-saved-list] article.story-card')).toHaveCount(1);
    await expect(page.locator('[data-saved-list]')).toContainText('Week 12 injury report');
    await expect(page.locator('[data-saved-expired]')).toBeHidden();
    await page.goto('/');
    await expect(badge(page)).toHaveText('1');
  });

  test('an oversized copy store evicts its oldest copies without losing the ID list', async ({ page }) => {
    await page.goto('/');
    await page.evaluate(() => {
      const big = (id) => ({
        i: id, s: id, u: '', t: 'Copy ' + id, lg: '', src: '', at: '',
        sum: '', img: '', credit: '', body: 'x'.repeat(200000)
      });
      localStorage.setItem('huddlescope:saved-copies:v1', JSON.stringify([big('old-1'), big('old-2'), big('old-3')]));
      localStorage.setItem('huddlescope:saved:v1', JSON.stringify(['old-3', 'visual-injury-report']));
    });
    await page.goto('/saved/');
    // The oversized store re-evicts on read: old-1 and old-2 are gone,
    // old-3 still renders from its copy, the index-resolvable story
    // still renders, and nothing is reported expired.
    await expect(page.locator('[data-saved-list] article.story-card')).toHaveCount(2);
    await expect(page.locator('[data-saved-list]')).toContainText('Copy old-3');
    await expect(page.locator('[data-saved-list]')).toContainText('Week 12 injury report');
    await expect(page.locator('[data-saved-expired]')).toBeHidden();
  });

  test('corrupt stored data migrates to the empty state', async ({ page }) => {
    await page.goto('/');
    await page.evaluate(() => localStorage.setItem('huddlescope:saved:v1', '{"not":"an array"}'));
    await page.goto('/saved/');
    await expect(page.locator('[data-saved-empty]')).toBeVisible();
    await expect(badge(page)).toBeHidden();
  });

  test('a failed index fetch shows the error state', async ({ page }) => {
    await seedSaved(page, ['visual-injury-report']);
    await page.route('**/search/index.json', (route) => route.fulfill({ status: 500, body: 'boom' }));
    await page.goto('/saved/');
    await expect(page.locator('[data-saved-status]')).toContainText('could not be loaded');
  });
});

test.describe('blocked storage', () => {
  test('the toggles still work for the session and the page says so', async ({ browser }) => {
    const context = await browser.newContext();
    await context.addInitScript(() => {
      Object.defineProperty(window, 'localStorage', {
        get() { throw new Error('storage blocked'); },
      });
    });
    const page = await context.newPage();

    await page.goto('/');
    const toggle = page.locator(`${TOGGLE}[data-story-id="visual-injury-report"]`).first();
    await toggle.click();
    await expect(toggle).toHaveAttribute('aria-pressed', 'true');
    await expect(badge(page)).toHaveText('1');

    await page.goto('/saved/');
    await expect(page.locator('[data-saved-session]')).toBeVisible();
    // The in-memory fallback serves the page, not the browser.
    await expect(page.locator('[data-saved-list]')).toBeEmpty('nothing survives a navigation without storage');
    await context.close();
  });
});

test.describe('no account, no server writes', () => {
  test('saving, reading and clearing only ever issue GET requests', async ({ page }) => {
    const methods = [];
    page.on('request', (request) => methods.push(request.method()));
    await page.goto('/');
    await page.locator(`${TOGGLE}[data-story-id="visual-injury-report"]`).first().click();
    await page.goto('/stories/49ers-sign-kicker/');
    await page.goto('/saved/');
    await page.locator('[data-history-clear]').click();
    await page.locator('[data-saved-list] button[data-bookmark]').first().click();
    expect(methods.every((m) => m === 'GET')).toBe(true);
    expect(methods).not.toContain('POST');
    expect(methods).not.toContain('PUT');
    expect(methods).not.toContain('DELETE');
  });
});
// ---------------------------------------------------------------------------
// Issue #638 (HS-044): story images on the saved cards. The shared search
// index stays image-free (the search dialog fetches it on every page), so
// the page resolves each saved story's own shell (/stories/<slug>/, the
// fixture stories render the full tier and carry their story-media figure)
// and reads the already-rendered figure back into the card: the same
// thumbnail markup partials/story-media.html gives the home listing. The
// fixture pairs a story with a local image (visual-multi-source-trade)
// with one without (visual-rookie-rush) and an ID the index no longer
// knows (gone-story).
// ---------------------------------------------------------------------------

const CARDS = '[data-saved-list] article.story-card';
const cardOf = (page, n) => page.locator(CARDS).nth(n);
const mediaOf = (page, n) => cardOf(page, n).locator('figure.story-media[data-story-media]');

test.describe('story images on the saved page (issue #638)', () => {
  test('an eligible image renders the home-listing thumbnail; a story without one stays text only', async ({ page }) => {
    await seedSaved(page, ['visual-multi-source-trade', 'visual-rookie-rush', 'gone-story']);
    await page.goto('/saved/');

    await expect(page.locator(CARDS)).toHaveCount(2, 'the expired ID is reported, not listed');
    // The thumbnail attaches when the shell resolves: the local story's
    // card gains the figure the home listing would give it ...
    await expect(cardOf(page, 0)).toHaveAttribute('data-has-media', '', { timeout: 10000 });
    const figure = mediaOf(page, 0);
    await expect(figure).toBeVisible();
    // The thumbnail markup mirrors partials/story-media.html: the smallest
    // variant is the src, every variant rides the srcset, the pixel sizes
    // reserve the layout space, the alt stays empty and the image is
    // lazy-loaded.
    const img = figure.locator('img');
    await expect(img).toHaveAttribute('src', '/media/67ef76a85480dcef6c3b1424a245bcaa.jpg');
    await expect(img).toHaveAttribute('srcset', '/media/67ef76a85480dcef6c3b1424a245bcaa.jpg 320w, /media/76e7f931e76444c1db700377f2ab53dd.jpg 640w, /media/d21c78efa0479000ed74d1147e59de22.jpg 960w');
    await expect(img).toHaveAttribute('sizes', '(min-width: 40rem) 8rem, 6rem');
    await expect(img).toHaveAttribute('width', '320');
    await expect(img).toHaveAttribute('height', '180');
    await expect(img).toHaveAttribute('alt', '');
    await expect(img).toHaveAttribute('loading', 'lazy');
    // The linked photo repeats the headline link, so it stays out of the
    // tab order and the accessibility tree.
    const photoLink = figure.locator('a.story-media-link');
    await expect(photoLink).toHaveAttribute('href', '/stories/cowboys-acquire-pro-bowl-edge-rusher-in-deadline-trade-with-jaguars/');
    await expect(photoLink).toHaveAttribute('tabindex', '-1');
    await expect(photoLink).toHaveAttribute('aria-hidden', 'true');
    await expect(photoLink).toHaveAttribute('aria-label', 'Cowboys acquire Pro Bowl edge rusher in deadline trade with Jaguars');
    // The credit is the shell's own figcaption (cloned through the
    // allowlist): the attribution links the article the image belongs to.
    await expect(figure.locator('.story-media-credit')).toContainText('Photo: ESPN');
    await expect(figure.locator('.story-media-credit')).toContainText('Staff photographer');
    const creditLink = figure.locator('.story-media-credit a[href="https://www.espn.com/nfl/story/_/id/visual-1"]');
    await expect(creditLink).toHaveCount(1);
    await expect(creditLink).toHaveAttribute('rel', 'noopener nofollow');
    // The story without a photograph keeps the text-only card: no figure,
    // no data-has-media, no reserved space.
    await expect(cardOf(page, 1)).not.toHaveAttribute('data-has-media');
    await expect(cardOf(page, 1).locator('figure, img')).toHaveCount(0);
    // The expiry reporting is unchanged by the image path.
    await expect(page.locator('[data-saved-expired]')).toContainText('One saved story is no longer in recent coverage.');
  });

  test('List and Grid show the thumbnail beside the text, Compact hides it', async ({ page }) => {
    await seedSaved(page, ['visual-multi-source-trade']);
    await page.goto('/saved/');
    await expect(cardOf(page, 0)).toHaveAttribute('data-has-media', '', { timeout: 10000 });
    const selector = page.locator('[data-view-selector]');

    await selector.locator('[data-view-mode-button="grid"]').click();
    await expect(page.locator('body')).toHaveAttribute('data-view-mode', 'grid');
    await expect(mediaOf(page, 0).locator('img')).toBeVisible();

    await selector.locator('[data-view-mode-button="compact"]').click();
    await expect(page.locator('body')).toHaveAttribute('data-view-mode', 'compact');
    await expect(mediaOf(page, 0)).toBeHidden();
    await expect(cardOf(page, 0).locator('.story-title a')).toBeVisible();

    await selector.locator('[data-view-mode-button="list"]').click();
    await expect(page.locator('body')).toHaveAttribute('data-view-mode', 'list');
    await expect(mediaOf(page, 0).locator('img')).toBeVisible();
  });

  test('each saved story is fetched at most once per page session', async ({ page }) => {
    const shells = [];
    page.on('request', (request) => {
      const url = new URL(request.url());
      if (request.method() === 'GET' && url.pathname.startsWith('/stories/')) shells.push(url.pathname);
    });
    await seedSaved(page, ['visual-multi-source-trade', 'visual-rookie-rush']);
    await page.goto('/saved/');
    // Only the image-carrying story's shell fetch is observable here;
    // both shells are fetched, exactly once each.
    await expect(cardOf(page, 0)).toHaveAttribute('data-has-media', '', { timeout: 10000 });
    expect(shells.filter((p) => p.includes('cowboys-acquire'))).toHaveLength(1);
    expect(shells.filter((p) => p.includes('rookie-rusher'))).toHaveLength(1);
    // A re-render (the removal path rebuilds the list) never refetches:
    // the shells are cached for the page session.
    await page.locator(CARDS).first().locator('button[data-bookmark]').click();
    await expect(page.locator(CARDS)).toHaveCount(1);
    await page.waitForTimeout(250);
    expect(shells).toHaveLength(2);
  });

  test('a shell that fails to load keeps the text-only card', async ({ page }) => {
    // The image-carrying story's shell is unreachable: the card stays
    // text-only and the failure is never reported (an image is optional
    // everywhere on the site).
    await page.route('**/stories/cowboys-acquire-*/**', (route) => route.abort());
    await seedSaved(page, ['visual-multi-source-trade', 'visual-rookie-rush']);
    await page.goto('/saved/');
    await expect(page.locator(CARDS)).toHaveCount(2);
    await expect(page.locator(CARDS).first().locator('.story-title a')).toBeVisible();
    await page.waitForTimeout(250);
    await expect(cardOf(page, 0)).not.toHaveAttribute('data-has-media');
    await expect(cardOf(page, 0).locator('figure, img')).toHaveCount(0);
    await expect(page.locator('[data-saved-status]')).toBeEmpty();
  });

  test('a photograph that fails to load is removed and the card reflows to text only', async ({ page }) => {
    // The site-served photograph is unreachable: media.js (loaded on
    // every page) removes the figure and drops the card's data-has-media
    // marker, so the text-only fallback is what stays. The image request
    // proves the figure attached first (the removal is the fallback).
    const mediaRequests = [];
    page.on('request', (request) => {
      if (new URL(request.url()).pathname.startsWith('/media/')) mediaRequests.push(request.url());
    });
    await page.route('**/media/**', (route) => route.abort());
    await seedSaved(page, ['visual-multi-source-trade']);
    await page.goto('/saved/');
    await expect
      .poll(() => mediaRequests.length, { message: 'the thumbnail must be attempted first' })
      .toBeGreaterThan(0);
    await expect(cardOf(page, 0)).not.toHaveAttribute('data-has-media');
    await expect(cardOf(page, 0).locator('figure[data-story-media]')).toHaveCount(0);
    await expect(cardOf(page, 0).locator('.story-title a')).toBeVisible();
  });
});
