package application

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// gitRepo creates a throwaway repository with a linear main history
// c1 <- c2 <- c3 and a side commit branching from c1. It returns the repo dir
// and the commit IDs.
func gitRepo(t *testing.T) (dir string, c1, c2, c3, side string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir = t.TempDir()
	run := func(args ...string) string {
		t.Helper()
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
	commit := func(msg string) string {
		run("commit", "-q", "--allow-empty", "-m", msg)
		return run("rev-parse", "HEAD")
	}
	c1 = commit("c1")
	c2 = commit("c2")
	c3 = commit("c3")
	run("checkout", "-q", "-b", "side", c1)
	side = commit("side")
	run("checkout", "-q", "main")
	return dir, c1, c2, c3, side
}

func TestGitAncestor(t *testing.T) {
	dir, c1, _, c3, side := gitRepo(t)
	anc := GitAncestor(dir)

	is, known, err := anc(c1, c3)
	require.NoError(t, err)
	assert.True(t, known)
	assert.True(t, is, "c1 is an ancestor of c3")

	is, known, err = anc(c3, c1)
	require.NoError(t, err)
	assert.True(t, known)
	assert.False(t, is, "c3 is not an ancestor of c1")

	is, known, err = anc(side, c3)
	require.NoError(t, err)
	assert.True(t, known)
	assert.False(t, is, "side branch is not an ancestor of main")

	_, known, err = anc(strings.Repeat("a", 40), c3)
	require.NoError(t, err)
	assert.False(t, known, "a commit missing from history is unknown, not an error")

	_, known, err = anc("--upload-pack=evil", c3)
	require.NoError(t, err)
	assert.False(t, known, "non-hex input is never passed to git")
}

func TestRelateRevisions(t *testing.T) {
	dir, c1, c2, c3, side := gitRepo(t)
	anc := GitAncestor(dir)
	cases := []struct {
		name, cand, dep string
		want            RevisionRelation
	}{
		{"same commit", c2, c2, RevisionSame},
		{"candidate newer", c3, c1, RevisionNewer},
		{"candidate superseded", c1, c3, RevisionSuperseded},
		{"diverged", side, c3, RevisionUnknown},
		{"legacy manifest without commit", c3, "", RevisionUnknown},
		{"unknown marker", c3, "unknown", RevisionUnknown},
		{"deployed commit missing from history", c3, strings.Repeat("b", 40), RevisionUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := RelateRevisions(tc.cand, tc.dep, anc)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	_, err := RelateRevisions("", c1, anc)
	assert.Error(t, err, "an empty candidate commit fails closed")
}

func TestRelateRevisions_AncestorErrorFailsClosed(t *testing.T) {
	boom := func(_, _ string) (bool, bool, error) { return false, false, assert.AnError }
	_, err := RelateRevisions("aaaaaaa", "bbbbbbb", boom)
	assert.ErrorIs(t, err, assert.AnError)
}

func TestApplyRevision(t *testing.T) {
	allow := GateResult{Verdict: GateVerdictAllow, Reason: "data newer"}
	skip := GateResult{Verdict: GateVerdictSkipIdentical, Reason: "identical"}
	deny := GateResult{Verdict: GateVerdictDeny, Reason: "stale data"}

	cases := []struct {
		name string
		in   GateResult
		rel  RevisionRelation
		want GateVerdict
	}{
		{"data deny always stands", deny, RevisionNewer, GateVerdictDeny},
		{"superseded denies newer data", allow, RevisionSuperseded, GateVerdictDeny},
		{"superseded denies identical data", skip, RevisionSuperseded, GateVerdictDeny},
		{"frontend-only change publishes", skip, RevisionNewer, GateVerdictAllow},
		{"legacy manifest publishes once", skip, RevisionUnknown, GateVerdictAllow},
		{"same revision identical data quiesces", skip, RevisionSame, GateVerdictSkipIdentical},
		{"same revision newer data allows", allow, RevisionSame, GateVerdictAllow},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ApplyRevision(tc.in, tc.rel, "c-new", "c-old")
			assert.Equal(t, tc.want, got.Verdict, got.Reason)
		})
	}
}

// publishRun models one run of the canonical publication workflow: it is
// built from a main commit and exports a data snapshot, then gates against the
// stored manifest (data + revision) and, when allowed, deploys and stamps the
// manifest monotonically.
type publishRun struct {
	commit string
	snap   *domain.Snapshot
}

func snapAt(generatedAt string, stories int) *domain.Snapshot {
	s := &domain.Snapshot{
		Version:     domain.SnapshotVersion,
		GeneratedAt: generatedAt,
		Stories:     []domain.SnapshotStory{},
		Latest:      []domain.SnapshotArticle{},
		Teams:       []domain.SnapshotTeam{},
	}
	for i := 0; i < stories; i++ {
		s.Stories = append(s.Stories, domain.SnapshotStory{
			ID:               string(rune('a' + i)),
			Title:            "Story",
			Summary:          "Summary",
			FirstPublishedAt: generatedAt,
			LastPublishedAt:  generatedAt,
			Score:            1,
			EvidenceLevel:    domain.EvidenceUnknown,
			EvidenceLevelCSS: "unknown",
			Publishers:       []domain.PublisherRef{{ID: "src", Name: "Source", URL: "https://news.invalid"}},
		})
	}
	return s
}

// publish returns the verdict and the (possibly advanced) stored manifest.
func publish(t *testing.T, anc AncestorFunc, stored *DeployedManifest, run publishRun) (GateVerdict, *DeployedManifest) {
	t.Helper()
	res, err := EvaluatePublishGate(run.snap, stored)
	require.NoError(t, err)
	if stored != nil {
		dep := stored.SourceCommit
		rel, rerr := RelateRevisions(run.commit, dep, anc)
		require.NoError(t, rerr)
		res = ApplyRevision(res, rel, run.commit, dep)
	}
	if res.Verdict != GateVerdictAllow {
		return res.Verdict, stored
	}
	m := StampManifestV2(run.snap, run.commit, "", "", run.commit, "")
	st := MonotonicStamp(stored, m)
	if st.Advanced {
		return res.Verdict, &st.Manifest
	}
	return res.Verdict, stored
}

// TestConcurrentTriggers_NeverPublishOlderOverNewer is the issue #248
// regression: cron, manual dispatch and CI-on-main runs reach one workflow
// and are serialized, but a stale queued run (older frontend commit and/or
// older data export) must never overwrite a newer deployment, whatever order
// the runs finish in.
func TestConcurrentTriggers_NeverPublishOlderOverNewer(t *testing.T) {
	dir, c1, c2, _, _ := gitRepo(t)
	anc := GitAncestor(dir)

	older := publishRun{commit: c1, snap: snapAt("2026-12-01T10:00:00Z", 3)}
	newer := publishRun{commit: c2, snap: snapAt("2026-12-01T10:30:00Z", 4)}

	// In order: both publish, newest last.
	v, m := publish(t, anc, nil, older)
	assert.Equal(t, GateVerdictAllow, v)
	v, m = publish(t, anc, m, newer)
	assert.Equal(t, GateVerdictAllow, v)
	assert.Equal(t, c2, m.SourceCommit)

	// Out of order: the newer run deploys first, the stale run is denied and
	// the stored manifest keeps describing the newer deployment.
	v, m = publish(t, anc, nil, newer)
	require.Equal(t, GateVerdictAllow, v)
	v, m = publish(t, anc, m, older)
	assert.Equal(t, GateVerdictDeny, v, "an older snapshot must not publish over a newer one")
	assert.Equal(t, c2, m.SourceCommit)
	assert.Equal(t, newer.snap.GeneratedAt, m.GeneratedAt)

	// Older frontend revision with NEWER data (a queued cron run built from
	// the pre-merge commit): still superseded. The next run publishes the
	// fresh data on the newer frontend.
	_, m = publish(t, anc, nil, newer)
	staleFrontend := publishRun{commit: c1, snap: snapAt("2026-12-01T11:00:00Z", 5)}
	v, m = publish(t, anc, m, staleFrontend)
	assert.Equal(t, GateVerdictDeny, v, "an older frontend must not publish over a newer one")
	assert.Equal(t, c2, m.SourceCommit)
}

// TestFrontendOnlyMerge_Publishes: a CI-on-main run whose data is identical
// to the deployment but whose frontend commit is newer must publish (not
// quiesce as skip-identical) and record the new revision; a repeat run of the
// same revision then quiesces.
func TestFrontendOnlyMerge_Publishes(t *testing.T) {
	dir, c1, c2, _, _ := gitRepo(t)
	anc := GitAncestor(dir)

	data := snapAt("2026-12-01T10:00:00Z", 3)
	_, m := publish(t, anc, nil, publishRun{commit: c1, snap: data})

	sameData := snapAt("2026-12-01T10:00:00Z", 3)
	v, m := publish(t, anc, m, publishRun{commit: c2, snap: sameData})
	assert.Equal(t, GateVerdictAllow, v, "frontend-only merge must publish")
	assert.Equal(t, c2, m.SourceCommit, "manifest must record the new frontend revision")

	v, _ = publish(t, anc, m, publishRun{commit: c2, snap: snapAt("2026-12-01T10:00:00Z", 3)})
	assert.Equal(t, GateVerdictSkipIdentical, v, "same revision and data quiesces")
}

func TestMonotonicStamp_SameInstantNewRevisionAdvances(t *testing.T) {
	s := snapAt("2026-12-01T10:00:00Z", 2)
	stored := StampManifestV2(s, "c1", "", "", "c1", "")
	cand := StampManifestV2(s, "c2", "", "", "c2", "")
	res := MonotonicStamp(&stored, cand)
	assert.True(t, res.Advanced)

	same := StampManifestV2(s, "c1", "", "", "c1", "")
	res = MonotonicStamp(&stored, same)
	assert.True(t, res.Skipped)
	assert.Empty(t, res.Warning)
}
