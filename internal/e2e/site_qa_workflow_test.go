package e2e

// Workflow contract tests for issue #150 / BRAND-07: CI checks what the
// public site looks like (visual regression, accessibility, release
// integrity), not only that Hugo compiles, and a Pages deployment is only a
// successful release once the live site serves the deployed commit.

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestWorkflowContract_CI_SiteQA: ci.yml builds the visual fixture through
// the production path and runs the offline smoke tests and the Playwright
// suite, uploading screenshots/diffs with a short retention on failure.
func TestWorkflowContract_CI_SiteQA(t *testing.T) {
	t.Parallel()
	wf := loadWorkflow(t, filepath.Join(workflowsDir, "ci.yml"))

	var scripts []string
	var upload map[string]any
	for _, s := range jobSteps(t, wf, "site-qa") {
		step, _ := s.(map[string]any)
		scripts = append(scripts, stepRunScript(step))
		if uses, _ := step["uses"].(string); strings.HasPrefix(uses, "actions/upload-artifact@") {
			upload = step
		}
	}
	all := strings.Join(scripts, "\n")
	for _, want := range []string{
		"scripts/visual-build.sh",
		"scripts/live-smoke-test.sh",
		"scripts/visual-test.sh",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("ci.yml site-qa: no step runs %s", want)
		}
	}
	if upload == nil {
		t.Fatal("ci.yml site-qa: missing failure artifact upload")
	}
	if cond, _ := upload["if"].(string); cond != "failure()" {
		t.Errorf("ci.yml site-qa: artifact upload must run on failure(), got %q", cond)
	}
	with := strMap(t, upload["with"])
	if days, _ := with["retention-days"].(int); days < 1 || days > 14 {
		t.Errorf("ci.yml site-qa: artifact retention must be short (1-14 days), got %v", with["retention-days"])
	}
}

// TestWorkflowContract_PublishSite_LiveSmokeIsHard: the post-deploy smoke
// check verifies the deployed SHA with retries (scripts/live-smoke.sh), is
// not soft (no continue-on-error) and uses no fixed sleep of its own.
func TestWorkflowContract_PublishSite_LiveSmokeIsHard(t *testing.T) {
	t.Parallel()
	wf := loadWorkflow(t, filepath.Join(workflowsDir, "publish-site.yml"))

	step := findStepByNameIn(t, wf, "deploy", "Verify live site serves this release")
	if step == nil {
		t.Fatal("publish-site.yml deploy: missing 'Verify live site serves this release' step")
	}
	if v, ok := step["continue-on-error"]; ok && v != false {
		t.Errorf("publish-site.yml: the live smoke must fail the run, got continue-on-error: %v", v)
	}
	run := stepRunScript(step)
	if !strings.Contains(run, "scripts/live-smoke.sh") || !strings.Contains(run, `--build "$SOURCE_SHA"`) {
		t.Errorf("publish-site.yml: live smoke must run scripts/live-smoke.sh --build \"$SOURCE_SHA\":\n%s", run)
	}
	if strings.Contains(run, "sleep ") {
		t.Errorf("publish-site.yml: live smoke must back off in live-smoke.sh, not with a fixed sleep")
	}
	if cond, _ := step["if"].(string); !strings.Contains(cond, "steps.deploy.conclusion == 'success'") {
		t.Errorf("publish-site.yml: live smoke must run after a successful deploy, got if: %q", cond)
	}
	if strings.Contains(readWorkflowText(t, "publish-site.yml"), "Verify live site smoke (soft)") {
		t.Error("publish-site.yml: the soft live smoke step must be gone")
	}
}
