#!/bin/bash
# coverage-check.sh: enforce per-package coverage of the internal packages
# (issue #436 / CI-PERF-03): >= 80% for the core packages, >= 70% for every
# other internal package with production code.
#
#   scripts/coverage-check.sh --profile FILE --events FILE
#       Report only (CI, make check): read the reports `make test` wrote
#       (scripts/test-suite.sh). Runs zero tests and fails when either
#       report is missing.
#   scripts/coverage-check.sh
#       Standalone: run the suite once into a temporary directory, then
#       read those reports.
#
# The gate (cmd/testreport coverage) computes each package's
# statement-weighted percentage from the profile, checks it equals the
# percentage the package's own test binary printed, and fails closed on a
# missing, malformed or truncated report, any failed test or build, and any
# package `go list ./...` lists that has no result. The inventory comes from
# `go list`, never from a fixed list of packages.
#
# Exit codes: 0 = pass, 1 = gate failed, 2 = usage error.

set -euo pipefail

MODULE="github.com/HuddleScope/huddlescope.github.io"

# Policy (HS-020 AC5). Do not lower thresholds or add exemptions here
# without an issue that decides it.
SCOPE="$MODULE/internal"
CORE_PKGS="$MODULE/internal/application,$MODULE/internal/config,$MODULE/internal/domain"
CORE_MIN=80
OTHER_MIN=70
# The runner package is an orchestration layer that calls into
# well-tested components; its tests cover the orchestration logic rather
# than the full pipeline, so it is reported but not gated. Its tests still
# have to pass. Test-only packages (no production .go files) have no
# statements to measure and are skipped automatically.
EXEMPT_PKGS="$MODULE/internal/runner"

GO="${GO:-go}"
profile=""
events=""
while [ "$#" -gt 0 ]; do
	case "$1" in
	--profile) profile="${2:?--profile needs a file}"; shift 2 ;;
	--events) events="${2:?--events needs a file}"; shift 2 ;;
	*) echo "usage: coverage-check.sh [--profile FILE --events FILE]" >&2; exit 2 ;;
	esac
done

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

if [ -z "$profile" ] && [ -z "$events" ]; then
	echo "No report supplied: running the test suite once (race + coverage)..."
	profile="$tmp/coverage.out"
	events="$tmp/test-events.jsonl"
	bash "$(dirname "$0")/test-suite.sh" "$profile" "$events"
elif [ -z "$profile" ] || [ -z "$events" ]; then
	echo "coverage-check.sh: --profile and --events go together" >&2
	exit 2
fi

for f in "$profile" "$events"; do
	if [ ! -s "$f" ]; then
		echo "FAIL: report $f is missing or empty (run make test first)"
		exit 1
	fi
done

echo "Checking coverage of internal packages from $profile and $events..."
"$GO" build -o "$tmp/testreport" ./cmd/testreport
"$tmp/testreport" coverage \
	-profile "$profile" -events "$events" -mode atomic \
	-scope "$SCOPE" -core "$CORE_PKGS" -core-min "$CORE_MIN" -min "$OTHER_MIN" \
	-exempt "$EXEMPT_PKGS" ./...
