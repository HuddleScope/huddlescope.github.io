// Package e2e: workflow contract tests (issue #163 / HS-PORT-07).
//
// These tests parse the GitHub Actions workflow YAML files and assert
// structural invariants (syntactic validity + branch-selection contract).
// They guard against accidental workflow regressions: missing decision
// steps, if: always() on commit/deploy steps, missing force_ingest input,
// missing push step, wrong permission scoping.
package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// loadWorkflow reads and parses a workflow YAML file. The top-level map uses
// map[any]any because YAML 1.1 parses the bare "on" key as boolean true.
// Nested maps are map[string]any (yaml.v3 uses map[string]interface{} for
// non-bool keys).
func loadWorkflow(t *testing.T, path string) map[any]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("failed to read workflow %s: %v", path, err)
	}
	var wf map[any]any
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatalf("failed to parse workflow YAML %s: %v", path, err)
	}
	return wf
}

// strMap converts a map[any]any to a map[string]any for nested lookups.
// yaml.v3 parses nested maps as map[string]interface{}, so this is a safe
// type assertion at the nesting level.
func strMap(t *testing.T, v any) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("expected map[string]any, got %T", v)
	}
	return m
}

// findStepByID searches a job's steps for a step with the given id.
func findStepByID(t *testing.T, wf map[any]any, jobID, stepID string) map[string]any {
	t.Helper()
	jobs := strMap(t, wf["jobs"])
	job, ok := jobs[jobID].(map[string]any)
	if !ok {
		t.Fatalf("workflow: missing job %q", jobID)
	}
	steps, ok := job["steps"].([]any)
	if !ok {
		t.Fatalf("workflow: job %q missing steps", jobID)
	}
	for _, s := range steps {
		step, ok := s.(map[string]any)
		if !ok {
			continue
		}
		if id, ok := step["id"].(string); ok && id == stepID {
			return step
		}
	}
	t.Fatalf("workflow: job %q missing step with id %q", jobID, stepID)
	return nil
}

// findStepByNameIn returns the step with the given name in the given job,
// or nil if not found (non-fatal; callers decide how to report).
func findStepByNameIn(t *testing.T, wf map[any]any, jobID, name string) map[string]any {
	t.Helper()
	jobs := strMap(t, wf["jobs"])
	job, ok := jobs[jobID].(map[string]any)
	if !ok {
		return nil
	}
	steps, ok := job["steps"].([]any)
	if !ok {
		return nil
	}
	for _, s := range steps {
		step, ok := s.(map[string]any)
		if !ok {
			continue
		}
		if n, ok := step["name"].(string); ok && n == name {
			return step
		}
	}
	return nil
}

// stepIdx returns the index of the step with the given id in the job's step
// list, or -1 if absent.
func stepIdx(steps []any, stepID string) int {
	for i, s := range steps {
		st, ok := s.(map[string]any)
		if ok {
			if id, ok := st["id"].(string); ok && id == stepID {
				return i
			}
		}
	}
	return -1
}

// hasAlwaysIf reports whether a step's if expression contains "always()".
func hasAlwaysIf(step map[string]any) bool {
	ifCond, ok := step["if"]
	if !ok {
		return false
	}
	s, ok := ifCond.(string)
	if !ok {
		return false
	}
	return strings.Contains(s, "always()")
}

// stepRunScript returns the run script of a step (empty if not a run step).
func stepRunScript(step map[string]any) string {
	run, ok := step["run"]
	if !ok {
		return ""
	}
	s, ok := run.(string)
	if !ok {
		return ""
	}
	return s
}

// getOnSection extracts the "on" section, handling both the string key "on"
// and the boolean key true (YAML 1.1 parses bare "on" as bool).
func getOnSection(t *testing.T, wf map[any]any) map[string]any {
	t.Helper()
	if v, ok := wf["on"]; ok {
		return strMap(t, v)
	}
	if v, ok := wf[true]; ok {
		return strMap(t, v)
	}
	t.Fatalf("workflow: missing or invalid 'on' section")
	return nil
}

