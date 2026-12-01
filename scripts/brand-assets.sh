#!/bin/bash
# scripts/brand-assets.sh — issue #144 (BRAND-01): HuddleScope logo assets.
#
# Single source of truth for the HuddleScope emblem and wordmark, traced by
# hand from the owner-approved reference docs/branding/approved-huddlescope-reference.png
# (six helmeted players in a circular huddle inside a scope ring with
# crosshair ticks, a teal X/O play route in the centre, and the wordmark
# "Huddle" in navy + "Scope" in teal).
#
# Every shape is a plain SVG primitive (circles, ellipses, rects, strokes);
# the wordmark is drawn as stroked geometric letterforms, so no font, remote
# CDN or third-party artwork is involved.
#
# Usage:
#   scripts/brand-assets.sh          regenerate SVGs and PNG exports
#   scripts/brand-assets.sh --svg    regenerate SVGs only (no rsvg-convert)
#
# PNG exports need rsvg-convert (librsvg: `brew install librsvg`,
# `apt-get install librsvg2-bin`). Outputs are committed; the site build does
# not run this script.

set -euo pipefail

cd "$(dirname "$0")/.."

OUT="web/static/branding"
STATIC="web/static"

NAVY="#0b2a4a"
TEAL="#0aa58a"
WHITE="#ffffff"

# --- Emblem (200x200 user units, centre 100,100) ---------------------------
# $1 ink (ring, players), $2 cut (detail lines on helmets: the colour of the
# background the logo sits on), $3 accent (route).

player() { # $1 rotation, $2 ink, $3 cut
  cat <<EOF
    <g transform="rotate($1 100 100)">
      <ellipse cx="100" cy="35" rx="29" ry="13" fill="$2"/>
      <circle cx="100" cy="46" r="16.5" fill="$2" stroke="$3" stroke-width="2.6"/>
      <rect x="96.5" y="30.5" width="7" height="17" rx="1.3" fill="$3"/>
      <rect x="98.5" y="29.5" width="3" height="18" fill="$2"/>
      <path d="M87.5 53.5Q100 65 112.5 53.5M91 58Q100 64.5 109 58" fill="none" stroke="$3" stroke-width="1.8" stroke-linecap="round"/>
    </g>
EOF
}

emblem() { # $1 ink, $2 cut, $3 accent
  cat <<EOF
  <g id="emblem">
    <circle cx="100" cy="100" r="84" fill="none" stroke="$1" stroke-width="7"/>
    <path d="M100 2V22M100 178V198M2 100H22M178 100H198" stroke="$1" stroke-width="7"/>
EOF
  for a in 0 60 120 180 240 300; do player "$a" "$1" "$2"; done
  cat <<EOF
    <g fill="none" stroke="$3" stroke-width="3.4" stroke-linecap="round" stroke-linejoin="round">
      <path d="M83 76L91 84M91 76L83 84M69 93L77 101M77 93L69 101"/>
      <circle cx="78" cy="122" r="4.3"/>
      <path d="M80 117.5C84 104 93 104 102 98S115 88 119 77"/>
      <path d="M111.5 80.5L119.5 76L121 85"/>
      <circle cx="128" cy="104" r="4.3"/>
      <path d="M88 131C94 119 108 112 123 106" stroke-dasharray="5 4.5"/>
    </g>
  </g>
EOF
}

# --- Wordmark (stroked geometric letters) ----------------------------------
# Cap height 0..100, x-height 26..100, descender to 128; total width 798.
# $1 "Huddle" colour, $2 "Scope" colour.
wordmark() {
  cat <<EOF
  <g id="wordmark" fill="none" stroke-width="19">
    <g stroke="$1">
      <path d="M9.5 0V100M60.5 0V100M9.5 50H60.5"/>
      <path transform="translate(77 0)" d="M9.5 26V66A24 24 0 0 0 57.5 66M57.5 26V100"/>
      <g transform="translate(150 0)"><circle cx="37" cy="63" r="27.5"/><path d="M64.5 0V100"/></g>
      <g transform="translate(230 0)"><circle cx="37" cy="63" r="27.5"/><path d="M64.5 0V100"/></g>
      <path transform="translate(311 0)" d="M9.5 0V100"/>
      <path transform="translate(336 0)" d="M9.5 63H64.5A27.5 27.5 0 1 0 59.5 78.8"/>
    </g>
    <g stroke="$2">
      <path transform="translate(416 0)" d="M55.8 21.2A23 20.25 0 1 0 35 50A25 20.25 0 1 1 12.3 78.8"/>
      <path transform="translate(491 0)" d="M58.1 45.3A27.5 27.5 0 1 0 58.1 80.7"/>
      <circle transform="translate(564 0)" cx="37" cy="63" r="27.5"/>
      <g transform="translate(644 0)"><circle cx="37" cy="63" r="27.5"/><path d="M9.5 26V128"/></g>
      <path transform="translate(724 0)" d="M9.5 63H64.5A27.5 27.5 0 1 0 59.5 78.8"/>
    </g>
  </g>
EOF
}

