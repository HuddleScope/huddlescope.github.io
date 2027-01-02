// Unit tests of the saved-story helpers (issue #567 / HS-RD-10): the
// pure helpers of web/assets/js/saved.js — the stored preference parsing
// (including corrupt-data migration), the bookmark toggle, the bounded
// reading history, the saved-list build against the public search index
// (expired stories reported, not dropped) and the status wording. Run
// with `node --test tests/js/*.test.mjs` (scripts/site-test.sh does).
// The browser behaviour (toggles, sync across references, the /saved/
// page, read marks, blocked storage) is covered by
// tests/visual/saved.spec.mjs.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const sw = require('../../web/assets/js/saved.js');

const entry = (i, s, extra = {}) => ({ t: 'Headline ' + s, s, m: '2026-12', i, at: '2026-12-01T10:00:00Z', lg: 'NFL', src: 'ESPN', ...extra });

const INDEX = {
  entries: [
    entry('s2', 'chiefs-extension', { at: '2026-12-02T10:00:00Z' }),
    entry('s1', 'shared-story', { at: '2026-12-01T10:00:00Z' }),
    entry('s3', 'cowboys-trade', { at: '2026-11-30T10:00:00Z' }),
    entry('s4', 'undated-lookback', { at: '' }),
    // A legacy page without a snapshot story ID can never be bookmarked,
    // but it must not break the list either.
    { t: 'Headline legacy', s: 'legacy-page', m: '2026-11' },
  ],
};

test('the module exposes its bounds and helpers', () => {
  assert.equal(sw.MAX_SAVED, 100);
  assert.equal(sw.MAX_HISTORY, 200);
  for (const fn of ['parseStored', 'serialize', 'toggleId', 'addToHistory', 'buildSavedList', 'resolveSaved', 'parseCopies', 'serializeCopies', 'touchCopy', 'viewableCount', 'storyUrl', 'initAll']) {
    assert.equal(typeof sw[fn], 'function', fn);
  }
});

test('parseStored reads a stored list of IDs', () => {
  assert.deepEqual(sw.parseStored('["a","b"]'), ['a', 'b']);
});

test('parseStored reads anything else as an empty list', () => {
  assert.deepEqual(sw.parseStored(null), []);
  assert.deepEqual(sw.parseStored(''), []);
  assert.deepEqual(sw.parseStored(undefined), []);
  assert.deepEqual(sw.parseStored('not json'), []);
  assert.deepEqual(sw.parseStored('{"a":1}'), []);
  assert.deepEqual(sw.parseStored('"a"'), []);
});

test('corrupt data migrates: bad entries are skipped, the rest survive', () => {
  assert.deepEqual(sw.parseStored('["a",42,null,"","  ","a","b"]'), ['a', 'b']);
});

test('parseStored is bounded and deduplicates', () => {
  const many = JSON.stringify(Array.from({ length: 150 }, (_, i) => 'id' + i));
  assert.equal(sw.parseStored(many, 100).length, 100);
  assert.deepEqual(sw.parseStored('["b","b","a"]'), ['b', 'a']);
});

test('serialize round-trips through parseStored', () => {
  assert.deepEqual(sw.parseStored(sw.serialize(['a', 'b'])), ['a', 'b']);
  assert.equal(sw.serialize(null), '[]');
  assert.equal(sw.serialize(undefined), '[]');
});

test('toggleId saves a story and unsaves it again', () => {
  const added = sw.toggleId([], 's1');
  assert.deepEqual(added.ids, ['s1']);
  assert.equal(added.saved, true);
  const removed = sw.toggleId(['s1', 's2'], 's1');
  assert.deepEqual(removed.ids, ['s2']);
  assert.equal(removed.saved, false);
});

test('toggleId keeps the list bounded and never duplicates', () => {
  const full = Array.from({ length: 100 }, (_, i) => 'id' + i);
  const result = sw.toggleId(full, 'new-one');
  assert.equal(result.saved, false);
  assert.equal(result.ids.length, 100);
  const again = sw.toggleId(['a', 'b'], 'a');
  assert.deepEqual(again.ids, ['b']);
});

test('addToHistory puts the newest read first and deduplicates', () => {
  assert.deepEqual(sw.addToHistory(['a', 'b'], 'c'), ['c', 'a', 'b']);
  assert.deepEqual(sw.addToHistory(['c', 'a', 'b'], 'c'), ['c', 'a', 'b']);
});

