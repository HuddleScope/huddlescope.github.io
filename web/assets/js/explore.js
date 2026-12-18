/* Issue #559 (HS-RD-02): the masthead's Explore menu. Progressive
   enhancement only: without this script the toggle button stays hidden
   (hidden attribute) and the menu is the plain inline list the template
   renders, so Stories, Archives, Topics, Sources and RSS remain reachable
   server-rendered. With it, the menu collapses into a disclosure panel
   under the sticky masthead: Enter/Space or click toggles it, ArrowDown
   opens it and moves into the list, the arrows and Home/End move between
   items, Escape (or a click or focus leaving the control) closes it and
   returns focus to the button. Dependency-free. */
(function () {
  "use strict";

  function setup(wrap, doc) {
    var w = wrap.ownerDocument.defaultView;
    doc = doc || wrap.ownerDocument;
    var btn = wrap.querySelector("[data-explore-toggle]");
    var menu = wrap.querySelector("[data-explore-menu]");
    if (!btn || !menu) return;

    wrap.classList.add("explore-ready");
    btn.hidden = false;

    function isOpen() {
      return wrap.classList.contains("explore-open");
    }

    function setOpen(open) {
      wrap.classList.toggle("explore-open", open);
      btn.setAttribute("aria-expanded", open ? "true" : "false");
      if (open) align();
    }

    /* Issue #607 (HS-RD-18): the panel anchors under the toggle (CSS),
       and this keeps it inside the viewport when the toggle sits too
       close to the right edge (the masthead wraps at narrow widths). */
    function align() {
      var wrapRect = wrap.getBoundingClientRect();
      var w = menu.offsetWidth || 0;
      var vw = doc.documentElement.clientWidth || w;
      var left = 0;
      if (wrapRect.left + w > vw - 8) left = vw - 8 - w - wrapRect.left;
      if (left < 8 - wrapRect.left) left = 8 - wrapRect.left;
      menu.style.left = left ? left + "px" : "";
    }

    w.addEventListener("resize", function () {
      if (isOpen()) align();
    });

    function items() {
      /* Issue #561: the menu can also hold the "Use automatic layout"
         button; hidden entries (no view-mode script) stay out. */
      var links = menu.querySelectorAll("a, button");
      var out = [];
      for (var i = 0; i < links.length; i++) {
        if (links[i].offsetParent !== null) out.push(links[i]);
      }
      return out;
    }

    function openAndFocus(index) {
      setOpen(true);
      var list = items();
      if (list.length) list[Math.max(0, Math.min(index, list.length - 1))].focus();
    }

    btn.addEventListener("click", function () {
      if (isOpen()) {
        setOpen(false);
      } else {
        openAndFocus(0);
      }
    });

    document.addEventListener("keydown", function (ev) {
      if (!isOpen()) {
        if (ev.key === "ArrowDown" && document.activeElement === btn) {
          ev.preventDefault();
          openAndFocus(0);
        }
        return;
      }
      if (ev.key === "Escape") {
        setOpen(false);
        btn.focus();
        return;
      }
      var list = items();
      var i = list.indexOf(document.activeElement);
      if (i === -1) return;
      if (ev.key === "ArrowDown") {
        ev.preventDefault();
        list[(i + 1) % list.length].focus();
      } else if (ev.key === "ArrowUp") {
        ev.preventDefault();
        list[(i - 1 + list.length) % list.length].focus();
      } else if (ev.key === "Home") {
        ev.preventDefault();
        list[0].focus();
      } else if (ev.key === "End") {
        ev.preventDefault();
        list[list.length - 1].focus();
      }
    });

    document.addEventListener("click", function (ev) {
      if (isOpen() && !wrap.contains(ev.target)) setOpen(false);
    });

    // Tabbing (or clicking) out of the whole control closes the panel.
    wrap.addEventListener("focusout", function (ev) {
      if (!wrap.contains(ev.relatedTarget)) setOpen(false);
    });
  }

  function init(doc) {
    if (!doc || typeof doc.querySelectorAll !== "function") return;
    var wraps = doc.querySelectorAll("[data-explore]");
    for (var i = 0; i < wraps.length; i++) setup(wraps[i]);
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", function () {
      init(document);
    });
  } else {
    init(document);
  }
})();