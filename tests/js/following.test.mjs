// Unit tests of the following helpers (issue #566 / HS-RD-09): the pure
// helpers of web/assets/js/following.js — the stored preference parsing,
// the star toggle, the story merge (deduplication by story ID, league
// filter, removed teams) and the status wording. Run with
// `node --test tests/js/*.test.mjs` (scripts/site-test.sh does). The
// browser behaviour (stars, the sidebar panel, the /following/ page,
// blocked storage) is covered by tests/visual/following.spec.mjs.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const fw = require('../../web/assets/js/following.js');

const team = (s, n, extra = {}) => ({ s, n, ...extra });
const story = (i, s, extra = {}) => ({ i, s, t: 'Headline ' + s, at: '2026-12-01T10:00:00Z', lg: 'NFL', ts: ['kansas-city-chiefs'], ...extra });

const INDEX = {
  stories: [
    story('s2', 'chiefs-extension', { at: '2026-12-02T10:00:00Z' }),
    story('s1', 'shared-story', { at: '2026-12-01T10:00:00Z', ts: ['kansas-city-chiefs', 'dallas-cowboys'] }),
    story('s3', 'cowboys-trade', { at: '2026-11-30T10:00:00Z', ts: ['dallas-cowboys'] }),
    story('s4', 'undated-lookback', { at: '', ts: ['kansas-city-chiefs'] }),
    story('s5', 'hurricanes-hire', { lg: 'FBS', ts: ['miami-hurricanes'] }),
  ],
  teams: [
    team('kansas-city-chiefs', 'Kansas City Chiefs', { l: 'NFL' }),
    team('dallas-cowboys', 'Dallas Cowboys', { l: 'NFL' }),
    team('miami-hurricanes', 'Miami Hurricanes', { l: 'FBS' }),
  ],
};

test('the module exports the pure helpers', () => {
  for (const name of ['parseStored', 'serialize', 'toggleId', 'mergeStories', 'leagueOptions', 'ageLabel', 'starLabel']) {
    assert.equal(typeof fw[name], 'function', name);
  }
});

test('parseStored reads a stored list and ignores junk', () => {
  assert.deepEqual(fw.parseStored(JSON.stringify(['kansas-city-chiefs', 'dallas-cowboys'])), ['kansas-city-chiefs', 'dallas-cowboys']);
  assert.deepEqual(fw.parseStored(null), [], 'empty storage starts empty');
  assert.deepEqual(fw.parseStored(''), []);
  assert.deepEqual(fw.parseStored('{oops'), [], 'hand edits never crash');
  assert.deepEqual(fw.parseStored('{"chiefs":true}'), [], 'an object is not a list');
  assert.deepEqual(fw.parseStored(JSON.stringify(['chiefs', 'chiefs', ' chiefs ', '', 7, null])), ['chiefs'], 'deduped, trimmed, typed');
});

test('parseStored is bounded by MAX_FOLLOWED', () => {
  const many = Array.from({ length: fw.MAX_FOLLOWED + 20 }, (_, i) => 'team-' + i);
  assert.equal(fw.parseStored(JSON.stringify(many)).length, fw.MAX_FOLLOWED);
});

test('serialize round-trips through parseStored', () => {
  assert.deepEqual(fw.parseStored(fw.serialize(['kansas-city-chiefs', 'dallas-cowboys'])), ['kansas-city-chiefs', 'dallas-cowboys']);
  assert.equal(fw.serialize(), '[]');
});

test('toggleId follows then unfollows', () => {
  const added = fw.toggleId(['chiefs'], 'cowboys');
  assert.equal(added.following, true);
  assert.deepEqual(added.ids, ['chiefs', 'cowboys']);
  const removed = fw.toggleId(['chiefs', 'cowboys'], 'chiefs');
  assert.equal(removed.following, false);
  assert.deepEqual(removed.ids, ['cowboys']);
});

test('toggleId never grows past the cap', () => {
  const full = Array.from({ length: fw.MAX_FOLLOWED }, (_, i) => 'team-' + i);
  const result = fw.toggleId(full, 'one-too-many');
  assert.equal(result.following, false);
  assert.equal(result.ids.length, fw.MAX_FOLLOWED);
});

test('mergeStories merges across followed teams, newest first', () => {
  const merged = fw.mergeStories(INDEX, ['kansas-city-chiefs', 'dallas-cowboys'], 'All');
  assert.deepEqual(merged.items.map((it) => it.i), ['s2', 's1', 's3', 's4'], 'undated stories sort last');
  assert.deepEqual(merged.teams.map((t) => t.s), ['dallas-cowboys', 'kansas-city-chiefs'], 'by name');
  assert.deepEqual(merged.removed, []);
});