// TestWorkflowContract_PublishSite_Structure validates the structural
// invariants of publish-site.yml (issue #457 / SNAP-08): the privileged
// supervisor job owns ingestion and snapshot publication, the read-only
// consumer job renders from the pinned digest with no Turso credentials, the
// deploy job re-checks the durable binding before deploying and records it
// afterwards, and no job mutates Git anywhere.
func TestWorkflowContract_PublishSite_Structure(t *testing.T) {
	t.Parallel()

	wfPath := filepath.Join("..", "..", ".github", "workflows", "publish-site.yml")
	wf := loadWorkflow(t, wfPath)
	jobs := wf["jobs"].(map[string]any)

	// --- Triggers: workflow_dispatch with force_ingest + snapshot_digest ---
	onSection := getOnSection(t, wf)
	dispatch, ok := onSection["workflow_dispatch"].(map[string]any)
	if !ok {
		t.Fatal("publish-site.yml: missing workflow_dispatch trigger")
	}
	inputs, ok := dispatch["inputs"].(map[string]any)
	if !ok {
		t.Fatal("publish-site.yml: workflow_dispatch missing inputs")
	}
	forceIngest, ok := inputs["force_ingest"].(map[string]any)
	if !ok {
		t.Fatal("publish-site.yml: missing force_ingest input")
	}
	if ft, _ := forceIngest["type"].(string); ft != "boolean" {
		t.Errorf("force_ingest input type = %v, want \"boolean\"", forceIngest["type"])
	}
	if fd, _ := forceIngest["default"].(string); fd != "false" {
		t.Errorf("force_ingest input default = %v, want \"false\"", forceIngest["default"])
	}
	digest, ok := inputs["snapshot_digest"].(map[string]any)
	if !ok {
		t.Fatal("publish-site.yml: missing snapshot_digest input (issue #457 manual recovery)")
	}
	if dt, _ := digest["type"].(string); dt != "string" {
		t.Errorf("snapshot_digest input type = %v, want \"string\"", digest["type"])
	}

	// --- Privilege scoping (issue #457 / SNAP-08): only the supervisor holds
	// Turso credentials and writes the package; the consumer reads it; only
	// the deploy job writes Pages. ---
	supJob := strMap(t, jobs["supervisor"])
	supPerms := strMap(t, supJob["permissions"])
	if supPerms["packages"] != "write" {
		t.Errorf("supervisor permissions = %v, want packages: write", supPerms)
	}
	supEnv := strMap(t, supJob["env"])
	if v, _ := supEnv["TURSO_DATABASE_URL"].(string); !strings.Contains(v, "secrets.TURSO_DATABASE_URL") {
		t.Error("supervisor job must hold the Turso credentials (issue #457)")
	}
	pubJob := strMap(t, jobs["publish"])
	pubPerms := strMap(t, pubJob["permissions"])
	if pubPerms["packages"] != "read" {
		t.Errorf("publish permissions = %v, want packages: read", pubPerms)
	}
	pubEnv := strMap(t, pubJob["env"])
	for _, banned := range []string{"TURSO_DATABASE_URL", "TURSO_AUTH_TOKEN"} {
		if _, has := pubEnv[banned]; has {
			t.Errorf("publish job must never hold %s (issue #457 read-only consumer)", banned)
		}
	}
	depJob := strMap(t, jobs["deploy"])
	depPerms := strMap(t, depJob["permissions"])
	if depPerms["pages"] != "write" || depPerms["id-token"] != "write" || depPerms["packages"] != "write" {
		t.Errorf("deploy permissions = %v, want pages/id-token/packages write", depPerms)
	}

	// --- Supervisor: decision step (AC-1, AC-2, AC-5) ---
	decisionStep := findStepByID(t, wf, "supervisor", "decision")
	decisionScript := stepRunScript(decisionStep)
	if !strings.Contains(decisionScript, "ingest should-run") {
		t.Error("decision step must invoke 'ingest should-run'")
	}
	if !strings.Contains(decisionScript, "--stale-after 75m") {
		t.Error("decision step must use --stale-after 75m")
	}
	if !strings.Contains(decisionScript, "--output json") {
		t.Error("decision step must use --output json")
	}
	if hasAlwaysIf(decisionStep) {
		t.Error("decision step must NOT use if: always()")
	}
	if _, hasCOE := decisionStep["continue-on-error"]; hasCOE {
		t.Error("decision step must NOT have continue-on-error (fail closed on DB error)")
	}

	// --- Supervisor: ingest step gated on decision or force_ingest (AC-1, AC-6) ---
	ingestStep := findStepByID(t, wf, "supervisor", "ingest")
	ingestIf, ok := ingestStep["if"].(string)
	if !ok {
		t.Fatal("ingest step must have an if condition")
	}
	if !strings.Contains(ingestIf, "steps.decision.outputs.should_run") {
		t.Error("ingest step if must reference steps.decision.outputs.should_run")
	}
	if !strings.Contains(ingestIf, "inputs.force_ingest") {
		t.Error("ingest step if must reference inputs.force_ingest")
	}
	ingestScript := stepRunScript(ingestStep)
	if !strings.Contains(ingestScript, "ingest run --mode backup") {
		t.Error("ingest step must invoke 'ingest run --mode backup'")
	}
	if !strings.Contains(ingestScript, "--stale-after 75m") {
		t.Error("ingest step must use --stale-after 75m")
	}

	// --- Supervisor: export writes the v1 JSON artifact in the commit pass ---
	exportStep := findStepByID(t, wf, "supervisor", "export")
	if hasAlwaysIf(exportStep) {
		t.Error("export step must NOT use if: always()")
	}
	if _, hasCOE := exportStep["continue-on-error"]; hasCOE {
		t.Error("export step must NOT have continue-on-error")
	}
	exportScript := stepRunScript(exportStep)
	if !strings.Contains(exportScript, "export run") {
		t.Error("export step must invoke 'export run'")
	}
	if !strings.Contains(exportScript, "--json-artifact dist/snapshot.tar.gz") {
		t.Error("export step must write the v1 JSON artifact (issue #457)")
	}

	// --- Supervisor: validate + publish gated on export success; the upload
	// names the artifact by run id with retention-days: 7 and
	// if-no-files-found: error (a missing package fails the job). ---
	validateStep := findStepByNameIn(t, wf, "supervisor", "Validate the JSON snapshot artifact")
	if validateStep == nil {
		t.Fatal("supervisor job must have a 'Validate the JSON snapshot artifact' step")
	}
	if vIf, _ := validateStep["if"].(string); !strings.Contains(vIf, "steps.export.conclusion == 'success'") {
		t.Error("validate step must gate on export success")
	}
	if !strings.Contains(stepRunScript(validateStep), "snapshot validate") {
		t.Error("validate step must invoke 'snapshot validate'")
	}
	publishStep := findStepByNameIn(t, wf, "supervisor", "Publish the JSON snapshot artifact")
	if publishStep == nil {
		t.Fatal("supervisor job must have a 'Publish the JSON snapshot artifact' step")
	}
	if pIf, _ := publishStep["if"].(string); !strings.Contains(pIf, "steps.export.conclusion == 'success'") {
		t.Error("publish step must gate on export success")
	}
	if !strings.Contains(stepRunScript(publishStep), "snapshot publish") {
		t.Error("publish step must invoke 'snapshot publish'")
	}
	uploadStep := findStepByNameIn(t, wf, "supervisor", "Upload snapshot artifact")
	if uploadStep == nil {
		t.Fatal("supervisor job must have an 'Upload snapshot artifact' step")
	}
	withBlock := strMap(t, uploadStep["with"])
	if name, _ := withBlock["name"].(string); !strings.Contains(name, "snapshot-${{ github.run_id }}") {
		t.Errorf("snapshot artifact must be named snapshot-<runId>, got %v", withBlock["name"])
	}
	switch rd := withBlock["retention-days"].(type) {
	case int:
		if rd != 7 {
			t.Error("snapshot artifact must retain for 7 days")
		}
	case float64:
		if rd != 7 {
			t.Error("snapshot artifact must retain for 7 days")
		}
	default:
		t.Error("snapshot upload must set retention-days: 7")
	}
	if withBlock["if-no-files-found"] != "error" {
		t.Error("snapshot upload must set if-no-files-found: error (fail closed)")
	}
	if hasAlwaysIf(uploadStep) {
		t.Error("upload step must NOT use if: always()")
	}
	if uIf, _ := uploadStep["if"].(string); !strings.Contains(uIf, "success") {
		t.Errorf("upload if = %q, must gate on success", uIf)
	}

	// --- Publish job: read-only consumer chain (issue #457 / SNAP-08) ---
	if !strings.Contains(stepRunScript(findStepByID(t, wf, "publish", "resolve-snapshot")), "snapshot resolve") {
		t.Error("publish job must resolve the committed generation")
	}
	if !strings.Contains(stepRunScript(findStepByID(t, wf, "publish", "fetch")), "snapshot fetch") {
		t.Error("publish job must fetch the pinned artifact")
	}
	if !strings.Contains(stepRunScript(findStepByID(t, wf, "publish", "inspect")), "snapshot inspect") {
		t.Error("publish job must inspect the pinned manifest")
	}
	gateStep := findStepByID(t, wf, "publish", "gate")
	gateScript := stepRunScript(gateStep)
	if !strings.Contains(gateScript, "snapshot binding get") {
		t.Error("publish gate must compare against the durable binding")
	}
	if hasAlwaysIf(gateStep) {
		t.Error("publish gate step must NOT use if: always()")
	}
	if _, hasCOE := gateStep["continue-on-error"]; hasCOE {
		t.Error("publish gate must fail closed (no continue-on-error)")
	}
	makeSiteStep := findStepByID(t, wf, "publish", "make-site")
	makeSiteScript := stepRunScript(makeSiteStep)
	if !strings.Contains(makeSiteScript, "make site-build SNAPSHOT=") {
		t.Error("production build must run 'make site-build SNAPSHOT=...'")
	}
	if _, soft := makeSiteStep["continue-on-error"]; soft {
		t.Error("the production build must fail closed (no continue-on-error)")
	}
	verifyStep := findStepByID(t, wf, "publish", "verify-html")
	if !strings.Contains(stepRunScript(verifyStep), "publish verify-html") {
		t.Error("publish job must verify the rendered HTML (issue #250)")
	}
	if _, soft := verifyStep["continue-on-error"]; soft {
		t.Error("verify-html must fail closed")
	}

	// --- Publish job: Pages steps gated on the gate verdict ---
	for _, s := range pubJob["steps"].([]any) {
		step, ok := s.(map[string]any)
		if !ok {
			continue
		}
		uses, _ := step["uses"].(string)
		if strings.Contains(uses, "configure-pages") || strings.Contains(uses, "upload-pages-artifact") {
			ifCond, ok := step["if"].(string)
			if !ok {
				t.Errorf("Pages step %q must have an if condition", uses)
			}
			if !strings.Contains(ifCond, "steps.gate.outputs.deploy") {
				t.Errorf("Pages step %q if must reference the gate verdict", uses)
			}
		}
	}

	// --- Concurrency: shared group + cancel-in-progress: false (AC-3) ---
	concurrency, ok := wf["concurrency"].(map[string]any)
	if !ok {
		t.Fatal("publish-site.yml: missing concurrency block")
	}
	if group, _ := concurrency["group"].(string); group != "huddlescope-pages-deploy" {
		t.Errorf("concurrency.group = %q, want huddlescope-pages-deploy", group)
	}
	if cancel, _ := concurrency["cancel-in-progress"].(bool); cancel != false {
		t.Error("concurrency.cancel-in-progress must be false (AC-3)")
	}

	// --- No job mutates Git (issue #252 / #457); no if: always() on any
	// deploy or upload step (AC-7). ---
	for _, jobID := range []string{"resolve", "supervisor", "publish", "deploy"} {
		job, ok := jobs[jobID].(map[string]any)
		if !ok {
			t.Fatalf("publish-site.yml: missing job %q", jobID)
		}
		for _, s := range job["steps"].([]any) {
			step, ok := s.(map[string]any)
			if !ok {
				continue
			}
			run := stepRunScript(step)
			if strings.Contains(run, "git push") || strings.Contains(run, "git commit") || strings.Contains(run, "gh pr") {
				id, _ := step["id"].(string)
				t.Errorf("job %s step %q must not mutate Git (issue #252, #457)", jobID, id)
			}
			uses, _ := step["uses"].(string)
			if (strings.Contains(uses, "deploy-pages") || strings.Contains(uses, "upload-pages-artifact") ||
				strings.Contains(uses, "upload-artifact")) && hasAlwaysIf(step) {
				id, _ := step["id"].(string)
				t.Errorf("job %s step %q deploys/uploads but uses if: always()", jobID, id)
			}
		}
	}

	// --- Deploy job: gated on publish intent + the consumer verdict, ordered
	// recheck < deploy < binding record. ---
	deployIf, ok := depJob["if"].(string)
	if !ok {
		t.Fatal("deploy job must have an if condition")
	}
	if !strings.Contains(deployIf, "needs.resolve.outputs.publish") || !strings.Contains(deployIf, "needs.publish.outputs.deploy") {
		t.Errorf("deploy job if = %q, must reference publish intent and the consumer verdict", deployIf)
	}
	depSteps := depJob["steps"].([]any)
	fresh, deploy, stamp := stepIdx(depSteps, "recheck"), stepIdx(depSteps, "deploy"), stepIdx(depSteps, "put-binding")
	if fresh < 0 || deploy <= fresh || stamp <= deploy {
		t.Fatalf("deploy job order must be recheck < deploy < put-binding, got %d, %d, %d", fresh, deploy, stamp)
	}
	if !strings.Contains(stepRunScript(depSteps[stamp].(map[string]any)), "snapshot binding put") {
		t.Error("deploy must record the durable binding (issue #457)")
	}
}

