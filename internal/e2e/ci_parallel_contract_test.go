package e2e

// Contract tests for issue #438 / CI-PERF-05: ci.yml runs its checks as
// parallel jobs and keeps exactly one required "Build" status context, an
// always() aggregate that scripts/ci-required.sh decides. A failed,
// cancelled, missing or unexpectedly skipped mandatory job must fail it;
// test and security may only be skipped when the changes job succeeded and
// reported no Go change.

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// The mandatory jobs behind "Build" and the subsets that may be skipped:
// test and security on a change without Go sources, e2e additionally on a
// determined docs-only change (issue #439). Changing either is a decision
// about what blocks merges: update the ruleset discussion in
// docs/ci-performance.md too.
var (
	ciRequiredJobs    = []string{"changes", "cli", "e2e", "lint", "security", "test"}
	ciSkipWhenNoGo    = []string{"security", "test"}
	ciSkipWhenDocsArg = []string{"e2e"}
	// Jobs outside "Build" that wait for the classification: cross-build is
	// not required by the ruleset, so its Go-only skip needs no aggregate.
	ciGoOnlySeparateJobs = []string{"cross-build"}
	// Separate checks that are not part of "Build" (the ruleset requires
	// some of them by their own names). Build must not silently absorb them.
	ciSeparateJobs = []string{"cross-build", "scheduler", "site-qa"}
)

const (
	noGoCondition     = "needs.changes.outputs.has_go == 'true'"
	docsOnlyCondition = "needs.changes.outputs.docs_only != 'true'"
)

func ciJobs(t *testing.T) map[string]any {
	t.Helper()
	return strMap(t, loadWorkflow(t, filepath.Join(workflowsDir, "ci.yml"))["jobs"])
}

// buildGate returns the id and body of the single job named "Build".
func buildGate(t *testing.T, jobs map[string]any) (string, map[string]any) {
	t.Helper()
	var id string
	for k, j := range jobs {
		if job, _ := j.(map[string]any); job["name"] == "Build" {
			if id != "" {
				t.Fatalf("two jobs named Build: %s and %s", id, k)
			}
			id = k
		}
	}
	if id == "" {
		t.Fatal(`ci.yml: no job named "Build" (the required status check)`)
	}
	return id, jobs[id].(map[string]any)
}

func jobNeeds(job map[string]any) []string {
	switch n := job["needs"].(type) {
	case string:
		return []string{n}
	case []any:
		var out []string
		for _, v := range n {
			out = append(out, v.(string))
		}
		sort.Strings(out)
		return out
	}
	return nil
}

// gateStep returns the aggregate step that runs scripts/ci-required.sh.
func gateStep(t *testing.T, gate map[string]any) map[string]any {
	t.Helper()
	var found map[string]any
	steps, _ := gate["steps"].([]any)
	for _, s := range steps {
		st, _ := s.(map[string]any)
		if strings.Contains(stepRunScript(st), "scripts/ci-required.sh") {
			if found != nil {
				t.Fatal("Build runs scripts/ci-required.sh twice")
			}
			found = st
		}
	}
	if found == nil {
		t.Fatal("Build must decide with scripts/ci-required.sh")
	}
	return found
}

func words(s string) []string {
	w := strings.Fields(s)
	sort.Strings(w)
	return w
}

func TestCIContract_Parallel_SingleBuildAggregate(t *testing.T) {
	t.Parallel()
	jobs := ciJobs(t)
	_, gate := buildGate(t, jobs)

	if got := jobNeeds(gate); !slices.Equal(got, ciRequiredJobs) {
		t.Errorf("Build needs %v, want exactly %v", got, ciRequiredJobs)
	}
	if gate["if"] != "always()" {
		t.Errorf("Build must run when a dependency fails or is cancelled, if = %v", gate["if"])
	}
	for _, sep := range ciSeparateJobs {
		if _, ok := jobs[sep]; !ok {
			t.Errorf("separate check %s is gone", sep)
		}
		if slices.Contains(jobNeeds(gate), sep) {
			t.Errorf("Build must not make %s mandatory without a ruleset decision", sep)
		}
	}

	step := gateStep(t, gate)
	env, _ := step["env"].(map[string]any)
	if env["NEEDS_JSON"] != "${{ toJSON(needs) }}" {
		t.Errorf("Build must pass the whole needs context, NEEDS_JSON = %v", env["NEEDS_JSON"])
	}
	if got := words(env["REQUIRED_JOBS"].(string)); !slices.Equal(got, ciRequiredJobs) {
		t.Errorf("REQUIRED_JOBS = %v, want %v (must equal needs)", got, ciRequiredJobs)
	}
	if got := words(env["SKIP_WHEN_NO_GO"].(string)); !slices.Equal(got, ciSkipWhenNoGo) {
		t.Errorf("SKIP_WHEN_NO_GO = %v, want %v", got, ciSkipWhenNoGo)
	}
	docsSkip, ok := env["SKIP_WHEN_DOCS_ONLY"].(string)
	if !ok {
		t.Fatal("Build must pass SKIP_WHEN_DOCS_ONLY (the docs-only skip must be validated, issue #439)")
	}
	if got := words(docsSkip); !slices.Equal(got, ciSkipWhenDocsArg) {
		t.Errorf("SKIP_WHEN_DOCS_ONLY = %v, want %v", got, ciSkipWhenDocsArg)
	}
	if v, _ := step["continue-on-error"].(bool); v {
		t.Error("the Build decision must be blocking")
	}
	if _, ok := step["if"]; ok {
		t.Error("the Build decision must always run")
	}
}

