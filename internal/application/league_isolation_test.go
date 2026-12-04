package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestPipeline_LeagueSourceOutageIsIsolated (issue #310): every league's
// sources run through the same fetch loop, so a CFL source outage neither
// blocks nor degrades NFL or NCAA ingestion, and a disabled source is never
// polled.
func TestPipeline_LeagueSourceOutageIsIsolated(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	cfl := &qualityFetcher{err: errors.New("503 service unavailable")}
	nfl := &qualityFetcher{status: 200, entries: mixedEntries("nfl-wire", now)}
	ncaa := &qualityFetcher{status: 200}
	off := &qualityFetcher{status: 200, entries: mixedEntries("retired", now)}
	sources := []domain.FeedSource{
		// The failing CFL source is polled first.
		{ID: "cfl-site", URL: "https://cfl.example/rss", Enabled: true, Priority: 0, Leagues: []string{"cfl"}, Scope: domain.ScopeDedicated},
		{ID: "nfl-wire", URL: "https://nfl.example/rss", Enabled: true, Priority: 1, Leagues: []string{"nfl"}, Scope: domain.ScopeMixed},
		{ID: "college", URL: "https://college.example/rss", Enabled: true, Priority: 2, Leagues: []string{"ncaa-fbs"}, Scope: domain.ScopeDedicated},
		{ID: "retired", URL: "https://retired.example/rss", Enabled: false, Priority: 0, Leagues: []string{"cfl"}},
	}
	app := qualityApp(t, map[string]*qualityFetcher{"cfl-site": cfl, "nfl-wire": nfl, "college": ncaa, "retired": off}, sources,
		WithRelevanceClassifier(gateTestClassifier(t)))

	rec := app.RunPipeline(context.Background(), now)

	if cfl.calls != 1 || nfl.calls != 1 || ncaa.calls != 1 {
		t.Fatalf("every enabled source is polled once (cfl=%d nfl=%d ncaa=%d)", cfl.calls, nfl.calls, ncaa.calls)
	}
	if off.calls != 0 {
		t.Fatalf("a disabled source must not be polled (%d calls)", off.calls)
	}
	byID := map[string]domain.SourceRunStatus{}
	for _, s := range rec.Sources {
		byID[s.SourceID] = s
	}
	if len(byID["cfl-site"].Errors) == 0 {
		t.Fatal("the CFL outage must be recorded on its source")
	}
	if s := byID["nfl-wire"]; len(s.Errors) != 0 || s.StoriesCreated == 0 {
		t.Fatalf("NFL ingestion must proceed despite the CFL outage: %+v", s)
	}

	leaguesOf := func(id string) []string {
		for _, s := range sources {
			if s.ID == id {
				return s.Leagues
			}
		}
		return nil
	}
	outcomes := map[string]domain.IngestRunStatus{}
	for _, o := range domain.LeagueRunOutcomes(rec, leaguesOf, []string{"nfl", "cfl", "ncaa-fbs"}) {
		outcomes[o.League] = o.Status
	}
	want := map[string]domain.IngestRunStatus{"nfl": domain.IngestRunOK, "cfl": domain.IngestRunFailed, "ncaa-fbs": domain.IngestRunOK}
	for l, st := range want {
		if outcomes[l] != st {
			t.Errorf("league %s outcome = %v, want %v (all: %v)", l, outcomes[l], st, outcomes)
		}
	}
}
