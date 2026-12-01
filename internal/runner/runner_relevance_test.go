package runner

import (
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestBuildIngestSummary_RelevanceGate (#177): gated sources print their
// decision counters (counts only); ungated sources print nothing.
func TestBuildIngestSummary_RelevanceGate(t *testing.T) {
	rec := &domain.RunRecord{
		RunID:     domain.NewRunID(),
		StartedAt: time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC),
		Sources: []domain.SourceRunStatus{
			{SourceID: "team"},
			{SourceID: "si", Relevance: &domain.RelevanceCounts{RulesetVersion: "1", Classified: 9, Accepted: 4, Rejected: 3, Ambiguous: 2}},
			{SourceID: "br", Relevance: &domain.RelevanceCounts{Classified: 2, Ambiguous: 2}},
		},
	}
	got := buildIngestSummary(rec)
	for _, want := range []string{
		"NFL relevance gate:",
		"  si: ruleset=1 classified=9 accepted=4 rejected=3 ambiguous=2",
		"  br: ruleset=none classified=2 accepted=0 rejected=0 ambiguous=2",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("summary missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "team: ruleset") {
		t.Errorf("ungated source printed gate counters:\n%s", got)
	}
	if strings.Contains(buildIngestSummary(&domain.RunRecord{RunID: domain.NewRunID()}), "NFL relevance gate") {
		t.Error("gate section printed without gated sources")
	}
}