// TestWorkflowContract_PublishSite_RetentionAbsence (issue #252 / PUB-06
// AC-1): normal news publication performs NO retention work and holds no
// Git-mutation capability for it. The retention block of the old contract is
// repurposed into this absence assertion set.
func TestWorkflowContract_PublishSite_RetentionAbsence(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "publish-site.yml"))
	if err != nil {
		t.Fatalf("read publish-site.yml: %v", err)
	}
	content := string(raw)

	// No step id or name mentioning retention, no retention CLI invocations.
	for _, banned := range []string{
		"retention-export", "commit-and-push-retention", "cleanup-retention-pr", "retention-apply",
		"run-retention", "retention export", "retention apply", "retention run",
		"archive/retention", "SITE_DATA_PAT", "[skip ci]",
	} {
		if strings.Contains(content, banned) {
			t.Errorf("publish-site.yml must NOT contain %q (issue #252 / AC-1)", banned)
		}
	}

	// No job may request contents:write (the retention-only commit was the
	// sole consumer; the deploy job is pages:write + id-token:write only).
	if strings.Contains(content, "contents: write") {
		t.Error("publish-site.yml must NOT grant contents: write anywhere (issue #252 / AC-1)")
	}

	// Structural: no step with a retention-related id in any job.
	wf := loadWorkflow(t, filepath.Join("..", "..", ".github", "workflows", "publish-site.yml"))
	jobs := strMap(t, wf["jobs"])
	for jobID, jv := range jobs {
		job, ok := jv.(map[string]any)
		if !ok {
			continue
		}
		steps, ok := job["steps"].([]any)
		if !ok {
			continue
		}
		for _, s := range steps {
			step, ok := s.(map[string]any)
			if !ok {
				continue
			}
			id, _ := step["id"].(string)
			name, _ := step["name"].(string)
			if strings.Contains(strings.ToLower(id), "retention") || strings.Contains(strings.ToLower(name), "retention") {
				t.Errorf("job %q: step %q (%q) mentions retention (issue #252 / AC-1)", jobID, id, name)
			}
		}
	}
}