test('addToHistory is bounded', () => {
  const full = Array.from({ length: 200 }, (_, i) => 'id' + i);
  const next = sw.addToHistory(full, 'newest');
  assert.equal(next.length, 200);
  assert.equal(next[0], 'newest');
  assert.equal(next.includes('id199'), false);
});

test('buildSavedList resolves titles newest first and reports expired IDs', () => {
  const result = sw.buildSavedList(['s1', 's2', 'gone-1', 'gone-2'], INDEX);
  assert.deepEqual(result.items.map((it) => it.i), ['s2', 's1']);
  assert.equal(result.expired, 2);
  // Issue #670 (HS-069): the same expired IDs ride along — the /saved/
  // render stores them so the masthead badge can subtract them.
  assert.deepEqual(result.expiredIds, ['gone-1', 'gone-2']);
  assert.equal(result.items[0].t, 'Headline chiefs-extension');
});

// Issue #671 (HS-070): the bounded local snapshot. The copy store is a
// JSON array in LRU order (oldest first), validated on read like the ID
// lists: corrupt entries drop, a hand-edited body is re-capped, and an
// oversized store evicts its oldest copies instead of failing.

const copy = (id, bodyLen = 10) => ({
  i: id, s: id + '-slug', u: '/stories/' + id + '-slug/', t: 'Title ' + id,
  lg: 'NFL', src: 'ESPN', at: '2026-12-01T10:00:00Z', sum: 'Summary ' + id,
  img: '', credit: '', body: 'x'.repeat(bodyLen),
});

test('parseCopies reads a stored copy list and migrates corrupt data', () => {
  assert.deepEqual(sw.parseCopies(null), []);
  assert.deepEqual(sw.parseCopies(''), []);
  assert.deepEqual(sw.parseCopies('not json'), []);
  assert.deepEqual(sw.parseCopies('{"a":1}'), []);
  assert.deepEqual(sw.parseCopies(JSON.stringify([copy('a'), copy('b')])), [copy('a'), copy('b')]);
  // Junk entries drop; missing fields normalize to empty strings.
  const migrated = sw.parseCopies(JSON.stringify([null, 42, [], 'a', { i: 'ok', t: 5 }, copy('b')]));
  assert.deepEqual(migrated.map((c) => c.i), ['ok', 'b']);
  assert.equal(migrated[0].t, '');
  assert.equal(migrated[0].body, '');
});

test('parseCopies re-caps a hand-edited body', () => {
  const huge = sw.parseCopies(JSON.stringify([copy('a', 700000)]));
  assert.equal(huge[0].body.length, 65536);
});

test('an oversized copy store evicts its oldest copies, never fails', () => {
  // Ten ~64 KB copies exceed the 500 KB total: the oldest go first.
  const ids = Array.from({ length: 10 }, (_, i) => 'copy-' + i);
  const store = sw.parseCopies(JSON.stringify(ids.map((id) => copy(id, 65536))));
  assert.ok(store.length < 10, 'the store stays bounded');
  assert.equal(store[store.length - 1].i, 'copy-9');
  assert.equal(store.some((c) => c.i === 'copy-0'), false);
  // The ID list is untouched by eviction — it lives in its own scope.
  assert.deepEqual(sw.parseStored(sw.serialize(ids)), ids);
});

test('touchCopy replaces an entry and moves it to the newest end', () => {
  const touched = sw.touchCopy([copy('a'), copy('b')], copy('a', 20));
  assert.deepEqual(touched.map((c) => c.i), ['b', 'a']);
  assert.equal(touched[1].body.length, 20);
  // Eviction still applies after a touch: nine ~64 KB copies exceed the
  // 500 KB total, so the oldest go first and the fresh copy stays.
  const big = Array.from({ length: 8 }, (_, i) => copy('b' + i, 65536));
  const evicted = sw.touchCopy(big, copy('fresh', 65536));
  assert.equal(evicted[evicted.length - 1].i, 'fresh');
  assert.equal(evicted.length, 7);
  assert.equal(evicted.some((c) => c.i === 'b0'), false);
});

test('serializeCopies round-trips through parseCopies', () => {
  const list = [copy('a'), copy('b')];
  assert.deepEqual(sw.parseCopies(sw.serializeCopies(list)), list);
  assert.equal(sw.serializeCopies(null), '[]');
});