svg_open() { # $1 viewBox, $2 width, $3 height
  cat <<EOF
<svg xmlns="http://www.w3.org/2000/svg" viewBox="$1" width="$2" height="$3" role="img" aria-labelledby="title">
  <title id="title">HuddleScope</title>
EOF
}

write_mark() { # $1 file, $2 ink, $3 cut
  { svg_open "0 0 200 200" 200 200; emblem "$2" "$3" "$TEAL"; echo "</svg>"; } >"$1"
}

write_horizontal() { # $1 file, $2 ink, $3 cut, $4 "Huddle" colour
  {
    svg_open "0 0 862 200" 862 200
    emblem "$2" "$3" "$TEAL"
    echo '  <g transform="translate(224 60) scale(0.8)">'
    wordmark "$4" "$TEAL"
    echo '  </g>'
    echo "</svg>"
  } >"$1"
}

write_stacked() { # $1 file, $2 ink, $3 cut, $4 "Huddle" colour
  {
    svg_open "0 0 370 296" 370 296
    echo '  <g transform="translate(85 0)">'
    emblem "$2" "$3" "$TEAL"
    echo '  </g>'
    echo '  <g transform="translate(1.5 232) scale(0.46)">'
    wordmark "$4" "$TEAL"
    echo '  </g>'
    echo "</svg>"
  } >"$1"
}

# Favicon: simplified emblem that stays readable at 16 px — ring, crosshair
# ticks, six solid helmets and the teal route arrow on a white disc, so it
# shows on light and dark browser chrome alike.
write_favicon() {
  cat >"$1" <<EOF
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="64" height="64">
  <title>HuddleScope</title>
  <circle cx="32" cy="32" r="28" fill="$WHITE"/>
  <circle cx="32" cy="32" r="26" fill="none" stroke="$NAVY" stroke-width="5"/>
  <path d="M32 1V9M32 55V63M1 32H9M55 32H63" stroke="$NAVY" stroke-width="5"/>
  <g fill="$NAVY">
    <circle cx="32" cy="15" r="6"/><circle cx="46.7" cy="23.5" r="6"/>
    <circle cx="46.7" cy="40.5" r="6"/><circle cx="32" cy="49" r="6"/>
    <circle cx="17.3" cy="40.5" r="6"/><circle cx="17.3" cy="23.5" r="6"/>
  </g>
  <path d="M26 38.5C29 33 32 33 37 27M32.5 26.5L37.5 26.5L37.5 31.5" fill="none" stroke="$TEAL" stroke-width="3.2" stroke-linecap="round" stroke-linejoin="round"/>
</svg>
EOF
}

mkdir -p "$OUT"
write_mark "$OUT/huddlescope-mark.svg" "$NAVY" "$WHITE"
write_mark "$OUT/huddlescope-mark-reversed.svg" "$WHITE" "$NAVY"
write_horizontal "$OUT/huddlescope-logo-horizontal.svg" "$NAVY" "$WHITE" "$NAVY"
write_horizontal "$OUT/huddlescope-logo-horizontal-reversed.svg" "$WHITE" "$NAVY" "$WHITE"
write_stacked "$OUT/huddlescope-logo-stacked.svg" "$NAVY" "$WHITE" "$NAVY"
write_stacked "$OUT/huddlescope-logo-stacked-reversed.svg" "$WHITE" "$NAVY" "$WHITE"
write_favicon "$STATIC/favicon.svg"

[[ "${1:-}" == "--svg" ]] && exit 0

command -v rsvg-convert >/dev/null || { echo "rsvg-convert not found (install librsvg)" >&2; exit 1; }
rsvg-convert -w 192 -h 192 "$OUT/huddlescope-mark.svg" -o "$OUT/huddlescope-mark-192.png"
rsvg-convert -w 512 -h 512 "$OUT/huddlescope-mark.svg" -o "$OUT/huddlescope-mark-512.png"
rsvg-convert -w 32 -h 32 "$STATIC/favicon.svg" -o "$STATIC/favicon-32.png"
# iOS fills transparency with black, so the touch icon gets a white tile.
rsvg-convert -w 180 -h 180 -b "$WHITE" "$STATIC/favicon.svg" -o "$STATIC/apple-touch-icon.png"
echo "Brand assets written to $OUT and $STATIC"
