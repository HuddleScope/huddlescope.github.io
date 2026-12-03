#!/bin/bash
# Generate the HuddleScope assets from the vector trace in brand-artwork.svg.
# Usage: scripts/brand-assets.sh [--svg]
# PNG exports require rsvg-convert (librsvg).
set -euo pipefail
cd "$(dirname "$0")/.."

OUT=web/static/branding
STATIC=web/static
ART=scripts/brand-artwork.svg
NAVY='#0b2a4a'
TEAL='#0aa58a'
WHITE='#ffffff'

# The source paths retain the coordinates of the approved reference image.
# Even-odd fills preserve the transparent helmet and letter details on any
# background, including the reversed versions.
art() { # artwork section, navy colour
  sed -n "s/<path id=\"$1-navy\" /<path fill=\"$2\" /p; s/<path id=\"$1-teal\" /<path fill=\"$TEAL\" /p" "$ART"
}
svg_open() {
  printf '<svg xmlns="http://www.w3.org/2000/svg" viewBox="%s" width="%s" height="%s" role="img" aria-labelledby="title">\n<title id="title">HuddleScope</title>\n' "$1" "$2" "$3"
}
write_mark() {
  { svg_open '410 125 625 625' 625 625; art mark "$2"; echo '</svg>'; } > "$1"
}
write_stacked() {
  { svg_open '180 125 1105 830' 1105 830; art mark "$2"; art wordmark "$2"; echo '</svg>'; } > "$1"
}
write_horizontal() {
  {
    svg_open '0 0 930 250' 930 250
    echo '<g transform="translate(-164 -50) scale(0.4)">'
    art mark "$2"
    echo '</g><g transform="translate(169 -386) scale(0.59)">'
    art wordmark "$2"
    echo '</g></svg>'
  } > "$1"
}
mkdir -p "$OUT"
write_mark "$OUT/huddlescope-mark.svg" "$NAVY"
write_mark "$OUT/huddlescope-mark-reversed.svg" "$WHITE"
write_stacked "$OUT/huddlescope-logo-stacked.svg" "$NAVY"
write_stacked "$OUT/huddlescope-logo-stacked-reversed.svg" "$WHITE"
write_horizontal "$OUT/huddlescope-logo-horizontal.svg" "$NAVY"
write_horizontal "$OUT/huddlescope-logo-horizontal-reversed.svg" "$WHITE"
# A white tile keeps the detailed mark visible on browser chrome of any colour.
{
  svg_open '410 125 625 625' 625 625
  echo '<rect x="410" y="125" width="625" height="625" fill="white"/>'
  art mark "$NAVY"
  echo '</svg>'
} > "$STATIC/favicon.svg"

[[ "${1:-}" == '--svg' ]] && exit 0
command -v rsvg-convert >/dev/null || { echo 'rsvg-convert not found (install librsvg)' >&2; exit 1; }
rsvg-convert -w 192 -h 192 "$OUT/huddlescope-mark.svg" -o "$OUT/huddlescope-mark-192.png"
rsvg-convert -w 512 -h 512 "$OUT/huddlescope-mark.svg" -o "$OUT/huddlescope-mark-512.png"
rsvg-convert -w 32 -h 32 "$STATIC/favicon.svg" -o "$STATIC/favicon-32.png"
rsvg-convert -w 180 -h 180 -b "$WHITE" "$STATIC/favicon.svg" -o "$STATIC/apple-touch-icon.png"
echo "Brand assets written to $OUT and $STATIC"
