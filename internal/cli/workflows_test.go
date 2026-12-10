package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/snapshot"
)

// TestPublishSiteWorkflow_Issue247 (issue #247 / PUB-01, AC-3, AC-8; the
// manifest plumbing is replaced by the durable deploy-binding in issue #457 /
// SNAP-08) parses publish-site.yml and asserts the structural invariants that
// make news data repo-less: no news-data commit/PR step, an explicit binding
// read before the gate, the gate re-check immediately before the deploy, a
// binding put (no git, no re-export) after the deploy, and Turso credentials
// confined to the privileged supervisor job (the read-only consumer job never
// queries Turso). The text-parse gate stands in for an Actions run in CI.
//
// issue #252 / PUB-06 (AC-1) repurposes the retention assertions: the
// retention-only commit step is REMOVED. Retention/archival is isolated to
// the dedicated retention.yml workflow, so publish-site.yml must contain no
// retention step, no archive/retention staging, no contents:write, and no
// SITE_DATA_PAT.
func TestPublishSiteWorkflow_Issue247(t *testing.T) {
	root := repoRoot(t)
	data, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "publish-site.yml"))
	require.NoError(t, err, "publish-site.yml must exist")
	c := string(data)

	// AC-3: no news-data commit/PR step remains.
	assert.NotContains(t, c, "Commit and push site-data files", "old site-data commit step must be removed (AC-3)")
	assert.NotContains(t, c, "Clean up site-data PR", "old site-data PR cleanup step must be removed (AC-3)")

	// issue #252 / AC-1: retention is isolated to retention.yml. publish-site
	// must contain NO retention commit/apply step, no archive/retention
	// staging, no contents:write, and no retention PAT.
	assert.NotContains(t, c, "Commit and push retention package", "retention-only commit step must be removed (issue #252 / AC-1)")
	assert.NotContains(t, c, "git add archive/retention", "publish-site must not stage archive/retention (issue #252 / AC-1)")
	assert.NotContains(t, c, "Clean up retention PR", "retention PR cleanup step must be removed (issue #252 / AC-1)")
	assert.NotContains(t, c, "retention apply", "publish-site must not run retention apply (issue #252 / AC-1)")
	assert.NotContains(t, c, "retention export", "publish-site must not run retention export (issue #252 / AC-1)")
	assert.NotContains(t, c, "run-retention", "publish-site must not have a run-retention input (issue #252 / AC-1)")
	assert.NotContains(t, c, "SITE_DATA_PAT", "publish-site must not reference a retention PAT (issue #252 / AC-1)")
	assert.NotContains(t, c, "contents: write", "publish-site must not grant contents:write (issue #252 / AC-1)")

	// Issue #457 / SNAP-08: the durable last-deployed binding replaces the
	// Turso manifest: the gate reads it before deciding, the deploy re-checks
	// it immediately before deploying and records it afterwards (no git, no
	// re-export, no manifest store).
	assert.Contains(t, c, "snapshot binding get", "binding get step must be present (#457)")
	assert.Contains(t, c, "Publish gate against the durable binding", "publish gate step must be present (#457)")
	assert.Contains(t, c, "Re-check the binding immediately before deploy", "deploy must re-check the binding before deploying (#457)")
	assert.Contains(t, c, "snapshot binding put", "binding put step must be present after deploy (#457)")
	assert.NotContains(t, c, "publish manifest", "the legacy Turso manifest plumbing must be gone (#457)")

	// Issue #457 / SNAP-08: the supervisor is the ONLY job holding Turso
	// credentials; the read-only consumer (publish) job never queries Turso.
	assert.Equal(t, 1, strings.Count(c, "TURSO_DATABASE_URL:"), "only the supervisor job may hold Turso credentials (#457)")
	supervisorJob := c[strings.Index(c, "\n  supervisor:\n"):strings.Index(c, "\n  publish:\n")]
	assert.Contains(t, supervisorJob, "TURSO_DATABASE_URL:", "supervisor job must hold Turso credentials")
	assert.Contains(t, supervisorJob, "TURSO_AUTH_TOKEN:", "supervisor job must hold the Turso token")
	publishJob := c[strings.Index(c, "\n  publish:\n"):strings.Index(c, "\n  deploy:\n")]
	assert.NotContains(t, publishJob, "TURSO_DATABASE_URL", "publish job must never hold Turso credentials (#457)")
	assert.NotContains(t, publishJob, "TURSO_AUTH_TOKEN", "publish job must never hold the Turso token (#457)")

	// Issue #275 / PUB-08 + issue #457: the deploy job deploys the verified
	// artifact, records the binding and smoke-tests the live site; it never
	// re-exports from the DB.
	deployJob := c[strings.Index(c, "\n  deploy:\n"):]
	assert.NotContains(t, deployJob, "export run", "deploy job must not re-export from the DB (#275, #457)")
	assert.Contains(t, deployJob, "actions/deploy-pages@v5", "deploy job must deploy Pages")
	assert.Contains(t, deployJob, "Record the last-deployed binding", "deploy must record the durable binding (#457)")
	assert.Contains(t, deployJob, "scripts/live-smoke.sh", "deploy must verify the live site serves this release")
}

