#!/bin/bash
# scripts/css-check.sh — issue #145 (BRAND-02): static guard for the
# HuddleScope design system in web/assets/css/main.css.
#
# Fails when the stylesheet drifts back towards competing overrides:
#   1. a selector is defined twice in the same context (top level or the
#      same @media query): one definition per component;
#   2. a hex colour appears outside the token blocks (:root and the
#      html[data-theme="dark"] redefinition): components use tokens
#      (var(--hs-*));
#   3. !important appears outside the prefers-reduced-motion block;
#   4. a prefers-color-scheme block exists: the site ships one complete light
#      theme, never a partial dark patch;
#   5. an @import or remote url() is present: CSS stays static and
#      self-contained (no web fonts or third-party services).
#
# Usage: scripts/css-check.sh [path/to/main.css]. Needs only perl and awk.

set -euo pipefail

cd "$(dirname "$0")/.."
CSS="${1:-web/assets/css/main.css}"

if [[ ! -f "$CSS" ]]; then
  echo "css-check: $CSS not found" >&2
  exit 1
fi

# Strip comments, then walk the braces. Each rule prints one line:
#   <context>\t<selector>\t<declarations>
# where context is the enclosing at-rule prelude (empty at the top level).
rules="$(perl -0pe 's{/\*.*?\*/}{}gs' "$CSS" | awk '
  function trim(s) { gsub(/^[ \t\n]+|[ \t\n]+$/, "", s); gsub(/[ \t\n]+/, " ", s); return s }
  BEGIN { RS = "\0"; depth = 0 }
  {
    buf = ""
    n = length($0)
    for (i = 1; i <= n; i++) {
      c = substr($0, i, 1)
      if (c == "{") {
        prelude = trim(buf); buf = ""
        depth++
        if (prelude ~ /^@/) { at[depth] = prelude; kind[depth] = "at" }
        else { sel[depth] = prelude; kind[depth] = "rule" }
      } else if (c == "}") {
        if (kind[depth] == "rule") {
          ctx = ""
          for (d = 1; d < depth; d++) if (kind[d] == "at") ctx = ctx (ctx == "" ? "" : " > ") at[d]
          printf "%s\t%s\t%s\n", ctx, sel[depth], trim(buf)
        }
        buf = ""
        depth--
      } else {
        buf = buf c
      }
    }
  }')"

status=0
fail() {
  echo "css-check: FAIL: $*" >&2
  status=1
}

# 1. Duplicate selectors in the same context.
dups="$(printf '%s\n' "$rules" | awk -F'\t' '{ k = $1 "\t" $2; if (seen[k]++ == 1) print ($1 == "" ? "(top level)" : $1) ": " $2 }')"
if [[ -n "$dups" ]]; then
  while IFS= read -r d; do fail "selector defined more than once: $d"; done <<< "$dups"
fi

# 2. Hex colours outside the token blocks (:root, and the issue #570 dark
# theme redefinition).
hex="$(printf '%s\n' "$rules" | awk -F'\t' '$2 != ":root" && $2 !~ /data-theme/ && $3 ~ /#[0-9a-fA-F]{3,8}([^0-9a-zA-Z]|$)/ { print $2 }')"
if [[ -n "$hex" ]]; then
  while IFS= read -r s; do fail "hard-coded hex colour outside :root tokens in: $s"; done <<< "$hex"
fi

# 3. !important outside the reduced-motion block.
imp="$(printf '%s\n' "$rules" | awk -F'\t' '$3 ~ /!important/ && $1 !~ /prefers-reduced-motion/ { print $2 }')"
if [[ -n "$imp" ]]; then
  while IFS= read -r s; do fail "!important outside prefers-reduced-motion in: $s"; done <<< "$imp"
fi

# 4 and 5 are plain-text checks on the comment-free source.
src="$(perl -0pe 's{/\*.*?\*/}{}gs' "$CSS")"
if grep -q 'prefers-color-scheme' <<< "$src"; then
  fail "prefers-color-scheme found: a dark theme must redefine every token, not patch components"
fi
if grep -qiE '@import|url\([[:space:]]*["'"'"']?(https?:)?//' <<< "$src"; then
  fail "@import or remote url() found: keep the stylesheet self-contained"
fi

# The token block must exist and components must use it.
if ! grep -q -- '--hs-navy:' <<< "$src" || ! grep -q 'var(--hs-' <<< "$src"; then
  fail "design tokens (--hs-*) missing or unused"
fi

if [[ "$status" -eq 0 ]]; then
  echo "css-check: OK ($(printf '%s\n' "$rules" | wc -l | tr -d ' ') rules in $CSS)"
fi
exit "$status"
