// Story photographs that fail to load (issue #323 / BRAND-11).
//
// A story image is optional. When one cannot be shown at runtime (a remote
// publisher image that is gone, blocked or broken), remove its <figure> and
// the card's data-has-media marker, so the card reflows to its text-only
// layout instead of showing a broken image or an empty frame. Headlines and
// source links never depend on this script. No dependencies, no tracking.
(function () {
  'use strict';

  function drop(img) {
    var figure = img.closest('[data-story-media]');
    if (!figure) return;
    var host = figure.closest('[data-has-media]');
    if (host) host.removeAttribute('data-has-media');
    figure.remove();
  }

  // Images that fail after this script runs (error does not bubble, so
  // listen in the capture phase).
  document.addEventListener('error', function (event) {
    var target = event.target;
    if (target && target.tagName === 'IMG' && target.closest('[data-story-media]')) {
      drop(target);
    }
  }, true);

  // Images that already failed before it ran.
  function sweep() {
    var images = document.querySelectorAll('[data-story-media] img');
    Array.prototype.forEach.call(images, function (img) {
      if (img.complete && img.naturalWidth === 0) drop(img);
    });
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', sweep);
  } else {
    sweep();
  }
})();