// TestWorkflowContract_Retention_Structure (issue #252 / PUB-06 AC-2, AC-3,
// AC-5): the dedicated retention.yml workflow must be fail-closed:
// dry-run by default, export -> verify -> persist -> apply ordering, apply
// gated on persist success, no permission escalation (contents: read only),
// no web/data writes, dedicated concurrency group.
func TestWorkflowContract_Retention_Structure(t *testing.T) {
	t.Parallel()

	wfPath := filepath.Join("..", "..", ".github", "workflows", "retention.yml")
	wf := loadWorkflow(t, wfPath)

	// --- Triggers: weekly schedule + workflow_dispatch with apply input
	// (default false = dry-run; AC-2, AC-5) ---
	onSection := getOnSection(t, wf)
	if _, hasSchedule := onSection["schedule"]; !hasSchedule {
		t.Error("retention.yml must have a schedule trigger (weekly maintenance)")
	}
	dispatch, ok := onSection["workflow_dispatch"].(map[string]any)
	if !ok {
		t.Fatal("retention.yml: missing workflow_dispatch trigger")
	}
	inputs, ok := dispatch["inputs"].(map[string]any)
	if !ok {
		t.Fatal("retention.yml: workflow_dispatch missing inputs")
	}
	applyIn, ok := inputs["apply"].(map[string]any)
	if !ok {
		t.Fatal("retention.yml: missing 'apply' dispatch input")
	}
	if ft, ok := applyIn["type"].(string); !ok || ft != "boolean" {
		t.Errorf("apply input type = %v, want \"boolean\"", applyIn["type"])
	}
	if fd, ok := applyIn["default"].(string); !ok || fd != "false" {
		t.Errorf("apply input default = %v, want \"false\" (dry-run by default)", applyIn["default"])
	}

	// --- Concurrency: dedicated group, no in-progress cancel (AC-3) ---
	concurrency, ok := wf["concurrency"].(map[string]any)
	if !ok {
		t.Fatal("retention.yml: missing concurrency block")
	}
	if group, _ := concurrency["group"].(string); group != "huddlescope-retention" {
		t.Errorf("concurrency.group = %q, want huddlescope-retention (dedicated)", group)
	}
	if cancel, _ := concurrency["cancel-in-progress"].(bool); cancel != false {
		t.Error("concurrency.cancel-in-progress must be false (never cut off a batch window)")
	}

	// --- Permissions: contents: read only (no escalation; AC-2) ---
	jobPerms, ok := wf["permissions"].(map[string]any)
	if !ok {
		t.Fatal("retention.yml: missing workflow-level permissions")
	}
	if contents, ok := jobPerms["contents"].(string); !ok || contents != "read" {
		t.Errorf("permissions.contents = %v, want \"read\" (no workflow permission escalation)", jobPerms["contents"])
	}

	// --- Job: maintenance job with the fixed step order ---
	jobs := strMap(t, wf["jobs"])
	job, ok := jobs["maintenance"].(map[string]any)
	if !ok {
		t.Fatal("retention.yml: missing 'maintenance' job")
	}
	// No job-level permissions block (workflow-level read only).
	if _, has := job["permissions"]; has {
		t.Error("maintenance job must NOT have job-level permissions (contents: read at workflow level only)")
	}
	steps, ok := job["steps"].([]any)
	if !ok {
		t.Fatal("retention.yml: maintenance job missing steps")
	}

	// Step order: export -> verify -> persist -> apply (AC-2).
	exportIdx := stepIdx(steps, "retention-export")
	verifyIdx := stepIdx(steps, "verify")
	persistIdx := stepIdx(steps, "persist")
	applyIdx := stepIdx(steps, "retention-apply")
	if exportIdx < 0 || verifyIdx < 0 || persistIdx < 0 || applyIdx < 0 {
		t.Fatalf("retention.yml: missing required steps (export=%d verify=%d persist=%d apply=%d)", exportIdx, verifyIdx, persistIdx, applyIdx)
	}
	if exportIdx >= verifyIdx || verifyIdx >= persistIdx || persistIdx >= applyIdx {
		t.Errorf("step order must be export -> verify -> persist -> apply (got export=%d verify=%d persist=%d apply=%d)",
			exportIdx, verifyIdx, persistIdx, applyIdx)
	}

	// Export: never deletes; no if: always(), no continue-on-error.
	exportStep := findStepByID(t, wf, "maintenance", "retention-export")
	exportScript := stepRunScript(exportStep)
	if !strings.Contains(exportScript, "retention export") {
		t.Error("export step must invoke 'retention export'")
	}
	if strings.Contains(exportScript, "retention apply") || strings.Contains(exportScript, "retention run") {
		t.Error("export step must NOT invoke retention apply/run (export never deletes)")
	}
	if hasAlwaysIf(exportStep) {
		t.Error("export step must NOT use if: always()")
	}
	if _, hasCOE := exportStep["continue-on-error"]; hasCOE {
		t.Error("export step must NOT have continue-on-error")
	}

	// Verify: scratch-DB import against a temp sqlite-file DB (never Turso).
	verifyStep := findStepByID(t, wf, "maintenance", "verify")
	verifyScript := stepRunScript(verifyStep)
	if !strings.Contains(verifyScript, "retention import --package") {
		t.Error("verify step must invoke 'retention import --package' against a scratch DB")
	}
	if !strings.Contains(verifyScript, "HSC_STORAGE_BACKEND=sqlite-file") {
		t.Error("verify step must run the import against a throwaway sqlite-file DB")
	}
	if !strings.Contains(verifyScript, "sha256") {
		t.Error("verify step must record the package sha256")
	}
	if hasAlwaysIf(verifyStep) {
		t.Error("verify step must NOT use if: always()")
	}
	if _, hasCOE := verifyStep["continue-on-error"]; hasCOE {
		t.Error("verify step must NOT have continue-on-error (fail closed)")
	}

	// Persist: gated on apply=true AND verify success; uses the scoped PAT.
	persistStep := findStepByID(t, wf, "maintenance", "persist")
	persistIf, ok := persistStep["if"].(string)
	if !ok {
		t.Fatal("persist step must have an if condition")
	}
	if !strings.Contains(persistIf, "inputs.apply == 'true'") || !strings.Contains(persistIf, "steps.verify.conclusion == 'success'") {
		t.Errorf("persist if = %q, must gate on apply=true AND verify success", persistIf)
	}
	persistEnv, ok := persistStep["env"].(map[string]any)
	if !ok || !strings.Contains(fmt.Sprint(persistEnv["GH_TOKEN"]), "RETENTION_ARCHIVE_PAT") {
		t.Error("persist step must set GH_TOKEN from secrets.RETENTION_ARCHIVE_PAT")
	}
	if hasAlwaysIf(persistStep) {
		t.Error("persist step must NOT use if: always()")
	}
	if _, hasCOE := persistStep["continue-on-error"]; hasCOE {
		t.Error("persist step must NOT have continue-on-error (a failed persist blocks apply)")
	}

	// Apply: the only delete path; gated on apply=true AND persist success.
	applyStep := findStepByID(t, wf, "maintenance", "retention-apply")
	applyIf, ok := applyStep["if"].(string)
	if !ok {
		t.Fatal("apply step must have an if condition")
	}
	if !strings.Contains(applyIf, "inputs.apply == 'true'") || !strings.Contains(applyIf, "steps.persist.conclusion == 'success'") {
		t.Errorf("apply if = %q, must gate on apply=true AND persist success (fail closed)", applyIf)
	}
	applyScript := stepRunScript(applyStep)
	if !strings.Contains(applyScript, "retention apply") {
		t.Error("apply step must invoke 'retention apply'")
	}
	if hasAlwaysIf(applyStep) {
		t.Error("apply step must NOT use if: always() (a failed persist must block the delete)")
	}
	if _, hasCOE := applyStep["continue-on-error"]; hasCOE {
		t.Error("apply step must NOT have continue-on-error")
	}

	// No step may write web/data (retention never touches the site data).
	for _, s := range steps {
		step, ok := s.(map[string]any)
		if !ok {
			continue
		}
		run := stepRunScript(step)
		if strings.Contains(run, "web/data") {
			id, _ := step["id"].(string)
			name, _ := step["name"].(string)
			t.Errorf("step %q (%q) must NOT write web/data (issue #252)", id, name)
		}
	}

	// No [skip ci] anywhere (no PRs are created by this workflow).
	for _, s := range steps {
		step, ok := s.(map[string]any)
		if !ok {
			continue
		}
		if strings.Contains(stepRunScript(step), "[skip ci]") {
			id, _ := step["id"].(string)
			name, _ := step["name"].(string)
			t.Errorf("step %q (%q) must NOT use [skip ci] (no PRs in retention.yml)", id, name)
		}
	}

	// The cleanup step (if: always()) is the ONLY always() step and is
	// log-only best-effort (it must not fail the run).
	for _, s := range steps {
		step, ok := s.(map[string]any)
		if !ok {
			continue
		}
		id, _ := step["id"].(string)
		if hasAlwaysIf(step) && id != "" && id != "cleanup" && !strings.Contains(id, "cleanup") {
			name, _ := step["name"].(string)
			t.Errorf("step %q (%q) uses if: always() but is not the best-effort cleanup step", id, name)
		}
	}
}

