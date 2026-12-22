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
// ---------------------------------------------------------------------
// Issue #638 (HS-044): the /saved/ page reads the story-media figure of
// each saved story's own shell page back into an image projection, so
// the shared search index stays image-free.
// ---------------------------------------------------------------------

test('the module exposes the issue #638 helpers', () => {
  for (const fn of ['parseSrcset', 'mediaFromFigure', 'cloneCaption', 'applyMedia']) {
    assert.equal(typeof sc[fn], 'function', fn);
  }
});

test('parseSrcset reads "<url> <n>w" entries and skips the rest', () => {
  assert.deepEqual(
    sc.parseSrcset('/a.jpg 320w, /b.jpg 640w, /c.jpg 960w'),
    [{ p: '/a.jpg', w: 320 }, { p: '/b.jpg', w: 640 }, { p: '/c.jpg', w: 960 }]
  );
  // Density descriptors, zero widths, empty gaps and junk never join.
  assert.deepEqual(sc.parseSrcset('/a.jpg 1x, /b.jpg, , 0w /c.jpg, /d.jpg 0w'), []);
  assert.deepEqual(sc.parseSrcset(''), []);
  assert.deepEqual(sc.parseSrcset(null), []);
  assert.deepEqual(sc.parseSrcset(undefined), []);
});

// A stand-in for a parsed shell figure: mediaFromFigure only touches
// querySelector('img'), getAttribute and the class list.
const stubFigure = (attrs, classes = []) => ({
  querySelector: (sel) => (sel === 'img' ? { getAttribute: (k) => (k in attrs ? attrs[k] : null) } : null),
  classList: { contains: (c) => classes.includes(c) },
});

test('mediaFromFigure reads a local shell figure into a local projection', () => {
  const figure = stubFigure({
    src: '/media/big.jpg',
    srcset: '/media/small.jpg 320w, /media/big.jpg 960w',
    width: '960',
    height: '540',
  });
  assert.deepEqual(sc.mediaFromFigure(figure), {
    d: 'local',
    v: [{ p: '/media/small.jpg', w: 320, h: 180 }, { p: '/media/big.jpg', w: 960, h: 540 }],
  });
});

test('mediaFromFigure maps the crop class and keeps the crop flag', () => {
  const figure = stubFigure(
    { src: '/media/a.jpg', srcset: '/media/a.jpg 320w', width: '320', height: '180' },
    ['story-media', 'story-media-detail', 'story-media-crop']
  );
  assert.deepEqual(sc.mediaFromFigure(figure), {
    d: 'local',
    v: [{ p: '/media/a.jpg', w: 320, h: 180 }],
    cr: true,
  });
});

test('mediaFromFigure reads a remote shell figure with its pixel sizes', () => {
  const figure = stubFigure({ src: 'https://photos.example.com/x.jpg', srcset: null, width: '1200', height: '800' });
  assert.deepEqual(sc.mediaFromFigure(figure), { d: 'remote', u: 'https://photos.example.com/x.jpg', w: 1200, h: 800 });
  // A non-https remote url is not eligible; a scheme-relative or plain
  // path src without a srcset still projects as local.
  assert.equal(sc.mediaFromFigure(stubFigure({ src: 'http://photos.example.com/x.jpg' })), null);
  assert.deepEqual(
    sc.mediaFromFigure(stubFigure({ src: '/media/a.jpg', srcset: '', width: '0', height: '0' })),
    { d: 'local', v: [{ p: '/media/a.jpg', w: 0 }] }
  );
});

test('mediaFromFigure adds the default src when the srcset lacks it', () => {
  const figure = stubFigure({ src: '/media/a.jpg', srcset: '/media/b.jpg 640w', width: '320', height: '180' });
  assert.deepEqual(sc.mediaFromFigure(figure), {
    d: 'local',
    v: [{ p: '/media/a.jpg', w: 320, h: 180 }, { p: '/media/b.jpg', w: 640, h: 360 }],
  });
});

test('mediaFromFigure reads anything without a usable image as null', () => {
  assert.equal(sc.mediaFromFigure(null), null);
  assert.equal(sc.mediaFromFigure({}), null);
  assert.equal(sc.mediaFromFigure(stubFigure({})), null); // no src at all
});
