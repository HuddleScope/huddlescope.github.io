// Top-story rotator (issues #562 / HS-RD-05, #593 / HS-RD-15). One story
// per enabled league, one at a time: previous/next still move a slide, and
// while the visitor is reading the rotator advances every 5000 ms and wraps
// to the start. The rotation suspends while hovered, while the section is
// offscreen, while the tab is hidden, and stops on keyboard focus until the
// reader explicitly restarts it with the Pause/Play control; a manual pause
// survives visibility changes, manual navigation hands the reader a fresh
// five seconds while playing, and prefers-reduced-motion starts the page
// paused. The position readout is plain text: an automatic advance never
// triggers a screen-reader announcement, and the timer never moves focus
// or changes the layout.
//
// Issue #669 / HS-068: the rotator's frame is pinned to its tallest
// slide — re-measured on every switch (and on resize and after the web
// fonts land), so switching slides never shifts the ranked feed below.
// The re-measure per switch is what makes the pin self-healing: late
// layout changes — the save buttons story-cards.js reveals, images
// decoding, fonts landing — can change any slide's height after this
// script has initialised, and a pin measured once would be stale. Every
// slide is server-rendered, so the measurement is one synchronous layout
// flush; nothing paints in between. Without the script nothing is pinned
// and the stacked fallback is untouched.
//
// Without this script every slide stays visible (stacked) and the controls
// stay hidden — the server-rendered fallback. A single slide renders no
// controls and no timer at all.
//
// UMD like the other site scripts: the pure helpers (ROTATION_MS,
// wrapIndex, toggleState, startsPlaying, tallestOf) are exported for
// tests/js/featured.test.mjs; the browser behaviour is covered by
// tests/visual/featured.spec.mjs.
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

  // Issue #593: the rotation interval, in milliseconds.
  var ROTATION_MS = 5000;

  // Pure helpers (node --test):
  // wrapIndex moves `delta` slides with wrap-around at both ends.
  function wrapIndex(current, delta, total) {
    if (total <= 0) return 0;
    return (((current + delta) % total) + total) % total;
  }

  // toggleState describes the Pause/Play control for the current playing
  // state: the accessible label and which icon the button shows.
  function toggleState(playing) {
    return playing
      ? { label: "Pause top story rotation", icon: "pause" }
      : { label: "Play top story rotation", icon: "play" };
  }

  // startsPlaying: reduced motion starts the page paused (issue #593).
  function startsPlaying(reducedMotion) {
    return !reducedMotion;
  }

  // tallestOf: the tallest of the measured slide heights — the height the
  // rotator's frame reserves (issue #669 / HS-068). An empty, missing or
  // junk list reserves nothing.
  function tallestOf(heights) {
    var max = 0;
    for (var i = 0; i < (heights || []).length; i++) {
      var h = heights[i];
      if (typeof h === "number" && isFinite(h) && h > max) max = h;
    }
    return max;
  }

  function init(win) {
    var doc = win.document;
    var rootEl = doc.querySelector("[data-featured-rotator]");
    if (!rootEl) return;

    var slides = Array.prototype.slice.call(rootEl.querySelectorAll("[data-featured-slide]"));
    var controls = rootEl.querySelector("[data-featured-controls]");
    var position = controls && controls.querySelector("[data-featured-position]");
    // One slide: a static card, no controls, no timer (issue #562/#593).
    if (slides.length < 2 || !controls) return;

    var slidesEl = rootEl.querySelector("[data-featured-slides]");

    // Issue #669 / HS-068: the reserved frame. The frame keeps the feed
    // below from shifting when a shorter or taller slide takes the stage.
    // The pin is re-measured from scratch on every switch — late layout
    // changes (the save buttons story-cards.js reveals, images decoding,
    // fonts landing) can change any slide's height after init, and a
    // pin measured once would be stale — plus on resize and after the
    // web fonts land.

    // The tallest natural slide height. The hidden slides are unhidden
    // for the read — one synchronous layout flush, no paint in between —
    // and the frame is cleared first so a stretched row cannot inflate
    // the reading. The read is fractional on purpose: offsetHeight rounds
    // to whole pixels, and rounding up would pin the frame a fraction of
    // a pixel taller than the tallest slide, nudging everything below it.
    var measure = function () {
      var previous = slides.map(function (slide) { return slide.hidden; });
      if (slidesEl) slidesEl.style.minHeight = "";
      slides.forEach(function (slide) { slide.hidden = false; });
      var heights = slides.map(function (slide) { return slide.getBoundingClientRect().height; });
      slides.forEach(function (slide, i) { slide.hidden = previous[i]; });
      return tallestOf(heights);
    };

    var setPin = function (height) {
      if (slidesEl) slidesEl.style.minHeight = height > 0 ? height + "px" : "";
    };

    var remeasure = function () { setPin(measure()); };

    var current = 0;
    var timer = null;
    var hovered = false;
    var offscreen = false;
    var focusStopped = false;
    var reduced = typeof win.matchMedia === "function" &&
      win.matchMedia("(prefers-reduced-motion: reduce)").matches;
    var playing = startsPlaying(reduced);

    var toggle = rootEl.querySelector("[data-featured-toggle]");
    var iconPause = controls.querySelector('[data-featured-icon="pause"]');
    var iconPlay = controls.querySelector('[data-featured-icon="play"]');

    var show = function (index) {
      current = index;
      slides.forEach(function (slide, i) {
        slide.hidden = i !== current;
      });
      // Re-measure on every switch (issue #669 / HS-068): the pin always
      // equals the tallest slide's current natural height, so the frame
      // never collapses to a stale value when a shorter slide takes the
      // stage, and it absorbs any late layout change on the next switch.
      remeasure();
      if (position) position.textContent = (current + 1) + " / " + slides.length;
    };

    var renderToggle = function () {
      var state = toggleState(playing);
      if (toggle) {
        toggle.setAttribute("aria-label", state.label);
        toggle.setAttribute("data-playing", playing ? "true" : "false");
      }
      if (iconPause) iconPause.hidden = state.icon !== "pause";
      if (iconPlay) iconPlay.hidden = state.icon !== "play";
    };

    var suspended = function () {
      return !playing || hovered || offscreen || focusStopped || doc.hidden === true;
    };
    var stopTimer = function () {
      if (timer !== null) {
        win.clearTimeout(timer);
        timer = null;
      }
    };
    // Arm a fresh full interval — after an advance, a manual navigation,
    // or any suspension lifting. One timer is ever live (issue #593).
    var armTimer = function () {
      stopTimer();
      if (!suspended()) timer = win.setTimeout(tick, ROTATION_MS);
    };
    function tick() {
      timer = null;
      if (suspended()) return;
      show(wrapIndex(current, 1, slides.length));
      armTimer();
    }

    var move = function (delta) {
      show(wrapIndex(current, delta, slides.length));
      armTimer();
    };

    var prev = rootEl.querySelector("[data-featured-prev]");
    var next = rootEl.querySelector("[data-featured-next]");
    if (prev) prev.addEventListener("click", function () { move(-1); });
    if (next) next.addEventListener("click", function () { move(1); });
    // The Pause/Play control is the explicit restart (issue #593): it
    // clears the keyboard-focus stop and a manual pause survives every
    // visibility change until it is pressed again.
    if (toggle) toggle.addEventListener("click", function () {
      playing = !playing;
      focusStopped = false;
      renderToggle();
      armTimer();
    });

    // Keyboard parity with the buttons while the rotator has focus: left
    // and right arrows navigate, like the other directional controls.
    rootEl.addEventListener("keydown", function (event) {
      if (event.target !== rootEl && !rootEl.contains(event.target)) return;
      if (event.key === "ArrowLeft") {
        event.preventDefault();
        move(-1);
      } else if (event.key === "ArrowRight") {
        event.preventDefault();
        move(1);
      }
    });

    // Keyboard focus stops the rotation until it is explicitly restarted;
    // a pointer press on a control keeps it playing (:focus-visible is
    // keyboard-only, so mouse navigation still earns a fresh five seconds).
    rootEl.addEventListener("focusin", function (event) {
      var target = event.target;
      if (target && typeof target.matches === "function" && target.matches(":focus-visible")) {
        focusStopped = true;
        stopTimer();
      }
    });

    // Hover suspends; leaving hands back a fresh full interval.
    rootEl.addEventListener("mouseenter", function () {
      hovered = true;
      stopTimer();
    });
    rootEl.addEventListener("mouseleave", function () {
      hovered = false;
      armTimer();
    });

    // A hidden tab never advances; coming back respects a manual pause.
    doc.addEventListener("visibilitychange", function () {
      if (doc.hidden) stopTimer();
      else armTimer();
    });

    // The frame follows the layout: a resize (the 720px stacking
    // breakpoint, orientation changes, zoom) re-measures every slide,
    // and the web fonts landing re-measures the text-driven heights
    // (issue #669 / HS-068).
    var resizeTimer = null;
    win.addEventListener("resize", function () {
      if (resizeTimer !== null) win.clearTimeout(resizeTimer);
      resizeTimer = win.setTimeout(function () {
        resizeTimer = null;
        remeasure();
      }, 150);
    });
    if (doc.fonts && doc.fonts.ready && typeof doc.fonts.ready.then === "function") {
      doc.fonts.ready.then(function () { remeasure(); });
    }

    // Offscreen (scrolled outside Top stories) suspends the rotation.
    if (typeof win.IntersectionObserver === "function") {
      var observer = new win.IntersectionObserver(function (entries) {
        offscreen = !(entries[entries.length - 1] && entries[entries.length - 1].isIntersecting);
        if (offscreen) stopTimer();
        else armTimer();
      });
      observer.observe(rootEl);
    }

    controls.hidden = false;
    renderToggle();
    show(0);
    armTimer();
  }

  return {
    ROTATION_MS: ROTATION_MS,
    wrapIndex: wrapIndex,
    toggleState: toggleState,
    startsPlaying: startsPlaying,
    tallestOf: tallestOf,
    init: init,
  };
});