test('resolveSaved renders copies first and falls back to the index', () => {
  const index = { entries: [{ i: 's1', s: 'index-slug', t: 'Index title', at: '2026-12-02T10:00:00Z', lg: 'NFL', src: 'ESPN' }] };
  const copies = [copy('s1', 5)];
  copies[0].t = 'Copy title';
  copies[0].at = '2026-12-01T10:00:00Z';
  const result = sw.resolveSaved(['s1'], index, copies);
  assert.equal(result.items.length, 1);
  assert.equal(result.items[0].t, 'Copy title');
  assert.equal(result.expired, 0);
  // A saved ID without a copy resolves from the index (legacy saves).
  const legacy = sw.resolveSaved(['s1'], index, []);
  assert.equal(legacy.items[0].t, 'Index title');
  // Expired only when neither carries the story.
  const gone = sw.resolveSaved(['s1', 'lost'], index, []);
  assert.equal(gone.expired, 1);
  assert.deepEqual(gone.expiredIds, ['lost']);
  const copySavesIt = sw.resolveSaved(['lost'], index, [copy('lost')]);
  assert.equal(copySavesIt.expired, 0);
  assert.equal(copySavesIt.items[0].t, 'Title lost');
});

test('resolveSaved keeps the newest-first order across copies and index', () => {
  const index = { entries: [{ i: 'newer', s: 'newer-slug', t: 'Newer', at: '2026-12-03T10:00:00Z', lg: '', src: '' }] };
  const copies = [copy('older', 5)];
  copies[0].at = '2026-12-01T10:00:00Z';
  const result = sw.resolveSaved(['older', 'newer'], index, copies);
  assert.deepEqual(result.items.map((it) => it.i), ['newer', 'older']);
});

// Issue #670 (HS-069): the honest badge count. The expired set is the
// saved-minus-index-resolvable set the last /saved/ render recorded; the
// badge subtracts its intersection with the saved list on every page.
test('viewableCount subtracts the recorded expired set', () => {
  assert.equal(sw.viewableCount(['s1', 's2'], ['gone-1']), 2);
  assert.equal(sw.viewableCount(['s1', 's2'], ['s1']), 1);
  assert.equal(sw.viewableCount(['s1', 's2'], ['s1', 's2']), 0);
  // Stale entries (unsaved since the last render) and junk are ignored.
  assert.equal(sw.viewableCount(['s1'], ['stale', 42, null]), 1);
  assert.equal(sw.viewableCount([], ['s1']), 0);
  assert.equal(sw.viewableCount(null, null), 0);
  assert.equal(sw.viewableCount(['s1'], undefined), 1);
});

test('buildSavedList sorts undated stories last with the slug as tiebreak', () => {
  const result = sw.buildSavedList(['s4', 's3', 's1'], INDEX);
  assert.deepEqual(result.items.map((it) => it.i), ['s1', 's3', 's4']);
});

test('buildSavedList survives an empty or missing index', () => {
  const empty = sw.buildSavedList(['s1'], { entries: [] });
  assert.deepEqual(empty.items, []);
  assert.equal(empty.expired, 1);
  const missing = sw.buildSavedList(['s1'], null);
  assert.equal(missing.expired, 1);
  assert.deepEqual(sw.buildSavedList([], INDEX).items, []);
});

// Issue #604 (HS-RD-15): the saved-story links must be site-root-
// relative, never page-relative — on /saved/ a relative "stories/<id>/"
// resolves to /saved/stories/<id>/ and 404s.
test('storyUrl builds base-path-aware story links', () => {
  assert.equal(sw.storyUrl('/stories/', 'chiefs-extension'), '/stories/chiefs-extension/');
  assert.equal(sw.storyUrl(null, 'chiefs-extension'), '/stories/chiefs-extension/');
  assert.equal(sw.storyUrl('', 'chiefs-extension'), '/stories/chiefs-extension/');
  assert.equal(sw.storyUrl(undefined, '49ers-sign-kicker'), '/stories/49ers-sign-kicker/');
  // Slug encoding and the trailing slash (story pages are directories).
  assert.equal(sw.storyUrl('/stories/', 'a b/c?'), '/stories/a%20b%2Fc%3F/');
  // Whatever the page the script runs on, the URL never starts relative.
  for (const base of ['/stories/', '/stories', '/deep/stories/']) {
    const url = sw.storyUrl(base, 's1');
    assert.equal(url, base + 's1/');
    assert.ok(!url.startsWith('stories/'));
  }
});

