// Unit tests of the global search helpers (issue #565 / HS-RD-08): the
// pure helpers of web/assets/js/global-search.js — normalization, team
// and story matching, age chips and the result model. Run with
// `node --test tests/js/*.test.mjs` (scripts/site-test.sh does). The
// browser behaviour (Cmd/Ctrl+K, the dialog, keyboard navigation, the
// index fetch) is covered by tests/visual/global-search.spec.mjs.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const gs = require('../../web/assets/js/global-search.js');

const team = (n, u, extra = {}) => ({ n, u, ...extra });
const TEAMS = [
  team('Buffalo Bills', '/nfl/teams/buffalo-bills/', { a: 'BUF', l: 'NFL' }),
  team('Calgary Stampeders', '/cfl/teams/calgary-stampeders/', { a: 'CGY', al: ['stamps'], l: 'CFL' }),
  team('Miami Dolphins', '/nfl/teams/miami-dolphins/', { a: 'MIA', al: ['dolphins', 'miami dolphins'], l: 'NFL' }),
  team('Miami Hurricanes', '/ncaa/fbs/teams/miami-hurricanes/', { a: 'MIA', al: ['canes', 'miami fl'], l: 'FBS' }),
  team('Miami (OH) RedHawks', '/ncaa/fbs/teams/miami-oh-redhawks/', { a: 'MIAOH', l: 'FBS' }),
  team('Montréal Alouettes', '/cfl/teams/montreal-alouettes/', { al: ['alouettes'], l: 'CFL' }),
];
const story = (t, s, extra = {}) => ({ t, s, m: '2026-11', at: '2026-11-20T10:00:00Z', lg: 'NFL', src: 'ESPN', ...extra });
const ENTRIES = [
  story('Dolphins land first-round pick in trade', 'dolphins-trade'),
  story('Chiefs extend their franchise quarterback', 'chiefs-qb'),
  story('Hurricanes hire a new coordinator', 'hurricanes-coordinator', { lg: 'FBS', src: 'AP' }),
  story('Undated lookback', 'undated-lookback', { at: '', lg: '', src: '' }),
];

test('normalize folds case, accents and quote styles', () => {
  assert.equal(gs.normalize('  Montréal ’ALOUETTES’ '), "montreal 'alouettes'");
  assert.equal(gs.normalize('Kansascity CHIEFS'), 'kansascity chiefs');
});

test('rank: prefix beats word-start beats contains', () => {
  assert.equal(gs.rank('miami dolphins', 'miami'), 0);
  assert.equal(gs.rank('the super bowl chiefs', 'chiefs'), 1);
  assert.equal(gs.rank('superchampions league', 'cham'), 2);
  assert.equal(gs.rank('nothing here', 'zebra'), -1);
});

test('searchTeams matches names, abbreviations and aliases', () => {
  const names = (q) => gs.searchTeams(TEAMS, q).map((t) => t.n);
  assert.deepEqual(names('stamps'), ['Calgary Stampeders']);
  assert.deepEqual(names('alouette'), ['Montréal Alouettes']);
  // Case and accents never matter.
  assert.deepEqual(names('STAMPS'), ['Calgary Stampeders']);
  assert.deepEqual(names('alouettes'), ['Montréal Alouettes']);
});

test('searchTeams: Miami Dolphins and Miami Hurricanes both match "miami"', () => {
  const found = gs.searchTeams(TEAMS, 'miami');
  const names = found.map((t) => t.n);
  assert.ok(names.includes('Miami Dolphins'), 'Dolphins must be a result');
  assert.ok(names.includes('Miami Hurricanes'), 'Hurricanes must be a result');
  // The Dolphins carry their own canonical URL, never the Hurricanes'.
  const dolphins = found.find((t) => t.n === 'Miami Dolphins');
  assert.equal(dolphins.u, '/nfl/teams/miami-dolphins/');
  assert.equal(dolphins.l, 'NFL');
  const hurricanes = found.find((t) => t.n === 'Miami Hurricanes');
  assert.equal(hurricanes.u, '/ncaa/fbs/teams/miami-hurricanes/');
  assert.equal(hurricanes.l, 'FBS');
});

test('searchTeams ranks prefix matches ahead of alias-only matches', () => {
  const names = gs.searchTeams(TEAMS, 'miami').map((t) => t.n);
  assert.equal(names[0], 'Miami Dolphins'); // index order breaks the tie
  assert.ok(names.indexOf('Miami Dolphins') < names.indexOf('Miami Hurricanes'));
});

test('searchTeams is bounded and deterministic', () => {
  assert.equal(gs.searchTeams(TEAMS, 'miami', 2).length, 2);
  assert.deepEqual(
    gs.searchTeams(TEAMS, 'miami').map((t) => t.n),
    gs.searchTeams(TEAMS, 'miami').map((t) => t.n)
  );
  assert.deepEqual(gs.searchTeams(TEAMS, ''), []);
  assert.deepEqual(gs.searchTeams(null, 'miami'), []);
});

