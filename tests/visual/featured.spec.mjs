// Top-story rotator regression (issue #562 / HS-RD-05). The homepage opens
// on one featured story instead of a slogan and stacked highlight cards: a
// split slide (52% photo, text to the right), a TOP STORY label, manual
// previous/next controls with a position readout, never autoplay. The
// rotator's stories stay out of the ranked feed and the sidebar; below
// 720px of content width the slide stacks; text-only stories render no
// empty image frame; without JavaScript every slide stays visible with the
// controls hidden. Screenshot baselines live in visual.spec.mjs.
import { test, expect } from '@playwright/test';
import { routeLogos } from './pages.mjs';

test.beforeEach(async ({ page }) => { await routeLogos(page); });

// The committed visual fixture has seven stories, so the rotator holds its
// capped maximum of four slides.
const SLIDES = 4;

const probe = (page) =>
  page.evaluate(() => {
    const root = document.querySelector('[data-featured-rotator]');
    if (!root) return null;
    const slides = [...root.querySelectorAll('[data-featured-slide]')];
    const controls = root.querySelector('[data-featured-controls]');
    const position = root.querySelector('[data-featured-position]');
    const visible = slides.findIndex((s) => !s.hidden);
    const slide = slides[visible];
    const media = slide?.querySelector('.story-media');
    return {
      slides: slides.length,
      visible,
      controlsHidden: controls ? controls.hidden : null,
      position: position ? position.textContent.trim() : null,
      status: controls?.querySelector('[role="status"]') ? 'status' : null,
      hasMedia: !!media,
      mediaRatio: media && slide ? media.getBoundingClientRect().width / slide.getBoundingClientRect().width : 0,
      titleSize: slide ? parseFloat(getComputedStyle(slide.querySelector('.featured-title')).fontSize) : 0,
      label: slide?.querySelector('.featured-label')?.textContent?.trim() ?? null,
      eager: slide?.querySelector('img')?.getAttribute('loading') ?? null,
      ids: slides.map((s) => s.getAttribute('data-story')),
    };
  });

test('desktop: one split slide with photo, TOP STORY label, right-hand attribution', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');

  const state = await probe(page);
  expect(state, 'the homepage must render the rotator').not.toBeNull();
  expect(state.slides, 'the fixture has seven stories; the rotator caps at four').toBe(SLIDES);
  expect(state.visible, 'the rotator opens on the first slide').toBe(0);
  expect(state.controlsHidden, 'the script reveals the controls').toBe(false);
  expect(state.position, 'the position readout shows the current slide').toBe(`1 / ${SLIDES}`);
  expect(state.status, 'the readout must be a polite status region').toBe('status');
  expect(state.hasMedia, 'the lead fixture story carries a photo').toBe(true);
  expect(state.mediaRatio, 'the photo is the 52% split column').toBeGreaterThan(0.45);
  expect(state.mediaRatio, 'the photo is the 52% split column').toBeLessThan(0.58);
  expect(state.titleSize, 'the headline must stay within 27-44px').toBeGreaterThanOrEqual(27);
  expect(state.titleSize, 'the headline must stay within 27-44px').toBeLessThanOrEqual(44);
  expect(state.label, 'every slide is labelled as the top story').toBe('Top story');
  expect(state.eager, 'only the lead photograph loads eagerly').toBe('eager');

  // Only one slide is on screen at a time; the others stay in the DOM.
  const shown = await page.evaluate(() =>
    [...document.querySelectorAll('[data-featured-slide]')].filter((s) => s.offsetParent !== null).length,
  );
  expect(shown, 'the rotator shows one slide at a time').toBe(1);
});

test('text-only stories render no empty image frame', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');

  // Advance to the last fixture slide, a text-only story.
  const last = await page.evaluate(() => {
    const slides = [...document.querySelectorAll('[data-featured-slide]')];
    return slides.findIndex((s) => !s.querySelector('.story-media'));
  });
  expect(last, 'the fixture must exercise a text-only slide').toBeGreaterThan(0);
  await page.evaluate((index) => {
    const root = document.querySelector('[data-featured-rotator]');
    const next = root.querySelector('[data-featured-next]');
    const start = [...root.querySelectorAll('[data-featured-slide]')].findIndex((s) => !s.hidden);
    for (let i = start; i < index; i += 1) next.click();
  }, last);
  const state = await probe(page);
  expect(state.visible, 'the manual navigation reaches the text-only slide').toBe(last);
  expect(state.hasMedia, 'a text-only slide must not reserve an image frame').toBe(false);
});

