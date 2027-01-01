// Unit tests of the featured-rotator helpers (issues #593 / HS-RD-15 and
// #669 / HS-068): the pure pieces of web/assets/js/featured.js — the
// wrap-around slide index, the Pause/Play control state, the reduced-motion
// start and the reserved-frame helpers. Run with
// `node --test tests/js/*.test.mjs` (scripts/site-test.sh does). The
// browser behaviour (the five-second timer, hover/offscreen/focus
// suspension, the timer handover, the pinned frame) is covered by
// tests/visual/featured.spec.mjs.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const featured = require('../../web/assets/js/featured.js');

test('the rotation interval is five seconds', () => {
  assert.equal(featured.ROTATION_MS, 5000);
});

test('wrapIndex advances and wraps at both ends', () => {
  // Four slides (issue #593: one story per league, capped at four).
  assert.equal(featured.wrapIndex(0, 1, 4), 1);
  assert.equal(featured.wrapIndex(2, 1, 4), 3);
  // Next on the last slide wraps to the start ("advance every 5000 ms,
  // wrap to the start").
  assert.equal(featured.wrapIndex(3, 1, 4), 0);
  // Previous on the first slide wraps to the last.
  assert.equal(featured.wrapIndex(0, -1, 4), 3);
  assert.equal(featured.wrapIndex(1, -1, 4), 0);
  // Deltas beyond one slide wrap too, both directions.
  assert.equal(featured.wrapIndex(0, 5, 4), 1);
  assert.equal(featured.wrapIndex(0, -5, 4), 3);
  // A single slide is its own neighbour; an empty deck is inert.
  assert.equal(featured.wrapIndex(0, 1, 1), 0);
  assert.equal(featured.wrapIndex(0, 1, 0), 0);
});

test('toggleState flips the accessible label and the icon', () => {
  assert.deepEqual(featured.toggleState(true), {
    label: 'Pause top story rotation',
    icon: 'pause',
  });
  assert.deepEqual(featured.toggleState(false), {
    label: 'Play top story rotation',
    icon: 'play',
  });
});

test('reduced motion starts the page paused', () => {
  // Issue #593: "Start paused with prefers-reduced-motion."
  assert.equal(featured.startsPlaying(true), false);
  assert.equal(featured.startsPlaying(false), true);
});

test('tallestOf picks the tallest measured slide height', () => {
  // Issue #669 / HS-068: the reserved frame is the tallest slide.
  assert.equal(featured.tallestOf([320, 412, 288]), 412);
  assert.equal(featured.tallestOf([412]), 412);
  // An empty, missing or junk list reserves nothing.
  assert.equal(featured.tallestOf([]), 0);
  assert.equal(featured.tallestOf(null), 0);
  assert.equal(featured.tallestOf([0, 'x', NaN, Infinity, 120]), 120);
});

