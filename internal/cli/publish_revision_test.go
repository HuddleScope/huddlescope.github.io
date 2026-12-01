package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/application"
)

// twoCommitRepo creates a git repo with main history old <- new.
func twoCommitRepo(t *testing.T) (dir, oldC, newC string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir = t.TempDir()
	run := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid",
			"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", "-b", "main")
	run("commit", "-q", "--allow-empty", "-m", "old")
	oldC = run("rev-parse", "HEAD")
	run("commit", "-q", "--allow-empty", "-m", "new")
	newC = run("rev-parse", "HEAD")
	return dir, oldC, newC
}

// writeV2Manifest stamps a v2 manifest for the candidate at the given commit.
func writeV2Manifest(t *testing.T, candPath, commit string) string {
	t.Helper()
	cand, err := application.LoadCandidateSnapshot(candPath)
	require.NoError(t, err)
	m := application.StampManifestV2(cand, commit, "", "", commit, "")
	b, err := json.Marshal(m)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "deployed.json")
	require.NoError(t, os.WriteFile(path, b, 0o644))
	return path
}

func runGate(t *testing.T, args ...string) (application.GateResult, error) {
	t.Helper()
	root := NewRootCommand()
	root.SilenceUsage = true
	root.SilenceErrors = true
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs(append([]string{"publish", "gate"}, args...))
	err := root.Execute()
	var res application.GateResult
	require.NoError(t, json.Unmarshal(out.Bytes(), &res), "gate output: %s", out.String())
	return res, err
}

// TestPublishGateCommand_Revision (issue #248 / PUB-02): the gate folds the
// frontend revision into the verdict.
func TestPublishGateCommand_Revision(t *testing.T) {
	repo, oldC, newC := twoCommitRepo(t)
	cand := writeCandidate(t, 3, "2026-12-01T10:00:00Z")

	t.Run("frontend-only change publishes", func(t *testing.T) {
		manifest := writeV2Manifest(t, cand, oldC)
		res, err := runGate(t, "--candidate", cand, "--manifest", manifest, "--require-manifest", "--source-commit", newC, "--repo", repo)
		require.NoError(t, err)
		assert.Equal(t, application.GateVerdictAllow, res.Verdict, res.Reason)
	})

	t.Run("same revision quiesces", func(t *testing.T) {
		manifest := writeV2Manifest(t, cand, newC)
		res, err := runGate(t, "--candidate", cand, "--manifest", manifest, "--source-commit", newC, "--repo", repo)
		require.NoError(t, err)
		assert.Equal(t, application.GateVerdictSkipIdentical, res.Verdict, res.Reason)
	})

	t.Run("superseded candidate is denied with exit 3", func(t *testing.T) {
		manifest := writeV2Manifest(t, cand, newC)
		newerData := writeCandidate(t, 4, "2026-12-01T11:00:00Z")
		res, err := runGate(t, "--candidate", newerData, "--manifest", manifest, "--source-commit", oldC, "--repo", repo)
		require.Error(t, err)
		var exitErr *ExitError
		require.ErrorAs(t, err, &exitErr)
		assert.Equal(t, 3, exitErr.ExitCode())
		assert.Equal(t, application.GateVerdictDeny, res.Verdict)
		assert.Contains(t, res.Reason, "superseded")
	})

	t.Run("without --source-commit the data-only verdict is unchanged", func(t *testing.T) {
		manifest := writeV2Manifest(t, cand, oldC)
		res, err := runGate(t, "--candidate", cand, "--manifest", manifest)
		require.NoError(t, err)
		assert.Equal(t, application.GateVerdictSkipIdentical, res.Verdict)
	})
}
