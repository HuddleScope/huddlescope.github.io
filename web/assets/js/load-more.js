/* Load more on paginated HTML (issue #568 / HS-RD-11).
 *
 * Every server-rendered nav.pager with a rel="next" link (the story
 * archive, /stories/undated/, league story pages, team pages) gains a
 * "Load more" button: it fetches the next page's HTML from the same
 * origin, appends the page's .list-grid entries to the current list and
 * keeps the pager in sync. The pages themselves are unchanged — issue
 * #506's build-time ordering stays authoritative and the server-rendered
 * pager links remain the no-JavaScript path.
 *
 * Navigation state lives in the history: each appended page pushes a
 * state ({ hsLoadMore: <blocks appended> }), so Back truncates the feed
 * to the state it lands on and restores the reading position, while
 * Forward re-appends cached pages or fetches the missing ones. Scope
 * (the section being browsed), the sidebar tab (sidebar-tabs.js) and
 * the layout (views.js) persist on their own through HSPrefs and need
 * nothing here.
 *
 * A failed fetch leaves the reader unstuck: the error is reported in
 * the pager status and a plain page link takes the button's place. */
(function () {
  "use strict";

  var doc = document;
  var pagers = Array.prototype.slice.call(doc.querySelectorAll("nav.pager"));
  if (!pagers.length || !window.DOMParser || !window.fetch) return;

  var parser = new DOMParser();

  function enhance(pager) {
    var link = pager.querySelector("a[rel='next']");
    if (!link) return;
    var host = pager.parentElement;
    var grid = null;
    var sibling = pager.previousElementSibling;
    while (sibling) {
      if (sibling.classList && sibling.classList.contains("list-grid")) { grid = sibling; break; }
      sibling = sibling.previousElementSibling;
    }
    if (!grid && host) grid = host.querySelector(".list-grid");
    if (!grid) return;

    var status = pager.querySelector(".pager-status");

    function statusText() {
      return status ? status.textContent.trim() : "";
    }

    /* nextUrls[i] is the href that loads the page after the i-th shown
       page (i counts blocks this script appended). undefined once the
       last real page has been reached. */
    var nextUrls = [link.getAttribute("href")];
    var blocks = []; /* appended node lists, one per fetched page */
    var positions = []; /* scrollY to restore when truncating past a block */
    var dead = false; /* the button failed and became a plain link */

    var button = doc.createElement("button");
    button.type = "button";
    button.className = "pager-more";
    button.setAttribute("data-load-more", "");

    function updateButton() {
      if (dead) return;
      var url = blocks.length < nextUrls.length ? nextUrls[blocks.length] : undefined;
      if (url) {
        button.textContent = "Load more";
        button.disabled = false;
        button.setAttribute("data-next", url);
        button.removeAttribute("data-exhausted");
      } else {
        button.textContent = "That's everything";
        button.disabled = true;
        button.removeAttribute("data-next");
        button.setAttribute("data-exhausted", "");
      }
    }

    function updateStatus() {
      if (!status) return;
      var match = statusText().match(/of\s+(\d+)/);
      if (match) status.textContent = "Showing " + grid.children.length + " of " + parseInt(match[1], 10) + " stories";
    }

    function appendBlock() {
      var url = nextUrls[blocks.length];
      if (!url) return Promise.resolve(false);
      return fetch(url, { credentials: "same-origin" }).then(function (response) {
        if (!response.ok) throw new Error("HTTP " + response.status);
        return response.text();
      }).then(function (html) {
        var parsed = parser.parseFromString(html, "text/html");
        var nextGrid = parsed.querySelector(".list-grid");
        var nextPager = parsed.querySelector("nav.pager");
        if (!nextGrid) throw new Error("no list");
        var nodes = [];
        while (nextGrid.firstChild) {
          var node = nextGrid.firstChild;
          nextGrid.removeChild(node);
          grid.appendChild(node);
          nodes.push(node);
        }
        blocks.push(nodes);
        if (nextPager) {
          var nextStatus = nextPager.querySelector(".pager-status");
          if (nextStatus) status.textContent = nextStatus.textContent;
          var nextLink = nextPager.querySelector("a[rel='next']");
          nextUrls.push(nextLink ? nextLink.getAttribute("href") : undefined);
        } else {
          nextUrls.push(undefined);
        }
        updateStatus();
        return true;
      });
    }

    function truncateTo(target) {
      var restored; /* the scroll position saved before the first block
                       removed — where the reader was when they pressed
                       Load more that created it */
      while (blocks.length > target) {
        var block = blocks.pop();
        restored = positions.pop();
        for (var i = block.length - 1; i >= 0; i--) {
          if (block[i].parentNode) block[i].parentNode.removeChild(block[i]);
        }
      }
      updateButton();
      updateStatus();
      return restored;
    }

    updateButton();
    updateStatus();
    link.replaceWith(button);

    if (window.history && window.history.replaceState) {
      window.history.replaceState({ hsLoadMore: 0 }, "", window.location.href);
    }

    button.addEventListener("click", function () {
      var url = blocks.length < nextUrls.length ? nextUrls[blocks.length] : undefined;
      if (!url || button.disabled) return;
      positions.push(window.scrollY);
      button.textContent = "Loading…";
      button.disabled = true;
      appendBlock().then(function () {
        updateButton();
        if (window.history && window.history.pushState) {
          window.history.pushState({ hsLoadMore: blocks.length }, "", url);
        }
      }).catch(function () {
        positions.pop();
        /* The plain page link takes over so the reader is never stuck. */
        dead = true;
        var a = doc.createElement("a");
        a.className = "pager-link";
        a.setAttribute("rel", "next");
        a.setAttribute("href", url);
        a.textContent = "Older stories";
        button.replaceWith(a);
        if (status) status.textContent = "Could not load more here — use the page link.";
      });
    });

    window.addEventListener("popstate", function (event) {
      if (dead) return;
      var state = event.state;
      var target = state && typeof state.hsLoadMore === "number" ? state.hsLoadMore : 0;
      if (target > blocks.length) {
        /* Forward past what is cached: fetch the missing pages in order. */
        var chain = Promise.resolve();
        for (var page = blocks.length; page < target; page++) {
          chain = chain.then(function () {
            return appendBlock();
          });
        }
        chain.then(function () {
          updateButton();
        }).catch(function () {});
        return;
      }
      var restored = truncateTo(target);
      if (typeof restored === "number" && typeof window.scrollTo === "function") {
        window.scrollTo({ top: restored, behavior: "instant" });
      }
    });
  }

  pagers.forEach(enhance);
})();