test('manual navigation: next, previous, wrap-around and arrow keys', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');

  await page.click('[data-featured-next]');
  expect((await probe(page)).position, 'next advances the position').toBe(`2 / ${SLIDES}`);

  await page.click('[data-featured-prev]');
  expect((await probe(page)).position, 'previous returns to the lead').toBe(`1 / ${SLIDES}`);

  // Wraps around at both ends.
  await page.evaluate(() => {
    document.querySelector('[data-featured-rotator] [data-featured-prev]').click();
  });
  expect((await probe(page)).position, 'previous wraps to the last slide').toBe(`${SLIDES} / ${SLIDES}`);
  await page.click('[data-featured-next]');
  expect((await probe(page)).position, 'next wraps to the lead').toBe(`1 / ${SLIDES}`);

  // Arrow keys work while a control has focus; focus stays put.
  await page.focus('[data-featured-next]');
  await page.keyboard.press('ArrowRight');
  expect((await probe(page)).position, 'ArrowRight advances').toBe(`2 / ${SLIDES}`);
  await expect(page.locator('[data-featured-next]')).toBeFocused();
  await page.keyboard.press('ArrowLeft');
  expect((await probe(page)).position, 'ArrowLeft returns').toBe(`1 / ${SLIDES}`);
});

test('the rotator never autoplays', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  await page.waitForTimeout(1600);
  const state = await probe(page);
  expect(state.visible, 'nothing advances without a click').toBe(0);
  expect(state.position).toBe(`1 / ${SLIDES}`);
});

test('the rotator stories stay out of the ranked feed and the sidebar', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');

  const overlap = await page.evaluate(() => {
    const rotator = new Set([...document.querySelectorAll('[data-featured-slide]')].map((s) => s.getAttribute('data-story')));
    const elsewhere = [...document.querySelectorAll('.story-grid [data-story], .home-sidebar [data-story]')]
      .map((el) => el.getAttribute('data-story'));
    return elsewhere.filter((id) => rotator.has(id));
  });
  expect(overlap, 'a rotator story must not repeat below it').toEqual([]);
  // And the feed still renders: the fixture has stories beyond the slides.
  const feed = await page.locator('.story-grid [data-story]').count();
  expect(feed, 'the ranked feed must still render the remaining stories').toBeGreaterThan(0);
});

test('below 720px of content width the slide stacks photo over text', async ({ page }) => {
  await page.setViewportSize({ width: 800, height: 900 });
  await page.goto('/');

  const geo = await page.evaluate(() => {
    const slide = [...document.querySelectorAll('[data-featured-slide]')].find((s) => !s.hidden);
    const media = slide.querySelector('.story-media');
    const text = slide.querySelector('.featured-text');
    return {
      mediaTop: media.getBoundingClientRect().top,
      textTop: text.getBoundingClientRect().top,
      feedWidth: document.querySelector('.home-feed').getBoundingClientRect().width,
      sameColumn: Math.abs(media.getBoundingClientRect().left - text.getBoundingClientRect().left) < 2,
    };
  });
  expect(geo.feedWidth, 'the content column is below the stacking width').toBeLessThan(720);
  expect(geo.mediaTop, 'the photo stacks above the text').toBeLessThan(geo.textTop);
  expect(geo.sameColumn, 'the stacked slide is one column').toBe(true);
});

test.describe('no JavaScript', () => {
  test.use({ javaScriptEnabled: false });

  test('every slide stays visible, the controls stay hidden', async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto('/');

    const state = await page.evaluate(() => {
      const root = document.querySelector('[data-featured-rotator]');
      const controls = root.querySelector('[data-featured-controls]');
      return {
        visibleSlides: [...root.querySelectorAll('[data-featured-slide]')].filter((s) => s.offsetParent !== null).length,
        controlsShown: !!controls && !controls.hidden && controls.offsetParent !== null,
        position: root.querySelector('[data-featured-position]')?.textContent?.trim() ?? null,
      };
    });
    expect(state.visibleSlides, 'without the script every slide renders in order').toBe(SLIDES);
    expect(state.controlsShown, 'navigation without the script would be dead').toBe(false);
    expect(state.position, 'the static page still tells how many stories are up').toBe(`1 / ${SLIDES}`);
  });
});