package e2e

// Contract tests for issue #437 / CI-PERF-04: every test in this package
// belongs to exactly one suite. Tests in files with the `e2e` build tag are
// the dedicated E2E run's (scripts/e2e-matrix.sh selects them with E2E_RUN);
// every other test belongs to the ordinary race + coverage suite, which
// compiles no `e2e` file. The E2E inventory below is explicit, so a test
// cannot be dropped, renamed out of the run or left running twice unnoticed.

import (
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// e2eInventory is every test the dedicated E2E run owns. Adding, removing or
// renaming one is a deliberate change to this list.
var e2eInventory = []string{
	// Binary suites: the real CLI against fixture servers and sqlite files.
	"TestBinaryVersion",
	"TestBinaryConfigCheck",
	"TestBinaryIngestRunSQLite",
	"TestBinaryIngestStatus",
	"TestBinaryIngestShouldRun",
	"TestBinaryExportRun",
	"TestBinaryHeartbeatCheck",
	"TestBinaryProductionRejectsFakeNow",
	"TestBinaryIngestRunStaleAfter",
	"TestBinaryPublicationIdentityQuiescesOnUnchangedState",
	"TestBinaryEvidenceGolden_ShoughIncident",
	"TestBinaryRelevanceGate_EndToEnd",
	"TestBinaryRelevanceShadow_StoresNothing",
	"TestBinaryAdmission_PFNIncident",
	"TestBinaryReportedLeaks_EndToEnd",
	"TestBinaryMultiLeague_RefreshesAndBudgets",
	"TestBinaryMultiLeague_FailureIsolation",
	"TestBinaryMultiLeague_SyntheticCompetition",
	// SNAP-09 parity matrix (issue #458): direct vs re-projected site data.
	"TestE2ESnap09ExportProjectParity",
	"TestE2ESnap09ReplayEquivalence",
	"TestE2ESnap09FixedClockNoChangeCycle",
	"TestE2ESnap09QuarantinedDoesNotResurface",
	"TestE2ESnap09MalformedArtifactFailsClosed",
	"TestPublishGate_S1_ConsecutiveExports",
	"TestPublishGate_S2_EmptyExportAfterReal",
	"TestPublishGate_S3_StaleCandidate",
	"TestPublishGate_S4_IdenticalContent",
	"TestPublishGate_S5_NoManifest",
	"TestPublishVerifyHTML_S6_SkeletonRender_Deny",
	"TestPublishVerifyHTML_S7_RenderedPass",
	"TestPublishManifest_PutMonotonic_LateRun_Skips",
	"TestPublishManifest_PutV2_BindingFields",
	"TestPublishReport_SecretFree",
	// The 8 failover scenarios.
	"TestFailoverS1SingleHostPrimary",
	"TestFailoverS2CrashedHolderLeaseExpires",
	"TestFailoverS3LockedBackupSkip",
	"TestFailoverS4TOCTOUPrimaryRecovers",
	"TestFailoverS5FencingBlocksStaleHolder",
	"TestFailoverS6WriteFailureNotFalseOK",
	"TestFailoverS7ClockSkewFutureIsFresh",
	"TestFailoverS8TwoHandlesSameFileSingleWriter",
	// Guard self-tests.
	"TestE2EMatrixScriptOfflineGuard",
	"TestE2EMatrixScriptOfflineGuardCleanEnv",
	"TestE2EBinary_SharedBinaryIsVerified",
	"TestE2EBinary_RejectsUnusableBinaries",
	"TestE2EBinary_WrongCommitFailsTheRun",
}

type packageTest struct {
	name, file string
	e2e        bool
}

// packageTests parses every _test.go file of this package and reports each
// top-level Test function with whether its file needs the `e2e` tag. It
// fails on any build constraint other than `e2e` combined with a GOOS-style
// tag, so no file can be excluded from both suites (e.g. `!e2e`).
func packageTests(t *testing.T) []packageTest {
	t.Helper()
	files, err := filepath.Glob("*_test.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("list test files: %v", err)
	}
	var tests []packageTest
	fset := token.NewFileSet()
	for _, f := range files {
		parsed, err := parser.ParseFile(fset, f, nil, parser.ParseComments)
		if err != nil {
			t.Fatalf("parse %s: %v", f, err)
		}
		e2e := false
		for _, cg := range parsed.Comments {
			if cg.Pos() > parsed.Package {
				break
			}
			for _, c := range cg.List {
				if !constraint.IsGoBuild(c.Text) {
					continue
				}
				expr, err := constraint.Parse(c.Text)
				if err != nil {
					t.Fatalf("%s: %v", f, err)
				}
				// Evaluate on a unix and a non-unix host, with and without e2e.
				var with, without bool
				for _, unix := range []bool{true, false} {
					on := func(e2e bool) bool {
						return expr.Eval(func(tag string) bool { return tag == "e2e" && e2e || tag == "unix" && unix })
					}
					if on(false) && !on(true) {
						t.Errorf("%s: %q excludes the file under -tags e2e", f, c.Text)
					}
					with = with || on(true)
					without = without || on(false)
				}
				if !with && !without {
					t.Errorf("%s: %q compiles in neither suite", f, c.Text)
				}
				e2e = with && !without
				if strings.Contains(c.Text, "!e2e") {
					t.Errorf("%s: %q: no file may opt out of the e2e build (lint runs with -tags e2e)", f, c.Text)
				}
			}
		}
		for _, d := range parsed.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !strings.HasPrefix(fn.Name.Name, "Test") || fn.Name.Name == "TestMain" {
				continue
			}
			tests = append(tests, packageTest{name: fn.Name.Name, file: f, e2e: e2e})
		}
	}
	return tests
}

