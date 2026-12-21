#!/bin/bash
# scripts/hugo-override-test.sh — regression test for issue #616.
#
# Site scripts document `HUGO=hugo` as the way to run with a system Hugo from
# PATH, but each script wraps $HUGO in a `hugo() { ... }` function. A function
# named hugo shadows the PATH lookup of the same name, so a naive wrapper made
# every call recurse into itself until the shell stack overflowed (segfault,
# exit 139, no output).
#
# This test extracts the wrapper definition from each script that has one,
# evaluates it with HUGO=hugo (bare command name) and runs `hugo version`.
# A correct wrapper resolves the bare name through PATH and succeeds; the
# recursive one crashes. Fast: no site build, no network.

set -euo pipefail
cd "$(dirname "$0")/.."

SCRIPTS=(scripts/site-test.sh scripts/homepage-baseline.sh)

fail=0
for script in "${SCRIPTS[@]}"; do
  # Extract the wrapper line exactly as the script defines it, so the test
  # tracks the real code instead of a copy that can drift.
  wrapper="$(grep -m1 -E '^hugo\(\)[[:space:]]*\{' "$script" || true)"
  if [[ -z "$wrapper" ]]; then
    echo "PASS: $script defines no hugo() wrapper (nothing to regress)"
    continue
  fi
  if HUGO=hugo bash -c "$wrapper
hugo version > /dev/null"; then
    echo "PASS: $script — wrapper resolves HUGO=hugo through PATH"
  else
    echo "FAIL: $script — wrapper cannot run HUGO=hugo (recursion into the function?)"
    fail=1
  fi
done

if [[ "$fail" -ne 0 ]]; then
  echo "ERROR: HUGO override regressions found (issue #616)" >&2
  exit 1
fi
echo "OK: HUGO override works in every hugo() wrapper"