// TestRetentionWorkflow_Issue252 (issue #252 / PUB-06, AC-1, AC-2) asserts the
// dedicated retention.yml workflow exists and is fail-closed: dry-run by
// default (apply input default false), export -> verify -> persist -> apply
// ordering, apply gated on persist success, contents:read only, and the
// scoped archive-repo PAT used only as the persist step's GH_TOKEN.
func TestRetentionWorkflow_Issue252(t *testing.T) {
	root := repoRoot(t)
	data, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "retention.yml"))
	require.NoError(t, err, "retention.yml must exist (issue #252 / AC-1)")
	c := string(data)

	// AC-2: dry-run by default — the apply dispatch input defaults to false.
	assert.Contains(t, c, "apply:", "retention.yml must have an 'apply' dispatch input (issue #252 / AC-2)")
	assert.Contains(t, c, "default: 'false'", "apply input must default to false = dry-run (issue #252 / AC-2)")
	assert.Contains(t, c, "schedule:", "retention.yml must have a schedule trigger (issue #252 / AC-5)")

	// AC-3: dedicated concurrency group, no in-progress cancel.
	assert.Contains(t, c, "group: huddlescope-retention", "dedicated concurrency group (issue #252 / AC-3)")
	assert.Contains(t, c, "cancel-in-progress: false", "never cancel an in-flight retention run (issue #252 / AC-3)")

	// AC-2: no permission escalation — contents: read only.
	assert.Contains(t, c, "contents: read", "retention.yml must use contents: read (no escalation)")
	assert.NotContains(t, c, "contents: write", "retention.yml must not grant contents: write (issue #252 / AC-2)")

	// AC-2: the export step never deletes; verify uses a scratch DB.
	assert.Contains(t, c, "retention export", "export step must be present")
	assert.Contains(t, c, "retention import --package", "verify step must import the package into a scratch DB")
	assert.Contains(t, c, "HSC_STORAGE_BACKEND=sqlite-file", "verify must run against a throwaway sqlite-file DB")

	// AC-2: the scoped archive-repo PAT is used only as the persist step's
	// GH_TOKEN; apply is gated on persist success.
	assert.Contains(t, c, "RETENTION_ARCHIVE_PAT", "persist step must use the scoped archive-repo PAT")
	assert.Contains(t, c, "inputs.apply == 'true'", "apply must be gated on the explicit apply input")
	assert.Contains(t, c, "steps.persist.conclusion == 'success'", "apply must be gated on persist success (fail closed)")
}

// TestSiteWorkflow_Issue248 (issue #248 / PUB-02): site.yml no longer
// deploys or merges a feature branch; it is fixture-only verification with no
// production secrets, so publish-site.yml is the only production path.
func TestSiteWorkflow_Issue248(t *testing.T) {
	root := repoRoot(t)
	data, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "site.yml"))
	require.NoError(t, err, "site.yml must exist")
	c := string(data)

	assert.Contains(t, c, "scripts/site-test.sh", "site.yml must run the fixture verification")
	assert.NotContains(t, c, "SITE_DATA_PAT", "site.yml must not use the data PAT")
	assert.NotContains(t, c, "TURSO_DATABASE_URL", "site.yml must not reach production data")
	assert.NotContains(t, c, "deploy-pages", "site.yml must not deploy Pages")
	assert.NotContains(t, c, "gh pr merge", "site.yml must not merge PRs")
}

// TestWorkflows_NoNewsDataCommit asserts no publication-related workflow
// commits web/data (none of them performs any Git mutation since #248).
func TestWorkflows_NoNewsDataCommit(t *testing.T) {
	root := repoRoot(t)
	for _, wf := range []string{"publish-site.yml", "site.yml"} {
		data, err := os.ReadFile(filepath.Join(root, ".github", "workflows", wf))
		require.NoError(t, err, "%s must exist", wf)
		c := string(data)
		// Neither workflow may `git add` a web/data path.
		assert.NotContains(t, c, "git add web/data", wf+" must not commit web/data (AC-3)")
	}
}