// Only the jobs that may be validly skipped carry a job-level if, and each
// is exactly its classification condition; nothing else waits for another job
// beyond the classification its skip rule needs.
func TestCIContract_Parallel_IndependentJobsAndExplicitSkips(t *testing.T) {
	t.Parallel()
	jobs := ciJobs(t)
	gateID, _ := buildGate(t, jobs)
	for id, j := range jobs {
		if id == gateID {
			continue
		}
		job := j.(map[string]any)
		cond, hasIf := job["if"].(string)
		switch {
		case slices.Contains(ciSkipWhenNoGo, id):
			if cond != noGoCondition {
				t.Errorf("job %s: if = %q, want %q", id, cond, noGoCondition)
			}
		case id == "e2e":
			if cond != docsOnlyCondition {
				t.Errorf("job %s: if = %q, want %q", id, cond, docsOnlyCondition)
			}
		case slices.Contains(ciGoOnlySeparateJobs, id):
			if cond != noGoCondition {
				t.Errorf("job %s: if = %q, want %q", id, cond, noGoCondition)
			}
		case hasIf:
			t.Errorf("job %s must run on every CI run (if = %q); a new skip needs a validated rule", id, cond)
		}
		needs := jobNeeds(job)
		switch id {
		case "test", "lint", "security", "e2e", "cross-build":
			if !slices.Equal(needs, []string{"changes"}) {
				t.Errorf("job %s must wait only for changes, needs = %v", id, needs)
			}
		default:
			if len(needs) > 0 {
				t.Errorf("job %s must not wait for another job, needs = %v", id, needs)
			}
		}
		steps, _ := job["steps"].([]any)
		for _, s := range steps {
			st, _ := s.(map[string]any)
			if v, _ := st["continue-on-error"].(bool); v && st["name"] != "CI timing summary" {
				t.Errorf("job %s step %v: continue-on-error would mask a mandatory failure", id, st["name"])
			}
		}
	}
	changes := jobs["changes"].(map[string]any)
	outputs, _ := changes["outputs"].(map[string]any)
	if outputs["has_go"] != "${{ steps.changes.outputs.has_go }}" {
		t.Errorf("changes must export has_go from the Classify changes step, got %v", outputs["has_go"])
	}
	if outputs["docs_only"] != "${{ steps.changes.outputs.docs_only }}" {
		t.Errorf("changes must export docs_only from the Classify changes step, got %v", outputs["docs_only"])
	}
}

// Every check the single Build job ran before #438 still runs in a job that
// Build requires.
func TestCIContract_Parallel_EveryOriginalCheckIsRequired(t *testing.T) {
	t.Parallel()
	jobs := ciJobs(t)
	checks := map[string]*regexp.Regexp{
		"change classification":    regexp.MustCompile(`scripts/ci-changes\.sh`),
		"vet + race + coverage":    regexp.MustCompile(`^make test$`),
		"coverage gate":            regexp.MustCompile(`^make check-coverage-report$`),
		"gofmt":                    regexp.MustCompile(`gofmt -l`),
		"golangci-lint":            regexp.MustCompile(`^make lint$`),
		"gosec + govulncheck":      regexp.MustCompile(`^make security$`),
		"CLI build":                regexp.MustCompile(`^make build$`),
		"CLI smoke":                regexp.MustCompile(`huddlescope version\n.*--help\n.*config check`),
		"clustering gate":          regexp.MustCompile(`cluster eval --gate`),
		"ranking gate":             regexp.MustCompile(`rank eval --gate`),
		"fixture site":             regexp.MustCompile(`scripts/site-test\.sh`),
		"production entry point":   regexp.MustCompile(`scripts/site-build-test\.sh`),
		"deploy.sh syntax":         regexp.MustCompile(`bash -n scripts/deploy\.sh`),
		"offline E2E matrix":       regexp.MustCompile(`make e2e`),
		"verified CLI for the E2E": regexp.MustCompile(`E2E_BINARY_SHA256=`),
	}
	for name, re := range checks {
		var in []string
		for id, j := range jobs {
			steps, _ := j.(map[string]any)["steps"].([]any)
			for _, s := range steps {
				st, _ := s.(map[string]any)
				if re.MatchString(strings.TrimSpace(stepRunScript(st))) {
					in = append(in, id)
				}
			}
		}
		required := slices.ContainsFunc(in, func(id string) bool { return slices.Contains(ciRequiredJobs, id) })
		if !required {
			t.Errorf("%s does not run in a job that Build requires (found in %v)", name, in)
		}
	}
}

