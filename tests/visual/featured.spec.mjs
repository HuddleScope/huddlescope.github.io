// Top-story rotator regression (issues #562 / HS-RD-05, #593 / HS-RD-15).
// The homepage opens on the league highlights: one story per enabled league
// (the committed visual fixture ships NFL, NCAA, CFL and UFL stories), a
// split slide with a 52% photo for the lead, a TOP STORY label, the
// assigned league label, previous/next controls, a Pause/Play control and a
// position readout that is plain text — an automatic advance must never
// trigger a screen-reader announcement. The rotation advances every 5000 ms
// and wraps; it suspends while hovered, offscreen or in a hidden tab, stops
// on keyboard focus until it is explicitly restarted, gives a manual
// navigation a fresh five seconds while playing, and starts paused under
// prefers-reduced-motion. The rotator's stories stay out of the ranked feed
// and the sidebar; below 720px of content width the slide stacks;
// text-only stories render no empty image frame; without JavaScript every
// slide stays visible with the controls hidden. Screenshots baselines live
// in visual.spec.mjs.
import { test, expect } from '@playwright/test';
import { routeLogos } from './pages.mjs';

test.beforeEach(async ({ page }) => { await routeLogos(page); });

// The committed visual fixture carries one enabled story per league in
// NFL, NCAA, CFL, UFL order (issue #593).
const SLIDES = 4;
const LEAGUES = ['nfl', 'ncaa', 'cfl', 'ufl'];

const probe = (page) =>
  page.evaluate(() => {
    const root = document.querySelector('[data-featured-rotator]');
    if (!root) return null;
    const slides = [...root.querySelectorAll('[data-featured-slide]')];
    const controls = root.querySelector('[data-featured-controls]');
    const position = root.querySelector('[data-featured-position]');
    const toggle = root.querySelector('[data-featured-toggle]');
    const visible = slides.findIndex((s) => !s.hidden);
    const slide = slides[visible];
    const media = slide?.querySelector('.story-media');
    return {
      slides: slides.length,
      visible,
      controlsHidden: controls ? controls.hidden : null,
      position: position ? position.textContent.trim() : null,
      // Issue #593: no live region may wrap the position — an automatic
      // advance must stay silent to screen readers.
      liveRegion: controls ? !!controls.querySelector('[role="status"], [aria-live]') : null,
      toggle: toggle
        ? {
            label: toggle.getAttribute('aria-label'),
            playing: toggle.getAttribute('data-playing'),
            icon: toggle.querySelector('[data-featured-icon]:not([hidden])')
              ?.getAttribute('data-featured-icon') ?? null,
          }
        : null,
      leagues: slides.map((s) => s.getAttribute('data-featured-league')),
      hasMedia: !!media,
      mediaRatio: media && slide ? media.getBoundingClientRect().width / slide.getBoundingClientRect().width : 0,
      titleSize: slide ? parseFloat(getComputedStyle(slide.querySelector('.featured-title')).fontSize) : 0,
      label: slide?.querySelector('.featured-label')?.textContent?.trim() ?? null,
      leagueLabel: slide?.querySelector('.league-label')?.textContent?.trim() ?? null,
      eager: slide?.querySelector('img')?.getAttribute('loading') ?? null,
      ids: slides.map((s) => s.getAttribute('data-story')),
    };
  });

test('desktop: one story per league, in NFL, NCAA, CFL, UFL order', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');

  const state = await probe(page);
  expect(state, 'the homepage must render the rotator').not.toBeNull();
  expect(state.slides, 'the fixture has one enabled story per league').toBe(SLIDES);
  expect(state.leagues, 'the slides run in the canonical league order').toEqual(LEAGUES);
  expect(state.visible, 'the rotator opens on the first slide').toBe(0);
  expect(state.controlsHidden, 'the script reveals the controls').toBe(false);
  expect(state.position, 'the position readout shows the actual slide count').toBe(`1 / ${SLIDES}`);
  expect(state.liveRegion, 'an automatic advance must not announce').toBe(false);
  expect(state.hasMedia, 'the lead fixture story carries a photo').toBe(true);
  expect(state.mediaRatio, 'the photo is the 52% split column').toBeGreaterThan(0.45);
  expect(state.mediaRatio, 'the photo is the 52% split column').toBeLessThan(0.58);
  expect(state.titleSize, 'the headline must stay within 27-44px').toBeGreaterThanOrEqual(27);
  expect(state.titleSize, 'the headline must stay within 27-44px').toBeLessThanOrEqual(44);
  expect(state.label, 'every slide is labelled as the top story').toBe('Top story');
  expect(state.leagueLabel, 'the slide shows its assigned league').toBe('NFL');
  expect(state.eager, 'only the lead photograph loads eagerly').toBe('eager');

  // Only one slide is on screen at a time; the others stay in the DOM.
  const shown = await page.evaluate(() =>
    [...document.querySelectorAll('[data-featured-slide]')].filter((s) => s.offsetParent !== null).length,
  );
  expect(shown, 'the rotator shows one slide at a time').toBe(1);
});

