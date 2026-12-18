// Unit tests of the shared story-card builder (issue #606 / HS-RD-17):
// the pure team-chip resolution of web/assets/js/story-cards.js used by
// the /saved/ and /following/ card listings. Run with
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
  for (const fn of ['teamChips', 'buildCard']) {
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