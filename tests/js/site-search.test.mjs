// Unit tests of the story search helpers (issue #33 / HS-033): the pure
// helpers of web/assets/js/site-search.js — normalization, month labels,
// match ranking, result shaping and the status-line texts. Run with
// `node --test tests/js/*.test.mjs` (scripts/site-test.sh does). The
// browser behaviour on the rendered /stories/ page (form reveal, index
// fetch, no-JavaScript fallback) is covered by the visual specs.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const search = require('../../web/assets/js/site-search.js');

const entry = (t, s, m) => ({ t, s, m });
const INDEX = [
  entry('Chiefs extend their franchise quarterback', 'chiefs-qb', '2026-11'),
  entry('Trevor Lawrence throws for four in Jacksonville', 'lawrence-four', '2026-11'),
  entry('Caecilious Blackmon returns picks', 'blackmon-returns', '2026-10'),
  entry('Montréal Alouettes hire a new coordinator', 'alouettes-coordinator', '2026-09'),
  entry('Undated lookback', 'undated-lookback', ''),
];

test('normalize folds case, accents, quote styles and whitespace', () => {
  assert.equal(search.normalize('  TrÊvor  LAWRENCE '), 'trevor lawrence');
  assert.equal(search.normalize('Chiefs’ Quarterback'), "chiefs' quarterback");
  assert.equal(search.normalize('A  B\n\tC'), 'a b c');
  assert.equal(search.normalize(null), '');
  // A folded query still finds the accented title (and vice versa).
  assert.equal(search.rank(search.normalize('Montréal Alouettes hire a new coordinator'), search.normalize('MONTREAL')), 0);
});

test('monthLabel renders "YYYY-MM" and passes anything else through', () => {
  assert.equal(search.monthLabel('2026-12'), 'December 2026');
  assert.equal(search.monthLabel('2026-01'), 'January 2026');
  assert.equal(search.monthLabel(''), '');
  assert.equal(search.monthLabel('2026-13'), '2026-13');
  assert.equal(search.monthLabel('not-a-month'), 'not-a-month');
  assert.equal(search.monthLabel(null), '');
});

test('rank: prefix first, then word start, then anywhere', () => {
  assert.equal(search.rank('chiefs extend their franchise quarterback', 'chiefs'), 0);
  assert.equal(search.rank('trevor lawrence throws for four', 'lawrence'), 1); // word start
  assert.equal(search.rank('trevor lawrence throws for four', 'rence'), 2); // mid-word
  assert.equal(search.rank('chiefs extend', 'chiefs'), 0);
  assert.equal(search.rank('nothing close', 'zebra'), -1);
  assert.equal(search.rank('anything', ''), -1); // empty query never matches
});

test('search: matches in rank order, index order breaks ties', () => {
  const res = search.search(INDEX, 'lawrence');
  assert.deepEqual(res.matches.map((m) => m.entry.s), ['lawrence-four']);
  assert.equal(res.total, 1);
  assert.equal(res.shown, 1);
});

test('search: prefix beats word-start beats substring', () => {
  // "e" appears in every title; the prefix ("Chiefs") must come first and
  // the mid-word hits last, newest (index) order within a rank.
  const res = search.search(INDEX, 'e', 20);
  const ranks = res.matches.map((m) => m.rank);
  assert.deepEqual(ranks, [...ranks].sort((a, b) => a - b)); // sorted by rank
  assert.equal(res.matches[0].entry.s, 'chiefs-qb'); // prefix match first
});

test('search: an empty or blank query matches nothing', () => {
  assert.deepEqual(search.search(INDEX, '').matches, []);
  assert.deepEqual(search.search(INDEX, '   ').matches, []);
  assert.deepEqual(search.search(INDEX, null).matches, []);
});

test('search: accents and quotes never block a match', () => {
  assert.deepEqual(search.search(INDEX, 'MONTREAL').matches.map((m) => m.entry.s), ['alouettes-coordinator']);
  assert.deepEqual(search.search(INDEX, 'chiefs\u2019').matches, []); // no title has an apostrophe-chiefs
});

