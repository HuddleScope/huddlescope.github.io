package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/application"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/runner"
)

// TestBuildExportSummary (#262): the export summary carries the per-story
// quarantine counts and IDs, capped so the report stays small.
func TestBuildExportSummary(t *testing.T) {
	failures := make([]application.QuarantinedStory, 0, maxSummaryEntries+10)
	for i := 0; i < maxSummaryEntries+10; i++ {
		failures = append(failures, application.QuarantinedStory{ID: fmt.Sprintf("page-%d", i), Reason: "publish failed"})
	}
	res := &runner.RunExportResult{
		SnapshotResult: application.SnapshotResult{
			Snapshot:    domain.Snapshot{Stories: []domain.SnapshotStory{{ID: "a"}, {ID: "b"}}},
			Quarantined: []application.QuarantinedStory{{ID: "bad", Reason: "story bad has empty summary"}},
		},
		StoryPagesResult: application.StoryPageResult{
			PagesBuilt:     100,
			PagesPublished: 100 - len(failures),
			FailedStories:  len(failures),
			Failures:       failures,
		},
	}
	res.ExitCode = 0

	s := buildExportSummary(res)

	assert.Equal(t, 0, s.ExitCode)
	assert.Equal(t, 2, s.SnapshotStories)
	assert.Equal(t, 1, s.SnapshotQuarantined)
	assert.Equal(t, []application.QuarantinedStory{{ID: "bad", Reason: "story bad has empty summary"}}, s.SnapshotQuarantinedStories)
	assert.Equal(t, 100, s.StoryPagesBuilt)
	assert.Equal(t, len(failures), s.StoryPagesFailed)
	assert.Len(t, s.StoryPageFailures, maxSummaryEntries, "failure list must be capped")
}

// TestWriteExportSummary (#262): the summary is written as JSON to the path.
func TestWriteExportSummary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "export-summary.json")
	require.NoError(t, writeExportSummary(path, exportSummary{ExitCode: 2, StoryPagesFailed: 3}))

	data, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	var got exportSummary
	require.NoError(t, json.Unmarshal(data, &got))
	assert.Equal(t, 2, got.ExitCode)
	assert.Equal(t, 3, got.StoryPagesFailed)
}

// TestPublishReport_IncludesExportSummary (#262): publish report embeds the
// export summary so quarantined stories appear in the diagnostic artifact.
func TestPublishReport_IncludesExportSummary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "export-summary.json")
	require.NoError(t, writeExportSummary(path, exportSummary{
		SnapshotStories:     10,
		SnapshotQuarantined: 1,
		SnapshotQuarantinedStories: []application.QuarantinedStory{
			{ID: "bad", Reason: "story bad has empty summary"},
		},
	}))

	var out strings.Builder
	cmd := newPublishReportCommand(nil)
	cmd.SetOut(&out)
	cmd.SetErr(&strings.Builder{})
	cmd.SetArgs([]string{"--run-id", "1", "--export-summary", path})
	require.NoError(t, cmd.Execute())

	var rep struct {
		Export *exportSummary `json:"export"`
	}
	require.NoError(t, json.Unmarshal([]byte(out.String()), &rep))
	require.NotNil(t, rep.Export, "report must include the export summary")
	assert.Equal(t, 1, rep.Export.SnapshotQuarantined)
	assert.Equal(t, "bad", rep.Export.SnapshotQuarantinedStories[0].ID)
}

// TestBuildExportSummary_Media (issue #322): the summary reports the media
// work (bandwidth, runtime, omissions) only when preparation was enabled.
func TestBuildExportSummary_Media(t *testing.T) {
	plain := buildExportSummary(&runner.RunExportResult{})
	b, err := json.Marshal(plain)
	require.NoError(t, err)
	assert.NotContains(t, string(b), `"media"`)

	res := &runner.RunExportResult{Media: domain.MediaReport{
		Enabled: true, Requested: 3, Prepared: 2, Omitted: map[string]int{domain.MediaOmitBudget: 1},
		Downloads: 2, DownloadedBytes: 400000, Variants: 6, GeneratedBytes: 300000, BudgetBytes: 16 << 20, DurationMS: 1200,
	}}
	b, err = json.Marshal(buildExportSummary(res))
	require.NoError(t, err)
	for _, want := range []string{`"media"`, `"prepared":2`, `"budget_exhausted":1`, `"downloaded_bytes":400000`, `"generated_bytes":300000`, `"duration_ms":1200`} {
		assert.Contains(t, string(b), want)
	}
}

// TestBuildExportSummary_ImageCoverage (#324): the per-source image coverage
// is part of the summary, and zero coverage is still reported (never omitted
// and never a failure).
func TestBuildExportSummary_ImageCoverage(t *testing.T) {
	res := &runner.RunExportResult{SnapshotResult: application.SnapshotResult{
		Images: domain.ImageCoverageReport{Stories: 3, StoriesWithImage: 1, Sources: map[string]domain.SourceImageCoverage{
			"pub-a": {Articles: 2, Discovered: 2, Eligible: 1, Selected: 1, Delivered: 1},
		}},
	}}
	s := buildExportSummary(res)
	assert.Equal(t, 1, s.ImageCoverage.StoriesWithImage)
	assert.Equal(t, 1, s.ImageCoverage.Sources["pub-a"].Delivered)

	b, err := json.Marshal(buildExportSummary(&runner.RunExportResult{}))
	require.NoError(t, err)
	assert.Contains(t, string(b), `"image_coverage":{"stories":0,"stories_with_image":0}`)
}

// TestBuildExportSummary_BudgetDegraded (#534): an export that deferred
// non-essential work under the opt-in budget degradation records the reason
// in the summary; a normal export omits the field entirely.
func TestBuildExportSummary_BudgetDegraded(t *testing.T) {
	res := &runner.RunExportResult{BudgetDegraded: "tight_budget"}
	s := buildExportSummary(res)
	assert.Equal(t, "tight_budget", s.BudgetDegraded)

	b, err := json.Marshal(s)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"budget_degraded":"tight_budget"`)

	// A normal export omits the marker (byte-identical to the pre-#534 shape).
	b, err = json.Marshal(buildExportSummary(&runner.RunExportResult{}))
	require.NoError(t, err)
	assert.NotContains(t, string(b), "budget_degraded")
}
