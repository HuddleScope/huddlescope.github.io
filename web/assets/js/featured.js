// Top-story rotator (issue #562 / HS-RD-05). Manual navigation only: the
// previous/next buttons move one slide at a time, wrapping around, and a
// polite status region announces the position ("2 / 4") so screen reader
// users get a single short update per navigation instead of a new reading
// of the page. Slides are toggled with the hidden attribute, which takes
// them out of the accessibility tree, so only the visible slide is ever
// announced. There is no autoplay and nothing is persisted: every visit
// opens on the lead story.
//
// Without this script every slide stays visible (stacked) and the controls
// stay hidden — the server-rendered fallback.
(() => {
  "use strict";

  const root = document.querySelector("[data-featured-rotator]");
  if (!root) return;

  const slides = Array.from(root.querySelectorAll("[data-featured-slide]"));
  const controls = root.querySelector("[data-featured-controls]");
  const position = controls && controls.querySelector("[data-featured-position]");
  if (slides.length < 2 || !controls) return;

  let current = 0;

  const show = (index) => {
    current = (index + slides.length) % slides.length;
    slides.forEach((slide, i) => {
      slide.hidden = i !== current;
    });
    if (position) position.textContent = `${current + 1} / ${slides.length}`;
  };

  const prev = root.querySelector("[data-featured-prev]");
  const next = root.querySelector("[data-featured-next]");
  if (prev) prev.addEventListener("click", () => show(current - 1));
  if (next) next.addEventListener("click", () => show(current + 1));

  // Keyboard parity with the buttons while the rotator has focus: left
  // and right arrows navigate, like the other directional controls.
  root.addEventListener("keydown", (event) => {
    if (event.target !== root && !root.contains(event.target)) return;
    if (event.key === "ArrowLeft") {
      event.preventDefault();
      show(current - 1);
    } else if (event.key === "ArrowRight") {
      event.preventDefault();
      show(current + 1);
    }
  });

  controls.hidden = false;
  show(0);
})();