test('the rotation advances every five seconds and wraps', async ({ page }) => {
  await page.clock.install();
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');

  // Anchor an interval the test can measure against: the Pause/Play
  // restart arms a fresh timer at a known fake time (the mouse leaves the
  // rotator afterwards so the hover suspension does not hold it).
  await page.click('[data-featured-toggle]');
  await page.click('[data-featured-toggle]');
  await page.mouse.move(5, 5);

  // The five-second boundary: the fake clock leaks real time across RPC
  // round trips, so the boundary gets a small margin — the exact 5000 ms
  // interval is pinned by tests/js/featured.test.mjs.
  await page.clock.runFor(4500);
  expect((await probe(page)).visible, '4500 ms is not yet an advance').toBe(0);
  await page.clock.runFor(1000);
  expect((await probe(page)).visible, 'past 5000 ms advances one slide').toBe(1);

  // A full cycle of four slides is twenty seconds and wraps to the start.
  await page.clock.runFor(15000);
  expect((await probe(page)).visible, 'three more intervals from slide 1 wrap to the start').toBe(0);

  await page.clock.runFor(5000);
  expect((await probe(page)).position, 'the cycle keeps wrapping').toBe(`2 / ${SLIDES}`);
});

test('manual navigation hands the reader a fresh five seconds', async ({ page }) => {
  await page.clock.install();
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');

  // Anchor a fresh interval at a known time before the timing assertions:
  // the Pause/Play restart arms a timer the test can measure against (the
  // mouse leaves the rotator afterwards so the hover suspension does not
  // hold it).
  await page.click('[data-featured-toggle]');
  await page.click('[data-featured-toggle]');
  await page.mouse.move(5, 5);

  await page.clock.runFor(3000);
  await page.click('[data-featured-next]');
  await page.mouse.move(5, 5);
  expect((await probe(page)).position, 'next advances the position').toBe(`2 / ${SLIDES}`);

  // The click restarted the interval: the old deadline must not fire, and
  // the fresh five seconds run from the click.
  await page.clock.runFor(4500);
  expect((await probe(page)).visible, 'the manual navigation earns a fresh five seconds').toBe(1);
  await page.clock.runFor(1000);
  expect((await probe(page)).visible, 'the fresh interval advances').toBe(2);

  // Previous, wrap-around and the position readout still work.
  await page.click('[data-featured-prev]');
  expect((await probe(page)).position, 'previous returns').toBe(`2 / ${SLIDES}`);
  await page.evaluate(() => {
    document.querySelector('[data-featured-rotator] [data-featured-prev]').click();
  });
  expect((await probe(page)).position, 'previous walks to the lead').toBe(`1 / ${SLIDES}`);
  await page.evaluate(() => {
    document.querySelector('[data-featured-rotator] [data-featured-prev]').click();
  });
  expect((await probe(page)).position, 'previous wraps to the last slide').toBe(`${SLIDES} / ${SLIDES}`);
  await page.click('[data-featured-next]');
  expect((await probe(page)).position, 'next wraps to the lead').toBe(`1 / ${SLIDES}`);
});

test('Pause stops the rotation and Play explicitly restarts it', async ({ page }) => {
  await page.clock.install();
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');

  const playing = await probe(page);
  expect(playing.toggle, 'the rotator starts playing').toEqual({
    label: 'Pause top story rotation',
    playing: 'true',
    icon: 'pause',
  });

  await page.click('[data-featured-toggle]');
  const paused = await probe(page);
  expect(paused.toggle, 'the control flips to Play').toEqual({
    label: 'Play top story rotation',
    playing: 'false',
    icon: 'play',
  });

  // A manual pause survives long absences and visibility changes.
  await page.evaluate(() => {
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => true });
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'hidden' });
    document.dispatchEvent(new Event('visibilitychange'));
  });
  await page.clock.runFor(30000);
  expect((await probe(page)).visible, 'a manual pause survives visibility changes').toBe(0);

  await page.evaluate(() => {
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => false });
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' });
    document.dispatchEvent(new Event('visibilitychange'));
  });
  await page.clock.runFor(30000);
  expect((await probe(page)).visible, 'staying paused is respected across tab switches').toBe(0);

  // Play is the explicit restart: a fresh interval, and it wins.
  await page.click('[data-featured-toggle]');
  await page.mouse.move(5, 5);
  await page.clock.runFor(5000);
  expect((await probe(page)).visible, 'Play restarts the rotation').toBe(1);
});

