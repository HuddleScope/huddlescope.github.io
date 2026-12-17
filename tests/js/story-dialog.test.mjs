// Unit tests of the story detail dialog helpers (issue #569 / HS-RD-12):
// the pure helpers of web/assets/js/story-dialog.js — which URLs are
// canonical story pages and which clicks are modified. Run with
// `node --test tests/js/*.test.mjs` (scripts/site-test.sh does). The
// browser behaviour (the fetch, the modal, Escape/Back, the focus trap)
// is covered by tests/visual/story-dialog.spec.mjs.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const sd = require('../../web/assets/js/story-dialog.js');

test('isStoryLink matches exactly one canonical story page', () => {
  assert.equal(sd.isStoryLink('/stories/cowboys-acquire-a-pro-bowl-edge-rusher/'), true);
  assert.equal(sd.isStoryLink('/stories/a/'), true);
  // The archive, its pagination and any other section are listings.
  assert.equal(sd.isStoryLink('/stories/'), false);
  assert.equal(sd.isStoryLink('/stories/page/2/'), false);
  assert.equal(sd.isStoryLink('/stories/a/b/'), false);
  assert.equal(sd.isStoryLink('/nfl/stories/a/'), false);
  assert.equal(sd.isStoryLink('/nfl/teams/dallas-cowboys/'), false);
  assert.equal(sd.isStoryLink('/'), false);
  assert.equal(sd.isStoryLink(''), false);
});

test('isModifiedEvent keeps the browser behaviour for modified clicks', () => {
  const plain = { metaKey: false, ctrlKey: false, shiftKey: false, altKey: false, button: 0 };
  assert.equal(sd.isModifiedEvent(plain), false);
  assert.equal(sd.isModifiedEvent({ ...plain, metaKey: true }), true);
  assert.equal(sd.isModifiedEvent({ ...plain, ctrlKey: true }), true);
  assert.equal(sd.isModifiedEvent({ ...plain, shiftKey: true }), true);
  assert.equal(sd.isModifiedEvent({ ...plain, altKey: true }), true);
  // Middle click and other buttons are never intercepted.
  assert.equal(sd.isModifiedEvent({ ...plain, button: 1 }), true);
  assert.equal(sd.isModifiedEvent({ ...plain, button: 2 }), true);
  // Synthetic events without a button number behave like a plain click.
  assert.equal(sd.isModifiedEvent({ metaKey: false, ctrlKey: false, shiftKey: false, altKey: false }), false);
});