// e2eRunPattern reads E2E_RUN from scripts/e2e-matrix.sh.
func e2eRunPattern(t *testing.T) *regexp.Regexp {
	t.Helper()
	m := regexp.MustCompile(`(?m)^E2E_RUN='([^']+)'$`).FindStringSubmatch(readRepoFile(t, "scripts/e2e-matrix.sh"))
	if m == nil {
		t.Fatal("scripts/e2e-matrix.sh: no E2E_RUN='...' line")
	}
	return regexp.MustCompile(m[1])
}

func TestCIContract_E2EOwnership_EachTestInExactlyOneSuite(t *testing.T) {
	t.Parallel()
	run := e2eRunPattern(t)
	var owned []string
	for _, tc := range packageTests(t) {
		switch {
		case tc.e2e && !run.MatchString(tc.name):
			t.Errorf("%s (%s) has the e2e tag but E2E_RUN does not select it: it would never run", tc.name, tc.file)
		case !tc.e2e && run.MatchString(tc.name):
			t.Errorf("%s (%s) is an ordinary test that E2E_RUN also selects: rename it or tag its file e2e", tc.name, tc.file)
		}
		if tc.e2e {
			owned = append(owned, tc.name)
		}
	}
	sort.Strings(owned)
	want := slices.Clone(e2eInventory)
	sort.Strings(want)
	if !slices.Equal(owned, want) {
		for _, n := range want {
			if !slices.Contains(owned, n) {
				t.Errorf("E2E test %s is missing (lost, renamed or untagged)", n)
			}
		}
		for _, n := range owned {
			if !slices.Contains(want, n) {
				t.Errorf("E2E test %s is not in e2eInventory", n)
			}
		}
	}
	failover := 0
	for _, n := range owned {
		if strings.HasPrefix(n, "TestFailoverS") {
			failover++
		}
	}
	if failover != 8 {
		t.Errorf("E2E run has %d failover scenarios, want 8", failover)
	}
}

func TestCIContract_E2EOwnership_ScriptRunsTheSuiteOnceWithoutBuilding(t *testing.T) {
	t.Parallel()
	script := codeLines(readRepoFile(t, "scripts/e2e-matrix.sh"))
	if n := strings.Count(script, "go test "); n != 1 {
		t.Fatalf("scripts/e2e-matrix.sh must run go test once, found %d", n)
	}
	var cmd string
	for _, line := range strings.Split(script, "\n") {
		if strings.Contains(line, "go test ") {
			cmd = line
		}
	}
	for _, want := range []string{"./internal/e2e/", "-tags e2e", "-race", "-count=1", "-v", `-run "$E2E_RUN"`} {
		if !strings.Contains(cmd, want) {
			t.Errorf("E2E go test lacks %s: %s", want, cmd)
		}
	}
	if regexp.MustCompile(`(?m)^\s*(go build|make (-s )?build)\b`).MatchString(script) {
		t.Error("scripts/e2e-matrix.sh must not build the CLI itself (TestMain builds once, or E2E_BINARY is reused)")
	}
	for _, want := range []string{"set -euo pipefail", `export E2E_BINARY="${E2E_BINARY:-}"`} {
		if !strings.Contains(script, want) {
			t.Errorf("scripts/e2e-matrix.sh lacks %q", want)
		}
	}
	mk := makeRecipe(t, readRepoFile(t, "Makefile"), "e2e")
	if !strings.Contains(mk, `E2E_BINARY="$(E2E_BINARY)"`) || !strings.Contains(mk, "scripts/e2e-matrix.sh") {
		t.Errorf("make e2e must pass E2E_BINARY to scripts/e2e-matrix.sh:\n%s", mk)
	}
	lint := readRepoFile(t, ".golangci.yml")
	if !regexp.MustCompile(`build-tags:\s*\n\s*- e2e`).MatchString(lint) {
		t.Error(".golangci.yml must lint with the e2e build tag so the E2E files are linted")
	}
}