// Least privilege: read-only token everywhere, pull-requests: read only for
// the file list, no deployment secrets, no persisted git credentials, and
// short-lived, per-attempt artifacts.
func TestCIContract_Parallel_LeastPrivilege(t *testing.T) {
	t.Parallel()
	text := readWorkflowText(t, "ci.yml")
	if regexp.MustCompile(`:\s*write\b`).MatchString(text) {
		t.Error("ci.yml must not grant any write permission")
	}
	for _, m := range regexp.MustCompile(`secrets\.([A-Za-z_]+)`).FindAllStringSubmatch(text, -1) {
		if m[1] != "GITHUB_TOKEN" {
			t.Errorf("ci.yml must not use secret %s", m[1])
		}
	}
	jobs := ciJobs(t)
	for id, j := range jobs {
		job := j.(map[string]any)
		perms, _ := job["permissions"].(map[string]any)
		if _, ok := perms["pull-requests"]; ok {
			t.Errorf("job %s: pull-requests access is no longer needed (issue #439)", id)
		}
		steps, _ := job["steps"].([]any)
		for _, s := range steps {
			st, _ := s.(map[string]any)
			uses, _ := st["uses"].(string)
			with, _ := st["with"].(map[string]any)
			if strings.HasPrefix(uses, "actions/checkout@") && with["persist-credentials"] != false {
				t.Errorf("job %s: checkout must set persist-credentials: false", id)
			}
			if strings.HasPrefix(uses, "actions/upload-artifact@") {
				name, _ := with["name"].(string)
				if !strings.Contains(name, "${{ github.run_id }}-${{ github.run_attempt }}") {
					t.Errorf("job %s: artifact %q must be scoped to the run attempt", id, name)
				}
				if d, _ := with["retention-days"].(int); d < 1 || d > 14 {
					t.Errorf("job %s: artifact %q retention must be 1-14 days, got %v", id, name, with["retention-days"])
				}
			}
		}
	}
	changes := jobs["changes"].(map[string]any)
	perms, _ := changes["permissions"].(map[string]any)
	if perms["contents"] != "read" || len(perms) != 1 {
		t.Errorf("changes job permissions = %v, want contents: read only (the diff is local now, issue #439)", perms)
	}
	_, gate := buildGate(t, jobs)
	if perms, _ := gate["permissions"].(map[string]any); len(perms) != 1 || perms["contents"] != "read" {
		t.Errorf("Build permissions = %v, want contents: read only", gate["permissions"])
	}
}

// The trigger model, cancellation and the workflow name (publish-site.yml
// listens for successful "CI" runs on main) are unchanged.
func TestCIContract_Parallel_TriggersAndCancellation(t *testing.T) {
	t.Parallel()
	wf := loadWorkflow(t, filepath.Join(workflowsDir, "ci.yml"))
	if wf["name"] != "CI" {
		t.Errorf("workflow name = %v, want CI", wf["name"])
	}
	on := getOnSection(t, wf)
	if len(on) != 2 || on["push"] == nil || on["pull_request"] == nil {
		t.Errorf("ci.yml must trigger on push and pull_request only, got %v", on)
	}
	conc := strMap(t, wf["concurrency"])
	if conc["cancel-in-progress"] != true ||
		conc["group"] != "ci-${{ github.event.pull_request.number || github.ref }}" {
		t.Errorf("concurrency changed: %v", conc)
	}
}

