#!/usr/bin/env bash
# hugo.sh — run the Hugo version pinned in tools/hugo/go.mod (issue #289).
#
# CI, `make site` and scripts/site-test.sh all go through this wrapper, so
# every build uses the same Hugo. Dependabot bumps the pin (gomod ecosystem,
# directory /tools/hugo). The first call compiles Hugo (about a minute); later
# calls reuse the Go build cache.
#
# Usage: scripts/hugo.sh [hugo args...]   e.g. scripts/hugo.sh -s web
set -euo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
exec go tool -modfile="$root/tools/hugo/go.mod" hugo "$@"
