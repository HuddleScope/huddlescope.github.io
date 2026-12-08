// Story photographs and publisher logos that fail to load (issues #323 /
// BRAND-11 and #409 / UX-08).
//
// A story image is optional. When one cannot be shown at runtime (a remote
// publisher image that is gone, blocked or broken), remove its <figure> and
// the card's data-has-media marker, so the card reflows to its text-only
// layout instead of showing a broken image or an empty frame. A publisher
// logo on /sources/ ([data-publisher-logo]) is removed the same way, so the
// publisher's name stands alone. Headlines, publisher names and source
// links never depend on this script. No dependencies, no tracking.
(function () {
  'use strict';

  var SELECTOR = '[data-story-media], [data-publisher-logo]';

  function drop(img) {
    var box = img.closest(SELECTOR);
    if (!box) return;
    var host = box.matches('[data-story-media]') && box.closest('[data-has-media]');
    if (host) host.removeAttribute('data-has-media');
    box.remove();
  }

  // Images that fail after this script runs (error does not bubble, so
  // listen in the capture phase).
  document.addEventListener('error', function (event) {
    var target = event.target;
    if (target && target.tagName === 'IMG' && target.closest(SELECTOR)) {
      drop(target);
    }
  }, true);

  // Images that already failed before it ran. A lazy image that has not
  // started loading is not complete, so it is left alone.
  function sweep() {
    var images = document.querySelectorAll('[data-story-media] img, [data-publisher-logo] img');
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