test('mergeStories deduplicates a story shared by two followed teams', () => {
  const merged = fw.mergeStories(INDEX, ['kansas-city-chiefs', 'dallas-cowboys'], 'All');
  const shared = merged.items.filter((it) => it.i === 's1');
  assert.equal(shared.length, 1, 'the shared story appears once');
});

test('mergeStories honors the league filter', () => {
  const merged = fw.mergeStories(INDEX, ['kansas-city-chiefs', 'dallas-cowboys', 'miami-hurricanes'], 'FBS');
  assert.deepEqual(merged.items.map((it) => it.i), ['s5']);
  const all = fw.mergeStories(INDEX, ['kansas-city-chiefs', 'dallas-cowboys', 'miami-hurricanes'], 'All');
  assert.equal(all.items.length, 5);
});

test('mergeStories reports teams the index no longer knows', () => {
  const merged = fw.mergeStories(INDEX, ['kansas-city-chiefs', 'ghost-team'], 'All');
  assert.deepEqual(merged.removed, ['ghost-team'], 'removed and disabled teams are reported');
  assert.deepEqual(merged.teams.map((t) => t.s), ['kansas-city-chiefs']);
});

test('mergeStories tolerates a missing or malformed index', () => {
  assert.deepEqual(fw.mergeStories(null, ['chiefs'], 'All'), { items: [], teams: [], removed: ['chiefs'] });
  assert.deepEqual(fw.mergeStories({ stories: null, teams: null }, [], 'All'), { items: [], teams: [], removed: [] });
});

test('leagueOptions lists the leagues the feed actually carries', () => {
  const merged = fw.mergeStories(INDEX, ['kansas-city-chiefs', 'miami-hurricanes'], 'All');
  assert.deepEqual(fw.leagueOptions(merged.items), ['FBS', 'NFL']);
  assert.deepEqual(fw.leagueOptions([]), []);
});

// Issue #605 (HS-RD-16): every URL the script builds must be
// base-path aware — on /following/ a relative "stories/<id>/" resolves
// to /following/stories/<id>/ and 404s, and the panel's "teams/" and
// "following/" links break the same way from any nested page.
test('storyUrl builds base-path-aware story links', () => {
  assert.equal(fw.storyUrl('/stories/', 'chiefs-extension'), '/stories/chiefs-extension/');
  assert.equal(fw.storyUrl(null, 'chiefs-extension'), '/stories/chiefs-extension/');
  assert.equal(fw.storyUrl('', 'chiefs-extension'), '/stories/chiefs-extension/');
  assert.equal(fw.storyUrl(undefined, 'cowboys-trade'), '/stories/cowboys-trade/');
  assert.equal(fw.storyUrl('/stories/', 'a b/c?'), '/stories/a%20b%2Fc%3F/');
  // Whatever the page the script runs on, the URL never starts relative.
  for (const base of ['/stories/', '/stories', '/deep/stories/']) {
    const url = fw.storyUrl(base, 's1');
    assert.equal(url, base + 's1/');
    assert.ok(!url.startsWith('stories/'));
  }
});

test('sectionUrl keeps the layout base and falls back to the root', () => {
  assert.equal(fw.sectionUrl('/teams/', '/teams/'), '/teams/');
  assert.equal(fw.sectionUrl('/following/', '/following/'), '/following/');
  assert.equal(fw.sectionUrl(null, '/teams/'), '/teams/');
  assert.equal(fw.sectionUrl('', '/following/'), '/following/');
});

test('ageLabel formats relative ages and stays blank for skew', () => {
  const now = Date.parse('2026-12-16T12:00:00Z');
  assert.equal(fw.ageLabel('2026-12-16T11:58:00Z', now), '2m ago');
  assert.equal(fw.ageLabel('2026-12-16T11:59:30Z', now), 'just now');
  assert.equal(fw.ageLabel('2026-12-16T09:00:00Z', now), '3h ago');
  assert.equal(fw.ageLabel('2026-12-14T12:00:00Z', now), '2d ago');
  assert.equal(fw.ageLabel('', now), '', 'undated stories show no chip');
  assert.equal(fw.ageLabel('2026-12-17T12:00:00Z', now), '', 'a badly skewed clock shows no chip');
  assert.equal(fw.ageLabel('not a date', now), '');
});

test('the status wording is pinned', () => {
  assert.equal(fw.emptyText(), 'You are not following any teams yet.');
  assert.equal(fw.removedText(1), 'One followed team no longer publishes coverage here.');
  assert.equal(fw.removedText(3), '3 followed teams no longer publish coverage here.');
  assert.equal(fw.starLabel(true, 'Dallas Cowboys'), 'Following Dallas Cowboys');
  assert.equal(fw.starLabel(false, 'Dallas Cowboys'), 'Follow Dallas Cowboys');
});