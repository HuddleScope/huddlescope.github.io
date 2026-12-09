package e2e

// Contract tests for issue #436 / CI-PERF-03: the ordinary Go suite runs
// once with the race detector and atomic coverage together, full `go vet`
// stays a separate blocking step before it, the coverage gate only reads
// that run's reports, and the coverage policy is unchanged.

import (
	"regexp"
	"strings"
	"testing"
)

func TestCIContract_SingleRaceCoverageSuite(t *testing.T) {
	t.Parallel()
	script := codeLines(readRepoFile(t, "scripts/test-suite.sh"))
	var cmd string
	for _, line := range strings.Split(script, "\n") {
		if strings.Contains(line, `"$GO" test `) {
			cmd = line
		}
	}
	if cmd == "" {
		t.Fatal("scripts/test-suite.sh: no go test command")
	}
	for _, want := range []string{"-race", "-covermode=atomic", `-coverprofile="$profile"`, "-json", "-vet=off"} {
		if !strings.Contains(cmd, want) {
			t.Errorf("suite command lacks %s: %s", want, cmd)
		}
	}
	for _, forbidden := range []string{"-coverpkg", "-short", "-failfast", "-run"} {
		if strings.Contains(script, forbidden) {
			t.Errorf("scripts/test-suite.sh must not use %s (it changes what runs or what coverage means)", forbidden)
		}
	}
	if !strings.Contains(script, "set -euo pipefail") {
		t.Error("scripts/test-suite.sh must use pipefail so a go test failure fails the pipe")
	}
	if !strings.Contains(script, `render -events "$events"`) {
		t.Error("scripts/test-suite.sh must save the events through testreport render")
	}
	if !strings.Contains(script, `rm -f "$profile" "$events"`) {
		t.Error("scripts/test-suite.sh must delete old reports so a failed run never leaves stale ones")
	}
	if goCleanCache.MatchString(script) {
		t.Error("scripts/test-suite.sh must not clear the Go caches")
	}
}

func TestCIContract_MakeTestVetsThenRunsSuiteOnce(t *testing.T) {
	t.Parallel()
	mk := readRepoFile(t, "Makefile")
	recipe := makeRecipe(t, mk, "test")
	vet := strings.Index(recipe, "$(GO) vet ./...")
	suite := strings.Index(recipe, "scripts/test-suite.sh")
	if vet < 0 || suite < 0 || vet > suite {
		t.Fatalf("make test must run the full go vet ./... before the suite:\n%s", recipe)
	}
	if strings.Contains(recipe, "-vet=off") || strings.Contains(recipe, "|| true") || regexp.MustCompile(`(?m)^\t[-@]*-`).MatchString(recipe) {
		t.Errorf("make test must keep go vet blocking:\n%s", recipe)
	}
	if n := strings.Count(recipe, "scripts/test-suite.sh"); n != 1 {
		t.Errorf("make test runs the suite %d times", n)
	}

	check := makeRecipe(t, mk, "check")
	if regexp.MustCompile(`\$\(MAKE\) (coverage|check-coverage);`).MatchString(check) {
		t.Errorf("make check must not run the suite again through coverage/check-coverage:\n%s", check)
	}
	for _, want := range []string{"$(MAKE) test;", "$(MAKE) check-coverage-report;", "$(MAKE) security;", "$(MAKE) lint;"} {
		if !strings.Contains(check, want) {
			t.Errorf("make check lost %q:\n%s", want, check)
		}
	}
	if strings.Index(check, "$(MAKE) test;") > strings.Index(check, "$(MAKE) check-coverage-report;") {
		t.Error("make check must run the tests before reading their reports")
	}
	report := makeRecipe(t, mk, "check-coverage-report")
	if !strings.Contains(report, "--profile") || !strings.Contains(report, "--events") || strings.Contains(report, "test-suite.sh") {
		t.Errorf("check-coverage-report must only read existing reports:\n%s", report)
	}
}

func TestCIContract_CoveragePolicyUnchanged(t *testing.T) {
	t.Parallel()
	script := codeLines(readRepoFile(t, "scripts/coverage-check.sh"))
	const m = "github.com/HuddleScope/huddlescope.github.io"
	for _, want := range []string{
		`SCOPE="$MODULE/internal"`,
		`CORE_PKGS="$MODULE/internal/application,$MODULE/internal/config,$MODULE/internal/domain"`,
		"CORE_MIN=80\n",
		"OTHER_MIN=70\n",
		`EXEMPT_PKGS="$MODULE/internal/runner"` + "\n",
		`MODULE="` + m + `"`,
		"-mode atomic",
		"-exempt \"$EXEMPT_PKGS\" ./...",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("scripts/coverage-check.sh: policy line %q changed or missing", want)
		}
	}
	// Report-only mode never runs a test: the suite is only invoked when no
	// report was supplied.
	if strings.Count(script, "test-suite.sh") != 1 || regexp.MustCompile(`(?m)^\s*"?\$GO"? test\b`).MatchString(script) {
		t.Error("scripts/coverage-check.sh must not run go test itself")
	}
}

func TestCIContract_CIRunsSuiteOnceAndGatesFromReport(t *testing.T) {
	t.Parallel()
	wf := loadWorkflow(t, workflowsDir+"/ci.yml")
	jobs := strMap(t, wf["jobs"])
	build, _ := jobs["build"].(map[string]any)
	steps, _ := build["steps"].([]any)
	idx := func(name string) int {
		for i, s := range steps {
			if st, ok := s.(map[string]any); ok && st["name"] == name {
				return i
			}
		}
		return -1
	}
	test := findStepByNameIn(t, wf, "build", "Test (vet, race + coverage)")
	gate := findStepByNameIn(t, wf, "build", "Coverage gate (report only, per package)")
	if test == nil || gate == nil {
		t.Fatal("ci.yml build: missing the Test or Coverage gate step")
	}
	if stepRunScript(test) != "make test" {
		t.Errorf("Test step must run make test, got %q", stepRunScript(test))
	}
	if stepRunScript(gate) != "make check-coverage-report" {
		t.Errorf("Coverage gate must read the reports only, got %q", stepRunScript(gate))
	}
	if idx("Test (vet, race + coverage)") > idx("Coverage gate (report only, per package)") {
		t.Error("the coverage gate must follow the Test step")
	}
	for _, st := range []map[string]any{test, gate} {
		if v, _ := st["continue-on-error"].(bool); v {
			t.Error("Test and Coverage gate must be blocking")
		}
	}
	suites := 0
	for _, s := range steps {
		st, _ := s.(map[string]any)
		run := stepRunScript(st)
		if regexp.MustCompile(`make (test|coverage|check-coverage)(\s|$)|test-suite\.sh|\bgo test\b`).MatchString(run) {
			suites++
		}
	}
	if suites != 1 {
		t.Errorf("ci.yml build must run the Go suite exactly once, found %d steps", suites)
	}
	timing := readRepoFile(t, "scripts/ci-timing.sh")
	if !strings.Contains(timing, `"Test (vet, race + coverage)"`) {
		t.Error("scripts/ci-timing.sh must classify runs by the renamed Test step")
	}
}

// codeLines drops comment lines from a shell script.
func codeLines(script string) string {
	var out []string
	for _, line := range strings.Split(script, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}