// ciRequiredOutcome runs scripts/ci-required.sh with the workflow's own
// REQUIRED_JOBS and SKIP_WHEN_NO_GO and the given needs context.
func ciRequiredOutcome(t *testing.T, env map[string]string, needs any) (int, string) {
	t.Helper()
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq not installed")
	}
	raw, ok := needs.(string)
	if !ok {
		b, err := json.Marshal(needs)
		if err != nil {
			t.Fatal(err)
		}
		raw = string(b)
	}
	cmd := exec.Command("bash", filepath.Join("..", "..", "scripts", "ci-required.sh"))
	cmd.Env = append(os.Environ(), "NEEDS_JSON="+raw, "GITHUB_STEP_SUMMARY=")
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, string(out)
	case errors.As(err, &exit):
		return exit.ExitCode(), string(out)
	}
	t.Fatalf("run ci-required.sh: %v", err)
	return -1, ""
}

type jobResult struct {
	Result  string            `json:"result"`
	Outputs map[string]string `json:"outputs"`
}

// allSuccess is the needs context of a green run with the given
// classification (has_go, docs_only as reported by the changes job).
func allSuccessClassified(hasGo, docsOnly string) map[string]jobResult {
	n := map[string]jobResult{}
	for _, j := range ciRequiredJobs {
		n[j] = jobResult{Result: "success", Outputs: map[string]string{}}
	}
	n["changes"] = jobResult{Result: "success", Outputs: map[string]string{"has_go": hasGo, "docs_only": docsOnly}}
	return n
}

// allSuccess is a green run whose change is not docs-only (the conservative
// default for the non-docs cases; docs-only sets it explicitly).
func allSuccess(hasGo string) map[string]jobResult {
	return allSuccessClassified(hasGo, "false")
}

func withResults(n map[string]jobResult, results map[string]string) map[string]jobResult {
	out := map[string]jobResult{}
	for k, v := range n {
		out[k] = v
	}
	for k, r := range results {
		v := out[k]
		v.Result = r
		out[k] = v
	}
	return out
}

