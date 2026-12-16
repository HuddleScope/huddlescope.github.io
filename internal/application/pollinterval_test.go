package application

import (
	"context"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestPipeline_PollIntervalDefersSource (#175): a source with a poll_interval
// is not fetched again until the interval has elapsed since its last attempt.
// Being deferred is not a failure: its health history, gate counters and
// diagnosis are kept, and other sources are fetched as usual.
func TestPipeline_PollIntervalDefersSource(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	last := now.Add(-20 * time.Minute)
	gate := domain.RelevanceCounts{RulesetVersion: "test-1", Classified: 5, Accepted: 2, Rejected: 2, Ambiguous: 1}
	mixed := &qualityFetcher{status: 200, entries: mixedEntries("mixed", now)}
	team := &qualityFetcher{status: 200}
	sources := []domain.FeedSource{
		{ID: "mixed", URL: "https://mixed.example/rss", Enabled: true, Category: domain.CategoryAllSports, PollInterval: time.Hour},
		{ID: "team", URL: "https://team.example/rss", Enabled: true, Category: "team-official", PollInterval: time.Hour},
	}
	prev := map[string]domain.SourceHealthState{"mixed": {
		SourceID: "mixed", LastRunID: "old", LastAttemptAt: &last, LastSuccessAt: &last, LastNewItemsAt: &last,
		Recent: "oo", LastGate: &gate,
	}}
	app := qualityApp(t, map[string]*qualityFetcher{"mixed": mixed, "team": team}, sources,
		WithSourceHealth(prev, nil), WithRelevanceClassifier(gateTestClassifier(t)))

	rec := app.RunPipeline(context.Background(), now)

	if mixed.callCount() != 0 {
		t.Fatalf("a source polled 20m ago with a 1h interval must not be fetched (%d calls)", mixed.callCount())
	}
	if team.callCount() != 1 {
		t.Fatalf("a never-attempted source is due (%d calls)", team.callCount())
	}
	var deferred *domain.SourceRunStatus
	for i := range rec.Sources {
		if rec.Sources[i].SourceID == "mixed" {
			deferred = &rec.Sources[i]
		}
	}
	if deferred == nil || deferred.NextPollAt == nil || !deferred.NextPollAt.Equal(last.Add(time.Hour)) || len(deferred.Errors) != 0 {
		t.Fatalf("deferral not recorded: %+v", deferred)
	}
	if run := domain.NewIngestRunFromRecord(rec, "test"); run.Status != domain.IngestRunOK {
		t.Fatalf("a deferred source must not degrade the run: %v", run.Status)
	}

	st := app.SourceHealth()["mixed"]
	if !st.LastAttemptAt.Equal(last) || st.Recent != "oo" || st.LastGate == nil || *st.LastGate != gate {
		t.Fatalf("a deferral must not change the source's history: %+v", st)
	}
	fh := app.BuildFeedHealth(rec, now)
	for _, f := range fh.Sources {
		if f.SourceID != "mixed" {
			continue
		}
		if f.Diagnosis != domain.DiagnosisHealthy || f.LastChecked != nil || f.NFLGate == nil || *f.NFLGate != gate {
			t.Fatalf("deferred feed row: %+v", f)
		}
	}

	// Once the interval has elapsed the source is fetched and gated again.
	app2 := qualityApp(t, map[string]*qualityFetcher{"mixed": mixed, "team": team}, sources,
		WithSourceHealth(app.SourceHealth(), nil), WithRelevanceClassifier(gateTestClassifier(t)))
	rec2 := app2.RunPipeline(context.Background(), last.Add(time.Hour))
	if mixed.callCount() != 1 {
		t.Fatalf("an elapsed interval must allow a fetch (%d calls)", mixed.callCount())
	}
	for _, s := range rec2.Sources {
		if s.SourceID == "mixed" && (s.NextPollAt != nil || s.Relevance == nil) {
			t.Fatalf("fetched source must be gated, not deferred: %+v", s)
		}
	}
}