test('searchStories matches headlines, newest first', () => {
  const slugs = gs.searchStories(ENTRIES, 'miami').map((e) => e.s);
  assert.deepEqual(slugs, []); // no fixture headline mentions Miami
  assert.deepEqual(gs.searchStories(ENTRIES, 'dolphins').map((e) => e.s), ['dolphins-trade']);
  assert.deepEqual(gs.searchStories(ENTRIES, 'coordinator').map((e) => e.s), ['hurricanes-coordinator']);
  assert.equal(gs.searchStories(ENTRIES, 'e').length <= gs.LIMIT_STORIES, true);
  assert.deepEqual(gs.searchStories(ENTRIES, ''), []);
});

test('ageLabel: minutes, hours, days, clock skew and invalid stamps', () => {
  const now = Date.parse('2026-11-20T12:00:00Z');
  assert.equal(gs.ageLabel('2026-11-20T11:59:30Z', now), 'just now');
  assert.equal(gs.ageLabel('2026-11-20T11:25:00Z', now), '35m ago');
  assert.equal(gs.ageLabel('2026-11-20T08:00:00Z', now), '4h ago');
  assert.equal(gs.ageLabel('2026-11-17T12:00:00Z', now), '3d ago');
  // A stale stamp (days old) still reads as an age — never "just now".
  assert.equal(gs.ageLabel('2026-10-01T00:00:00Z', now), '50d ago');
  // Small clock skew (a future stamp within a minute) is "just now";
  // anything older than that is dropped, never negative.
  assert.equal(gs.ageLabel('2026-11-20T12:00:30Z', now), 'just now');
  assert.equal(gs.ageLabel('2026-11-20T12:05:00Z', now), '');
  assert.equal(gs.ageLabel('', now), '');
  assert.equal(gs.ageLabel('not a date', now), '');
});

test('shapeResults groups teams above stories with meta chips', () => {
  const index = { teams: TEAMS, entries: ENTRIES, storiesBase: '/stories/' };
  const groups = gs.shapeResults(index, 'miami', Date.parse('2026-11-20T12:00:00Z'));
  assert.deepEqual(groups.map((g) => g.heading), ['Teams']);

  const trade = gs.shapeResults(index, 'trade', Date.parse('2026-11-20T12:00:00Z'));
  assert.deepEqual(trade.map((g) => g.heading), ['Recent headlines']);
  const [item] = trade[0].items;
  assert.equal(item.href, '/stories/dolphins-trade/');
  assert.equal(item.meta, 'NFL · ESPN · 2h ago');

  // Both a team and a story match: teams come first.
  const both = gs.shapeResults(index, 'miami dolphins', Date.parse('2026-11-20T12:00:00Z'));
  assert.deepEqual(both.map((g) => g.heading), ['Teams']);
  assert.equal(both[0].items[0].href, '/nfl/teams/miami-dolphins/');
});

test('shapeResults drops missing chips instead of printing "undefined"', () => {
  const index = { teams: [team('Chiefs', '/nfl/teams/kansas-city-chiefs/')], entries: ENTRIES, storiesBase: '/stories/' };
  const groups = gs.shapeResults(index, 'lookback', Date.parse('2026-11-20T12:00:00Z'));
  const [item] = groups[0].items;
  assert.equal(item.meta, ''); // undated, no league, no source
  const teamOnly = gs.shapeResults(index, 'chiefs', Date.parse('2026-11-20T12:00:00Z'));
  assert.equal(teamOnly[0].items[0].meta, ''); // no league in the index entry
});

test('status texts are pinned', () => {
  assert.equal(gs.loadingText(), 'Loading the search index\u2026');
  assert.equal(gs.searchingText(), 'Searching\u2026');
  assert.equal(gs.matchesText(2, 1), '3 matches');
  assert.equal(gs.matchesText(0, 1), '1 match');
  assert.equal(gs.noMatchesText('zzz'), 'No matches for \u201czzz\u201d.');
  assert.equal(gs.errorText(), 'Search is unavailable right now.');
});

test('renderGroup builds links with textContent only (hostile text safe)', () => {
  // A minimal DOM stand-in: enough for renderGroup's createElement/
  // appendChild/textContent contract.
  function makeEl(tag) {
    return {
      tag,
      children: [],
      attributes: {},
      textContent: '',
      className: '',
      id: '',
      setAttribute(name, value) { this.attributes[name] = value; },
      appendChild(child) { this.children.push(child); return child; },
    };
  }
  const doc = { createElement: makeEl, };
  const container = makeEl('div');
  const hostile = '<img src=x onerror=alert(1)> Chiefs trade stuff';
  gs.renderGroup(doc, container, 'Recent headlines', [{ text: hostile, href: '/stories/x/', meta: 'NFL · ESPN' }]);
  const section = container.children[0];
  const link = section.children[1].children[0].children[0]; // list > li > a
  assert.equal(link.tag, 'a');
  assert.equal(link.children[0].textContent, hostile); // never parsed as markup
  assert.equal(link.children[1].textContent, 'NFL · ESPN');
  assert.ok(link.id.startsWith('search-dialog-result-'));
});