func TestCIRequired_Decisions(t *testing.T) {
	t.Parallel()
	_, gate := buildGate(t, ciJobs(t))
	wfEnv, _ := gateStep(t, gate)["env"].(map[string]any)
	env := map[string]string{
		"REQUIRED_JOBS":       wfEnv["REQUIRED_JOBS"].(string),
		"SKIP_WHEN_NO_GO":     wfEnv["SKIP_WHEN_NO_GO"].(string),
		"SKIP_WHEN_DOCS_ONLY": wfEnv["SKIP_WHEN_DOCS_ONLY"].(string),
	}
	noGoSkip := withResults(allSuccess("false"), map[string]string{"test": "skipped", "security": "skipped"})
	// A determined docs-only change: test, security and e2e skipped.
	docsSkip := withResults(allSuccessClassified("false", "true"), map[string]string{"test": "skipped", "security": "skipped", "e2e": "skipped"})
	// A pre-#439 changes job: has_go only, no docs_only report.
	legacy := allSuccess("false")
	delete(legacy["changes"].Outputs, "docs_only")
	changesFailed := withResults(allSuccess(""), map[string]string{"changes": "failure", "test": "skipped", "lint": "skipped", "security": "skipped"})
	missingE2E := allSuccess("true")
	delete(missingE2E, "e2e")
	extra := allSuccess("true")
	extra["site-qa"] = jobResult{Result: "success"}

	cases := []struct {
		name  string
		needs any
		want  int
		say   string
	}{
		{"all succeeded, Go change", allSuccess("true"), 0, "all mandatory CI jobs passed"},
		{"all succeeded, no Go change", allSuccess("false"), 0, "all mandatory CI jobs passed"},
		{"valid skip: no Go change", noGoSkip, 0, "test: skipped (allowed: no Go changes)"},
		{"test failed", withResults(allSuccess("true"), map[string]string{"test": "failure"}), 1, "test: failure"},
		{"lint failed on a non-Go change", withResults(allSuccess("false"), map[string]string{"lint": "failure"}), 1, "lint: failure"},
		{"e2e cancelled", withResults(allSuccess("true"), map[string]string{"e2e": "cancelled"}), 1, "e2e: cancelled"},
		{"whole run cancelled", withResults(allSuccess("true"), map[string]string{"test": "cancelled", "security": "cancelled", "e2e": "cancelled", "cli": "cancelled", "lint": "cancelled"}), 1, "cli: cancelled"},
		{"test skipped although Go changed", withResults(allSuccess("true"), map[string]string{"test": "skipped"}), 1, "test: skipped (NOT allowed"},
		{"security skipped although Go changed", withResults(allSuccess("true"), map[string]string{"security": "skipped"}), 1, "security: skipped (NOT allowed"},
		{"skip with unknown has_go", withResults(allSuccess(""), map[string]string{"test": "skipped", "security": "skipped"}), 1, "has_go=unset"},
		{"skip with malformed has_go", withResults(allSuccess("False"), map[string]string{"test": "skipped"}), 1, "NOT allowed"},
		{"changes failed, dependents skipped", changesFailed, 1, "changes: failure"},
		{"changes cancelled, no-go skip", withResults(noGoSkip, map[string]string{"changes": "cancelled"}), 1, "NOT allowed: changes=cancelled"},
		{"e2e skipped on a non-Go change", withResults(noGoSkip, map[string]string{"e2e": "skipped"}), 1, "e2e: skipped (NOT allowed"},
		{"cli skipped on a non-Go change", withResults(noGoSkip, map[string]string{"cli": "skipped"}), 1, "cli: skipped (NOT allowed"},
		{"lint skipped on a non-Go change", withResults(noGoSkip, map[string]string{"lint": "skipped"}), 1, "lint: skipped (NOT allowed"},
		{"all succeeded, docs-only", allSuccessClassified("false", "true"), 0, "all mandatory CI jobs passed"},
		{"valid skip: docs-only change", docsSkip, 0, "e2e: skipped (allowed: docs-only change)"},
		{"e2e skipped although the change is not docs-only", withResults(allSuccess("false"), map[string]string{"e2e": "skipped"}), 1, "e2e: skipped (NOT allowed"},
		{"e2e skipped with docs_only but a Go change", withResults(allSuccessClassified("true", "true"), map[string]string{"e2e": "skipped"}), 1, "e2e: skipped (NOT allowed"},
		{"e2e skipped with no docs_only report", withResults(legacy, map[string]string{"e2e": "skipped"}), 1, "docs_only=unset"},
		{"unknown result", withResults(allSuccess("true"), map[string]string{"cli": "neutral"}), 1, "cli: neutral"},
		{"required job missing from needs", missingE2E, 1, "e2e: missing from needs"},
		{"unexpected job in needs", extra, 1, "site-qa: not a required job"},
		{"needs is not JSON", "not json", 2, "not a JSON object"},
		{"needs is an array", "[]", 2, "not a JSON object"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			code, out := ciRequiredOutcome(t, env, c.needs)
			if code != c.want {
				t.Errorf("exit %d, want %d\n%s", code, c.want, out)
			}
			if !strings.Contains(out, c.say) {
				t.Errorf("output lacks %q:\n%s", c.say, out)
			}
		})
	}
}

func TestCIRequired_RejectsBadConfiguration(t *testing.T) {
	t.Parallel()
	needs := allSuccess("true")
	for name, env := range map[string]map[string]string{
		"skippable job not required":      {"REQUIRED_JOBS": "changes test", "SKIP_WHEN_NO_GO": "e2e"},
		"skips without changes job":       {"REQUIRED_JOBS": "test e2e", "SKIP_WHEN_NO_GO": "test"},
		"docs-only job not required":      {"REQUIRED_JOBS": "changes test", "SKIP_WHEN_DOCS_ONLY": "e2e"},
		"docs-only skips without changes": {"REQUIRED_JOBS": "test e2e", "SKIP_WHEN_DOCS_ONLY": "e2e"},
		"no required jobs":                {"REQUIRED_JOBS": ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if code, out := ciRequiredOutcome(t, env, needs); code == 0 {
				t.Errorf("accepted a bad configuration:\n%s", out)
			}
		})
	}
}

func TestCIRequired_WritesJobSummary(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq not installed")
	}
	summary := filepath.Join(t.TempDir(), "summary.md")
	b, _ := json.Marshal(withResults(allSuccess("true"), map[string]string{"e2e": "failure"}))
	cmd := exec.Command("bash", filepath.Join("..", "..", "scripts", "ci-required.sh"))
	cmd.Env = append(os.Environ(), "NEEDS_JSON="+string(b), "REQUIRED_JOBS=changes test lint security cli e2e",
		"SKIP_WHEN_NO_GO=test security", "GITHUB_STEP_SUMMARY="+summary)
	if err := cmd.Run(); err == nil {
		t.Fatal("a failed e2e job passed Build")
	}
	got, err := os.ReadFile(summary)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "### Build (required check): FAIL") || !strings.Contains(string(got), "- e2e: failure") {
		t.Errorf("job summary:\n%s", got)
	}
}