// TestWorkflowContract_HeartbeatCheck_Structure validates the structural
// invariants of heartbeat-check.yml (issue #163 / AC-9).
func TestWorkflowContract_HeartbeatCheck_Structure(t *testing.T) {
	t.Parallel()

	wfPath := filepath.Join("..", "..", ".github", "workflows", "heartbeat-check.yml")
	wf := loadWorkflow(t, wfPath)

	jobs := strMap(t, wf["jobs"])
	checkJob, ok := jobs["check"].(map[string]any)
	if !ok {
		t.Fatal("heartbeat-check.yml: missing check job")
	}
	steps := checkJob["steps"].([]any)

	var foundTursoCheck bool
	var foundHTTPCheck bool
	var foundCheckoutFileCheck bool
	var publicationScript string

	for _, s := range steps {
		step, ok := s.(map[string]any)
		if !ok {
			continue
		}
		run := stepRunScript(step)
		name, _ := step["name"].(string)

		// AC-9: Turso-backed should-run check
		if strings.Contains(run, "ingest should-run") && strings.Contains(run, "--stale-after 90m") {
			foundTursoCheck = true
			if !strings.Contains(run, "--output json") {
				t.Error("Turso check must use --output json")
			}
			// Issue #580: the verdict must also carry the committed anchor.
			if !strings.Contains(run, "committed_as_of") {
				t.Error("Turso check must read committed_as_of from the verdict (issue #580)")
			}
		}

		// AC-9: HTTP fetch of deployed site's data/heartbeat.json
		if strings.Contains(run, "curl") && strings.Contains(run, "huddlescope.github.io") {
			foundHTTPCheck = true
			publicationScript = run
			if strings.Contains(run, "web/data/heartbeat.json") {
				foundCheckoutFileCheck = true
			}
		}

		// AC-9: must NOT read checkout's web/data/heartbeat.json as a remote signal
		if strings.Contains(run, "heartbeat check --file web/data/heartbeat.json") {
			foundCheckoutFileCheck = true
			t.Errorf("step %q reads checkout web/data/heartbeat.json as a remote signal (AC-9 violation)", name)
		}
	}

	// Issue #580 / SNAP-11: publication quiesces by design, so publication
	// freshness is a LAG check (deployed anchor vs committed anchor), never a
	// wall-clock threshold on published_at.
	if publicationScript != "" {
		if !strings.Contains(publicationScript, "ingested_at") {
			t.Error("publication check must read the deployed data anchor (ingested_at, issue #580)")
		}
		if !strings.Contains(publicationScript, "committed_as_of") {
			t.Error("publication check must compare against the committed anchor (issue #580)")
		}
		if strings.Contains(publicationScript, "THRESHOLD_SECONDS=5400") {
			t.Error("publication check must not gate on a wall-clock published_at threshold (issue #580)")
		}
	}

	if !foundTursoCheck {
		t.Error("heartbeat-check.yml: missing Turso-backed ingest freshness check (should-run --stale-after 90m)")
	}
	if !foundHTTPCheck {
		t.Error("heartbeat-check.yml: missing HTTP publication freshness check (curl to deployed site)")
	}
	if foundCheckoutFileCheck {
		t.Error("heartbeat-check.yml: must NOT read checkout files as a remote signal (AC-9)")
	}

	// AC-9: workflow must have TURSO_* env vars for the Turso check
	env, ok := checkJob["env"].(map[string]any)
	if !ok {
		t.Fatal("heartbeat-check.yml: check job must have env block")
	}
	if _, ok := env["TURSO_DATABASE_URL"]; !ok {
		t.Error("heartbeat-check.yml: check job env must include TURSO_DATABASE_URL")
	}
	if _, ok := env["TURSO_AUTH_TOKEN"]; !ok {
		t.Error("heartbeat-check.yml: check job env must include TURSO_AUTH_TOKEN")
	}
}

