#!/usr/bin/env bash
# test-suite.sh: the single Go test run (issue #436 / CI-PERF-03).
#
#   scripts/test-suite.sh PROFILE EVENTS [packages...]
#
# Runs the ordinary unit/integration suite exactly once, with the race
# detector and atomic coverage together:
#
#   go test -race -covermode=atomic -timeout=20m -coverprofile=PROFILE -json -vet=off ./...
#
# and writes two reports for the coverage gate (scripts/coverage-check.sh),
# which reads them without running any test:
#   PROFILE  merged coverage profile. Each test binary instruments only its
#            own package (no -coverpkg), so per-package percentages mean the
#            same as when every package was tested on its own.
#   EVENTS   the raw `go test -json` event stream.
# The terminal gets a readable log (cmd/testreport render): one line per
# passing package and the full output of failing tests and packages.
#
# -vet=off: `make test` runs the full `go vet ./...` (every analyzer, test
# files included) before this script and stops if it fails, so the subset
# go test would vet again is already covered. Callers that skip `go vet`
# (make coverage, standalone make check-coverage) are coverage commands,
# not the vet gate.
#
# -timeout=20m: go's default 10-minute per-binary panic fired four times in
#   a row on PR #600 (CI run 50066616266, attempts 1-4: the sqlite package
#   at 600.06-600.09s, with the go-test-reports artifacts showing the last
#   test starting 11s before the panic — not a hang, just no headroom).
#   The same package measures 491.7s on a passing main run (50057030944)
#   under -race, and the default timeout has also fired on #568 and #569.
#   20 minutes keeps ~2.4x headroom over the worst observed run.
#
# Go test result caching is kept on purpose (as decided in #434): go only
# caches passing results, keyed on the test binary, flags, environment
# variables and files the tests read, and replays the same coverage profile
# and events. Pass GOFLAGS=-count=1 to force a fresh run.
#
# Exit status: non-zero when go test fails (pipefail), when any package
# fails or never finishes, or when the stream is malformed. Existing
# reports are deleted first so a failed or interrupted run never leaves a
# previous run's reports behind.

set -euo pipefail

profile="${1:?usage: test-suite.sh PROFILE EVENTS [packages...]}"
events="${2:?usage: test-suite.sh PROFILE EVENTS [packages...]}"
shift 2
[ "$#" -gt 0 ] || set -- ./...

GO="${GO:-go}"
rm -f "$profile" "$events"

tooldir="$(mktemp -d)"
trap 'rm -rf "$tooldir"' EXIT
"$GO" build -o "$tooldir/testreport" ./cmd/testreport

"$GO" test -race -covermode=atomic -timeout=20m -coverprofile="$profile" -json -vet=off "$@" |
	"$tooldir/testreport" render -events "$events"
