// Unit tests of the team directory search (issue #406 / UX-05):
// normalization, matching and filter combinations of the pure helpers of
// web/assets/js/team-directory.js. Run with `node --test tests/js/*.test.mjs`
// (scripts/site-test.sh does). The browser behaviour on the rendered
// directories is covered by tests/visual/team-directory.spec.mjs.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const dir = require('../../web/assets/js/team-directory.js');

const entry = (terms, league = 'nfl', conference = '') => ({
  league,
  conference,
  index: dir.buildIndex(terms),
});
const state = (q, leagues = null, conference = '') => ({ query: dir.parseQuery(q), leagues, conference });
const find = (terms, q) => dir.matchesQuery(dir.buildIndex(terms), dir.parseQuery(q));

test('words folds case, accents, punctuation and whitespace', () => {
  assert.equal(dir.words('  San José  State '), 'san jose state');
  assert.equal(dir.words('MIAMI (OH)'), 'miami oh');
  assert.equal(dir.words("St. John's"), 'st johns');
  assert.equal(dir.words('Hawaiʻi Rainbow Warriors'), 'hawaii rainbow warriors');
  assert.equal(dir.words('Texas A&M'), 'texas am');
  assert.equal(dir.words('Montréal Alouettes'), 'montreal alouettes');
  assert.equal(dir.words('Ole\tMiss\nRebels'), 'ole miss rebels');
  assert.equal(dir.words(null), '');
});

test('search finds names and abbreviations whatever the case or accents', () => {
  const sj = ['San José State Spartans', 'SJSU', 'Spartans'];
  assert.ok(find(sj, 'san jose'));
  assert.ok(find(sj, 'SAN JOSÉ'));
  assert.ok(find(sj, 'sjsu'));
  assert.ok(find(sj, 'Spartans'));
  assert.ok(find(sj, '  jose   state '));
  assert.ok(!find(sj, 'san diego'));

  const mtl = ['Montreal Alouettes', 'MTL', 'Alouettes'];
  assert.ok(find(mtl, 'Montréal'));
  assert.ok(find(mtl, 'mtl'));
});

test('punctuation-insensitive: ampersands, apostrophes and periods', () => {
  const tam = ['Texas A&M Aggies', 'TAMU', 'Aggies'];
  assert.ok(find(tam, 'texas a&m'));
  assert.ok(find(tam, 'texas am'));
  assert.ok(find(tam, 'Texas A & M'));
  assert.ok(find(tam, 'texasam'));
  const wm = ['William & Mary Tribe', 'WM', 'Tribe'];
  assert.ok(find(wm, 'william and mary'));
  assert.ok(find(wm, 'william & mary'));
  assert.ok(find(wm, 'william mary'));
  const hi = ["Hawai'i Rainbow Warriors", 'HAW', 'Rainbow Warriors'];
  assert.ok(find(hi, 'hawaii'));
  assert.ok(find(hi, 'Hawaiʻi'));
});

test('a match never spans two terms', () => {
  // "lions" + "bc" are separate terms; "sbc" must not match "...lions|bc".
  assert.ok(!find(['Detroit Lions', 'DET', 'Lions'], 'lionsdet'));
  assert.ok(find(['Detroit Lions', 'DET', 'Lions'], 'lions det'));
});

test('an empty query matches every team', () => {
  assert.ok(find(['Buffalo Bills', 'BUF', 'Bills'], ''));
  assert.ok(find(['Buffalo Bills', 'BUF', 'Bills'], '   '));
  assert.ok(find(['Buffalo Bills', 'BUF', 'Bills'], '&.'));
  assert.equal(dir.isActive(state('')), false);
  assert.equal(dir.isActive(state(' , ')), false);
  assert.equal(dir.isActive(state('a')), true);
  assert.equal(dir.isActive(state('', ['nfl'])), true);
  assert.equal(dir.isActive(state('', null, 'nfl/afc')), true);
});

test('league and conference filters combine with the search', () => {
  const teams = [
    entry(['Alabama Crimson Tide', 'ALA', 'Crimson Tide'], 'ncaa-fbs', 'ncaa-fbs/sec'),
    entry(['Alabama A&M Bulldogs', 'AAMU', 'Bulldogs'], 'ncaa-fcs', 'ncaa-fcs/swac'),
    entry(['Notre Dame Fighting Irish', 'ND', 'Fighting Irish'], 'ncaa-fbs', 'ncaa-fbs/independents'),
    entry(['Bucknell Bison', 'BUCK', 'Bison'], 'ncaa-fcs', 'ncaa-fcs/patriot'),
    entry(['Kansas City Chiefs', 'KC', 'Chiefs'], 'nfl', 'nfl/afc'),
    entry(['BC Lions', 'BC', 'Lions'], 'cfl', ''),
  ];
  const names = (s) => teams.filter((t) => dir.matches(t, s)).map((t) => t.index.words.split('|')[1]);

  assert.deepEqual(names(state('alabama')), ['alabama crimson tide', 'alabama am bulldogs']);
  // FBS and FCS never leak into each other.
  assert.deepEqual(names(state('alabama', ['ncaa-fbs'])), ['alabama crimson tide']);
  assert.deepEqual(names(state('alabama', ['ncaa-fcs'])), ['alabama am bulldogs']);
  assert.deepEqual(names(state('', ['ncaa-fbs', 'ncaa-fcs'])).length, 4);
  // Conferences are scoped by league: an ID shared across subdivisions
  // never matches the other's teams.
  assert.deepEqual(names(state('', null, 'ncaa-fbs/independents')), ['notre dame fighting irish']);
  assert.deepEqual(names(state('', null, 'ncaa-fcs/independents')), []);
  assert.deepEqual(names(state('', ['ncaa-fcs'], 'ncaa-fbs/sec')), []);
  assert.deepEqual(names(state('crimson', ['ncaa-fbs'], 'ncaa-fbs/sec')), ['alabama crimson tide']);
  assert.deepEqual(names(state('bulldogs', ['ncaa-fbs'])), []);
  // Single-league directories (NFL, CFL) and teams without a conference.
  assert.deepEqual(names(state('', ['cfl'])), ['bc lions']);
  assert.deepEqual(names(state('kc', ['nfl'], 'nfl/afc')), ['kansas city chiefs']);
  assert.deepEqual(names(state('lions', null, 'nfl/afc')), []);
  // No filter: every team (what reset restores).
  assert.equal(names(state('')).length, teams.length);
});