test('search: the limit caps the shown results but keeps the total', () => {
  // Every fixture title contains an "e", so "e" matches all five.
  const res = search.search(INDEX, 'e', 2);
  assert.equal(res.shown, 2);
  assert.equal(res.total, 5);
  const limited = search.search(INDEX, 'e', 1);
  assert.equal(limited.shown, 1);
  assert.equal(limited.total, 5);
});

test('search: undated entries (m "") still match', () => {
  const res = search.search(INDEX, 'undated');
  assert.deepEqual(res.matches.map((m) => m.entry.s), ['undated-lookback']);
});

test('status texts: singular, plural, showing-note and scope-note', () => {
  assert.equal(search.searchingText(), 'Searching\u2026');
  assert.equal(search.noMatchesText('zzz'), 'No matches for \u201czzz\u201d.');
  assert.equal(search.errorText(), 'Search is unavailable right now. Every story is listed in the archive below.');

  const one = { total: 1, shown: 1 };
  assert.equal(search.matchesText(one, 'chiefs', { count: 5, maxEntries: 2000 }), '1 match for \u201cchiefs\u201d');

  const many = { total: 30, shown: 20 };
  assert.equal(
    search.matchesText(many, 'e', { count: 2000, maxEntries: 2000 }),
    '30 matches for \u201ce\u201d \u2014 showing the first 20 \u00b7 searching the 2000 most recent stories',
  );
  // An index smaller than its cap needs no scope note.
  assert.equal(
    search.matchesText({ total: 2, shown: 2 }, 'e', { count: 5, maxEntries: 2000 }),
    '2 matches for \u201ce\u201d',
  );
});

// A minimal DOM double: renderResults must only use createElement,
// appendChild, textContent, className and href — never innerHTML.
const fakeDoc = () => {
  const make = (tag) => ({
    tagName: tag,
    children: [],
    className: '',
    textContent: '',
    href: '',
    innerHTML: undefined,
    appendChild(child) { this.children.push(child); return child; },
    removeChild(child) { this.children = this.children.filter((c) => c !== child); return child; },
    get firstChild() { return this.children.length ? this.children[0] : null; },
  });
  return { createElement: make };
};

test('renderResults: links, month chips and clearing', () => {
  const doc = fakeDoc();
  const list = doc.createElement('ul');
  list.appendChild(doc.createElement('li')); // a stale row from a previous query
  const res = search.search(INDEX, 'chiefs');
  search.renderResults(doc, list, res, '/stories/');
  assert.equal(list.children.length, 1); // stale row cleared, one result
  const item = list.children[0];
  assert.equal(item.tagName, 'li');
  assert.equal(item.className, 'site-search-result');
  const [link, month] = item.children;
  assert.equal(link.tagName, 'a');
  assert.equal(link.href, '/stories/chiefs-qb/');
  assert.equal(link.textContent, 'Chiefs extend their franchise quarterback');
  assert.equal(month.className, 'site-search-result-month');
  assert.equal(month.textContent, 'November 2026');
});

test('renderResults: undated results carry no month chip', () => {
  const doc = fakeDoc();
  const list = doc.createElement('ul');
  const res = search.search(INDEX, 'undated');
  search.renderResults(doc, list, res, '/stories/');
  const item = list.children[0];
  assert.equal(item.children.length, 1); // link only, no month span
  assert.equal(item.children[0].href, '/stories/undated-lookback/');
});

test('renderResults: a headline can never inject markup', () => {
  const doc = fakeDoc();
  const list = doc.createElement('ul');
  const evil = [{ entry: { t: '<script>alert(1)</script>', s: 'x"onmouseover="y', m: '2026-01' } }];
  search.renderResults(doc, list, { matches: evil }, '/stories/');
  const item = list.children[0];
  const [link] = item.children;
  // The title stays plain text and the slug stays URL-encoded: no markup,
  // no attribute breakout.
  assert.equal(link.textContent, '<script>alert(1)</script>');
  assert.equal(link.innerHTML, undefined);
  assert.equal(link.href, '/stories/x%22onmouseover%3D%22y/');
});

test('renderResults: an empty result clears the list', () => {
  const doc = fakeDoc();
  const list = doc.createElement('ul');
  list.appendChild(doc.createElement('li'));
  search.renderResults(doc, list, { matches: [] }, '/stories/');
  assert.equal(list.children.length, 0);
});