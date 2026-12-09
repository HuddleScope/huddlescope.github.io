package e2e

// Contract tests for issue #439 / CI-PERF-06: scripts/ci-changes.sh is the
// conservative change-impact matrix behind the CI skips. It classifies a git
// --name-status change set into go, site, scheduler and docs; anything it
// does not know, any rename side, and any diff it cannot determine with
// certainty (initial push, force push, missing revision) fails safe to
// "every check runs". The workflow wiring, the docs-only skip rule in
// scripts/ci-required.sh's inputs, and the deterministic frontend caches
// (scheduler npm ci, cached Playwright-suite npm downloads) are guarded here.

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// ciChanges runs scripts/ci-changes.sh with the given extra environment and
// stdin (git --name-status lines), returning the exit code and output.
func ciChanges(t *testing.T, env map[string]string, stdin string) (int, string) {
	t.Helper()
	cmd := exec.Command("bash", filepath.Join("..", "..", "scripts", "ci-changes.sh"))
	cmd.Env = append(os.Environ(), "GITHUB_OUTPUT=", "GITHUB_STEP_SUMMARY=")
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, string(out)
	case errors.As(err, &exit):
		return exit.ExitCode(), string(out)
	}
	t.Fatalf("run ci-changes.sh: %v", err)
	return -1, ""
}

// classifyFiles classifies git --name-status lines (one per entry) and
// returns the reported has_go and docs_only values.
func classifyFiles(t *testing.T, nameStatus ...string) (hasGo, docsOnly string) {
	t.Helper()
	code, out := ciChanges(t, map[string]string{"CI_CHANGES_MODE": "files"}, strings.Join(nameStatus, "\n")+"\n")
	if code != 0 {
		t.Fatalf("exit %d, want 0:\n%s", code, out)
	}
	return flagFromOutput(t, out, "has_go"), flagFromOutput(t, out, "docs_only")
}

func flagFromOutput(t *testing.T, out, key string) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(line, key+"="); ok {
			return v
		}
	}
	t.Fatalf("output has no %s= line:\n%s", key, out)
	return ""
}