// TestPublishSiteWorkflow_Issue249 (issue #249 / PUB-03, AC-3, AC-4; the
// artifact chain is the v1 JSON snapshot in issue #457 / SNAP-08) parses
// publish-site.yml and asserts the snapshot-artifact invariants: an
// export/validate/publish/upload step chain with the run-derived artifact
// name, 7-day retention and if-no-files-found: error, the pages-binding
// manifest/run-identity artifact, the digest-pinned manual-recovery dispatch
// path, and the demo-marker list pinned to snapshot.DemoMarkers.
func TestPublishSiteWorkflow_Issue249(t *testing.T) {
	root := repoRoot(t)
	data, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "publish-site.yml"))
	require.NoError(t, err, "publish-site.yml must exist")
	c := string(data)

	// AC-1/AC-2 (#457): the export commits the generation and writes the v1
	// JSON artifact in the same pass; an independent validate runs before the
	// publish, so an invalid artifact never reaches the package.
	assert.Contains(t, c, "Export and build the v1 JSON snapshot artifact", "export step must be present")
	assert.Contains(t, c, "--json-artifact dist/snapshot.tar.gz", "export must write the v1 JSON artifact")
	assert.Contains(t, c, "Validate the JSON snapshot artifact", "validate step must be present")
	assert.Contains(t, c, "snapshot validate dist/snapshot.tar.gz", "validate step must call snapshot validate")
	assert.Contains(t, c, "Publish the JSON snapshot artifact", "publish step must be present")
	assert.Contains(t, c, "snapshot publish dist/snapshot.tar.gz", "publish step must call snapshot publish")

	// AC-3: the snapshot artifact is uploaded with the run-derived name,
	// 7-day retention, and if-no-files-found: error (a missing package fails
	// the job so the last-good Pages content is preserved).
	assert.Contains(t, c, "Upload snapshot artifact", "snapshot upload step must be present")
	assert.Contains(t, c, "name: snapshot-${{ github.run_id }}", "artifact must be named by run id")
	assert.Contains(t, c, "retention-days: 7", "snapshot artifact must retain for 7 days")
	assert.Contains(t, c, "if-no-files-found: error", "a missing snapshot package must fail the job")

	// AC-3: the Pages binding artifact links the rendered output to the
	// snapshot and the run identity.
	assert.Contains(t, c, "Write Pages binding manifest", "pages-binding step must be present")
	assert.Contains(t, c, "pages-${{ github.run_id }}", "binding artifact must be named by run id")
	assert.Contains(t, c, "githubRunId", "binding must carry the run id")
	assert.Contains(t, c, "githubSha", "binding must carry the commit sha")
	assert.Contains(t, c, "indexHtmlSha256", "binding must carry the rendered index hash")

	// AC-4 (#457): manual recovery path: a digest-pinned dispatch input
	// replaces the legacy restore_artifact path; the publish gate and the
	// deploy re-check are waived only on that explicit path, and the binding
	// put forces the monotonic record.
	assert.Contains(t, c, "snapshot_digest:", "snapshot_digest dispatch input must be present")
	assert.NotContains(t, c, "restore_artifact", "the legacy restore_artifact path must be gone (#457)")
	assert.Contains(t, c, "Manual recovery: the operator pinned this digest; the gate is waived",
		"the publish gate must be waived only for an explicit pinned digest")
	assert.Contains(t, c, `MANUAL_RECOVERY: ${{ inputs.snapshot_digest != '' }}`,
		"the deploy job must know the manual-recovery path")
	assert.Contains(t, c, "Manual recovery: deploying the operator-pinned artifact",
		"the deploy re-check must be waived only for an explicit pinned digest")
	assert.Contains(t, c, `FORCE="--force"`, "manual recovery must force the monotonic binding record")

	// The demo-marker grep in the workflow must stay in sync with the Go
	// constant used by the snapshot validator (no drift between the two).
	markerList := workflowDemoMarkers(t, c)
	assert.ElementsMatch(t, snapshot.DemoMarkers, markerList, "workflow demo markers must match snapshot.DemoMarkers")
}

// workflowDemoMarkers extracts the MARKERS='a|b|c' list from the
// "Verify no demo markers" step of publish-site.yml (unescaping the regexp
// dot escapes) so the guard test can pin it against snapshot.DemoMarkers.
func workflowDemoMarkers(t *testing.T, yml string) []string {
	t.Helper()
	re := regexp.MustCompile(`MARKERS='([^']+)'`)
	m := re.FindStringSubmatch(yml)
	require.NotNil(t, m, "MARKERS grep list must exist in publish-site.yml")
	parts := strings.Split(m[1], "|")
	for i := range parts {
		parts[i] = strings.ReplaceAll(parts[i], `\.`, ".")
	}
	return parts
}
