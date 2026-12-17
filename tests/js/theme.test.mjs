// Unit tests of the theme helpers (issue #570 / HS-RD-13): the pure
// pieces of web/assets/js/theme.js — preference normalisation, the
// light -> dark -> system cycle and the dark resolution. Run with
// `node --test tests/js/*.test.mjs` (scripts/site-test.sh does). The
// browser behaviour (the switch, persistence, system changes, blocked
// storage) is covered by tests/visual/theme.spec.mjs.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const theme = require('../../web/assets/js/theme.js');

test('normalizeMode maps anything unrecognised to system', () => {
  assert.equal(theme.normalizeMode('light'), 'light');
  assert.equal(theme.normalizeMode('dark'), 'dark');
  assert.equal(theme.normalizeMode('auto'), 'auto');
  assert.equal(theme.normalizeMode(null), 'auto');
  assert.equal(theme.normalizeMode(''), 'auto');
  assert.equal(theme.normalizeMode('DARK'), 'auto');
  assert.equal(theme.normalizeMode('nonsense'), 'auto');
});

test('nextMode forces the opposite theme, then resets to the system', () => {
  // On the system default the press picks the other explicit theme.
  assert.equal(theme.nextMode('auto', false), 'dark');
  assert.equal(theme.nextMode('auto', true), 'light');
  // An explicit choice resets to the system.
  assert.equal(theme.nextMode('light', false), 'auto');
  assert.equal(theme.nextMode('light', true), 'auto');
  assert.equal(theme.nextMode('dark', false), 'auto');
  assert.equal(theme.nextMode('dark', true), 'auto');
  // Stale values enter at "system", like storedMode does.
  assert.equal(theme.nextMode('bogus', false), 'dark');
});

test('isDark is explicit dark, or system on a dark-scheme device', () => {
  assert.equal(theme.isDark('dark', false), true);
  assert.equal(theme.isDark('dark', true), true);
  assert.equal(theme.isDark('light', true), false);
  assert.equal(theme.isDark('light', false), false);
  assert.equal(theme.isDark('auto', true), true);
  assert.equal(theme.isDark('auto', false), false);
});

test('storedMode reads the theme scope through HSPrefs', () => {
  const win = { HSPrefs: { get: (scope) => (scope === 'theme' ? 'dark' : null) } };
  assert.equal(theme.storedMode(win), 'dark');
  // Absent, stale or a foreign value all mean "follow the system".
  assert.equal(theme.storedMode({ HSPrefs: { get: () => null } }), 'auto');
  assert.equal(theme.storedMode({ HSPrefs: { get: () => 'teal' } }), 'auto');
  // Without HSPrefs (blocked storage before prefs.js loaded) nothing
  // persists: the site follows the system.
  assert.equal(theme.storedMode({}), 'auto');
  assert.equal(theme.storedMode(null), 'auto');
});