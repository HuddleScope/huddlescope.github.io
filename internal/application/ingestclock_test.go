package application

// Issue #584: the ingest run record lives on the injected clock. The end
// instant is stamped as the injected start plus the real elapsed wall time
// (`endedAt := now.UTC().Add(time.Since(started))`), so a faked clock
// produces a coherent finished_at — inside the fake world, never before
// started_at — while the recorded duration stays honest. Before issue #584
// the end instant rode the real wall clock, which mixed two time worlds in
// the run history whenever the injected clock was not the wall clock.

import (
	"context"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// fakeIngestClock is the injected clock under test: deliberately far from
// the real wall clock, so a run record stamped with time.Now() is trivially
// distinguishable from one stamped on the injected clock.
var fakeIngestClock = time.Date(2024, 7, 31, 14, 0, 0, 0, time.UTC)

// assertEndedAtOnInjectedClock checks the run record's end instant sits on
// the injected clock: never before the start, inside the fake world (start
// + 1 minute is generous for the real elapsed time of a test run) and never
// anywhere near the real wall clock.
func assertEndedAtOnInjectedClock(t *testing.T, record domain.RunRecord) {
	t.Helper()
	if record.EndedAt == nil {
		t.Fatalf("EndedAt = nil, want the run's end instant on the injected clock")
	}
	end := record.EndedAt.UTC()
	start := record.StartedAt.UTC()
	if end.Before(start) {
		t.Errorf("EndedAt %s precedes StartedAt %s: finished_at >= started_at must hold",
			end.Format(time.RFC3339), start.Format(time.RFC3339))
	}
	if end.After(start.Add(time.Minute)) {
		t.Errorf("EndedAt %s escapes the injected clock's world (start %s + 1m): the run record must not mix in the wall clock",
			end.Format(time.RFC3339), start.Format(time.RFC3339))
	}
	if real := time.Now().UTC(); real.Sub(start) > time.Hour {
		if d := end.Sub(real); d > -time.Minute && d < time.Minute {
			t.Errorf("EndedAt %s sits on the real wall clock (%s), not on the injected clock",
				end.Format(time.RFC3339), real.Format(time.RFC3339))
		}
	}
}

// RunIngestOnly (the production path behind Runner.RunIngestLeagues) must
// stamp its end instant on the injected clock.
func TestRunIngestOnly_EndedAtFollowsInjectedClock(t *testing.T) {
	record := ingestPublicationEntries(t, fakeIngestClock, []domain.FeedEntry{
		{
			Title:       "Past article",
			Source:      "pub-time-feed",
			PublishedAt: fakeIngestClock.Add(-30 * time.Minute),
			URL:         "https://example.com/past",
			GUID:        "g-past",
		},
	})
	if record.Status != domain.RunStatusOK {
		t.Fatalf("RunIngestOnly status = %s, want ok", record.Status)
	}
	assertEndedAtOnInjectedClock(t, record)
}

// The legacy combined pipeline stamps its end instant the same way.
func TestRunPipeline_EndedAtFollowsInjectedClock(t *testing.T) {
	repo := storage.NewMemoryRepository()
	app := New(
		withTestGate(t),
		withRecordedRepo(repo),
		WithRegistry(testPublicationRegistry(t)),
		WithFetcherMap(map[string]domain.FeedFetcher{"pub-time-feed": &mockFetcher{
			entries: []domain.FeedEntry{
				{
					Title:       "Past article",
					Source:      "pub-time-feed",
					PublishedAt: fakeIngestClock.Add(-30 * time.Minute),
					Summary:     "Summary",
					URL:         "https://example.com/past",
					GUID:        "g-past",
				},
			},
		}}),
		WithClusterer(domain.NewClusterer()),
		WithScorer(domain.NewScorer()),
		WithLookback(24*time.Hour),
	)
	record := app.RunPipeline(context.Background(), fakeIngestClock)
	if record.Status != domain.RunStatusOK {
		t.Fatalf("RunPipeline status = %s, want ok", record.Status)
	}
	assertEndedAtOnInjectedClock(t, record)
}

// RebuildRanking stamps its end instant the same way.
func TestRebuildRanking_EndedAtFollowsInjectedClock(t *testing.T) {
	repo := storage.NewMemoryRepository()
	if _, err := repo.Upsert(domain.Story{
		ID:          "story-clock",
		Title:       "Story",
		Source:      "pub-time-feed",
		PublishedAt: fakeIngestClock.Add(-time.Hour),
		Summary:     "Summary",
		Teams:       []string{"team-a"},
	}); err != nil {
		t.Fatalf("Upsert story: %v", err)
	}
	app := New(
		withTestGate(t),
		withRecordedRepo(repo),
		WithClusterer(domain.NewClusterer()),
		WithScorer(domain.NewScorer()),
		WithLookback(24*time.Hour),
	)
	record := app.RebuildRanking(context.Background(), fakeIngestClock)
	if record.Status != domain.RunStatusOK {
		t.Fatalf("RebuildRanking status = %s, want ok", record.Status)
	}
	assertEndedAtOnInjectedClock(t, record)
}
