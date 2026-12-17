/* Theme switch (issue #570 / HS-RD-13).
 *
 * One control drives the device preference: a press forces the opposite
 * explicit theme (the sun/moon switch), a press on an explicit choice
 * resets to the system. The choice persists through HSPrefs ("theme"
 * scope, values "light" / "dark" / absent for system) and is applied to
 * <html data-theme="dark">. The
 * pre-paint bootstrap in partials/head.html already resolved the stored
 * value; this script reveals the (hidden) masthead button, keeps its
 * glyph, label and the status announcement in sync, follows system
 * changes while the preference is "system", and removes the preference
 * on reset. Blocked storage degrades to a session-only choice through
 * HSPrefs — the switch keeps working, it just does not persist.
 * Dependency-free; the site is fully usable without it.
 *
 * UMD like the other site scripts: the pure helpers (normalizeMode,
 * nextMode, isDark) are exported for tests/js/theme.test.mjs; the
 * browser behaviour is covered by tests/visual/theme.spec.mjs. */
(function (root, factory) {
  "use strict";
  var api = factory();
  if (typeof module !== "undefined" && module.exports) {
    module.exports = api;
  }
  if (root && typeof root.document !== "undefined") {
    if (root.document.readyState === "loading") {
      root.document.addEventListener("DOMContentLoaded", function () { api.init(root); });
    } else {
      api.init(root);
    }
  }
})(typeof window !== "undefined" ? window : null, function () {
  "use strict";

  var SCOPE = "theme";
  var LABELS = {
    light: "Theme: light. Activate to switch to dark.",
    dark: "Theme: dark. Activate to reset to the system theme.",
    auto: "Theme: system. Activate to switch the theme."
  };
  var ANNOUNCE = {
    light: "Light theme",
    dark: "Dark theme",
    auto: "Using the system theme"
  };

  function prefsOf(win) {
    return win && win.HSPrefs ? win.HSPrefs : null;
  }

  /* The stored preference: "light", "dark" or "auto". Absent, stale or
     hand-edited values are treated as "auto" (follow the system). */
  function normalizeMode(value) {
    return value === "light" || value === "dark" ? value : "auto";
  }

  function storedMode(win) {
    var store = prefsOf(win);
    return store ? normalizeMode(store.get(SCOPE)) : "auto";
  }

  /* One press forces the opposite explicit theme (the sun/moon switch);
     a press on an explicit choice resets to the system. */
  function nextMode(mode, systemIsDark) {
    var m = normalizeMode(mode);
    if (m !== "auto") return "auto";
    return systemIsDark ? "light" : "dark";
  }

  /* Dark applies for an explicit dark choice, or for "system" on a
     dark-scheme device. */
  function isDark(mode, systemDark) {
    var m = normalizeMode(mode);
    return m === "dark" || (m === "auto" && !!systemDark);
  }

  function systemDark(win) {
    return !!(win && typeof win.matchMedia === "function" &&
      win.matchMedia("(prefers-color-scheme: dark)").matches);
  }

  function apply(win, mode) {
    var dark = isDark(mode, systemDark(win));
    if (dark) win.document.documentElement.setAttribute("data-theme", "dark");
    else win.document.documentElement.removeAttribute("data-theme");
    return dark;
  }

  function init(win) {
    var doc = win.document;
    var button = doc.querySelector("[data-theme-toggle]");
    if (!button) return;
    var status = doc.querySelector("[data-theme-status]");

    function render(mode) {
      button.setAttribute("data-theme-mode", mode);
      button.setAttribute("aria-label", LABELS[mode]);
      button.setAttribute("title", LABELS[mode]);
      if (status) status.textContent = ANNOUNCE[mode];
    }

    var mode = storedMode(win);
    apply(win, mode);
    render(mode);
    button.hidden = false;

    button.addEventListener("click", function () {
      var next = nextMode(storedMode(win), systemDark(win));
      var store = prefsOf(win);
      if (store) {
        if (next === "auto") store.remove(SCOPE);
        else store.set(SCOPE, next);
      }
      /* Without HSPrefs the choice still serves this session. */
      mode = next;
      apply(win, mode);
      render(mode);
    });

    /* System changes matter while the preference is "system". */
    if (typeof win.matchMedia === "function") {
      var query = win.matchMedia("(prefers-color-scheme: dark)");
      var onSystem = function () {
        if (storedMode(win) === "auto") {
          apply(win, "auto");
          render("auto");
        }
      };
      if (typeof query.addEventListener === "function") {
        query.addEventListener("change", onSystem);
      } else if (typeof query.addListener === "function") {
        query.addListener(onSystem);
      }
    }
  }

  return {
    SCOPE: SCOPE,
    normalizeMode: normalizeMode,
    storedMode: storedMode,
    nextMode: nextMode,
    isDark: isDark,
    systemDark: systemDark,
    apply: apply,
    init: init
  };
});