// TestWorkflowContract_PublishSite_VerifyHTML (issue #250 / PUB-04 AC6, R7;
// the consumer job is `publish` since issue #457 / SNAP-08): publish-site.yml
// must have a verify-html step that fails closed, ordered after the build and
// before the Pages uploads; the durable binding record must carry the run
// identity; and the diagnostic artifact (the pages binding manifest) must be
// uploaded.
func TestWorkflowContract_PublishSite_VerifyHTML(t *testing.T) {
	t.Parallel()
	wf := loadWorkflow(t, filepath.Join("..", "..", ".github", "workflows", "publish-site.yml"))

	// Find the verify-html step in the consumer job.
	verifyStep := findStepByID(t, wf, "publish", "verify-html")
	if verifyStep == nil {
		t.Fatal("publish-site.yml: publish job must have a step with id 'verify-html' (issue #250)")
	}
	// verify-html must fail closed (no continue-on-error).
	if coe, ok := verifyStep["continue-on-error"].(bool); ok && coe {
		t.Error("verify-html step must NOT have continue-on-error: true (it must fail closed)")
	}

	// The durable binding record must carry the run identity.
	putStep := findStepByID(t, wf, "deploy", "put-binding")
	if putStep == nil {
		t.Fatal("publish-site.yml: deploy job must have a step with id 'put-binding'")
	}
	runBlock, _ := putStep["run"].(string)
	if !strings.Contains(runBlock, "--run-id") {
		t.Error("binding put must pass --run-id (issue #250)")
	}
	if !strings.Contains(runBlock, "--source-commit") {
		t.Error("binding put must pass --source-commit (issue #250)")
	}

	// The diagnostic artifact upload (pages binding manifest: digest,
	// generation, archive sha256, run identity) must be present in the
	// consumer job.
	jobs := strMap(t, wf["jobs"])
	publishJob, ok := jobs["publish"].(map[string]any)
	if !ok {
		t.Fatal("publish-site.yml: missing publish job")
	}
	steps, _ := publishJob["steps"].([]any)
	var reportUploadFound bool
	for _, s := range steps {
		step, ok := s.(map[string]any)
		if !ok {
			continue
		}
		name, _ := step["name"].(string)
		uses, _ := step["uses"].(string)
		if strings.Contains(uses, "upload-artifact") && strings.Contains(name, "Pages binding") {
			reportUploadFound = true
			break
		}
	}
	if !reportUploadFound {
		t.Error("publish-site.yml: publish job must upload the pages binding diagnostic artifact (issue #250)")
	}

	// Concurrency invariants retained.
	raw, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "publish-site.yml"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	if !strings.Contains(string(raw), "cancel-in-progress: false") {
		t.Error("publish-site.yml: concurrency group must retain cancel-in-progress: false")
	}
}
