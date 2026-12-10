package e2e

// Contract tests for issue #251 / PUB-05: fixture verification is isolated
// from production builds, and the production build renders only a validated
// site snapshot through scripts/site-build.sh. The scripts themselves are
// exercised end to end by scripts/site-test.sh and scripts/site-build-test.sh
// in CI; these tests pin how the workflows and scripts are wired.

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var scriptsDir = filepath.Join("..", "..", "scripts")

func readScript(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(scriptsDir, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(b)
}

// shellCode drops comment lines so contract checks only see commands.
func shellCode(script string) string {
	var b strings.Builder
	for line := range strings.SplitSeq(script, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

func stepRuns(t *testing.T, wf map[any]any, jobID string) []string {
	t.Helper()
	var runs []string
	for _, s := range jobSteps(t, wf, jobID) {
		step, ok := s.(map[string]any)
		if !ok {
			continue
		}
		if run, ok := step["run"].(string); ok {
			runs = append(runs, run)
		}
	}
	return runs
}

// TestSiteBuildContract_PublishUsesValidatedSnapshot (issue #457 /
// SNAP-08): the read-only consumer job renders through `make site-build`
// from the pinned, validated v1 snapshot archive, stamps the deployed SHA,
// never runs the fixture test, and never builds web/ in place with `make site`.
func TestSiteBuildContract_PublishUsesValidatedSnapshot(t *testing.T) {
	t.Parallel()
	wf := loadWorkflow(t, filepath.Join(workflowsDir, "publish-site.yml"))

	step := findStepByID(t, wf, "publish", "make-site")
	run, _ := step["run"].(string)
	if !strings.Contains(run, "make site-build SNAPSHOT=") {
		t.Errorf("production build must run `make site-build SNAPSHOT=...`, got:\n%s", run)
	}
	if !strings.Contains(run, "dist/snapshot.tar.gz") {
		t.Error("production build must use the pinned and validated dist/snapshot.tar.gz")
	}
	if !strings.Contains(run, "snapshot validate") {
		t.Error("production build must re-validate the pinned artifact before rendering")
	}
	env, _ := step["env"].(map[string]any)
	if v, _ := env["HUGO_PARAMS_BUILD"].(string); !strings.Contains(v, "needs.resolve.outputs.sha") {
		t.Error("the build must stamp the trusted revision (HUGO_PARAMS_BUILD)")
	}
	if _, soft := step["continue-on-error"]; soft {
		t.Error("the production build must fail closed (no continue-on-error)")
	}

	inPlace := regexp.MustCompile(`make site(\s|$)`)
	for _, r := range stepRuns(t, wf, "publish") {
		if strings.Contains(r, "site-test.sh") {
			t.Error("publish-site.yml must not run the fixture test in the production workspace")
		}
		if inPlace.MatchString(r) {
			t.Errorf("publish-site.yml must not build web/ in place with `make site`:\n%s", r)
		}
	}
}

// TestSiteBuildContract_CIRunsBothBuilds: CI runs the fixture verification and
// the production build tests on every PR, without production secrets.
func TestSiteBuildContract_CIRunsBothBuilds(t *testing.T) {
	t.Parallel()
	wf := loadWorkflow(t, filepath.Join(workflowsDir, "ci.yml"))
	for _, script := range []string{"scripts/site-test.sh", "scripts/site-build-test.sh"} {
		found := false
		for _, s := range jobSteps(t, wf, "cli") {
			step, _ := s.(map[string]any)
			run, _ := step["run"].(string)
			if !strings.Contains(run, script) {
				continue
			}
			found = true
			if env, ok := step["env"].(map[string]any); ok {
				for k, v := range env {
					if strings.Contains(k, "TURSO") || strings.Contains(v.(string), "secrets.") {
						t.Errorf("%s step must not receive production secrets (%s)", script, k)
					}
				}
			}
		}
		if !found {
			t.Errorf("ci.yml cli job must run %s", script)
		}
	}
}

// TestSiteBuildContract_FixtureTestIsIsolated: site-test.sh works in a
// temporary copy and never writes the repository's Hugo data, content or
// output; it checks web/ is unchanged.
func TestSiteBuildContract_FixtureTestIsIsolated(t *testing.T) {
	t.Parallel()
	script := readScript(t, "site-test.sh")
	code := shellCode(script)
	for _, want := range []string{"mktemp -d", "site_workspace_prepare", "site_tree_digest"} {
		if !strings.Contains(code, want) {
			t.Errorf("site-test.sh must use %q", want)
		}
	}
	for _, banned := range []string{`"web/data`, `"web/public`, `"web/content`, "web/.site-test-tmp", "TURSO_DATABASE_URL", "export run"} {
		if strings.Contains(code, banned) {
			t.Errorf("site-test.sh must not reference %q (fixture tests are isolated from production paths)", banned)
		}
	}
}

// TestSiteBuildContract_ProductionScriptHasNoFallback: site-build.sh requires
// a snapshot, validates it, and never reads the fixtures.
func TestSiteBuildContract_ProductionScriptHasNoFallback(t *testing.T) {
	t.Parallel()
	code := shellCode(readScript(t, "site-build.sh"))
	for _, want := range []string{"--snapshot is required", "snapshot validate", "snapshot project", "site_workspace_prepare", "publish verify-html", "--cleanDestinationDir"} {
		if !strings.Contains(code, want) {
			t.Errorf("site-build.sh must contain %q", want)
		}
	}
	if strings.Contains(code, "fixtures") {
		t.Error("site-build.sh must never read web/fixtures")
	}
	lib := shellCode(readScript(t, filepath.Join("lib", "site-workspace.sh")))
	if !strings.Contains(lib, "--exclude=./fixtures") || !strings.Contains(lib, "--exclude=./data") || !strings.Contains(lib, "--exclude=./public") {
		t.Error("the workspace copy must leave out fixtures, data and build output")
	}
}
