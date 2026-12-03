package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/hugo"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

const auditShoughURL = "https://www.cbssports.com/nfl/news/breaking-saints-qb-tyler-shough-out-indefinitely-due-to-ac-joint-injury/"

// writeAuditFixture writes a pre-EVID deployed homepage.json, a recomputed
// candidate and the candidate's story page.
func writeAuditFixture(t *testing.T, pageTeams []string) (baseline, candidate, content string) {
	t.Helper()
	dir := t.TempDir()
	baseline = filepath.Join(dir, "deployed.json")
	require.NoError(t, os.WriteFile(baseline, []byte(`{"version":"2","generatedAt":"2026-12-02T12:00:00Z","stories":[
	  {"id":"g1","title":"Saints QB Tyler Shough out indefinitely","summary":"","firstPublishedAt":"2026-12-02T10:00:00Z",
	   "lastPublishedAt":"2026-12-02T10:00:00Z","score":80,"evidenceLevel":1,
	   "publishers":[{"id":"cbs-nfl","name":"CBS Sports","url":"`+auditShoughURL+`"}],
	   "teams":["cincinnati-bengals","new-orleans-saints"]}],"latest":[],"teams":[]}`), 0o600))

	cand := domain.Snapshot{Version: domain.SnapshotVersion, GeneratedAt: "2026-12-03T12:00:00Z",
		Stories: []domain.SnapshotStory{{ID: "g2", Title: "Saints QB Tyler Shough out indefinitely",
			FirstPublishedAt: "2026-12-02T10:00:00Z", LastPublishedAt: "2026-12-02T10:00:00Z", Score: 80,
			EvidenceLevel: domain.EvidenceReported, EvidenceLevelCSS: "reported",
			Publishers: []domain.PublisherRef{{ID: "cbs-nfl", Name: "CBS Sports", URL: auditShoughURL}},
			Teams:      []string{"new-orleans-saints"}}},
		Latest: []domain.SnapshotArticle{}, Teams: []domain.SnapshotTeam{}}
	data, err := json.Marshal(cand)
	require.NoError(t, err)
	candidate = filepath.Join(dir, "homepage.json")
	require.NoError(t, os.WriteFile(candidate, data, 0o600))

	content = filepath.Join(dir, "stories")
	require.NoError(t, os.MkdirAll(content, 0o750))
	at := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	md, err := hugo.RenderMarkdown(domain.StoryDetailPage{Slug: "shough", Path: "/stories/shough/", PageKey: "k",
		Headline: "Saints QB Tyler Shough out indefinitely", Teams: pageTeams,
		FirstPublishedAt: at, LastPublishedAt: at, FirstSeenAt: at,
		Articles: []domain.PublisherArticle{{SourceName: "CBS Sports", URL: auditShoughURL, Title: "Shough", PublishedAt: at}},
		Evidence: &domain.GroupEvidence{State: domain.EvidenceReported}}, "")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(content, "shough.md"), md, 0o600))
	return baseline, candidate, content
}

func runAudit(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out strings.Builder
	cmd := NewExportAuditCommand(nil)
	cmd.SetOut(&out)
	cmd.SetErr(&strings.Builder{})
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestExportAudit_ShoughPasses(t *testing.T) {
	base, cand, content := writeAuditFixture(t, []string{"new-orleans-saints"})
	out, err := runAudit(t, "--baseline", base, "--candidate", cand, "--candidate-content", content,
		"--check-url", auditShoughURL, "--expect-evidence", "reported,corroborated,confirmed",
		"--expect-teams", "new-orleans-saints", "-o", "json")
	require.NoError(t, err, out)
	var a domain.SnapshotAudit
	require.NoError(t, json.Unmarshal([]byte(out), &a))
	require.Len(t, a.Changes, 1)
	assert.Equal(t, "unverified", a.Changes[0].EvidenceBefore)
	assert.Equal(t, "reported", a.Changes[0].EvidenceAfter)
	assert.Equal(t, []string{"cincinnati-bengals"}, a.Changes[0].TeamsRemoved)
	assert.Equal(t, 1, a.PagesChecked)
	assert.Empty(t, a.PageMismatches)

	text, err := runAudit(t, "--baseline", base, "--candidate", cand, "--check-url", auditShoughURL)
	require.NoError(t, err)
	assert.Contains(t, text, "evidence unverified -> reported")
	assert.Contains(t, text, "teams cincinnati-bengals,new-orleans-saints -> new-orleans-saints")
	assert.Contains(t, text, "read-only: nothing was written")
	// Issue #344: the diagnostic review and before/after scores.
	assert.Contains(t, text, "review: rumor labels 1 -> 0 (removed 1, added 0), team links removed 1, added 0, merges 0, splits 0")
	assert.Contains(t, text, "score 80.00 -> 80.00  reports 0, origins 0")
	assert.Contains(t, text, "after:  reported, teams new-orleans-saints, score 80.00")
	assert.Equal(t, 1, a.Review.RumorLabelsRemoved)
	assert.Equal(t, 1, a.Review.TeamLinksRemoved)

	limited, err := runAudit(t, "--baseline", base, "--candidate", cand, "--limit", "1")
	require.NoError(t, err)
	assert.NotContains(t, limited, "truncated", "one change fits a limit of one")
}

func TestExportAudit_Failures(t *testing.T) {
	base, cand, content := writeAuditFixture(t, []string{"cincinnati-bengals", "new-orleans-saints"})
	out, err := runAudit(t, "--baseline", base, "--candidate", cand, "--candidate-content", content)
	require.Error(t, err, "a story page listing the Bengals disagrees with the homepage")
	assert.Contains(t, out, "teams")

	_, err = runAudit(t, "--baseline", base, "--candidate", cand,
		"--check-url", auditShoughURL, "--expect-evidence", "confirmed")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "evidence reported")

	_, err = runAudit(t, "--baseline", base, "--candidate", cand,
		"--check-url", auditShoughURL, "--expect-teams", "cincinnati-bengals")
	require.Error(t, err)

	for _, args := range [][]string{
		{"--candidate", cand},
		{"--baseline", base, "--candidate", cand, "-o", "yaml"},
		{"--baseline", base, "--candidate", cand, "--expect-evidence", "reported"},
		{"--baseline", base, "--candidate", cand, "--check-url", "x", "--expect-evidence", "rumor"},
		{"--baseline", base, "--candidate", cand, "--limit", "-1"},
	} {
		_, err := runAudit(t, args...)
		assert.Error(t, err, args)
	}
}
