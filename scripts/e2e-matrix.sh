#!/usr/bin/env bash
# scripts/e2e-matrix.sh — offline end-to-end matrix (issue #165 / HS-PORT-09).
#
# The dedicated, offline E2E run (issue #437 / CI-PERF-04). It owns every
# test in internal/e2e that carries the `e2e` build tag, and only those:
#   - binary suites (binary_test.go, evidence_golden, relevance_gate,
#     reported_leaks, multi_league, publish, publish_safety): exec the real
#     CLI against a 127.0.0.1 fixture RSS server + local sqlite-file DBs;
#   - failover_test.go: the 8 failover scenarios against the real sqlite-file
#     backend + shared ingest lease;
#   - the guard self-tests: matrix_script_test.go (this script's env scrub)
#     and e2e_binary_test.go (CLI binary verification).
# `go test ./...` / `make test` compiles none of these files, and this run
# selects them with E2E_RUN, so each test runs exactly once per full check.
# internal/e2e/e2e_ownership_contract_test.go keeps the tag and E2E_RUN in
# step.
#
# The CLI is built once per run. With E2E_BINARY (an absolute path, e.g.
# dist/huddlescope from `make build` in the same job) the suites exec that
# binary; otherwise TestMain builds it once with `make build` into a temp dir
# it removes afterwards. Either way the binary must report this checkout's
# commit and the host platform, and match E2E_BINARY_SHA256 when that is set,
# or the run fails before any test starts. `-race` instruments the Go test
# harness (fixture servers, in-process failover scenarios); the spawned CLI is
# the production build, not race-instrumented.
#
# Offline invariants (AC-9):
#   - DBs live in t.TempDir(); the fixture server binds 127.0.0.1 only.
#   - No TURSO_* / GITHUB_* env reaches the tested binary (the binary tests run
#     the CLI in a hermetic env that excludes every HSC_* / TURSO_* / GITHUB_*
#     variable).
#   - The published site-data directory is a temp dir (HSC_DATA_DIR), never
#     web/data. No external feeds: sources point exclusively at the fixture server.
#
# The matrix is offline by construction; this script makes that explicit by
# scrubbing any accidental TURSO/GITHUB env from the matrix environment.
set -euo pipefail

cd "$(dirname "$0")/.."

# Offline invariant: the matrix environment must be free of credentials and of
# GitHub context. GitHub Actions sets GITHUB_REPOSITORY (and friends) on every
# job as non-secret repo context, so the guard SCRUBS these vars instead of
# failing — failing on GITHUB_REPOSITORY broke the required "Build" check for
# any run hosted on GitHub Actions. Safety is preserved two ways: this scrub
# removes the vars from the matrix process env, and the suites themselves exec
# the CLI in a fully hermetic env (no HSC_*/TURSO_*/GITHUB_* variables) against
# t.TempDir()-scoped sqlite DBs and a 127.0.0.1-only fixture server, so no
# external service or real credential is reachable regardless of the host env.
scrubbed=""
for var in TURSO_DATABASE_URL TURSO_AUTH_TOKEN GITHUB_TOKEN GITHUB_REPOSITORY; do
  if [ -n "${!var:-}" ]; then
    scrubbed="$scrubbed $var"
    unset "$var"
  fi
done
if [ -n "$scrubbed" ]; then
  echo "    scrubbed from matrix env:$scrubbed"
fi

# Self-test mode: verify the offline guard (env scrubbing) without running the
# suites. Exercised by internal/e2e/matrix_script_test.go.
if [ "${E2E_MATRIX_SELFTEST:-}" = "1" ]; then
  for var in TURSO_DATABASE_URL TURSO_AUTH_TOKEN GITHUB_TOKEN GITHUB_REPOSITORY; do
    if [ -n "${!var:-}" ]; then
      echo "ERROR: self-test failed, $var still set after scrub" >&2
      exit 1
    fi
  done
  echo "e2e-matrix self-test: PASS (env scrubbed)"
  exit 0
fi

# Exactly the tests with the `e2e` build tag (see the header).
E2E_RUN='^Test(Binary|Failover|E2E|Publish)'

if [ -n "${E2E_BINARY:-}" ]; then
  echo "==> e2e matrix: using the supplied CLI binary $E2E_BINARY"
else
  echo "==> e2e matrix: no E2E_BINARY; the suite builds the CLI once (make build)"
fi
export E2E_BINARY="${E2E_BINARY:-}" E2E_BINARY_SHA256="${E2E_BINARY_SHA256:-}"

echo "==> e2e matrix: running the E2E suites (-tags e2e, -race, -count=1)"
# -count=1 busts the test cache so the matrix always re-runs.
go test ./internal/e2e/ -tags e2e -race -count=1 -v -run "$E2E_RUN"

echo "==> e2e matrix: PASS (offline; no external services contacted)"
