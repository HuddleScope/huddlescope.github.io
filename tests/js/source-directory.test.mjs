// Unit tests of the publisher directory search and filters (issue #409 /
// UX-08): normalization, matching and filter combinations of the pure
// helpers of web/assets/js/source-directory.js, including mixed feeds, the
// NCAA parent scope and paused feeds. Run with `node --test
// tests/js/*.test.mjs` (scripts/site-test.sh does). The browser behaviour
// on the rendered directory is covered by tests/visual/sources.spec.mjs.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const dir = require('../../web/assets/js/source-directory.js');

const feed = (publisher, name, id, leagues, enabled = true, status = 'healthy') => ({
  id,
  leagues,
  enabled,
  status,
  index: dir.buildIndex([publisher, name, id]),
});
const state = (q = '', leagues = null, status = '') => ({ query: dir.parseQuery(q), leagues, status });
const NCAA = ['ncaa-fbs', 'ncaa-fcs'];

const FEEDS = [
  feed('Yahoo Sports', 'Yahoo Sports College Football', 'yahoo-college-football', NCAA, true, 'not_checked'),
  feed('Yahoo Sports', 'Yahoo Sports NFL', 'yahoo-nfl', ['nfl'], true, 'no_updates'),
  feed('CBS Sports', 'CBS Sports FCS', 'cbs-fcs', ['ncaa-fcs']),
  feed('Pro Football Focus', 'PFF Bills', 'pff-bills', ['nfl'], false, 'disabled'),
  feed('Example Wire', 'Cross-border Football', 'cross-border', ['cfl', 'nfl'], true, 'failed'),
];
const ids = (s) => FEEDS.filter((f) => dir.matches(f, s)).map((f) => f.id);

test('search folds case, accents and punctuation', () => {
  assert.equal(dir.words('  Montréal  GAZETTE '), 'montreal gazette');
  assert.equal(dir.words('Yahoo! Sports'), 'yahoo sports');
  assert.equal(dir.words('CBSSports.com'), 'cbssportscom');
  assert.deepEqual(ids(state('YAHOO')), ['yahoo-college-football', 'yahoo-nfl']);
  assert.deepEqual(ids(state('cbssports')), ['cbs-fcs']);
  assert.deepEqual(ids(state('pff-bills')), ['pff-bills']);
});

test('a publisher name finds all of its feeds; a feed name only that feed', () => {
  assert.deepEqual(ids(state('pro football focus')), ['pff-bills']);
  assert.deepEqual(ids(state('yahoo nfl')), ['yahoo-nfl']);
  assert.deepEqual(ids(state('college')), ['yahoo-college-football']);
  assert.deepEqual(ids(state('no such publisher')), []);
});

test('a parent league finds the feeds of every child league', () => {
  assert.deepEqual(ids(state('', NCAA)), ['yahoo-college-football', 'cbs-fcs']);
  assert.deepEqual(ids(state('', ['ncaa-fcs'])), ['yahoo-college-football', 'cbs-fcs']);
  assert.deepEqual(ids(state('', ['ncaa-fbs'])), ['yahoo-college-football']);
});

test('a mixed feed matches every league it covers, once', () => {
  assert.ok(ids(state('', ['cfl'])).includes('cross-border'));
  assert.ok(ids(state('', ['nfl'])).includes('cross-border'));
  assert.equal(ids(state('', ['cfl', 'nfl'])).filter((id) => id === 'cross-border').length, 1);
  assert.ok(!ids(state('', NCAA)).includes('cross-border'));
});

test('status filter: enabled, paused and each health status', () => {
  assert.deepEqual(ids(state('', null, 'paused')), ['pff-bills']);
  assert.deepEqual(ids(state('', null, 'enabled')), ['yahoo-college-football', 'yahoo-nfl', 'cbs-fcs', 'cross-border']);
  assert.deepEqual(ids(state('', null, 'not_checked')), ['yahoo-college-football']);
  assert.deepEqual(ids(state('', null, 'failed')), ['cross-border']);
  assert.deepEqual(ids(state('', null, 'disabled')), ['pff-bills']);
});

test('search, league and status combine', () => {
  assert.deepEqual(ids(state('yahoo', ['nfl'])), ['yahoo-nfl']);
  assert.deepEqual(ids(state('yahoo', NCAA, 'not_checked')), ['yahoo-college-football']);
  assert.deepEqual(ids(state('yahoo', NCAA, 'healthy')), []);
  assert.deepEqual(ids(state('', ['nfl'], 'paused')), ['pff-bills']);
  assert.deepEqual(ids(state('pff', ['nfl'], 'enabled')), []);
});

test('no filter is active by default, and every feed matches then', () => {
  assert.equal(dir.isActive(state()), false);
  assert.equal(dir.isActive(state(' !. ')), false);
  assert.equal(dir.isActive(state('a')), true);
  assert.equal(dir.isActive(state('', ['nfl'])), true);
  assert.equal(dir.isActive(state('', null, 'paused')), true);
  assert.equal(ids(state()).length, FEEDS.length);
});

test('the count separates publishers from feeds', () => {
  assert.equal(dir.summary(null, { publishers: 79, feeds: 99 }, false), '79 publishers · 99 feeds');
  assert.equal(dir.summary(null, { publishers: 1, feeds: 1 }, false), '1 publisher · 1 feed');
  assert.equal(dir.summary({ publishers: 2, feeds: 5 }, { publishers: 79, feeds: 99 }, true), 'Showing 2 of 79 publishers · 5 of 99 feeds');
});
