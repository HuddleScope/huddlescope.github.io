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
// Without this script every slide stays visible (stacked) and the controls
// stay hidden — the server-rendered fallback. A single slide renders no
// controls and no timer at all.
//
// UMD like the other site scripts: the pure helpers (ROTATION_MS,
// wrapIndex, toggleState, startsPlaying) are exported for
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

  function init(win) {
    var doc = win.document;
    var rootEl = doc.querySelector("[data-featured-rotator]");
    if (!rootEl) return;

    var slides = Array.prototype.slice.call(rootEl.querySelectorAll("[data-featured-slide]"));
    var controls = rootEl.querySelector("[data-featured-controls]");
    var position = controls && controls.querySelector("[data-featured-position]");
    // One slide: a static card, no controls, no timer (issue #562/#593).
    if (slides.length < 2 || !controls) return;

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
    init: init,
  };
});