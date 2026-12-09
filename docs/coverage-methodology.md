# Coverage Methodology

## Overview

This document describes how test coverage is measured and enforced in the
HuddleScope repository. Since issue #436 (CI-PERF-03) coverage comes from
the same single test run that runs the race detector; the gate only reads
that run's reports.

## Measurement

`make test` runs the full `go vet ./...` and then the ordinary Go suite
once (`scripts/test-suite.sh`):

```
go test -race -covermode=atomic -coverprofile=coverage.out -json -vet=off ./...
```

- **One run, two reports.** `coverage.out` is the merged coverage profile.
  `test-events.jsonl` is the `go test -json` event stream. The terminal
  shows a readable log made from the events (`cmd/testreport render`): one
  line per passing package, and the full output of each failing test or
  package (assertion messages, panics, data race reports).
- **Same meaning as per-package runs.** No `-coverpkg` is used, so each test
  binary instruments only its own package, exactly as when every package
  was tested on its own. A package's percentage counts only its own tests.
- **Statement-weighted per package.** For each package the gate adds up the
  statements of its blocks in the profile and the statements that ran at
  least once: covered / total, the number `go test` prints and
  `go tool cover -func` reports as `total:` for that package. It is never
  the global average of all packages.
- **Atomic mode.** `-race` requires `-covermode=atomic`. A block counts as
  covered when its counter is above zero, so atomic and set mode give the
  same percentages.

## Thresholds

| Packages | Minimum |
|---|---|
| `internal/application`, `internal/config`, `internal/domain` | 80% |
| Every other package under `internal/` with production code | 70% |

Exceptions (unchanged):

- `internal/runner` is reported but not gated. It is an orchestration layer
  that calls into well-tested components. Its tests must still pass.
- Test-only packages (no non-test `.go` files, e.g. `internal/e2e`) have no
  statements to measure and are skipped.
- `cmd/...` is outside the gated scope (tested through integration tests).

The threshold is compared with the percentage rounded to one decimal, as
`go test` prints it and as the previous per-package script compared it. The
policy lives in `scripts/coverage-check.sh`. Do not lower a threshold or add
an exemption without an issue that decides it.

## The gate fails closed

`cmd/testreport coverage` (called by `scripts/coverage-check.sh`) reads the
two reports and the package inventory from `go list ./...`. It runs no
tests. It fails when:

- a report is missing, empty, malformed or truncated (a bad profile line,
  an unknown mode, a line that is not a JSON event);
- the profile is not `mode: atomic`, or names a file that no package in
  `go list` has (a stale or foreign report);
- any test, package or build in the run failed, including a data race;
- a package that `go list ./...` lists has no result in the events (a
  partial or interrupted run), or the events name a package `go list` does
  not list;
- a gated package's percentage computed from the profile differs from the
  one its test binary printed (they must agree to one decimal);
- a gated package has production code but no measured statements, or is
  below its threshold;
- a core or exempt package named in the policy no longer exists.

## Commands

| Command | What it does |
|---|---|
| `make test` | Full `go vet ./...` (blocking), then the suite once. Writes `coverage.out` and `test-events.jsonl` (override with `COVER_PROFILE` / `TEST_EVENTS`). |
| `make check-coverage-report` | The gate on the reports `make test` wrote. Runs zero tests and fails when the reports are missing. CI and `make check` use it. |
| `make check-coverage` | Standalone gate: runs the suite once into a temporary directory, then the gate. |
| `make coverage` | Runs the suite once and prints `go tool cover -func`. |
| `make check` | fmt, lint, `make test`, `make check-coverage-report`, security: the suite runs once. |

`scripts/test-suite.sh` deletes old reports before it starts, so a failed or
interrupted run never leaves a previous run's reports behind. Go's test
result cache is used as before (#434): Go caches only passing results, keyed
on the test binary, flags, environment variables and files read, and replays
the same profile lines and events. Use `GOFLAGS=-count=1` for a fresh run.

## CI Enforcement

The `Test (race + coverage)` job in `.github/workflows/ci.yml` (part of the
required `Build` check since #438) runs `make test` in the
`Test (vet, race + coverage)` step and then `make check-coverage-report` in
`Coverage gate (report only, per package)`. On failure the two reports are
uploaded as an artifact for seven days.
