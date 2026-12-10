# CI performance

How long the `CI` workflow (`.github/workflows/ci.yml`) takes, how it is
organized to stay fast, how to re-measure it, and what is still slow.

The CI-PERF series (issues #434–#440) cut the median CI wall time on a Go
change from **14.0 to about 5 minutes**. The history of each change is kept at
the end of this page. Every figure comes from a completed run or a named local
measurement; anything not measured is marked **unavailable**.

## Contents

- [At a glance](#at-a-glance)
- [How CI is organized](#how-ci-is-organized)
- [Operational runbook](#operational-runbook)
- [Benchmark results (CI-PERF-07)](#benchmark-results-ci-perf-07)
- [Remaining bottlenecks and deferred work](#remaining-bottlenecks-and-deferred-work)
- [History: the CI-PERF series](#history-the-ci-perf-series)

## At a glance

| Metric (go class, warm cache, successful runs) | Before (#434) | Target (#440) | Measured after #466 |
|---|---:|---:|---|
| Median full-CI wall time | 14.0 min | ≤ 8 min | 4.0–5.4 min (**met**, small sample) |
| p90 full-CI wall time | 16.0 min | ≤ 12 min | max 5.4 min (**met**) |
| Runner-minutes per run | 18.1 | no material increase | 13.4–15.3 (**decreased**) |
| Docs-only change | 5.1 min (same path as non-go) | — | 1.8 min, 3.1 runner-minutes |

What made the difference:

| Change | Issue | Effect |
|---|---|---|
| Stop clearing the Go build cache before the scanners | #434 | Coverage, build and E2E reuse the restored cache |
| Cache verified tool binaries (Hugo, linters) | #435 | 93–120 s linter install and up to 85 s Hugo build become a cache hit |
| One race + coverage run instead of two suites | #436 | About 1 minute less on every Go change |
| E2E in its own job, one verified CLI build | #437 | E2E leaves the critical path; 76 duplicated tests removed |
| Parallel jobs behind one required `Build` check | #438 | Wall time = the slowest job, not the sum of all steps |
| Conservative change classification, npm caches | #439 | Docs-only changes skip the Go suite, security, E2E and cross-builds |

These targets are engineering goals, not checks: no CI step fails on wall
time, because hosted-runner timings are noisy. Job `timeout-minutes` values
are hang guards only. Never buy time by weakening a check.

## How CI is organized

### Jobs

| Job (status context) | Needs | Runs when | Does |
|---|---|---|---|
| `changes` (Detect changes) | – | always | Classifies the diff locally with git (see below) |
| `test` (Test (race + coverage)) | changes | Go change | `make test` (full `go vet`, then one race + coverage run), coverage gate from the reports |
| `lint` (Static analysis (gofmt, golangci-lint)) | changes | always; golangci-lint only on Go change | gofmt with the `go.mod` toolchain; `make lint` |
| `security` (Security (gosec, govulncheck)) | changes | Go change | `make security` |
| `cli` (CLI and site checks) | – | always | `make build`, smoke, cluster and rank gates, fixture site, entry point, `bash -n scripts/deploy.sh` |
| `e2e` (E2E (offline)) | changes | not docs-only | One verified CLI build, `make e2e` |
| `build-required` (**Build**) | the six above | `always()` | `scripts/ci-required.sh`: passes only if every mandatory job succeeded or was validly skipped |
| `site-qa` (Site visual and accessibility) | – | always | Visual regression and accessibility ([visual-testing.md](visual-testing.md)) |
| `cross-build` ×4 | changes | Go change | Release targets and static-linking checks (not required) |
| `scheduler` (Scheduler worker) | – | always | `npm ci`, worker tests |

The critical path is `changes` + `test`. Everything else runs beside it.

The repository ruleset requires `Build`, `Site visual and accessibility`,
`Scheduler worker` and `Validate RSS sources` by name.

### Valid skips

`Build` accepts a skipped job only in these cases. Any other skip, a failed
or cancelled job, or an unreported classification fails `Build`.

| Job | May skip when | Since |
|---|---|---|
| `test`, `security` | `changes` succeeded and reported `has_go=false` | #438 |
| `e2e` | `changes` succeeded and reported `has_go=false` **and** `docs_only=true` | #439 |
| `cross-build` ×4 | `has_go=false` (not part of `Build`) | #439 |

### Change classification

`scripts/ci-changes.sh` classifies the diff with git (`base...head` for PRs,
`before..head` for pushes): no API pagination, renames count both sides,
deletions count. An initial push, a force push, a missing revision or a
failed diff counts as "everything changed".

| Category | Paths | Effect |
|---|---|---|
| **go** | `*.go`, `go.mod`, `go.sum`, `Makefile`, `Dockerfile*`, `.golangci.yml`, `conf/**`, `tools/**` (except `tools/hugo/**`), `scripts/**`, `.github/**`, `*/testdata/**`, `*.sql`, `web/fixtures/**`, **and any path not listed below** | `has_go=true`: everything runs |
| **site** | `web/**` (outside fixtures), `tests/**`, `tools/hugo/**` | No Go checks; `cli` and `site-qa` cover them |
| **scheduler** | `scheduler/**` | No Go checks; `scheduler` runs anyway |
| **docs** | `docs/**`, any `*.md`, `LICENSE*` | `docs_only=true` only when **every** file is docs |

### Caches

| Cache | Key | Notes |
|---|---|---|
| setup-go (modules, build cache) | `go.sum` + `tools/hugo/go.sum` (cross-builds: `go.sum` only) | The first job to finish saves it ("first-writer effect", see [#435](#435-cached-tool-binaries)) |
| Tool binaries (`hugo`, `lint` groups) | Toolchain, GO settings, pins (`tools/hugo/go.mod`, `tools/ci-tools.txt`) | Exact keys, no `restore-keys`; every restored binary is verified before use |
| Scheduler npm | `scheduler/package-lock.json` | `npm ci` |
| Visual npm | `tests/visual/package-lock.json` | Tarballs only, one entry per lockfile |

GitHub scopes caches by ref: a PR reads its own and `main`'s, never the
reverse. The production workflow (`publish-site.yml`) uses none of these
tool caches.

### Guards

The ordinary (offline) test suite pins the structure that keeps CI both fast
and correct. No test reads a wall-clock budget.

| Test (`internal/e2e/`) | Guards |
|---|---|
| `ci_cache_contract_test.go` | No `go clean -cache` / `-testcache` in checks; scanners keep failing on findings |
| `ci_tools_cache_test.go` | Pinned, verified, exact-key tool caches; production does not use them |
| `ci_test_suite_contract_test.go` | Exactly one suite run, vet first, report-only coverage gate |
| `e2e_ownership_contract_test.go` | Every E2E test is owned by exactly one suite (40-test inventory) |
| `ci_parallel_contract_test.go` | One `Build`, exact `needs`, only validated skips, no `continue-on-error` |
| `ci_changes_contract_test.go` | The classification matrix and its fail-safe modes |

## Operational runbook

`scripts/ci-timing.sh` does all of the measuring:

| Command | What it does |
|---|---|
| `scripts/ci-timing.sh runs [LIMIT] [WORKFLOW]` | Prints one row per completed run from the Actions API: queue time, wall time, Build job time, total runner-minutes and input class. Then prints median and p90 per class for successful runs. Needs `gh`. |
| `scripts/ci-timing.sh go-tests [args]` | Runs `go test -json` (default `./... -race`) and lists the slowest packages and tests from the JSON events. |
| `scripts/ci-timing.sh summary JOB` | Used by the `CI timing summary` step of every CI job that does work: `Test (race + coverage)`, `Static analysis (gofmt, golangci-lint)`, `Security (gosec, govulncheck)`, `CLI and site checks` (all four were one `Build` job before #437 and one `Test and verify` job until #438), `E2E (offline)` and `Site visual and accessibility`. On success or failure it adds step durations, the setup-go `cache-hit` value, the Go version, the build-cache size and the runner image to the job summary. It reads only the jobs API and a fixed list of values, never the environment, always exits 0 and enforces no time limit. |

Input class follows `ci.yml`'s own split. A run is **go** when the Build job
ran `Test (race, vet)`, because the change touched `*.go`, `go.mod` or
`go.sum`. Otherwise it is **non-go**. Cache state comes from setup-go's log
line in each run ("Cache restored successfully" vs "Cache is not found").
The timing summary reports it directly.

- **Re-measure:** `scripts/ci-timing.sh runs [LIMIT]` prints per-run wall,
  queue, critical-job and runner-minutes plus median/p90 per class. Update the
  tables above from its output; keep raw run links.
- **Per-job timings:** every working job ends with a `CI timing summary` step
  (step durations, cache-hit flags, build-cache size, runner image) in the job
  summary. It is informational and can never fail a job.
- **Cache invalidation map:** setup-go keys on `go.sum` (+ `tools/hugo/go.sum`
  for the app jobs, `go.sum` only for cross-builds); tool binaries key on
  toolchain, GO settings and the pins (`tools/hugo/go.mod`,
  `tools/ci-tools.txt`); scheduler and visual npm caches key on their
  lockfiles. Exact keys only for tools (no `restore-keys`): a pin change is a
  deliberate miss. GitHub evicts least-recently-used entries at the 10 GB
  per-repository cap (see `docs/ops-runbook.md`).
- **Tool updates:** Hugo via Dependabot on `tools/hugo/go.mod`; linters by
  editing `tools/ci-tools.txt`. The next run misses, rebuilds once, verifies
  and saves. A corrupt restored entry never passes `verify` (#435); bump the
  `schema` in `scripts/ci-tools.sh` to move to fresh keys.
- **If CI suddenly slows:** compare the `CI timing summary` lines run-over-run
  for a cache miss (`cache-hit false`, tool `exact hit=false`), a new
  classification (`Detect changes` outputs), or a slow package from
  `scripts/ci-timing.sh go-tests`. Do not weaken a gate to buy time.

## Benchmark results (CI-PERF-07)

Issue #440 benchmarked the series. Every number below comes from a completed run in the Actions UI (linked) or from
the local measurements already cited in this page. Nothing is extrapolated from
in-progress jobs.

### Method and window

- **Before:** the baseline window above — 59 completed `CI` runs from
  2026-12-06 to 2026-12-09 08:58 UTC, one serial `Build` job, uncached tools,
  two Go suite passes.
- **After:** the runs from the first series merge (`c306e39`, #460, 2026-12-09
  10:03 UTC) up to and including the first main push on the fully optimized
  graph (`e43358f`, #466, run [48310604885]). Same runner class (`ubuntu-latest`
  → `ubuntu-26.04`), same Go 1.27.4, same checks.
- **Classes:** unchanged definitions from "How to measure": **go** when the
  `Test (race + coverage)` job ran, **non-go** when it was skipped. Warm means
  the setup-go log says "Cache restored successfully".
- **Sample sizes.** Only **two** successful go-class runs exist after the last
  merge (#466), so per #440's own rule this section reports individual timings
  for those two and reserves median/p90 for the larger post-#464 (parallel
  graph) group and the baseline. The sample grows with every push; re-run
  `scripts/ci-timing.sh runs` to refresh.

### Full-run totals (successful, go class)

| Run | Commit | Event | Wall (min) | Test job (min) | Runner-min | State of the graph |
|---|---|---|---:|---:|---:|---|
| [48277061502](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/48277061502) | `c306e39` | push | 14.6 | 14.6 | 19.1 | after #460 only (serial job, cached tools) |
| [48285084204](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/48285084204) | `0461ad2` | push | 12.0 | 12.0 | 17.2 | after #461 |
| [48292007379](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/48292007379) | `3f9006b` | push | 9.5 | 9.5 | 13.9 | after #462 (one suite pass) |
| [48298324036](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/48298324036) | `fa329ab` | push | 4.3 | 4.2 | 10.6 | after #463 (E2E split out) |
| [48301268939](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/48301268939) | `0d64be1` | push | 4.2 | 3.9 | 13.3 | after #464 (parallel graph) |
| [48300151810](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/48300151810) | `22c945f` | PR | 4.5 | 4.1 | 13.8 | after #464 |
| [48296123059](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/48296123059) | `36568c2` | PR | 5.2 | 5.1 | 11.6 | after #464 |
| [48309681804](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/48309681804) | `edf1524` | PR | 4.0 | 3.7 | 13.4 | after #466 |
| [48310604885](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/48310604885) | `e43358f` | push | **5.4** | 5.0 | **15.3** | after #466 — fully optimized graph |

The six post-#464 go runs (the parallel graph, before/after #466) have wall
median 4.4 min and max 5.4 min — but that is six samples across two graph
states, so treat it as indicative, not a budget. The two post-#466 runs
(4.0 and 5.4 min) are the honest current figures.

Non-go, after #464: [48308165999](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/48308165999)
(2.5 min wall, 7.6 runner-min) and [48306637612](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/48306637612)
(2.3 min, 7.9) against the baseline non-go warm median of 5.1 min / 9.1.
Those two ran on the pre-#466 workflow (cross-builds still executed on non-go
pushes).

The first **docs-only** run after #466 is [48317313418](https://github.com/HuddleScope/huddlescope.github.io/actions/runs/48317313418)
(this page's own benchmark commit): `test`, `security`, `e2e` and all four
cross-builds skipped on the validated classification, `Build` passed on the
remaining jobs — **1.8 min wall, 3.1 runner-minutes** (site-qa 1:46 with the
visual-npm cache hit, CLI checks 0:51, gofmt-only lint 0:07) against the
baseline non-go warm median of 5.1 min / 9.1.

### Job breakdown of run 48310604885 (main push, go, warm)

| Job | Duration | Notes |
|---|---:|---|
| Test (race + coverage) | 5:00 | **critical path**: vet + suite 279 s, setup-go 11 s (warm, 448 MB restored), coverage gate 0 s |
| Site visual and accessibility | 2:09 | visual npm cache first miss, saved |
| E2E (offline) | 1:52 | hugo tool cache exact hit |
| Security (gosec, govulncheck) | 1:23 | lint tool cache exact hit |
| Static analysis (gofmt, golangci-lint) | 1:03 | |
| CLI and site checks | 0:58 | |
| Cross-build ×4 | 0:17–0:47 | not ruleset-required; skipped only on non-go changes |
| Scheduler worker | 0:15 | npm cache first miss, saved |
| Build (aggregate) | 0:04 | passes only if all six mandatory jobs succeeded |
| Detect changes | 0:10 | |
| **Total runner-minutes** | **15.3** | wall 5.4 min (3 s queue + Test job + 4 s Build) |

Cache state of that run: setup-go "Cache restored successfully" in the test,
lint, security, CLI, E2E, site-qa and cross-build jobs (warm); `hugo` tool
cache exact hit (~36 MB download); `lint` tool cache exact hit; scheduler npm
and visual-npm caches first miss and save (they were added by #466, so the
first run after it cannot hit them). Baseline comparison: the go warm wall
median fell from **14.0 min to 5.4 min** and total runner-minutes from
**18.1 to 15.3**, even though runner-minutes now include the per-job checkout
and cache restores of six more jobs.

### Target scorecard

| Metric (go class, warm, successful) | Baseline | Target (#440) | Measured |
|---|---:|---:|---|
| Median full-CI wall time | 14.0 min | ≤ 8 min | 4.0–5.4 min on the two post-#466 runs; every post-#463 run ≤ 5.4 min. **Met** (small sample: report individual timings until ≥5 post-#466 runs exist) |
| p90 full-CI wall time | 16.0 min | ≤ 12 min | max observed post-#464: 5.4 min. **Met**, same sample-size caveat |
| Runner-minutes | 18.1 median | no material increase | 13.4–15.3. **Decreased**, not increased |
| Cold runs under timeouts | 16.2–18.3 min (serial) | comfortably under `timeout-minutes` | **Unavailable:** no cold go-class run has occurred since #466 (the cache key is `go.sum`, which the series did not change). On the parallel graph a cold run re-compiles per job in parallel, so wall time should not approach the old serial cold figures; the Test job's 15-min hang guard still applies. Verify on the next `go.sum` change and record it here |

No wall-time assertion fails a job anywhere (by design, see [Guards](#guards)),
so the targets stay engineering objectives backed by the measurements above.

### Quality and correctness validation (#440 acceptance)

- **All required checks remain effective.** The ruleset requires `Build`,
  `Site visual and accessibility`, `Scheduler worker` and `Validate RSS sources`
  by name; all four contexts still exist with unchanged names (#438 did not
  rename or fold them). `Build` is the aggregate that fails unless every
  mandatory job succeeded, with the only skip being the validated
  no-Go-change skip (#438/#439). `scripts/ci-required.sh` plus
  `ci_parallel_contract_test.go` (21 `needs` contexts: success, failure,
  cancellation, invalid skips, missing/extra jobs) enforce the semantics.
- **Coverage thresholds unchanged.** One race+coverage run feeds the
  report-only per-package gate; the same-revision comparison table is in the
  #436 section, and `ci_test_suite_contract_test.go` pins the flags and policy.
- **Publication still gated.** `publish-site.yml` has no `pull_request`
  trigger; its `workflow_run` trigger accepts only a successful `CI` run on
  `main`, plus `workflow_dispatch` on main. A green main CI still enables
  publication; nothing in the series touched it.
- **Fork PR and main push isolation.** GitHub scopes caches per ref (PRs read
  their own and main's, never the reverse); every checkout uses
  `persist-credentials: false`; PR jobs see no deployment secret; the tool
cache holds only verified executables (#435 section).
- **Failure and cancellation.** Any failed job fails the run and the
  `Build` aggregate; `cancel-in-progress` and the concurrency group are
  unchanged; "Re-run failed jobs" re-decides `Build`.
- **Offline fixtures.** E2E runs against the committed fixtures with no
  network dependency (`E2E (offline)`, #437/#438).
- **Autopilot and local checks.** Autopilot observes required checks by name;
  those names are unchanged. Local commands (`make test`, `lint`, `security`,
  `build`, `e2e`, `check`, `check-coverage-report`) are exactly what the jobs
  run, unchanged across the series.
- **Structural assertions instead of wall-time gates.** The invariants that
  keep the benchmark valid are asserted by the ordinary (non-flaky, offline)
  suite: `ci_test_suite_contract_test.go` (exactly one suite invocation, vet
  first, report-only gate), `ci_cache_contract_test.go` (no unconditional
  `go clean -cache`/`go clean -testcache` in checks),
  `ci_parallel_contract_test.go` (valid gate dependency graph, one `Build`,
  no `continue-on-error` on mandatory steps), `ci_changes_contract_test.go`
  (classification matrix and skip rules), `ci_tools_cache_test.go` (pinned,
  verified, exact-key tool caches). No test reads a wall-clock budget.

## Remaining bottlenecks and deferred work

1. **The Test job's race+coverage suite (279 s of the 5.4-min run).**
   `internal/adapters/storage/sqlite` remains the longest package (its tests
   are timing-dependent). Splitting or trimming that package is the next
   highest-value improvement; it needs a new ticket and would attack the
   critical path directly.
2. **Cold-cache runs on the parallel graph are unmeasured** (see scorecard).
   Next `go.sum` change is the measurement opportunity.
3. **Deferred by the series, explicitly:**
   - a separate Build-namespaced setup-go cache (#435 assessed it; the shared
     key got smaller once Hugo left it, so splitting is optional — measure on
     a cold run before doing it);
   - Playwright Docker-image cache and visual-suite sharding (#439 measured
     first and declined: the tmpfs install plus the npm tarball cache already
     covers it, and image caching risks unbounded growth);
   - a shared CLI artifact between `cli`, `e2e` and `site-qa` (#438 rejected:
     serializes jobs to save seconds);
   - production deployment changes: out of scope for the CI-PERF backlog.

## History: the CI-PERF series

Each subsection records what one change did and the measurements taken when
it merged. Notes marked **unavailable until CI has run it** describe the state
at that time; the measured outcome is in [Benchmark results](#benchmark-results-ci-perf-07).

### Baseline (before #434)

- **Runs:** the 59 `CI` runs completed between 2026-12-06 10:19 UTC (run
  47637796149, commit `59748c8`) and 2026-12-09 08:58 UTC (run 48266045995,
  commit `7e96cd5`). The change itself is measured against `main` at
  `2e39e6a`.
- **Runner:** GitHub-hosted `ubuntu-latest`, which resolved to image
  `ubuntu-26.04` version 20261129.15.1 with runner 2.338.2, using Go 1.27.4
  linux/amd64 from `go.mod`.
- **Outcomes:** 54 succeeded, 3 failed and 2 were cancelled (a newer push
  superseded them via `cancel-in-progress`). The tables below use only the
  successful runs.
- **Queue time:** 2–8 s per job (median 3 s). Queueing does not matter here.
- **Critical path:** the `Build` job. Every other job finishes long before
  it, so the run's wall time is Build plus about 5 s.

#### Run totals (minutes)

| Class | Cache | Runs | Wall median | Wall p90 | Wall max | Runner-min median | Runner-min p90 |
|---|---|---:|---:|---:|---:|---:|---:|
| go | warm | 32 | 14.0 | 16.0 | 16.9 | 18.1 | 20.6 |
| go | cold | 4 | 16.2 | 18.3 | 18.3 | 23.1 | 24.5 |
| non-go | warm | 17 | 5.1 | 5.2 | 5.3 | 9.1 | 9.8 |
| non-go | cold | 1 | 6.7 | 6.7 | 6.7 | 12.9 | 12.9 |

Runner-minutes add up every job: Build, Site visual and accessibility (median
1.7, max 3.9), four Cross-build jobs (0.3–0.7 each, max 1.0) and Scheduler
worker (0.2). The four cold Go runs follow `go.sum` changes (Dependabot
bumps and #433), because setup-go keys its cache on `go.sum`.

**Unavailable:** a separate frontend, config-only or docs-only breakdown.
`ci.yml` sends all of these down the same non-go path (checkout, Hugo, build,
smoke, E2E, site checks), so they cost the same. The window had no non-go run
with a cold cache other than the Hugo bump.

#### Build job steps (seconds, successful runs)

| Step | go median | go max | non-go median |
|---|---:|---:|---:|
| Test (race, vet) | 296 | 356 | skipped |
| E2E matrix (offline) | 228 | 255 | 255 |
| Install linters (golangci-lint, gosec, govulncheck) | 93 | 120 | skipped |
| Security (gosec, govulncheck) | 86 | 120 | skipped |
| Coverage gate | 68 | 88 | skipped |
| Build binaries | 27 | 36 | 3 |
| Lint | 17 | 24 | skipped |
| Site verification (fixtures, Hugo) | 8 | 14 | 10 |
| Set up Go (cache restore, ~448 MB) | 7 | 12 | 8 |
| Set up Hugo | 6 warm | 85 cold | 6 warm |

The issue cited run 48157304102 (commit `9399190`, the gofeed bump) at about
20 minutes. It measured **18.3 min wall / 24.5 runner-minutes with a cold
cache**. Tool setup took 196 s (Hugo build 85 s, linters 111 s), race tests
and vet 352 s, E2E 254 s and security 120 s.

#### Phases inside the steps

From the Build log of run 48266045995 (warm, go):

- **Security:** each `go clean -cache` took about 2 s, gosec 94 s and
  govulncheck 6 s.
- **Slowest `-race` test packages:** `internal/adapters/storage/sqlite`
  197 s, `internal/e2e` 191 s, `internal/adapters/media` 50 s,
  `internal/application` 43 s, `internal/cli` 41 s. Packages run in
  parallel, so these overlap.
- **E2E matrix:** builds the CLI in about 1 s, then about 55 s to compile
  the `-race -tags e2e` test binary. The suites take about 3 min, mostly in
  fixed 5–13 s scenarios (`TestIngestIdempotency`, `TestRetryAndCatchup`,
  `TestBinary*`).

**Unavailable:** per-test JSON timings from CI. `make test` prints the normal
`go test` output, so the numbers above are package totals from the log. Use
`scripts/ci-timing.sh go-tests` locally for per-test timings.

### #434: stop clearing the Go caches

1. **`make security` no longer runs `go clean -cache` before each scanner.**
   HS-002 (#39) added it when the locally installed gosec and govulncheck had
   been built with an older Go than the active toolchain. Rebuilding the
   scanner fixes that, and CI already does so with `go install`. Clearing
   the cache did not speed the scanners up, and it hurt everything after
   them: within a run, coverage, build and E2E recompiled every dependency
   (including the pure-Go SQLite driver, with and without `-race`) instead
   of reusing the cache setup-go restored. setup-go saves the cache only on
   the first run after a `go.sum` change, so that saved cache also held
   only what was rebuilt after the clean.
2. **`scripts/coverage-check.sh` no longer runs `go clean -testcache` before
   each package.** A cached `go test -coverprofile` result replays the same
   profile. The cache key covers the test binary, flags, environment
   variables read and files opened, so the gate still checks the same
   numbers.
3. **The unused `PACKAGE := $(shell go list ./...)` line is gone from the
   Makefile.** It ran `go list` on every `make` call, including `make help`.
   No target or script referenced it. All `make` targets keep their names
   and behaviour.
4. **Timing instrumentation** as described above. The workflow gains
   `actions: read` (read-only) so the summary can read step durations.

`internal/e2e/ci_cache_contract_test.go` guards changes 1–3. It also checks
that both scanners keep their exclusions and still fail on findings, and
that the timing summary cannot fail a job.

#### Scanner equivalence (fixtures)

All measured locally on darwin/arm64 (8 cores) with Go 1.27.4 and the
scanners built with it, using an isolated `GOCACHE`:

| Check | Cache cleared | Cache kept |
|---|---|---|
| gosec on the repo (current exclusions) | 0 issues, exit 0, 47.9 s | identical JSON issues and stats, exit 0, 47.8 s |
| govulncheck on the repo | no findings, exit 0, 3.7 s | identical findings, exit 0, 2.8 s |
| gosec fixture (md5, unchecked error, variable path) | exit 1: G104, G401, G501, G703 | exit 1: same rules |
| govulncheck fixture (`golang.org/x/text` v0.3.5, `language.Parse`) | exit 3: GO-2021-0113 | exit 3: same |

#### Effect on the steps after the scanners

Local run, cache pre-warmed by one full pass to stand in for the restored
CI cache, then the security scanners, then the later steps:

| Step | Before (cache cleared) | After |
|---|---:|---:|
| Coverage gate | 51.4 s | 31.9 s (5.6 s once the test cache is warm) |
| `make build` equivalent (`go build -trimpath ./cmd/huddlescope`) | 11.9 s | 0.5 s |
| E2E test binary compile (`-race -tags e2e`) | 22.6 s | 2.8 s |

CI already shows the same effect. `Build binaries` takes 1–4 s (median
3 s) on non-go runs, which skip the security step and keep the restored
cache. On go runs, where it follows `go clean -cache`, it takes 20–36 s
(median 27 s).

The coverage gate printed the same output both ways. One exception, which
predates this change: `internal/adapters/storage/sqlite` reports 79.4% or
79.5% from one fresh `-count=1` run to the next. Its tests are
timing-dependent, so the 0.1-point jitter shows up with or without the
cache, far above the 70% gate.

**Unavailable until CI has run it:** the hosted-runner effect of this
change. Hosted runners have fewer cores than the local machine, so the
recompilation cost removed there is probably larger. The `CI timing
summary` of this PR's run and later runs record it. Re-run
`scripts/ci-timing.sh runs` to update the baseline above.

### #435: cached tool binaries

Before #435, every Build run on a go change ran `go install` for
golangci-lint, gosec and govulncheck (median 93 s, max 120 s). Build and
Site visual and accessibility each built Hugo from `tools/hugo/go.mod`
(6 s with a warm Go build cache, 85 s cold). setup-go caches modules and
build output, but not those executables.

Now `.github/actions/setup-ci-tool` provides each tool group to the jobs
that need it:

| Group | Pinned in | Used by | Exposed as |
|---|---|---|---|
| `hugo` | `tools/hugo/go.mod` (unchanged, #289) | Build, Site visual and accessibility | `$HUGO`, PATH |
| `lint` | `tools/ci-tools.txt` | Build, go changes only | `$GOLANGCI_LINT`, `$GOSEC`, `$GOVULNCHECK`, PATH |

- **Exact key, exact paths.** `scripts/ci-tools.sh key` builds the key
  from the Go toolchain (`go env GOVERSION`), OS and architecture,
  `GOAMD64`/`GOARM64`/`GOFLAGS`, the build settings (`CGO_ENABLED=0`,
  `-trimpath`), a schema number and a hash of the group's pins. The
  `hugo` group also hashes `tools/hugo/go.mod` and `go.sum`. Comment-only
  edits of `tools/ci-tools.txt` keep the key. The cache stores only the
  executables (`~/.cache/huddlescope-ci-tools/<group>/<tool>`), has no
  `restore-keys` and is saved only after a miss, once the binaries pass
  verification. A Hugo bump invalidates only `hugo` and a linter bump only
  `lint`.
- **Verified before use.** A restored binary is not trusted because its key
  matched. `scripts/ci-tools.sh verify` reads its embedded build info
  (`go version -m`) and checks the package path, the module version against
  the pin, the Go toolchain, GOOS/GOARCH, `CGO_ENABLED=0` and
  `-trimpath=true`. On any mismatch it rebuilds that tool and verifies
  again, failing the step if the rebuilt binary still does not match. If a
  corrupt entry is ever restored, every run rebuilds (correct, but slow)
  because an existing key is never overwritten. Bump `schema` in the script
  to move to fresh keys.
- **Same versions as before.** The tools are still built with
  `go install PACKAGE@VERSION` (each from its own `go.mod`, so none of
  their dependencies enter the application module or its scans), and Hugo
  is still built from `tools/hugo/go.mod`. Only the build settings changed:
  `CGO_ENABLED=0 -trimpath` makes static binaries that do not depend on the
  runner image's C library. No official release archives or install
  scripts are downloaded.
- **Vulnerability data stays fresh.** govulncheck downloads the current
  database from vuln.go.dev on every run. Only the executable is cached.
- **Trust boundary.** GitHub scopes caches by ref: a pull request reads its
  own caches and those of `main`, and `main` never reads a pull request's.
  The cache holds only executables built by the script, no credentials and
  no module cache. `publish-site.yml` (production) does not use the action
  and still builds Hugo from source. `site.yml` keeps its own build too,
  because it checks out an arbitrary ref that may predate the action.
- **Local parity.** `make lint` and `make security` read
  `GOLANGCI_LINT`, `GOSEC` and `GOVULNCHECK` (defaults unchanged:
  `golangci-lint` on PATH, `~/go/bin/gosec`, `~/go/bin/govulncheck`).
  `make tools` builds the pinned versions into `TOOLS_BIN` (default
  `~/go/bin`), skipping any that already verify. Hugo still runs through
  `scripts/hugo.sh` locally.
- **Updating a version.** For Hugo, Dependabot bumps `tools/hugo/go.mod`
  as before. For a linter, edit its line in `tools/ci-tools.txt`. Either
  way the next CI run misses, rebuilds once, verifies and saves. Build's
  "Detect Go changes" step counts a change to `tools/ci-tools.txt`,
  `scripts/ci-tools.sh` or the action as a Go change, so a linter bump
  runs lint and security on its own PR. Hugo runs on every PR anyway. The
  `CI timing summary` and the action's summary line report the exact-hit
  state and the setup time (restore and save included) of each group.
  Dependabot also watches the actions pinned inside `.github/actions/*`.

`internal/e2e/ci_tools_cache_test.go` checks the wiring (both jobs use
the action, no tool version or build left in `ci.yml`, a pin change runs
the Go checks, no restore keys,
verify before save, production does not use the cache, Makefile paths
are overridable). It also checks the key behaviour (deterministic, scoped
per group, ignores comments, changes with Go settings) and that verify
rejects a missing binary, another version, another package, other build
flags and a non-Go executable.

#### Cold vs warm setup

Local measurement (darwin/arm64, 8 cores, Go 1.27.4, empty `GOCACHE`,
modules already downloaded):

| Group | Cold (miss: build + verify) | Warm (binaries present: verify only) | Size |
|---|---:|---:|---:|
| `hugo` | 31 s | 0.2 s | 80 MB |
| `lint` | 46 s | 0.5 s | 167 MB (3 binaries) |

On a warm hosted-runner hit the setup cost is the cache download of
those executables (compressed) plus under a second of verification.
**Unavailable until CI has run it:** the hosted-runner cold and warm
times, including restore and save. The action's summary line and the
`CI timing summary` record them on every run. The target is warm setup in
tens of seconds or less, against the 93–120 s linter install and up to
85 s cold Hugo build of the baseline. The first run after this change, and
the first run after any pin change, is a cold miss.

#### setup-go cache: first-writer effect (assessed, unchanged)

Build and Site visual and accessibility share one setup-go key (`go.sum`
and `tools/hugo/go.sum`). The four Cross-build jobs share another (`go.sum`
only). setup-go saves in a post step, so the first job to finish writes
the entry. In cold run 48157304102, Site visual and accessibility saved
the shared key about 4 minutes in, and Build's save failed 18 minutes in
("Unable to reserve cache … another job may be creating this cache"). So
the Go build cache that Build restores holds the module downloads, the CLI
build and (until now) Hugo's compiled packages, never Build's `-race` or
coverage objects. Among the Cross-build jobs, whichever finishes first
writes their key.

This change leaves the namespaces as they are. With the `hugo` group
cached, the shared entry no longer needs Hugo's compiled packages, so it
gets smaller and Build restores it faster. A separate Build namespace
would let Build keep its race and coverage objects across runs, but it
would add a larger second entry per `go.sum` (more quota pressure and
eviction, longer restore and save). Whether that pays off depends on how
#436 (race and coverage in one pass) and #438 (parallel jobs) reshape the
Build job, so measure it there before splitting. Sharing a Hugo artifact
between the two jobs would serialize them (one job builds, the other
waits). The exact-key cache avoids that: on a cold miss both jobs build
Hugo in parallel, costing runner-minutes but not wall time, and the second
save is a harmless "already exists".

### #436: one race + coverage run

Before #436 the Go suite ran twice on every go change: `make test` ran
`go test ./... -race`, then `scripts/coverage-check.sh` ran each internal
package again, one at a time, with `-coverprofile` and without `-race`.
Locally `make check` also ran `make coverage`, a third full suite.

Now:

- **One run.** `make test` runs the full `go vet ./...` (blocking, first),
  then `scripts/test-suite.sh`, which runs
  `go test -race -covermode=atomic -coverprofile=coverage.out -json -vet=off ./...`
  once and saves the event stream to `test-events.jsonl`. The terminal shows
  a readable log built from the events by `cmd/testreport render`: one line
  per passing package, full output of failing tests and packages.
- **Report-only gate.** The `Coverage gate (report only, per package)` step
  runs `make check-coverage-report`, which runs zero tests and does not touch
  any cache. `cmd/testreport coverage` computes each package's
  statement-weighted percentage from the profile, checks it equals the
  percentage the package's own test binary printed, and fails closed on
  missing, malformed or truncated reports, any failed test or build, and any
  package from `go list ./...` without a result. Thresholds and exemptions
  are unchanged; see [coverage-methodology.md](coverage-methodology.md).
- **No `-coverpkg`.** Each test binary instruments only its own package, so
  the per-package numbers mean what they meant when each package was tested
  alone.
- **`-vet=off` in the suite.** `go vet ./...` runs every analyzer on every
  package, test files included, just before the suite and stops `make test`
  if it fails. The vet subset `go test` would repeat is covered by it (no
  file in the repo has a `race` build tag, so both see the same files).
- **Test result cache kept** (as in #434). Go caches only passing results,
  keyed on the test binary, flags, environment variables and files read, and
  replays the same profile lines and coverage summary. A replayed run passes
  the same gate cross-check. `GOFLAGS=-count=1` forces a fresh run.
- **Parallelism unchanged.** `go test` keeps its default `-p` (GOMAXPROCS
  packages at a time). The combined run used less memory than the old
  race-only run (below), so the hosted runner (4 vCPU, 16 GB) is not
  overcommitted.
- On failure the Build job uploads both reports as an artifact for 7 days.
- `scripts/ci-timing.sh runs` classifies a run as **go** by either name of
  the test step (`Test (race, vet)` before, `Test (vet, race + coverage)` now).

`internal/e2e/ci_test_suite_contract_test.go` guards the wiring: the suite
flags (`-race`, `-covermode=atomic`, `-json`, no `-coverpkg`), pipefail, vet
before the suite, one suite in `make check` and in the Build job, a
report-only gate step, and the unchanged policy values.
`internal/testreport` tests the gate on fixtures and on a real
`go test -race` run of a synthetic module with deliberately low coverage, a
data race and a failing test.

#### Same coverage, same revision

Old gate (`main` at `0461ad2`) and new gate on this branch, both fresh
(`GOFLAGS=-count=1`):

| Package | Old | New |
|---|---:|---:|
| internal/application | 92.9% | 92.9% |
| internal/config | 91.8% | 91.8% |
| internal/domain | 93.7% | 93.7% |
| internal/adapters/heartbeat | 79.3% | 79.3% |
| internal/adapters/hugo | 85.3% | 85.3% |
| internal/adapters/media | 86.5% | 86.5% |
| internal/adapters/publish | 100.0% | 100.0% |
| internal/adapters/rss | 84.8% | 84.8% |
| internal/adapters/storage | 73.0% | 73.0% |
| internal/adapters/storage/sqlite | 79.5% | 79.5% |
| internal/adapters/storage/turso | 72.5% | 72.5% |
| internal/catalog | 89.9% | 89.9% |
| internal/cli | 82.8% | 82.8% |
| internal/clustereval | 96.0% | 96.0% |
| internal/rankeval | 97.3% | 97.3% |
| internal/snapshot | 80.7% | 80.7% |
| internal/types | 82.6% | 82.6% |
| internal/e2e, internal/runner | skipped | skipped |
| internal/testreport (new in #436) | n/a | 96.7% |

The `sqlite` package's 0.1-point jitter noted under #434 still applies.

#### Duration and memory

Local measurement (darwin/arm64, 8 cores, Go 1.27.4, warm build cache).
Peak memory is the summed RSS of the whole process tree, sampled every
0.5 s.

| | Before | After |
|---|---:|---:|
| `make test`, fresh (`-count=1`) | 208.7 s, 1.26 GB peak | 205.5 s, 1.01 GB peak |
| Coverage gate after `make test` | 40.4 s (second run of every internal package) | 1.8 s (reads the reports, runs no test) |
| `make test` + gate, fresh | 249.1 s | 207.2 s |
| `make test` + gate, empty test cache, warm build cache | n/a | 205.0 s |
| `make test`, fully warm (test results cached) | n/a | 1.7 s |
| `make check` Go suites | 3 (test, coverage, check-coverage) | 1 |

In CI the old gate took a median of 68 s (max 88 s) on top of the race
tests, so the go path should lose about a minute.
**Unavailable until CI has run it:** the hosted-runner time of the combined
step; the `CI timing summary` records it on every run.

### #437: a separate offline E2E job, one verified CLI build

Before, `internal/e2e/binary_test.go` and the other files that exec the CLI
had no build tag. The ordinary `-race` suite ran them, and `make e2e` ran
them again with `-tags e2e`. Every run of the package also built the CLI in
`TestMain`, and the seven publish tests ran their own `go build` each.
`scripts/e2e-matrix.sh` built `dist/huddlescope-e2e`, which nothing used. 76
test and subtest results ran in both suites.

Now:

- **One owner per test.** Every internal/e2e file that execs the CLI, the
  failover scenarios and the guard self-tests carry the `e2e` build tag:
  `binary`, `evidence_golden`, `relevance_gate`, `reported_leaks`,
  `multi_league`, `publish`, `publish_safety`, `failover`,
  `matrix_script` and the new `e2e_binary`. `go test ./...` compiles none
  of them. `scripts/e2e-matrix.sh` runs
  `go test ./internal/e2e/ -tags e2e -race -count=1 -v -run "$E2E_RUN"`,
  where `E2E_RUN='^Test(Binary|Failover|E2E|Publish)'` selects exactly the
  tagged tests. The in-process pipeline tests and the workflow contracts
  stay in the ordinary suite. No file uses `!e2e`, so `.golangci.yml` lints
  with the `e2e` tag and sees every file. That linted the publish tests for
  the first time and fixed six unchecked errors in them.
- **Inventory guard.** `internal/e2e/e2e_ownership_contract_test.go`
  (ordinary suite) parses the package. It fails when a tagged test is not
  selected by `E2E_RUN`, an ordinary test is, or the E2E tests differ from
  the committed 40-test inventory, which includes the 8 failover scenarios.
  It also checks the script (one `go test`, no build), the Makefile, the
  lint tag and the workflow wiring below.
- **One CLI build, verified.** `TestMain` resolves the binary once. With
  `E2E_BINARY` (an absolute path) it reuses that binary. Otherwise it runs
  `make build` once into a temp dir and removes the dir after the run, so
  the suites test the production flags: `CGO_ENABLED=0`, `-trimpath`, and
  the stamped version, revision and build time. Either way `huddlescope
  version` must report this checkout's commit and the host's GOOS/GOARCH,
  and the binary must match `E2E_BINARY_SHA256` when that is set.
  Otherwise the run fails before any test starts. `e2e_binary_test.go`
  covers a wrong commit, wrong platform, bad checksum, relative path,
  non-executable file and garbage `version` output. It also re-executes the
  test binary with a wrong-commit `E2E_BINARY` to prove `TestMain` exits
  non-zero. `-race` instruments the test harness (fixture servers,
  in-process failover). The spawned CLI is the production build without
  race instrumentation.
- **CI.** The E2E matrix left the build job (now named `Test and verify`).
  It runs in a new `E2E (offline)` job in parallel. That job sets up Go and
  Hugo (needed by the reported-leaks render), runs `make build` once and
  runs `make e2e E2E_BINARY=$PWD/dist/huddlescope E2E_BINARY_SHA256=...`.
  Building in the job takes seconds with the build cache. That is cheaper
  than an artifact round trip and keeps E2E independent of the build job;
  sharing one same-run artifact is left to #438. The required **`Build`**
  check is now a small aggregate job. It needs both jobs and runs
  `if: always()`, so a failed or cancelled dependency fails `Build` instead
  of leaving a skipped check that the ruleset would accept.
  `scripts/ci-timing.sh runs` now finds the build job by its Go test step
  rather than by the name `Build`.
- **Fixed waits removed.**
  - The in-process pipeline tests created the production per-host limiter
    (1 s between requests). Every fixture feed is served by the one
    127.0.0.1 server, so each run waited about 1 s per feed. They now use a
    zero interval (`fixtureRateLimiter`). The rss package's own tests still
    cover the interval, Retry-After cooldown and shared limiter.
  - The two failover takeovers slept a fixed `TTL + 500 ms`. They now poll
    `Acquire` until the lease expires (`acquireAfterExpiry`), bounded at
    TTL + 5 s. A refused `Acquire` is a no-op, and the first attempt must
    still be refused. `lease_until` has one-second resolution, so the old
    sleep sat on the expiry boundary.
  - The binary tests run with `t.Parallel()`. Each one has its own temp
    dir, sqlite file, fixture server (own port) and CLI env, and none uses
    `t.Setenv`. The multi-league failure-isolation subtests share one
    workspace on purpose and stay sequential. The failover scenarios stay
    sequential because they assert on short real-time lease windows, and
    the script self-tests use `t.Setenv`.
  - The production CLI keeps its 1 s per-host interval, so the
    `TestBinaryMultiLeague_FailureIsolation` sequence (about 42 s) is now
    the floor of the E2E run.

#### Duration and memory

Local measurement (darwin/arm64, 8 cores, Go 1.27.4, warm build cache,
fresh test results). Time and peak RSS come from `/usr/bin/time -l` of the
`go test`/`make` process. User CPU counts only that process and the
processes it waited for, so read it as a trend.

| | Before | After |
|---|---:|---:|
| `internal/e2e` in the ordinary suite (`go test -race -count=1`) | 186.9 s wall, 8.6 s user, 369 MB | 8.6 s wall, 2.2 s user, 370 MB |
| `make e2e` (fallback: one `make build` inside) | 198.3 s wall, 20.9 s user, 376 MB | 53.7 s wall, 11.5 s user, 379 MB |
| `make e2e E2E_BINARY=...` (reuses `dist/huddlescope`) | n/a | 52.2 s wall, 10.1 s user |
| `make test`, fresh (whole suite; `-count=1`) | 205.5 s (#436 measurement; `internal/e2e` was the longest package) | 144.0 s, 412 MB (`sqlite`, 140.8 s, is now the longest package) |
| CLI builds per E2E run | 1 shell + 1 `TestMain` + 7 publish tests | 1 (or 0 with `E2E_BINARY`) |
| Test results run in both suites | 76 | 0 |

Inventory: the before and after test (and subtest) names from the JSON and
`-v` logs give the same union, minus nothing. Seven tests are new: the four
ownership contracts and the three binary-verification tests.

Stability: two `make e2e` runs at the same time both passed (51.2 s each).
`go test ./internal/e2e/ -race -count=5` passed, and so did the failover and
verification tests with `-tags e2e -race -count=5`, run at the same time
as the ordinary repeats. A wrong checksum, a relative path and a binary
stamped with another commit each failed `make e2e` within a second, with
the reason printed.

**Unavailable until CI has run it:** the hosted-runner time of the new E2E
job and the effect on full-CI wall time. The `CI timing summary` of both jobs
records them on every run.

### #438: parallel jobs behind one required Build check

Until #438, one `Test and verify` job ran Go change detection, vet and the
race + coverage suite, gofmt, golangci-lint, gosec and govulncheck, the
coverage gate, the CLI build and smoke checks, the clustering and ranking
gates, the fixture site, the production entry-point tests and the
`deploy.sh` syntax check, one after the other. Its wall time was the sum of
all of them.

Now `ci.yml` is this graph:

| Job (status context) | Needs | Runs when | Does |
|---|---|---|---|
| `changes` (Detect changes) | – | always | Go change classification (unchanged rule), no checkout |
| `test` (Test (race + coverage)) | changes | Go change | `make test` (full vet, then one race + coverage run), coverage gate, reports on failure |
| `lint` (Static analysis (gofmt, golangci-lint)) | changes | always; lint on Go change | gofmt with the `go.mod` toolchain; `make lint` |
| `security` (Security (gosec, govulncheck)) | changes | Go change | `make security` |
| `cli` (CLI and site checks) | – | always | `make build`, smoke, cluster and rank gates, fixture site, entry point, `bash -n scripts/deploy.sh` |
| `e2e` (E2E (offline)) | – | always | one verified CLI build, `make e2e` (unchanged from #437) |
| `build-required` (**Build**) | all six above | `always()` | `scripts/ci-required.sh` |
| `site-qa`, `cross-build` ×4, `scheduler` | – | always | unchanged |

- **Nothing waits for unrelated work.** `cli` and `e2e` start at once.
  `test`, `lint` and `security` wait only for `changes`, a few-second job
  that reads the PR file list (or the push range) from the API without a
  checkout. The longest job (`test`) sets the critical path; the scanners,
  linter, CLI gates and E2E all run beside it.
- **One `Build` context, explicit decision.** `Build` is the only job with
  that name. It needs exactly the six mandatory jobs, runs `if: always()`
  and hands `toJSON(needs)` to `scripts/ci-required.sh`, which passes only
  when every one of them succeeded. The single exception: `test` and
  `security` may be **skipped** when, and only when, `changes` succeeded and
  reported `has_go == "false"`. That is the same rule that skipped their
  steps inside the old job; no new skip is accepted. A failed or cancelled
  job, a skip with Go changes or an unknown `has_go`, a skip of any other
  job, a job missing from `needs` or an unexpected one all fail `Build`.
  The decision is listed in the job summary. Broader, validated skipping
  (docs-only changes and so on) is #439, which has to extend this script's
  rule explicitly.
- **What stayed out of `Build`.** The ruleset ("Require CI before merging
  to main") requires `Build`, `Site visual and accessibility`, `Scheduler
  worker` and `Validate RSS sources` by name. The cross-builds are not
  required. #438 did not change the ruleset and does not fold any of these
  into `Build`, so nothing that was optional became mandatory. Their job
  names are unchanged, so the ruleset and Autopilot's required-check
  observation see the same contexts.
- **Publication unchanged.** Any failed job fails the workflow run, and
  `publish-site.yml` only accepts a successful `CI` run for a push to
  `main` (`workflow_run`). The workflow name, triggers and
  `cancel-in-progress` concurrency group are unchanged.
- **Re-runs.** "Re-run failed jobs" re-runs the failed job and every job
  that needs it, so `Build` is re-decided; `changes` keeps its outputs from
  the first attempt. Artifact names carry `run_id-run_attempt`, so a
  re-run never overwrites the first attempt's reports.
- **Least privilege.** `changes` gets `contents: read` and
  `pull-requests: read` (the PR file list) and nothing else; `Build`,
  `cross-build` and `scheduler` get `contents: read`; the rest keep the
  workflow default (`contents: read`, `actions: read` for the timing
  summary). Every checkout sets `persist-credentials: false`. The only
  secret is the read-only `GITHUB_TOKEN`; PR jobs see no deployment secret.
- **Local commands unchanged.** `make test`, `make lint`, `make security`,
  `make check-coverage-report`, `make build`, `make e2e` and `make check`
  are what the jobs run.

`internal/e2e/ci_parallel_contract_test.go` guards this. It checks that:

- `Build` is unique, needs exactly the mandatory jobs, runs always and
  passes the full `needs` context;
- only `test` and `security` have a job-level `if` (the Go change
  condition), and nothing but those three waits for another job;
- no mandatory step has `continue-on-error`, and every check of the old job
  runs in a job `Build` requires;
- permissions, credentials, artifact scope, triggers and concurrency are
  as designed.

It also runs `scripts/ci-required.sh` with the workflow's own
`REQUIRED_JOBS` and `SKIP_WHEN_NO_GO` over 21 `needs` contexts (success,
failure, cancellation, valid and invalid skips, a failed `changes`, a
malformed `has_go`, missing and extra jobs, bad input). Deliberately
weakening the workflow (dropping `security` from `needs`, adding a skip to
`cli`, `continue-on-error` on the scanners, ...) fails those tests.

#### Decisions

- **Vet stays in `make test`.** `make test` runs the full `go vet ./...`
  before the suite and the contract from #436 depends on that order. With
  the restored build cache vet takes seconds, so moving it to the lint job
  would save little and would break `make test` as the local equivalent.
- **The two scanners share one job.** gosec (about 1.5 min) and
  govulncheck (seconds) together finish well inside the test job. A second
  job would add a checkout, a Go cache restore and a tool cache restore
  (runner-minutes) without shortening the critical path.
- **No shared CLI artifact.** Three jobs build the native CLI (`cli`,
  `e2e`, `site-qa`). A warm `make build` takes 0.4 s locally and 1–4 s on
  the hosted runner (non-go median 3 s in the baseline). Handing over one
  artifact means uploading and downloading a 17 MB binary (7 MB
  compressed) and, worse, making `e2e` and `site-qa` wait for the producer
  job, which is exactly the serialization #438 removes. Each consumer
  verifies what it runs instead: the E2E `TestMain` checks commit,
  platform and checksum (#437), and the visual build stamps and checks
  this commit's build marker. The cross-builds stay separate on purpose
  (other targets, static linking checks).
- **Clustering and ranking gates: both kept.** `internal/clustereval` and
  `internal/rankeval` assert the same thresholds and fixtures as Go tests,
  but those run only on Go changes. The CLI gates (`cluster eval --gate`,
  `rank eval --gate`) also run when only `conf/` or the corpus changes,
  and test the CLI flags, config loading and exit status. They are not
  redundant executions, so nothing was removed.
- **No Hugo in the test job.** Since #437 the only ordinary test that
  rendered with Hugo (the reported-leaks E2E) carries the `e2e` tag, so the
  ordinary suite needs no Hugo binary.
- **setup-go cache.** Up to five jobs now share the setup-go key, and the
  first to finish saves it (see "first-writer effect" above). On a cold
  `go.sum` change every job compiles its dependencies itself, in parallel:
  more runner-minutes, not more wall time. The `test` job's race objects
  are still never in the saved entry, as before.

#### Measurement

**Unavailable until CI has run it on enough runs:** median warm full-CI
wall time, queue time and runner-minutes of the new graph. `scripts/ci-timing.sh runs`
reports them per class (a run whose `Test (race + coverage)` job was
skipped is non-go) and the `CI timing summary` of each job records its
steps. The first measured runs are listed in the #438 pull request; #440
benchmarks the series. Expected shape: wall time ≈ `changes` + the `test`
job (vet + race suite + coverage gate), instead of the sum of every step;
runner-minutes rise by the per-job setup (checkout and cache restores) of
the three extra jobs.

### #439: conservative change classification and deterministic frontend caches

Before #439, `changes` ran one grep over the API file list: `.go`, root
`go.mod`/`go.sum`, `tools/ci-tools.txt`, `scripts/ci-tools.sh` and the
setup-ci-tool action counted as a Go change, everything else did not. The
compare-API path for pushes could truncate, renames were invisible, and
the only possible skip was `test`/`security` on "no Go change". Docs,
config, migrations, fixtures, templates, tool manifests, scripts and
workflow changes all went down the same non-go path, and the frontend
installs (`npm install` for the scheduler, uncached `npm ci` inside the
Playwright image) repeated on every run.

Now `scripts/ci-changes.sh` is the change-impact matrix. The `changes` job
checks out with `fetch-depth: 0` and classifies the diff **locally with
git** (`base...head` for PRs, `before..head` for pushes): no pagination to
truncate, no compare-API file cap, renames classify both sides, deletions
count. An initial push, a force push, a missing revision or a failed diff
is a fail-safe "everything changed" (`has_go=true`), never a silent
undercount. `pull-requests: read` is gone: no job reads the API any more.

#### The matrix

| Category | Paths | Effect |
|---|---|---|
| **go** | `*.go`, `go.mod`, `go.sum`, `Makefile`, `Dockerfile*`, `.golangci.yml`, `conf/**`, `tools/**` (except `tools/hugo/**`), `scripts/**`, `.github/**`, any `*/testdata/**`, `*.sql` (the embedded SQLite migrations), `web/fixtures/**` (Go tests assert against them), **and every path not listed below** | `has_go=true`: `test`, `security` and golangci-lint run; `cross-build` runs |
| **site** | `web/**` (outside fixtures), `tests/**`, `tools/hugo/**` | no Go checks; the always-on `cli` job (fixture site, production entry point, eval gates) and `site-qa` (visual + accessibility) cover them on every run |
| **scheduler** | `scheduler/**` | no Go checks; the `scheduler` job runs on every run anyway (ruleset-required by its own name) |
| **docs** | `docs/**`, any `*.md`, `LICENSE*` | contributes to `docs_only` only |

A change set is **docs-only** (`docs_only=true`) only when the diff was
determined and *every* file is in the docs category. It implies
`has_go=false`.

#### What may now skip, and who validates it

| Job | Skip rule | Validated by |
|---|---|---|
| `test`, `security`, golangci-lint steps | `has_go == false` | `scripts/ci-required.sh` (as since #438) |
| `e2e` | `docs_only == true` (added by #439) | `scripts/ci-required.sh` via `SKIP_WHEN_DOCS_ONLY=e2e`: the skip passes only when `changes` succeeded and reported `has_go=false` **and** `docs_only=true`; anything else (unreported flag, contradictory flags, failed `changes`) fails `Build` |
| `cross-build` ×4 | `has_go == false` (added by #439) | not part of `Build` and not required by the ruleset, so no aggregate rule; a docs-only or site-only change cannot alter a cross-compiled Go binary |

Everything else runs on every PR and push, exactly as before: the workflow
has no path filters, `cli` still builds and checks the CLI and the fixture
site on every run (so a config, SQL, fixture or template change that breaks
them is caught even without Go edits), `site-qa` and `scheduler` are
ruleset-required by their own names and were not touched, and security is
never skipped for dependency or toolchain changes (`go.sum`, `tools/**`,
`.github/**` are all go-category). Aggregate `Build` still cannot pass on an
unexplained skip: `scripts/ci-required.sh` reports one line per job and
fails on any skip whose classification was not reported.

#### Deterministic frontend caches

- **Scheduler:** `npm ci` instead of `npm install` (the committed
  `scheduler/package-lock.json` is lockfileVersion 3 and matches
  `package.json`), with `setup-node`'s npm cache keyed by that lockfile.
- **Visual suite:** the pinned Playwright image still installs into a
  tmpfs `node_modules` (never a shared writable tree — the image's Linux
  binaries must not land in the working tree), but `npm ci` now runs with
  `npm_config_cache=/work/.cache/visual-npm` and `--prefer-offline`, and
  `site-qa` caches `.cache/visual-npm` under a key derived from
  `tests/visual/package-lock.json`. One entry per lockfile, replaced on
  change: no unbounded growth. Platform, font and image pins and the
  committed screenshot baselines are unchanged; the cache holds tarballs
  only.
- **Fixture builds:** there is no duplicate visual/team-directory fixture
  build to remove — `site-qa` builds the visual fixture once and
  `visual-test.sh` (with `VISUAL_SKIP_BUILD=1`) reuses it and builds the
  team-directory fixture once; `site.yml` is a manual dispatch check and
  `publish-site.yml` builds production output from live data. Measured
  before adding anything else: no Docker-image cache and no sharding was
  added (#439 guidance: measure first, avoid unbounded cache growth).
- **Other workflows:** `site.yml` and the release checks share no fixture
  build with `ci.yml` in the same run (`site.yml` is manual-only), so
  nothing was consolidated; production export and Pages stay separate.

#### Guards

`internal/e2e/ci_changes_contract_test.go` runs the classifier as a
table-driven matrix (Go, modules, migrations, config, fixtures, templates,
assets, tool pins, scripts, workflows, scheduler, docs, renames, deletions,
unknown paths, quoted paths, empty diffs), the fail-safe modes (initial
push, force push, missing revision, bad mode), the local diff modes and the
workflow wiring (checkout depth, outputs, permissions, skip conditions,
`SKIP_WHEN_DOCS_ONLY`, scheduler `npm ci` + cache, visual npm cache).
`ci_parallel_contract_test.go` and `e2e_ownership_contract_test.go` now
require the docs-only skip to be declared and validated, and
ci_tools_cache_contract's linter-pin test runs the classifier instead of
grepping a pattern.

**Unavailable until CI has run it:** the hosted-runner saving. Expected:
a docs-only PR skips the race suite (median 5 min), security (median 2 min)
and four cross-build runners, and every run reuses the scheduler and visual
npm caches. The `CI timing summary` of the docs-only runs after this merge
records it; re-run `scripts/ci-timing.sh runs` to update the baseline.
