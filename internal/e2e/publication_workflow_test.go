package e2e

// Workflow contract tests for issue #248 / PUB-02: one canonical production
// publication workflow (publish-site.yml) reached by cron (Cloudflare
// dispatch), manual dispatch and successful CI on main; PRs cannot deploy;
// site.yml is fixture-only; the legacy refresh-news.yml shim is retired
// (issue #253 / PUB-07).

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var workflowsDir = filepath.Join("..", "..", ".github", "workflows")

func readWorkflowText(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(workflowsDir, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(b)
}

func jobSteps(t *testing.T, wf map[any]any, jobID string) []any {
	t.Helper()
	job, ok := strMap(t, wf["jobs"])[jobID].(map[string]any)
	if !ok {
		t.Fatalf("missing job %q", jobID)
	}
	steps, _ := job["steps"].([]any)
	return steps
}

// TestWorkflowContract_SinglePublicationPath: only publish-site.yml holds
// GitHub Pages deployment steps or permissions.
func TestWorkflowContract_SinglePublicationPath(t *testing.T) {
	t.Parallel()
	entries, err := os.ReadDir(workflowsDir)
	if err != nil {
		t.Fatalf("read workflows dir: %v", err)
	}
	var publishers []string
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".yml") && !strings.HasSuffix(name, ".yaml") {
			continue
		}
		c := readWorkflowText(t, name)
		for _, marker := range []string{"deploy-pages", "upload-pages-artifact", "configure-pages", "pages: write"} {
			if strings.Contains(c, marker) {
				publishers = append(publishers, name)
				break
			}
		}
	}
	if !slices.Equal(publishers, []string{"publish-site.yml"}) {
		t.Errorf("workflows with Pages deployment steps/permissions = %v, want only [publish-site.yml]", publishers)
	}
}

// TestWorkflowContract_PublishSite_Triggers: cron/manual dispatch and
// successful CI on main reach the workflow; no PR/push/schedule trigger; the
// resolve job accepts only trusted events and pins the main revision.
func TestWorkflowContract_PublishSite_Triggers(t *testing.T) {
	t.Parallel()
	wf := loadWorkflow(t, filepath.Join(workflowsDir, "publish-site.yml"))
	on := getOnSection(t, wf)

	for _, banned := range []string{"pull_request", "pull_request_target", "push", "schedule"} {
		if _, ok := on[banned]; ok {
			t.Errorf("publish-site.yml must not be triggered by %s", banned)
		}
	}
	if _, ok := on["workflow_dispatch"]; !ok {
		t.Error("publish-site.yml must keep workflow_dispatch (Cloudflare cron + manual)")
	}
	run, ok := on["workflow_run"].(map[string]any)
	if !ok {
		t.Fatal("publish-site.yml must be triggered by workflow_run (successful CI on main)")
	}
	if wfs, _ := run["workflows"].([]any); len(wfs) != 1 || wfs[0] != "CI" {
		t.Errorf("workflow_run.workflows = %v, want [CI]", run["workflows"])
	}
	if br, _ := run["branches"].([]any); len(br) != 1 || br[0] != "main" {
		t.Errorf("workflow_run.branches = %v, want [main]", run["branches"])
	}
	ci := readWorkflowText(t, "ci.yml")
	if !strings.Contains(ci, "\nname: CI\n") {
		t.Error("ci.yml must be named CI (publish-site.yml workflow_run depends on it)")
	}

	// Trusted-event guard on the first job; build/deploy depend on it.
	jobs := strMap(t, wf["jobs"])
	resolve, ok := jobs["resolve"].(map[string]any)
	if !ok {
		t.Fatal("publish-site.yml: missing resolve job")
	}
	guard, _ := resolve["if"].(string)
	for _, want := range []string{
		"github.ref == 'refs/heads/main'",
		"github.event.workflow_run.conclusion == 'success'",
		"github.event.workflow_run.event == 'push'",
		"github.event.workflow_run.head_branch == 'main'",
		"github.event.workflow_run.head_repository.full_name == github.repository",
	} {
		if !strings.Contains(guard, want) {
			t.Errorf("resolve job guard must contain %q", want)
		}
	}
	if strings.Contains(readWorkflowText(t, "publish-site.yml"), "secrets.") {
		// Secrets are fine in build/deploy; the resolve job must have none.
		for _, s := range jobSteps(t, wf, "resolve") {
			step, _ := s.(map[string]any)
			if env, ok := step["env"].(map[string]any); ok {
				for k, v := range env {
					if vs, _ := v.(string); strings.Contains(vs, "secrets.") {
						t.Errorf("resolve job must not use production secrets (env %s)", k)
					}
				}
			}
		}
	}
	// Issue #457 / SNAP-08: the supervisor (privileged ingestion), the
	// read-only consumer (publish) and the deploy job all pin the trusted
	// revision; full history is no longer needed because the durable binding
	// gate compares identities, not ancestry.
	for _, jobID := range []string{"supervisor", "publish", "deploy"} {
		job := strMap(t, jobs[jobID])
		needs := job["needs"]
		hasResolve := needs == "resolve"
		if list, ok := needs.([]any); ok {
			hasResolve = slices.Contains(list, any("resolve"))
		}
		if !hasResolve {
			t.Errorf("job %s must need resolve (trusted-event guard)", jobID)
		}
		co := findStepByNameIn(t, wf, jobID, "Checkout trusted main revision")
		if co == nil {
			t.Fatalf("job %s: missing 'Checkout trusted main revision'", jobID)
		}
		with := strMap(t, co["with"])
		if with["ref"] != "${{ needs.resolve.outputs.sha }}" {
			t.Errorf("job %s must check out the resolved main SHA, got %v", jobID, with["ref"])
		}
	}

	conc := strMap(t, wf["concurrency"])
	if conc["group"] != "huddlescope-pages-deploy" || conc["cancel-in-progress"] != false {
		t.Errorf("publish-site.yml concurrency = %v, want huddlescope-pages-deploy without cancel-in-progress", conc)
	}
}