func TestCIContract_E2EOwnership_CIRunsE2EOnceInItsOwnRequiredJob(t *testing.T) {
	t.Parallel()
	wf := loadWorkflow(t, workflowsDir+"/ci.yml")
	jobs := strMap(t, wf["jobs"])

	e2eRuns := 0
	for id, j := range jobs {
		job, _ := j.(map[string]any)
		steps, _ := job["steps"].([]any)
		for _, s := range steps {
			st, _ := s.(map[string]any)
			run := stepRunScript(st)
			if regexp.MustCompile(`make e2e\b|e2e-matrix\.sh|-tags[ =]e2e`).MatchString(run) {
				e2eRuns++
				if id != "e2e" {
					t.Errorf("job %s runs the E2E suites; only the e2e job may", id)
				}
			}
		}
	}
	if e2eRuns != 1 {
		t.Errorf("ci.yml runs the E2E suites %d times, want 1", e2eRuns)
	}

	e2e, _ := jobs["e2e"].(map[string]any)
	if e2e == nil {
		t.Fatal("ci.yml: no e2e job")
	}
	// Issue #439: e2e waits only for the change classification and is skipped
	// only for a determined docs-only change (scripts/ci-required.sh validates
	// that skip against the reported classification).
	if needs, _ := e2e["needs"].(string); needs != "changes" {
		if arr, ok := e2e["needs"].([]any); !ok || len(arr) != 1 || arr[0] != "changes" {
			t.Errorf("the e2e job must wait only for the changes job, needs = %v", e2e["needs"])
		}
	}
	if cond, _ := e2e["if"].(string); cond != docsOnlyCondition {
		t.Errorf("the e2e job must run on every CI run except a determined docs-only change, if = %q", cond)
	}
	build := findStepByNameIn(t, wf, "e2e", "Build CLI (once for the E2E suites)")
	matrix := findStepByNameIn(t, wf, "e2e", "E2E matrix (offline)")
	if build == nil || matrix == nil {
		t.Fatal("e2e job: missing the CLI build or the E2E matrix step")
	}
	if stepRunScript(build) != "make build" {
		t.Errorf("e2e job must build the CLI with make build, got %q", stepRunScript(build))
	}
	run := stepRunScript(matrix)
	for _, want := range []string{"make e2e", `E2E_BINARY="$PWD/dist/huddlescope"`, "E2E_BINARY_SHA256="} {
		if !strings.Contains(run, want) {
			t.Errorf("E2E matrix step must reuse the built CLI (%s): %s", want, run)
		}
	}
	for _, st := range []map[string]any{build, matrix} {
		if v, _ := st["continue-on-error"].(bool); v {
			t.Error("E2E steps must be blocking")
		}
		if _, ok := st["if"]; ok {
			t.Error("E2E steps must always run")
		}
	}

	// The required "Build" check is the aggregate of both jobs.
	var gateID string
	for id, j := range jobs {
		job, _ := j.(map[string]any)
		if job["name"] == "Build" {
			if gateID != "" {
				t.Fatalf("two jobs named Build: %s and %s", gateID, id)
			}
			gateID = id
		}
	}
	gate, _ := jobs[gateID].(map[string]any)
	if gate == nil {
		t.Fatal(`ci.yml: no job named "Build" (the required status check)`)
	}
	// Since issue #438 the aggregate covers every mandatory job; its full
	// contract is TestCIContract_Parallel_* (ci_parallel_contract_test.go).
	needs, _ := gate["needs"].([]any)
	if !slices.Contains(needs, any("e2e")) {
		t.Errorf("the Build check must need the e2e job, needs = %v", needs)
	}
	if gate["if"] != "always()" {
		t.Errorf("the Build check must run even when a dependency fails or is cancelled, if = %v", gate["if"])
	}
}

// TestCIContract_E2EOwnership_OrdinarySuiteBuildsNoCLI: without the e2e tag the package
// has no TestMain and nothing execs the CLI, so `make test` builds no binary.
func TestCIContract_E2EOwnership_OrdinarySuiteBuildsNoCLI(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		src, err := os.ReadFile(f) //nolint:gosec // package test files
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(string(src), "//go:build e2e") || f == "e2e_ownership_contract_test.go" {
			continue
		}
		for _, banned := range []string{"func TestMain(", "e2eBinaryPath", `"build", "-o"`} {
			if strings.Contains(string(src), banned) {
				t.Errorf("%s is in the ordinary suite but uses %s", f, banned)
			}
		}
	}
}
