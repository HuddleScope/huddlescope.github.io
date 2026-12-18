// Story detail dialog (issue #569 / HS-RD-12): clicking a story headline
// on a listing opens the story's own deep-linkable page content inside an
// accessible modal instead of navigating away.
//
// Progressive enhancement. Without this script every headline is a plain
// link to its canonical story page and the whole flow works server-side.
// A story page opened directly (typed or shared URL) is the canonical
// detail view and this script does nothing on it.
//
// The dialog is built from the canonical story page itself: the script
// fetches the same-origin page, parses it with DOMParser and moves the
// <article class="story-detail"> subtree (headline, league and team
// labels, date, prominent source link, permitted image, attributed
// excerpt and the coverage list of real publisher article links) into a
// role="dialog" container. No markup is duplicated in the templates and
// no article body is ever reproduced here — only what the canonical page
// already publishes.
//
// Behaviour:
//   - Modified clicks (Cmd/Ctrl/Shift/Alt, middle click) keep the
//     browser's open-in-tab behaviour; plain clicks open the dialog.
//   - Opening pushes a history state, so the browser Back button closes
//     the dialog; the close button, backdrop and Escape route through
//     history too so Back never becomes a dead step.
//   - Closing (any way) removes the dialog, restores the page scroll and
//     returns focus to the headline that opened it.
//   - While open, Tab cycles inside the dialog (focus trap).
//
// Any failure (fetch error, non-200, missing article) falls back to a
// plain navigation, so the reader always reaches the story. No
// dependencies, no tracking, no client Turso calls. The pure helpers are
// exported for the Node unit tests.
(function (root, factory) {
  'use strict';
  var api = factory();
  if (typeof module === 'object' && module.exports) {
    module.exports = api;
  }
  if (typeof document !== 'undefined') {
    if (document.readyState === 'loading') {
      document.addEventListener('DOMContentLoaded', function () { api.initAll(document); });
    } else {
      api.initAll(document);
    }
  }
}(this, function () {
  'use strict';

  // A story page URL is /stories/<slug>/ — exactly one path segment.
  // The archive (/stories/), its pagination (/stories/page/2/) and
  // other sections never match.
  var STORY_PAGE_RE = /^\/stories\/[^/]+\/$/;

  function isStoryLink(pathname) {
    return STORY_PAGE_RE.test(pathname);
  }

  // Modified clicks (new tab/window, copy location, …) keep the
  // browser's own behaviour and are never intercepted.
  function isModifiedEvent(event) {
    return Boolean(
      (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) ||
      (typeof event.button === "number" && event.button !== 0)
    );
  }

  function initAll(doc) {
    // Direct entry: the canonical story page IS the detail view. The
    // dialog only enhances listings that link to story pages.
    if (doc.querySelector("article.story-detail")) return;
    if (typeof doc.addEventListener !== "function") return;

    // The one dialog currently open, if any:
    // { link, scrollY, backdrop, dialog }.
    var open = null;

    function teardown() {
      if (!open) return;
      var state = open;
      open = null;
      if (state.dialog.parentNode) state.dialog.parentNode.removeChild(state.dialog);
      doc.documentElement.classList.remove("story-dialog-open");
      if (typeof state.scrollY === "number" && typeof window.scrollTo === "function") {
        window.scrollTo(0, state.scrollY);
      }
      if (state.link && state.link.focus) state.link.focus();
    }

    // Every explicit close (button, backdrop, Escape) pops the state
    // pushed at open time; popstate then does the single teardown path,
    // so the Back button and the close button stay in sync.
    function closeViaHistory() {
      if (!open) return;
      if (window.history && window.history.back) {
        window.history.back();
      } else {
        teardown();
      }
    }

    function focusables() {
      if (!open) return [];
      return Array.prototype.slice.call(
        open.dialog.querySelectorAll('a[href], button:not([disabled])')
      );
    }

    function buildDialog(article, storyUrl) {
      var backdrop = doc.createElement("div");
      backdrop.className = "story-dialog-backdrop";
      // The backdrop lives inside the dialog container so it stacks
      // above the page (a sticky masthead included); the container lets
      // pointer events through except on the backdrop and the panel, so
      // a click beside the panel closes the dialog.
      backdrop.addEventListener("click", closeViaHistory);

      var dialog = doc.createElement("div");
      dialog.className = "story-dialog";
      dialog.setAttribute("role", "dialog");
      dialog.setAttribute("aria-modal", "true");
      dialog.setAttribute("data-story-dialog", storyUrl);
      dialog.addEventListener("click", function (event) {
        if (event.target === dialog) closeViaHistory();
      });
      dialog.appendChild(backdrop);

      // Label the dialog with the story's own headline (imported from
      // the canonical page, where its id is unique on a listing page).
      var heading = article.querySelector("h1");
      if (heading && heading.id) dialog.setAttribute("aria-labelledby", heading.id);

      var close = doc.createElement("button");
      close.type = "button";
      close.className = "story-dialog-close";
      close.setAttribute("data-story-dialog-close", "");
      close.setAttribute("aria-label", "Close story details");
      // Issue #608 (HS-RD-19): a small textual hint next to the glyph so
      // the keyboard exit is discoverable, not just the backdrop click.
      close.title = "Close (Esc)";
      close.textContent = "\u00d7";
      close.addEventListener("click", closeViaHistory);

      var panel = doc.createElement("div");
      panel.className = "story-dialog-panel";
      // Issue #608 (HS-RD-19): the close control lives inside the panel,
      // above the article, so it reads as the dialog's own control at
      // every viewport instead of floating against the viewport corner.
      panel.appendChild(close);
      panel.appendChild(article);

      dialog.appendChild(panel);

      doc.body.appendChild(dialog);
      doc.documentElement.classList.add("story-dialog-open");
      close.focus();
      return { dialog: dialog };
    }

    function openDialog(href, link) {
      if (open) return;
      window.fetch(href, { credentials: "same-origin" })
        .then(function (response) {
          if (!response.ok) throw new Error("story page responded " + response.status);
          return response.text();
        })
        .then(function (html) {
          var parsed = new window.DOMParser().parseFromString(html, "text/html");
          var article = parsed.querySelector("article.story-detail");
          if (!article) throw new Error("story page has no story detail");
          var imported = doc.importNode(article, true);
          var scrollY = window.scrollY || window.pageYOffset || 0;
          var built = buildDialog(imported, href);
          open = { link: link, scrollY: scrollY, dialog: built.dialog };
          if (window.history && window.history.pushState) {
            window.history.pushState({ hsStoryDialog: href }, "", window.location.href);
          }
        })
        .catch(function () {
          // Progressive enhancement: any failure falls back to the
          // canonical page so the story is always reachable.
          window.location.assign(href);
        });
    }

    doc.addEventListener("click", function (event) {
      if (isModifiedEvent(event)) return;
      var target = event.target;
      if (!target || typeof target.closest !== "function") return;
      var link = target.closest("a[href]");
      if (!link || link.target === "_blank" || link.hasAttribute("download")) return;
      // Links inside any dialog (the global search results, this
      // dialog's own content) keep their own behaviour.
      if (link.closest('[role="dialog"]')) return;
      var url;
      try {
        url = new window.URL(link.href, window.location.href);
      } catch (e) {
        return;
      }
      if (url.origin !== window.location.origin) return;
      if (!isStoryLink(url.pathname)) return;
      event.preventDefault();
      openDialog(url.pathname + url.search + url.hash, link);
    });

    doc.addEventListener("keydown", function (event) {
      if (!open) return;
      if (event.key === "Escape") {
        event.preventDefault();
        closeViaHistory();
        return;
      }
      if (event.key === "Tab") {
        // Keep focus inside the dialog while it is open.
        var items = focusables();
        if (!items.length) return;
        var first = items[0];
        var last = items[items.length - 1];
        var active = doc.activeElement;
        if (items.indexOf(active) === -1) {
          event.preventDefault();
          (event.shiftKey ? last : first).focus();
        } else if (event.shiftKey && active === first) {
          event.preventDefault();
          last.focus();
        } else if (!event.shiftKey && active === last) {
          event.preventDefault();
          first.focus();
        }
      }
    });

    window.addEventListener("popstate", function () {
      if (open) teardown();
    });
  }

  return {
    initAll: initAll,
    isStoryLink: isStoryLink,
    isModifiedEvent: isModifiedEvent,
  };
}));