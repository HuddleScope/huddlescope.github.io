package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/HuddleScope/huddlescope.github.io/internal/application"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/runner"
)

// maxSummaryEntries caps the quarantined/failed story lists in the export
// summary so the diagnostic stays small even in a bad run.
const maxSummaryEntries = 50

// exportSummary is the structured, secret-free outcome of `export run`
// (issue #262): how many stories were published and which ones were
// quarantined, so the workflow can annotate the run and `publish report` can
// include it in the diagnostic artifact. It holds only counts, story IDs and
// validation/publish reasons — no DSN, token or credential.
type exportSummary struct {
	ExitCode                   int                            `json:"exit_code"`
	SnapshotStories            int                            `json:"snapshot_stories"`
	SnapshotQuarantined        int                            `json:"snapshot_quarantined"`
	SnapshotQuarantinedStories []application.QuarantinedStory `json:"snapshot_quarantined_stories,omitempty"`
	StoryPagesBuilt            int                            `json:"story_pages_built"`
	StoryPagesPublished        int                            `json:"story_pages_published"`
	StoryPagesFailed           int                            `json:"story_pages_failed"`
	StoryPageFailures          []application.QuarantinedStory `json:"story_page_failures,omitempty"`
	// AdmissionEligibility is the export eligibility pass (issue #339):
	// how many stored stories were published on a recorded admission, on
	// a current-gate re-evaluation (legacy rows), or withheld, with
	// bounded samples of the withheld ones.
	AdmissionEligibility domain.EligibilityReport `json:"admission_eligibility"`
	// Media is the image preparation of the export (issue #322): images
	// prepared and omitted (by reason), bandwidth and time. Omitted when
	// preparation was not enabled.
	Media *domain.MediaReport `json:"media,omitempty"`
	// ImageCoverage is the per-source image discovery, eligibility,
	// selection and delivery of the published stories (issue #324). It is
	// evidence for rolling out sources, never a gate: zero is valid.
	ImageCoverage domain.ImageCoverageReport `json:"image_coverage"`
	// StoryReads is the number of content-window story loads of the export
	// (issue #428): one for a normal export.
	StoryReads int `json:"story_reads"`
	// AppTelemetry is the aggregate application-side statement
	// instrumentation of the export (parent issue #431): statements,
	// returned/written rows and wall-clock latency. Application-side
	// estimates, never provider-billed counts.
	AppTelemetry application.StatementStats `json:"app_telemetry"`
	// BudgetDegraded is the reason non-essential work was deferred by the
	// opt-in budget degradation (issue #534 / DB-PERF-07d): "exhausted"
	// or "tight_budget". Omitted when the export ran at normal cadence.
	BudgetDegraded string `json:"budget_degraded,omitempty"`
}

// buildExportSummary derives the export summary from a runner result.
func buildExportSummary(res *runner.RunExportResult) exportSummary {
	return exportSummary{
		ExitCode:                   res.ExitCode,
		SnapshotStories:            len(res.SnapshotResult.Snapshot.Stories),
		SnapshotQuarantined:        len(res.SnapshotResult.Quarantined),
		SnapshotQuarantinedStories: capEntries(res.SnapshotResult.Quarantined),
		StoryPagesBuilt:            res.StoryPagesResult.PagesBuilt,
		StoryPagesPublished:        res.StoryPagesResult.PagesPublished,
		StoryPagesFailed:           res.StoryPagesResult.FailedStories,
		StoryPageFailures:          capEntries(res.StoryPagesResult.Failures),
		AdmissionEligibility:       res.SnapshotResult.Eligibility,
		Media:                      mediaSummary(res.Media),
		ImageCoverage:              res.SnapshotResult.Images,
		StoryReads:                 res.StoryReads,
		AppTelemetry:               res.Consumption,
		BudgetDegraded:             res.BudgetDegraded,
	}
}

func mediaSummary(r domain.MediaReport) *domain.MediaReport {
	if !r.Enabled {
		return nil
	}
	return &r
}

func capEntries(in []application.QuarantinedStory) []application.QuarantinedStory {
	if len(in) > maxSummaryEntries {
		return in[:maxSummaryEntries]
	}
	return in
}

// writeExportSummary writes the summary as indented JSON, creating parent
// directories as needed.
func writeExportSummary(path string, s exportSummary) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal export summary: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("create export summary dir: %w", err)
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
		return fmt.Errorf("write export summary to %s: %w", path, err)
	}
	return nil
}

// readExportSummary loads an export summary written by `export run --summary`.
func readExportSummary(path string) (*exportSummary, error) {
	data, err := os.ReadFile(path) // #nosec G304: path is operator-provided
	if err != nil {
		return nil, fmt.Errorf("read export summary: %w", err)
	}
	var s exportSummary
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("parse export summary: %w", err)
	}
	return &s, nil
}