// TestWorkflowContract_PublishSite_FreshnessBeforeDeploy (issue #457 /
// SNAP-08): the publish gate compares the candidate against the durable
// last-deployed binding and the deploy job re-reads that binding right before
// deploy-pages; the binding is recorded only after a successful deploy.
func TestWorkflowContract_PublishSite_FreshnessBeforeDeploy(t *testing.T) {
	t.Parallel()
	wf := loadWorkflow(t, filepath.Join(workflowsDir, "publish-site.yml"))

	gate := stepRunScript(findStepByID(t, wf, "publish", "gate"))
	if !strings.Contains(gate, "snapshot binding get") {
		t.Error("publish gate must re-read the durable binding (revision-aware)")
	}

	steps := jobSteps(t, wf, "deploy")
	fresh, deploy, stamp := stepIdx(steps, "recheck"), stepIdx(steps, "deploy"), stepIdx(steps, "put-binding")
	if fresh < 0 || deploy <= fresh || stamp <= deploy {
		t.Fatalf("deploy job order must be recheck < deploy < put-binding, got %d, %d, %d", fresh, deploy, stamp)
	}
	freshStep := findStepByID(t, wf, "deploy", "recheck")
	script := stepRunScript(freshStep)
	for _, want := range []string{"snapshot binding get", "fail closed"} {
		if !strings.Contains(script, want) {
			t.Errorf("binding re-check must mention %q", want)
		}
	}
	if _, coe := freshStep["continue-on-error"]; coe {
		t.Error("binding re-check must fail closed (no continue-on-error)")
	}
	if ifc, _ := findStepByID(t, wf, "deploy", "deploy")["if"].(string); !strings.Contains(ifc, "steps.recheck.outputs.deploy == 'true'") {
		t.Errorf("deploy-pages must be gated on the binding re-check, got %q", ifc)
	}
	if ifc, _ := findStepByID(t, wf, "deploy", "put-binding")["if"].(string); !strings.Contains(ifc, "steps.deploy.conclusion == 'success'") {
		t.Errorf("binding record must run only after a successful deploy, got %q", ifc)
	}
}

// TestWorkflowContract_Site_FixtureOnly: site.yml verifies fixtures and can
// never publish or reach production data.
func TestWorkflowContract_Site_FixtureOnly(t *testing.T) {
	t.Parallel()
	c := readWorkflowText(t, "site.yml")
	for _, banned := range []string{"secrets.", "TURSO", "pages:", "gh pr", "git push", "contents: write", "export run", "publish manifest"} {
		if strings.Contains(c, banned) {
			t.Errorf("site.yml must be fixture-only verification; found %q", banned)
		}
	}
	if !strings.Contains(c, "scripts/site-test.sh") {
		t.Error("site.yml must run the fixture verification (scripts/site-test.sh)")
	}
}

// TestWorkflowContract_NoLegacyPublicationPaths (issue #253 / PUB-07): the
// Cloudflare cutover is complete, so the legacy refresh-news.yml trigger shim
// is gone and no workflow keeps a data-PR credential, a generated-data commit,
// or an automated pull-request path. publish-site.yml stays the only workflow
// that can deploy Pages.
func TestWorkflowContract_NoLegacyPublicationPaths(t *testing.T) {
	t.Parallel()
	if _, err := os.Stat(filepath.Join(workflowsDir, "refresh-news.yml")); !os.IsNotExist(err) {
		t.Error("legacy refresh-news.yml must be deleted after the Worker cutover (issue #253)")
	}
	entries, err := os.ReadDir(workflowsDir)
	if err != nil {
		t.Fatalf("read workflows dir: %v", err)
	}
	banned := []string{
		"SITE_DATA_PAT", "refresh-news", "create-pull-request", "gh pr create",
		"git add web/data", "[skip ci]",
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		c := readWorkflowText(t, e.Name())
		for _, b := range banned {
			if strings.Contains(c, b) {
				t.Errorf("%s must not contain legacy publication logic %q (issue #253)", e.Name(), b)
			}
		}
		if e.Name() != "publish-site.yml" && strings.Contains(c, "deploy-pages") {
			t.Errorf("%s must not deploy Pages; publish-site.yml is the only production path", e.Name())
		}
	}
}
