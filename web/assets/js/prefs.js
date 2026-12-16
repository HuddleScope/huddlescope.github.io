/* Shared local-preference helper (issue #561 / HS-RD-04).
 *
 * window.HSPrefs is the one place the site's client-side preferences
 * touch localStorage: view mode today (assets/js/views.js), theme, saved
 * teams and bookmarks later (#570, #566, #567). Every preference gets a
 * versioned key ("huddlescope:<scope>:v1"), so a future change to what a
 * preference stores invalidates old values instead of misreading them.
 *
 * Blocked storage (private windows, enterprise policy) and failed writes
 * degrade to an in-memory table for the session: callers keep working,
 * the preference just is not persisted. Callers must still validate
 * whatever get() returns — a stored value can be stale, hand-edited or
 * from another build. Dependency-free. */
(function () {
  "use strict";

  var VERSION = "v1";
  var memory = {};
  var store = null;

  try {
    store = window.localStorage;
    /* A write probe catches browsers that expose localStorage but throw
       on setItem (Safari private mode used to behave this way). */
    var probe = "huddlescope:__probe";
    store.setItem(probe, "1");
    store.removeItem(probe);
  } catch (err) {
    store = null;
  }

  function key(scope) {
    return "huddlescope:" + scope + ":" + VERSION;
  }

  window.HSPrefs = {
    /* True when preferences persist across sessions on this browser. */
    persistent: store !== null,
    key: key,
    get: function (scope) {
      var k = key(scope);
      try {
        if (store !== null) return store.getItem(k);
      } catch (err) {
        /* fall through to memory */
      }
      return Object.prototype.hasOwnProperty.call(memory, k) ? memory[k] : null;
    },
    set: function (scope, value) {
      var k = key(scope);
      memory[k] = String(value);
      try {
        if (store !== null) store.setItem(k, String(value));
      } catch (err) {
        /* quota or blocked: the in-memory copy still serves this session */
      }
    },
    remove: function (scope) {
      var k = key(scope);
      delete memory[k];
      try {
        if (store !== null) store.removeItem(k);
      } catch (err) {
        /* ignore */
      }
    }
  };
})();