// The matrix itself: one table, one changed file per row, the expected
// classification. Every category from the ticket is covered, plus the
// fail-safe catch-all for unknown paths.
func TestCIChanges_ClassificationMatrix(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name             string
		files            []string
		wantGo, wantDocs string
	}{
		// Go sources and modules.
		{"go source", []string{"M\tinternal/cli/root.go"}, "true", "false"},
		{"go test", []string{"M\tinternal/cli/root_test.go"}, "true", "false"},
		{"go.mod", []string{"M\tgo.mod"}, "true", "false"},
		{"go.sum (dependency bump)", []string{"M\tgo.sum"}, "true", "false"},
		{"Makefile", []string{"M\tMakefile"}, "true", "false"},
		{"linter config", []string{"M\t.golangci.yml"}, "true", "false"},
		{"Dockerfile", []string{"M\tDockerfile"}, "true", "false"},
		// SQL migrations: embedded into the binary, so Go behavior depends on them.
		{"sqlite migration", []string{"M\tinternal/adapters/storage/sqlite/migrations/024_x.sql"}, "true", "false"},
		{"new migration", []string{"A\tinternal/adapters/storage/sqlite/migrations/025_x.sql"}, "true", "false"},
		// Configs: Go config tests load the committed conf/ files.
		{"config yaml", []string{"M\tconf/clustering.yaml"}, "true", "false"},
		{"config source dir", []string{"M\tconf/sources/nfl.yaml"}, "true", "false"},
		// Fixtures Go tests read.
		{"go testdata", []string{"M\tinternal/rankeval/testdata/fixtures.yaml"}, "true", "false"},
		{"web fixture read by go tests", []string{"M\tweb/fixtures/homepage.json"}, "true", "false"},
		// Tool manifests and scripts.
		{"linter pin", []string{"M\ttools/ci-tools.txt"}, "true", "false"},
		{"ci tools script", []string{"M\tscripts/ci-tools.sh"}, "true", "false"},
		{"test script", []string{"M\tscripts/test-suite.sh"}, "true", "false"},
		// Workflows and actions always count as Go changes (they wire every job).
		{"workflow", []string{"M\t.github/workflows/ci.yml"}, "true", "false"},
		{"composite action", []string{"M\t.github/actions/setup-ci-tool/action.yml"}, "true", "false"},
		// Site inputs: covered by the always-on cli and site-qa checks.
		{"hugo layout", []string{"M\tweb/layouts/index.html"}, "false", "false"},
		{"css", []string{"M\tweb/assets/css/main.css"}, "false", "false"},
		{"site js", []string{"M\tweb/assets/js/team-directory.js"}, "false", "false"},
		{"playwright suite", []string{"M\ttests/visual/visual.spec.mjs"}, "false", "false"},
		{"pinned hugo build", []string{"M\ttools/hugo/go.mod"}, "false", "false"},
		// Scheduler code: the scheduler job runs on every run anyway.
		{"scheduler source", []string{"M\tscheduler/src/index.js"}, "false", "false"},
		{"scheduler lockfile", []string{"M\tscheduler/package-lock.json"}, "false", "false"},
		{"scheduler workflow", []string{"M\t.github/workflows/dependabot-automerge.yml"}, "true", "false"},
		// Docs. A change consisting only of these is docs-only.
		{"docs page", []string{"M\tdocs/ci-performance.md"}, "false", "true"},
		{"readme", []string{"M\tREADME.md"}, "false", "true"},
		{"license", []string{"M\tLICENSE"}, "false", "true"},
		// Fail-safe catch-alls.
		{"unknown path", []string{"M\treclassify-dry-run.json"}, "true", "false"},
		{"unknown file type", []string{"A\tcompose.yaml"}, "true", "false"},
		{"quoted path with a space", []string{"M\t\"web/layouts/my page.html\""}, "true", "false"},
		// Combinations.
		{"docs only", []string{"M\tdocs/a.md", "M\tREADME.md"}, "false", "true"},
		{"docs and site", []string{"M\tdocs/a.md", "M\tweb/layouts/index.html"}, "false", "false"},
		{"docs and scheduler", []string{"M\tdocs/a.md", "M\tscheduler/src/index.js"}, "false", "false"},
		{"docs and one go file", []string{"M\tdocs/a.md", "M\tinternal/cli/root.go"}, "true", "false"},
		{"empty change set", nil, "false", "false"},
		// Renames classify both sides; a deletion still counts.
		{"rename docs into conf", []string{"R100\tdocs/x.md\tconf/x.yaml"}, "true", "false"},
		{"rename go file away", []string{"R100\tinternal/a.go\tinternal/b.txt"}, "true", "false"},
		{"rename within docs", []string{"R100\tdocs/a.md\tdocs/b.md"}, "false", "true"},
		{"delete a go file", []string{"D\tinternal/cli/main.go"}, "true", "false"},
		{"delete a doc", []string{"D\tdocs/old.md"}, "false", "true"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			hasGo, docsOnly := classifyFiles(t, c.files...)
			if hasGo != c.wantGo || docsOnly != c.wantDocs {
				t.Errorf("has_go=%s docs_only=%s, want has_go=%s docs_only=%s", hasGo, docsOnly, c.wantGo, c.wantDocs)
			}
		})
	}
}