test('hover and a hidden tab suspend the rotation', async ({ page }) => {
  await page.clock.install();
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');

  await page.hover('[data-featured-rotator]');
  await page.clock.runFor(20000);
  expect((await probe(page)).visible, 'hovering pauses the rotation').toBe(0);

  await page.mouse.move(5, 5);
  await page.clock.runFor(5000);
  expect((await probe(page)).visible, 'leaving the hover resumes with a fresh interval').toBe(1);

  // A hidden tab never advances; the visible tab picks the interval up.
  await page.evaluate(() => {
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => true });
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'hidden' });
    document.dispatchEvent(new Event('visibilitychange'));
  });
  await page.clock.runFor(20000);
  expect((await probe(page)).visible, 'a hidden tab does not advance').toBe(1);

  await page.evaluate(() => {
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => false });
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' });
    document.dispatchEvent(new Event('visibilitychange'));
  });
  await page.clock.runFor(5000);
  expect((await probe(page)).visible, 'the visible tab resumes the rotation').toBe(2);
});

test('scrolling the rotator offscreen suspends it', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.clock.install();
  await page.goto('/');

  await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight));
  // Let the IntersectionObserver deliver the offscreen callback.
  await page.waitForFunction(() => {
    const root = document.querySelector('[data-featured-rotator]');
    const rect = root.getBoundingClientRect();
    return rect.bottom <= 0;
  });
  await page.clock.runFor(20000);
  expect((await probe(page)).visible, 'offscreen, the rotation waits').toBe(0);

  await page.evaluate(() => window.scrollTo(0, 0));
  await page.waitForFunction(() => {
    const root = document.querySelector('[data-featured-rotator]');
    return root.getBoundingClientRect().top >= 0;
  });
  await page.clock.runFor(5000);
  expect((await probe(page)).visible, 'back in view, the rotation resumes').toBe(1);
});

test('keyboard focus stops the rotation until it is restarted', async ({ page }) => {
  await page.clock.install();
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  await page.evaluate(() => document.activeElement?.blur());

  // Tab until a rotator control holds the keyboard focus.
  let reached = false;
  for (let i = 0; i < 40; i += 1) {
    await page.keyboard.press('Tab');
    reached = await page.evaluate(() => {
      const el = document.activeElement;
      return !!el && el.matches('[data-featured-prev], [data-featured-toggle], [data-featured-next]');
    });
    if (reached) break;
  }
  expect(reached, 'tabbing reaches the rotator controls').toBe(true);

  await page.clock.runFor(20000);
  expect((await probe(page)).visible, 'keyboard focus stops the rotation').toBe(0);

  // The explicit restart is the Pause/Play control (two presses: the
  // first pauses, the second plays and clears the focus stop).
  await page.click('[data-featured-toggle]');
  await page.click('[data-featured-toggle]');
  await page.mouse.move(5, 5);
  await page.clock.runFor(5000);
  expect((await probe(page)).visible, 'an explicit restart resumes the rotation').toBe(1);
});

test('prefers-reduced-motion starts the page paused', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.clock.install();
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');

  const state = await probe(page);
  expect(state.toggle, 'reduced motion starts paused').toEqual({
    label: 'Play top story rotation',
    playing: 'false',
    icon: 'play',
  });
  await page.clock.runFor(20000);
  expect((await probe(page)).visible, 'nothing advances while paused').toBe(0);

  // Manual navigation still works from the paused start.
  await page.click('[data-featured-next]');
  expect((await probe(page)).position, 'manual navigation works while paused').toBe(`2 / ${SLIDES}`);
});

test('arrow keys navigate while a control has focus; focus stays put', async ({ page }) => {
  await page.clock.install();
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');

  await page.focus('[data-featured-next]');
  await page.keyboard.press('ArrowRight');
  expect((await probe(page)).position, 'ArrowRight advances').toBe(`2 / ${SLIDES}`);
  await expect(page.locator('[data-featured-next]')).toBeFocused();
  await page.keyboard.press('ArrowLeft');
  expect((await probe(page)).position, 'ArrowLeft returns').toBe(`1 / ${SLIDES}`);
  await expect(page.locator('[data-featured-next]')).toBeFocused();
});