test('ageLabel renders the shared relative wording', () => {
  const now = Date.parse('2026-12-16T12:00:00Z');
  assert.equal(sw.ageLabel('2026-12-16T11:59:30Z', now), 'just now');
  assert.equal(sw.ageLabel('2026-12-16T11:30:00Z', now), '30m ago');
  assert.equal(sw.ageLabel('2026-12-16T09:00:00Z', now), '3h ago');
  assert.equal(sw.ageLabel('2026-12-14T12:00:00Z', now), '2d ago');
  assert.equal(sw.ageLabel('', now), '');
  assert.equal(sw.ageLabel('not a date', now), '');
  assert.equal(sw.ageLabel('2026-12-16T13:00:00Z', now), '');
});

test('the status wording is pinned', () => {
  assert.equal(sw.countText(1), '1 story saved.');
  assert.equal(sw.countText(3), '3 stories saved.');
  assert.equal(sw.emptyText(), 'You have not saved any stories yet.');
  // Issue #670 (HS-069): the expired note names the coverage window.
  assert.equal(
    sw.expiredText(1),
    'One saved story is no longer in recent coverage. HuddleScope keeps roughly the last 7 days of coverage, so a saved story leaves the list when its story does.'
  );
  assert.equal(
    sw.expiredText(2),
    '2 saved stories are no longer in recent coverage. HuddleScope keeps roughly the last 7 days of coverage, so a saved story leaves the list when its story does.'
  );
  assert.equal(sw.historyText(0), 'No stories read on this device yet.');
  assert.equal(sw.historyText(1), '1 story read on this device.');
  assert.equal(sw.historyText(4), '4 stories read on this device.');
  assert.equal(sw.historyClearedText(), 'Reading history cleared.');
  assert.equal(sw.bookmarkLabel(false, 'Trade'), 'Save: Trade');
  assert.equal(sw.bookmarkLabel(true, 'Trade'), 'Saved: Trade');
});

test('initAll does nothing without the preference helper', () => {
  // The Node environment has no window/document: the guard returns null
  // instead of throwing (the script is safe to load anywhere).
  assert.equal(sw.initAll(null), null);
});
// ---------------------------------------------------------------------
// Issue #638 (HS-044): story images on the saved cards. The page
// resolves each saved story's own shell (/stories/<slug>/) instead of
// growing the shared search index: at most one fetch per slug per page
// session, bounded concurrency, cached for the session. The fetch and
// the figure read-back live in the DOM pass (tests/visual/saved.spec.mjs
// covers them); the work-list resolution is pure and pinned here.
// ---------------------------------------------------------------------

test('the module exposes the issue #638 helpers and the shell bound', () => {
  assert.equal(sw.SHELL_CONCURRENCY, 4);
  assert.equal(typeof sw.pendingShells, 'function');
});

test('pendingShells lists the slugs whose shell is not resolved yet', () => {
  const items = [
    { i: 's1', s: 'alpha-story' },
    { i: 's2', s: 'beta-story' },
    { i: 's3', s: 'alpha-story' }, // two saved stories can share a slug
    { i: 's4', s: '' },            // no slug: nothing to resolve
    { i: 's5' },                   // no slug field at all
  ];
  assert.deepEqual(sw.pendingShells(items, {}), ['alpha-story', 'beta-story']);
});

test('pendingShells skips cached slugs', () => {
  const items = [{ i: 's1', s: 'alpha-story' }, { i: 's2', s: 'beta-story' }];
  // alpha is cached — with a figure or resolved to null (the shell had
  // no eligible image); both count as resolved and never fetch again.
  assert.deepEqual(sw.pendingShells(items, { 'alpha-story': null }), ['beta-story']);
  assert.deepEqual(sw.pendingShells(items, { 'alpha-story': {} }), ['beta-story']);
  // Both cached: nothing left to do (an in-flight slug is filtered by
  // the queue itself, not by the cache).
  assert.deepEqual(sw.pendingShells(items, { 'alpha-story': null, 'beta-story': null }), []);
  // A missing cache reads as "nothing resolved yet".
  assert.deepEqual(sw.pendingShells(items), ['alpha-story', 'beta-story']);
  assert.deepEqual(sw.pendingShells(null, {}), []);
  assert.deepEqual(sw.pendingShells([], {}), []);
});
