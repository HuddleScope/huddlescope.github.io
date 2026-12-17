/* Mobile bottom bar (issue #568 / HS-RD-11).
 *
 * The bar itself is server-rendered and pure CSS (shown at 700px and
 * below); this script only enhances it:
 *
 *   - it reveals the More button (a dead control without JavaScript,
 *     so it renders hidden) and wires the More sheet: a list of the
 *     remaining browse destinations, toggled with aria-expanded,
 *     closed by Escape, an outside click or a link press;
 *   - it keeps the sheet out of the way when the viewport grows past
 *     the bar's media query (rotation to a tablet or desktop width).
 *
 * The Search tab is a plain link to the archive that the global search
 * dialog (global-search.js) upgrades in place, so it always has a
 * usable fallback destination. No storage, no HTML injection, GET-only. */
(function () {
  "use strict";

  var doc = document;
  var bar = doc.querySelector("[data-bottom-bar]");
  if (!bar) return;

  var moreItem = bar.querySelector("[data-bottom-bar-more-item]");
  var more = bar.querySelector("[data-bottom-bar-more]");
  var sheet = doc.getElementById("bottom-bar-sheet") || bar.querySelector("[data-bottom-bar-sheet]");
  if (!moreItem || !more || !sheet) return;

  function open() {
    sheet.hidden = false;
    more.setAttribute("aria-expanded", "true");
    bar.setAttribute("data-sheet-open", "true");
  }

  function close() {
    sheet.hidden = true;
    more.setAttribute("aria-expanded", "false");
    bar.removeAttribute("data-sheet-open");
  }

  more.addEventListener("click", function () {
    if (sheet.hidden) open();
    else close();
  });

  doc.addEventListener("keydown", function (event) {
    if (event.key === "Escape" && !sheet.hidden) {
      close();
      more.focus();
    }
  });

  doc.addEventListener("click", function (event) {
    if (sheet.hidden) return;
    if (!sheet.contains(event.target) && !more.contains(event.target)) close();
  });

  sheet.addEventListener("click", function (event) {
    if (event.target.closest("a")) close();
  });

  /* Rotation or a resize past the bar's breakpoint: the sheet must not
     stay open over the desktop masthead. */
  var narrow = window.matchMedia("(max-width: 43.75rem)");
  function onViewportChange() {
    if (!narrow.matches) close();
  }
  if (narrow.addEventListener) narrow.addEventListener("change", onViewportChange);
  else if (narrow.addListener) narrow.addListener(onViewportChange);

  /* Reveal the More control only once the sheet works. */
  moreItem.hidden = false;
})();