test('text-only stories render no empty image frame', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');

  // The NCAA slide of the fixture is a text-only story.
  const last = await page.evaluate(() => {
    const slides = [...document.querySelectorAll('[data-featured-slide]')];
    return slides.findIndex((s) => !s.querySelector('.story-media'));
  });
  expect(last, 'the fixture must exercise a text-only slide').toBe(1);
  await page.evaluate(() => {
    document.querySelector('[data-featured-rotator] [data-featured-next]').click();
  });
  const state = await probe(page);
  expect(state.visible, 'the navigation reaches the text-only slide').toBe(last);
  expect(state.hasMedia, 'a text-only slide must not reserve an image frame').toBe(false);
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
  expect(feed, 'the ranked feed must still render the remaining stories').toBe(6);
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

test('switching slides never shifts the content below the rotator', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');

  // Issue #669 / HS-068: the frame must be pinned to the tallest slide —
  // only meaningful when the fixture slides differ in height (a photo
  // split slide, a text-only slide, titles from one to three lines). The
  // measurement unhides every slide for the read and restores the hidden
  // flags and the pinned frame exactly as they were.
  const measureHeights = () => page.evaluate(() => {
    const slides = [...document.querySelectorAll('[data-featured-slide]')];
    const frameEl = document.querySelector('[data-featured-slides]');
    const previous = slides.map((s) => s.hidden);
    const previousMin = frameEl.style.minHeight;
    frameEl.style.minHeight = '';
    slides.forEach((s) => { s.hidden = false; });
    const measured = slides.map((s) => s.getBoundingClientRect().height);
    slides.forEach((s, i) => { s.hidden = previous[i]; });
    frameEl.style.minHeight = previousMin;
    return measured;
  });

  // The reserved frame and the content below it (the ranked feed).
  const frame = () => page.evaluate(() => {
    const root = document.querySelector('[data-featured-rotator]');
    const ranked = document.querySelector('.ranked-stories');
    return {
      frame: document.querySelector('[data-featured-slides]').getBoundingClientRect().height,
      rotatorBottom: root.getBoundingClientRect().bottom + window.scrollY,
      rankedTop: ranked.getBoundingClientRect().top + window.scrollY,
    };
  });

  const heights = await measureHeights();
  const tallest = Math.max(...heights);
  expect(tallest - Math.min(...heights), 'the fixture slides must differ in height').toBeGreaterThan(20);

  const before = await frame();
  expect(before.frame, 'the script pins the frame to the tallest slide').toBeGreaterThanOrEqual(tallest - 1);

  // Cycle the whole deck forward and back across the wrap: the frame
  // holds and the content below never moves. The mouse leaves the
  // rotator after each click so the hover suspension does not hold the
  // timer; every advance here is manual, and an automatic one has to
  // hold the frame too (the loop cannot rule one out, which is fine —
  // the assertions hold either way).
  for (let i = 0; i < SLIDES * 2; i += 1) {
    await page.click('[data-featured-next]');
    await page.mouse.move(5, 5);
    const now = await frame();
    expect(Math.abs(now.frame - before.frame), `the frame holds on step ${i}`).toBeLessThan(1);
    expect(Math.abs(now.rotatorBottom - before.rotatorBottom), `the rotator bottom holds on step ${i}`).toBeLessThan(1);
    expect(Math.abs(now.rankedTop - before.rankedTop), `the ranked feed never moves on step ${i}`).toBeLessThan(1);
  }
  await page.click('[data-featured-prev]');
  await page.mouse.move(5, 5);
  const back = await frame();
  expect(Math.abs(back.rankedTop - before.rankedTop), 'previous navigation also holds the feed').toBeLessThan(1);

  // The same at the stacking width, where the debounced re-measure pins
  // the frame to the tallest stacked slide: it follows the breakpoint,
  // then holds while the slides cycle there.
  await page.setViewportSize({ width: 800, height: 900 });
  await page.waitForTimeout(400);
  const stackedTallest = Math.max(...(await measureHeights()));
  const stacked = await frame();
  expect(stacked.frame, 'the re-measured frame covers the tallest stacked slide').toBeGreaterThanOrEqual(stackedTallest - 1);
  for (let i = 0; i < SLIDES; i += 1) {
    await page.click('[data-featured-next]');
    await page.mouse.move(5, 5);
    const now = await frame();
    expect(Math.abs(now.frame - stacked.frame), `the frame holds stacked on step ${i}`).toBeLessThan(1);
    expect(Math.abs(now.rankedTop - stacked.rankedTop), `the feed never moves stacked on step ${i}`).toBeLessThan(1);
  }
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
        // Issue #669 / HS-068: the frame pin is a script behaviour; the
        // server-rendered page reserves nothing.
        pinnedFrame: root.querySelector('[data-featured-slides]').style.minHeight,
      };
    });
    expect(state.visibleSlides, 'without the script every slide renders in order').toBe(SLIDES);
    expect(state.controlsShown, 'navigation without the script would be dead').toBe(false);
    expect(state.position, 'the static page still tells how many stories are up').toBe(`1 / ${SLIDES}`);
    expect(state.pinnedFrame, 'without the script nothing is pinned').toBe('');
  });
});