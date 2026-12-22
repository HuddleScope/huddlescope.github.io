// Unit tests of the shared story-card builder (issue #606 / HS-RD-17):
// the pure team-chip resolution and the image-projection resolver
// (issue #636 / HS-042) of web/assets/js/story-cards.js used by the
// /saved/ and /following/ card listings. Run with
// `node --test tests/js/*.test.mjs` (scripts/site-test.sh does). The
// card markup and the page integration are covered by
// tests/visual/saved.spec.mjs and tests/visual/following.spec.mjs.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const sc = require('../../web/assets/js/story-cards.js');

const TEAMS = [
  { s: 'chiefs', n: 'Kansas City Chiefs', a: 'KC', u: '/nfl/teams/kansas-city-chiefs/' },
  { s: 'chargers', n: 'Los Angeles Chargers', a: 'LAC', u: '/nfl/teams/los-angeles-chargers/' },
  // A team without an abbreviation (the chip label falls back to the
  // full name) and one without a page URL (the chip renders, unlinked).
  { s: 'legacy', n: 'Legacy Union' },
  { s: 'orphan', n: 'Orphan Town FC', u: '' },
];

test('the module exposes its helpers', () => {
  for (const fn of ['teamChips', 'storyMedia', 'buildCard']) {
    assert.equal(typeof sc[fn], 'function', fn);
  }
});

test('teamChips resolves slugs to labelled, linked chips', () => {
  assert.deepEqual(sc.teamChips(['chiefs', 'chargers'], TEAMS), [
    { label: 'KC', title: 'Kansas City Chiefs', url: '/nfl/teams/kansas-city-chiefs/' },
    { label: 'LAC', title: 'Los Angeles Chargers', url: '/nfl/teams/los-angeles-chargers/' },
  ]);
});

test('teamChips falls back to the full name without an abbreviation', () => {
  assert.deepEqual(sc.teamChips(['legacy'], TEAMS), [
    { label: 'Legacy Union', title: 'Legacy Union', url: '' },
  ]);
});

test('teamChips skips unknown slugs and keeps order', () => {
  assert.deepEqual(sc.teamChips(['nope', 'chargers', 'also-nope'], TEAMS).map((c) => c.label), ['LAC']);
});

test('teamChips deduplicates repeated slugs', () => {
  assert.equal(sc.teamChips(['chiefs', 'chiefs'], TEAMS).length, 1);
});

test('teamChips carries over the #313 rule: duplicate short labels show the full name', () => {
  // Two different teams abbreviating to "KC" must not render two chips
  // reading "KC"; both show the full team name instead.
  const teams = [
    { s: 'a', n: 'Kansas City Chiefs', a: 'KC', u: '/x/' },
    { s: 'b', n: 'KCMo Kansas City', a: 'KC', u: '/y/' },
    { s: 'c', n: 'Clear Chip', a: 'CC', u: '/z/' },
  ];
  const chips = sc.teamChips(['a', 'b', 'c'], teams);
  assert.deepEqual(chips.map((c) => c.label), ['Kansas City Chiefs', 'KCMo Kansas City', 'CC']);
});

test('teamChips survives missing or malformed input', () => {
  assert.deepEqual(sc.teamChips(null, null), []);
  assert.deepEqual(sc.teamChips(['chiefs']), []);
  assert.deepEqual(sc.teamChips([null, '', 42], TEAMS), []);
});

// Issue #636 (HS-042): the compact image projection ("im") of the feed
// index resolves to the same thumbnail choice partials/story-media.html
// makes for the thumb role; nothing the image policy forbids may render.
const LOCAL_IMAGE = {
  d: 'local',
  v: [
    { p: '/media/smallest.jpg', w: 320, h: 180 },
    { p: '/media/large.jpg', w: 960, h: 540 },
  ],
  a: 'Photo: ESPN',
  c: 'Staff photographer',
  sn: 'ESPN',
  au: 'https://www.espn.com/nfl/story/x',
  cr: true,
};

const REMOTE_IMAGE = {
  d: 'remote',
  u: 'https://cdn.ap.com/photo/x.jpg',
  w: 1200,
  h: 800,
  a: 'Photo: AP',
  sn: 'AP',
  au: 'https://ap.com/x',
};

test('storyMedia projects local variants smallest first with a srcset', () => {
  const media = sc.storyMedia(LOCAL_IMAGE);
  assert.equal(media.src, '/media/smallest.jpg');
  assert.equal(media.srcset, '/media/smallest.jpg 320w, /media/large.jpg 960w');
  assert.equal(media.sizes, '(min-width: 40rem) 8rem, 6rem');
  assert.equal(media.width, 320);
  assert.equal(media.height, 180);
  assert.equal(media.crop, true);
  assert.equal(media.attribution, 'Photo: ESPN');
  assert.equal(media.credit, 'Staff photographer');
  assert.equal(media.source, 'ESPN');
  assert.equal(media.articleUrl, 'https://www.espn.com/nfl/story/x');
});

test('storyMedia uses the publisher url for remote delivery', () => {
  const media = sc.storyMedia(REMOTE_IMAGE);
  assert.equal(media.src, 'https://cdn.ap.com/photo/x.jpg');
  assert.equal(media.srcset, '');
  assert.equal(media.width, 1200);
  assert.equal(media.height, 800);
  assert.equal(media.crop, false);
});

test('storyMedia never shows an image the policy forbids', () => {
  // Absent or unknown delivery: no image, never a placeholder.
  assert.equal(sc.storyMedia({ u: 'https://x.com/a.jpg' }), null);
  assert.equal(sc.storyMedia({ d: 'other', u: 'https://x.com/a.jpg' }), null);
  // Local without usable variants.
  assert.equal(sc.storyMedia({ d: 'local' }), null);
  assert.equal(sc.storyMedia({ d: 'local', v: [] }), null);
  assert.equal(sc.storyMedia({ d: 'local', v: [null, { p: '', w: 0 }] }), null);
  // A remote url that is not https.
  assert.equal(sc.storyMedia({ d: 'remote', u: 'http://cdn.ap.com/x.jpg' }), null);
  assert.equal(sc.storyMedia({ d: 'remote', u: '' }), null);
  // Malformed input reads as no image.
  assert.equal(sc.storyMedia(null), null);
  assert.equal(sc.storyMedia('local'), null);
  assert.equal(sc.storyMedia(42), null);
});

test('storyMedia trims the credit fields and skips missing ones', () => {
  const media = sc.storyMedia({ d: 'remote', u: 'https://x.com/a.jpg', a: '  Photo: AP  ', sn: ' AP ' });
  assert.equal(media.attribution, 'Photo: AP');
  assert.equal(media.source, 'AP');
  assert.equal(media.credit, '');
  assert.equal(media.articleUrl, '');
});