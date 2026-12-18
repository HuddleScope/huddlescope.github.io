/* Story view modes (issue #561 / HS-RD-04): List, Grid and Compact for
 * the homepage's ranked story feed and, since issue #606 (HS-RD-17),
 * the /saved/ and /following/ card listings — every page with a
 * [data-view-selector] gets the controls.
 *
 * The mode lives in one attribute, body[data-view-mode], and CSS does
 * all the layout: the same DOM list is reused, so sort order, focus,
 * loaded items and the scroll position survive a mode switch. The
 * automatic mode (the default) shows List below 1600px and Grid at or
 * above it — the switch itself is a media query, and the resize
 * listener here only re-syncs the pressed states while in automatic
 * mode. An explicit choice (persisted through HSPrefs, key
 * "huddlescope:view-mode:v1") overrides the automatic default until
 * "Use automatic layout" in the Explore menu clears it.
 *
 * Without this script the selector and the Explore item stay hidden and
 * the automatic defaults still apply — the enhancement is cosmetic. */
(function () {
  "use strict";

  var MODES = ["list", "grid", "compact"];
  var SCOPE = "view-mode";
  var AUTO = "auto";

  var body = document.body;
  if (!body) return;
  var selector = document.querySelector("[data-view-selector]");
  if (!selector) return; /* no view selector on this page */

  var buttons = selector.querySelectorAll("[data-view-mode-button]");
  var autoItem = document.querySelector("[data-view-auto]");
  var wide = window.matchMedia("(min-width: 100rem)");

  function stored() {
    if (!window.HSPrefs) return null;
    var value = window.HSPrefs.get(SCOPE);
    return MODES.indexOf(value) >= 0 ? value : null;
  }

  var mode = stored() || AUTO;

  function effective() {
    return mode === AUTO ? (wide.matches ? "grid" : "list") : mode;
  }

  function apply() {
    body.setAttribute("data-view-mode", mode);
    var eff = effective();
    for (var i = 0; i < buttons.length; i++) {
      buttons[i].setAttribute(
        "aria-pressed",
        buttons[i].getAttribute("data-view-mode-button") === eff ? "true" : "false"
      );
    }
    if (autoItem) autoItem.setAttribute("aria-pressed", mode === AUTO ? "true" : "false");
  }

  function setMode(next) {
    mode = next;
    if (window.HSPrefs) {
      if (next === AUTO) window.HSPrefs.remove(SCOPE);
      else window.HSPrefs.set(SCOPE, next);
    }
    apply();
  }

  for (var i = 0; i < buttons.length; i++) {
    buttons[i].addEventListener("click", function () {
      setMode(this.getAttribute("data-view-mode-button"));
    });
  }
  if (autoItem) {
    autoItem.addEventListener("click", function () {
      setMode(AUTO);
    });
  }

  /* Re-evaluate on resize only while in automatic mode; an explicit
     choice ignores the viewport width. */
  function onViewportChange() {
    if (mode === AUTO) apply();
  }
  if (wide.addEventListener) wide.addEventListener("change", onViewportChange);
  else if (wide.addListener) wide.addListener(onViewportChange);

  /* Reveal the enhancement: the selector and the Explore item render
     hidden and appear only once this script can serve them. */
  selector.hidden = false;
  if (autoItem && autoItem.parentElement && autoItem.parentElement.tagName === "LI") {
    autoItem.parentElement.hidden = false;
  }
  apply();
})();