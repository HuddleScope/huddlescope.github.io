/* Issue #444 (RSS-OUT-04): progressive enhancement for the subscription
   directory (/rss/). Every feed URL is a plain link that works without
   JavaScript; this script only reveals a "Copy URL" button on pages where
   the clipboard API is available and copies the feed URL on click. It never
   changes which feeds are listed. Dependency-free. */
(function () {
  "use strict";

  function init(doc) {
    if (!doc || typeof doc.querySelectorAll !== "function") return;
    if (!navigator.clipboard || typeof navigator.clipboard.writeText !== "function") {
      return; // No clipboard API: the buttons stay hidden, the links work.
    }
    var buttons = doc.querySelectorAll("[data-rss-copy]");
    for (var i = 0; i < buttons.length; i++) {
      var btn = buttons[i];
      btn.hidden = false;
      btn.addEventListener("click", function () {
        var self = this;
        var url = self.getAttribute("data-rss-copy");
        navigator.clipboard.writeText(url).then(function () {
          var original = "Copy URL";
          self.textContent = "Copied";
          window.setTimeout(function () { self.textContent = original; }, 1500);
        });
      });
    }
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", function () { init(document); });
  } else {
    init(document);
  }
})();