// Every diff the script cannot determine with certainty fails safe: every
// check runs. This is the "unknown/truncated/unavailable" acceptance rule.
func TestCIChanges_FailSafe(t *testing.T) {
	t.Parallel()
	head := func(t *testing.T) string {
		t.Helper()
		out, err := exec.Command("git", "-C", filepath.Join("..", ".."), "rev-parse", "HEAD").Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	const missing = "0123456789abcdef0123456789abcdef01234567"
	cases := []struct {
		name string
		env  map[string]string
	}{
		{"pr with a missing base", map[string]string{"CI_CHANGES_MODE": "pr", "CI_CHANGES_BASE": missing, "CI_CHANGES_HEAD": "x"}},
		{"pr with an empty base", map[string]string{"CI_CHANGES_MODE": "pr", "CI_CHANGES_BASE": "", "CI_CHANGES_HEAD": "x"}},
		{"pr with a missing head", map[string]string{"CI_CHANGES_MODE": "pr", "CI_CHANGES_BASE": missing, "CI_CHANGES_HEAD": ""}},
		{"initial push", map[string]string{"CI_CHANGES_MODE": "push", "CI_CHANGES_BEFORE": "0000000000000000000000000000000000000000", "CI_CHANGES_HEAD": head(t)}},
		{"force push (before gone)", map[string]string{"CI_CHANGES_MODE": "push", "CI_CHANGES_BEFORE": missing, "CI_CHANGES_HEAD": head(t)}},
		{"push with an empty before", map[string]string{"CI_CHANGES_MODE": "push", "CI_CHANGES_BEFORE": "", "CI_CHANGES_HEAD": head(t)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			code, out := ciChanges(t, c.env, "")
			if code != 0 {
				t.Fatalf("exit %d, want 0:\n%s", code, out)
			}
			if got := flagFromOutput(t, out, "has_go"); got != "true" {
				t.Errorf("has_go=%s, want true (fail safe):\n%s", got, out)
			}
			if got := flagFromOutput(t, out, "docs_only"); got != "false" {
				t.Errorf("docs_only=%s, want false:\n%s", got, out)
			}
			if !strings.Contains(out, "not certain") {
				t.Errorf("output must say the classification is uncertain:\n%s", out)
			}
		})
	}
	t.Run("bad mode", func(t *testing.T) {
		t.Parallel()
		if code, _ := ciChanges(t, map[string]string{"CI_CHANGES_MODE": "nope"}, ""); code != 2 {
			t.Errorf("exit %d, want 2 for an unknown mode", code)
		}
	})
}

// Real git revisions through the pr mode: HEAD against itself is an empty,
// fully determined change set, so nothing is skipped-by-uncertainty.
func TestCIChanges_LocalDiffModes(t *testing.T) {
	t.Parallel()
	h := func(t *testing.T) string {
		t.Helper()
		out, err := exec.Command("git", "-C", filepath.Join("..", ".."), "rev-parse", "HEAD").Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	t.Run("pr empty diff", func(t *testing.T) {
		code, out := ciChanges(t, map[string]string{"CI_CHANGES_MODE": "pr", "CI_CHANGES_BASE": h(t), "CI_CHANGES_HEAD": h(t)}, "")
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		if got := flagFromOutput(t, out, "has_go"); got != "false" {
			t.Errorf("has_go=%s on an empty determined diff, want false:\n%s", got, out)
		}
	})
	t.Run("push empty diff", func(t *testing.T) {
		code, out := ciChanges(t, map[string]string{"CI_CHANGES_MODE": "push", "CI_CHANGES_BEFORE": h(t), "CI_CHANGES_HEAD": h(t)}, "")
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		if got := flagFromOutput(t, out, "has_go"); got != "false" {
			t.Errorf("has_go=%s on an empty determined diff, want false:\n%s", got, out)
		}
	})
}

// The workflow wiring around the classifier: a full-history checkout feeds
// it local revisions, it exports both flags, no job needs the pull-requests
// API any more, e2e carries the docs-only skip, cross-build waits for the
// Go classification, and the deterministic frontend caches are in place.
func TestCIChanges_WorkflowWiring(t *testing.T) {
	t.Parallel()
	jobs := ciJobs(t)

	changes := jobs["changes"].(map[string]any)
	outputs, _ := changes["outputs"].(map[string]any)
	if outputs["has_go"] != "${{ steps.changes.outputs.has_go }}" || outputs["docs_only"] != "${{ steps.changes.outputs.docs_only }}" {
		t.Errorf("changes outputs = %v, want has_go and docs_only from steps.changes", outputs)
	}
	perms, _ := changes["permissions"].(map[string]any)
	if len(perms) != 1 || perms["contents"] != "read" {
		t.Errorf("changes permissions = %v, want contents: read only (the diff is local now)", perms)
	}
	var classify, checkout map[string]any
	steps, _ := changes["steps"].([]any)
	for _, s := range steps {
		st, _ := s.(map[string]any)
		if strings.Contains(stepRunScript(st), "scripts/ci-changes.sh") {
			classify = st
		}
		if uses, _ := st["uses"].(string); strings.HasPrefix(uses, "actions/checkout@") {
			checkout = st
		}
	}
	if classify == nil {
		t.Fatal("changes job must classify with scripts/ci-changes.sh")
	}
	if checkout == nil {
		t.Fatal("changes job must check out the repository (the diff is computed locally)")
	}
	with, _ := checkout["with"].(map[string]any)
	if with["fetch-depth"] != 0 && with["fetch-depth"] != "0" {
		t.Errorf("checkout fetch-depth = %v, want 0 (full history for the diff)", with["fetch-depth"])
	}
	env, _ := classify["env"].(map[string]any)
	for _, k := range []string{"CI_CHANGES_MODE", "CI_CHANGES_BASE", "CI_CHANGES_BEFORE", "CI_CHANGES_HEAD"} {
		if env[k] == nil || env[k] == "" {
			t.Errorf("classify step must set %s", k)
		}
	}

	// No job may hold pull-requests access any more: nothing reads the API.
	for id, j := range jobs {
		if perms, _ := j.(map[string]any)["permissions"].(map[string]any); perms != nil {
			if _, ok := perms["pull-requests"]; ok {
				t.Errorf("job %s: pull-requests access is no longer needed", id)
			}
		}
	}

	// e2e: skipped only for a determined docs-only change.
	e2e := jobs["e2e"].(map[string]any)
	if cond, _ := e2e["if"].(string); cond != docsOnlyCondition {
		t.Errorf("e2e if = %q, want %q", cond, docsOnlyCondition)
	}
	// cross-build: Go changes only (not required by the ruleset).
	cross := jobs["cross-build"].(map[string]any)
	if cond, _ := cross["if"].(string); cond != noGoCondition {
		t.Errorf("cross-build if = %q, want %q", cond, noGoCondition)
	}

	// The aggregate validates the docs-only skip against the classification.
	_, gate := buildGate(t, jobs)
	step := gateStep(t, gate)
	genv, _ := step["env"].(map[string]any)
	if words(genv["SKIP_WHEN_DOCS_ONLY"].(string))[0] != "e2e" || len(words(genv["SKIP_WHEN_DOCS_ONLY"].(string))) != 1 {
		t.Errorf("SKIP_WHEN_DOCS_ONLY = %v, want exactly e2e", genv["SKIP_WHEN_DOCS_ONLY"])
	}

	// Scheduler: reproducible install from the committed lockfile, cached.
	schedSteps, _ := jobs["scheduler"].(map[string]any)["steps"].([]any)
	var npmCI, nodeSetup bool
	for _, s := range schedSteps {
		st, _ := s.(map[string]any)
		run := strings.TrimSpace(stepRunScript(st))
		if run == "npm ci" {
			npmCI = true
		}
		if strings.Contains(run, "npm install") {
			t.Error("scheduler must install with npm ci, not npm install")
		}
		if uses, _ := st["uses"].(string); strings.HasPrefix(uses, "actions/setup-node@") {
			nodeSetup = true
			swith, _ := st["with"].(map[string]any)
			if swith["cache"] != "npm" || swith["cache-dependency-path"] != "scheduler/package-lock.json" {
				t.Errorf("scheduler setup-node cache = %v, want npm keyed by scheduler/package-lock.json", swith)
			}
		}
	}
	if !npmCI || !nodeSetup {
		t.Errorf("scheduler steps: npm ci = %v, setup-node = %v", npmCI, nodeSetup)
	}

	// Visual suite: the npm download cache is keyed by the suite lockfile and
	// scripts/visual-test.sh points npm at it inside the pinned container.
	siteQaSteps, _ := jobs["site-qa"].(map[string]any)["steps"].([]any)
	var npmCache bool
	for _, s := range siteQaSteps {
		st, _ := s.(map[string]any)
		if uses, _ := st["uses"].(string); strings.HasPrefix(uses, "actions/cache@") {
			cwith, _ := st["with"].(map[string]any)
			key, _ := cwith["key"].(string)
			path, _ := cwith["path"].(string)
			if !strings.Contains(key, "tests/visual/package-lock.json") || path != ".cache/visual-npm" {
				t.Errorf("site-qa npm cache = key %q path %q", key, path)
			}
			npmCache = true
		}
	}
	if !npmCache {
		t.Error("site-qa must cache the visual suite's npm downloads")
	}
	visual := readRepoFile(t, "scripts/visual-test.sh")
	if !strings.Contains(visual, "npm_config_cache=/work/.cache/visual-npm") || !strings.Contains(visual, "tmpfs /work/tests/visual/node_modules") {
		t.Error("visual-test.sh must cache npm downloads under .cache/visual-npm and keep node_modules on tmpfs")
	}
	if !strings.Contains(visual, "--prefer-offline") {
		t.Error("visual-test.sh should use --prefer-offline so the cached tarballs are used")
	}
}
