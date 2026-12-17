/* Sidebar section tabs (issue #563 / HS-RD-06): Trending now and Latest
 * updates share one panel. Both lists are rendered by the server; this
 * script only reveals the tab strip (rendered hidden) and shows Trending
 * first. Without it, the two lists simply stack — no content is lost.
 *
 * Pressed state lives in aria-pressed on each button, so screen readers
 * announce the active section; switching hides one panel and shows the
 * other with no re-render, focus loss or network activity.
 *
 * Issue #568 (HS-RD-11): the chosen section persists through HSPrefs
 * (key "huddlescope:sidebar-tab:v1"), so Back navigation and reloads
 * restore the tab the reader left on. Without the script or with
 * blocked storage the Trending list simply shows first. */
(function () {
  "use strict";

  var NAMES = ["trending", "latest"];
  var SCOPE = "sidebar-tab";

  var tabs = document.querySelector("[data-sidebar-tabs]");
  if (!tabs) return; /* not the homepage */

  var buttons = Array.prototype.slice.call(tabs.querySelectorAll("[data-sidebar-tab]"));
  var panels = Array.prototype.slice.call(document.querySelectorAll("[data-sidebar-tab-panel]"));
  if (!buttons.length || !panels.length) return;

  function activate(name) {
    buttons.forEach(function (button) {
      button.setAttribute("aria-pressed", String(button.getAttribute("data-sidebar-tab") === name));
    });
    panels.forEach(function (panel) {
      panel.hidden = panel.getAttribute("data-sidebar-tab-panel") !== name;
    });
  }

  buttons.forEach(function (button) {
    button.addEventListener("click", function () {
      var name = button.getAttribute("data-sidebar-tab");
      activate(name);
      if (window.HSPrefs) window.HSPrefs.set(SCOPE, name);
    });
  });

  tabs.hidden = false;
  var saved = window.HSPrefs ? window.HSPrefs.get(SCOPE) : null;
  activate(NAMES.indexOf(saved) >= 0 ? saved : "trending");
})();