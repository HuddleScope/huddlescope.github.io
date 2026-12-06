package domain

import (
	"errors"
	"testing"
	"time"
)

func finishedRun(at time.Time, status IngestRunStatus, leagues ...LeagueRunOutcome) IngestRun {
	return IngestRun{RunID: at.Format(time.RFC3339), StartedAt: at.Add(-time.Minute), FinishedAt: &at, Status: status, Leagues: leagues}
}

func TestLeagueFreshnessReport(t *testing.T) {
	now := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
	ok := func(l string) LeagueRunOutcome {
		return LeagueRunOutcome{League: l, Status: IngestRunOK, SourcesChecked: 2, SourcesSucceeded: 2, Accepted: 3}
	}
	failed := func(l string) LeagueRunOutcome {
		return LeagueRunOutcome{League: l, Status: IngestRunFailed, SourcesChecked: 1}
	}
	running := IngestRun{RunID: "running", StartedAt: now, Status: IngestRunRunning,
		Leagues: []LeagueRunOutcome{failed("nfl")}}
	runs := []IngestRun{ // newest first
		running,
		finishedRun(now.Add(-10*time.Minute), IngestRunPartial, ok("nfl"), failed("cfl")),
		finishedRun(now.Add(-40*time.Minute), IngestRunOK, ok("nfl"), ok("cfl")),
		finishedRun(now.Add(-5*time.Hour), IngestRunOK, ok("ncaa-fbs")),
	}
	leagues := []LeagueFreshnessInput{
		{League: "nfl", Active: true, SourcesConfigured: 2},
		{League: "cfl", Active: true, SourcesConfigured: 1},
		{League: "ncaa-fbs", Active: true, SourcesConfigured: 4},
		{League: "ncaa-fcs", Active: true, SourcesConfigured: 4},
		{League: "ufl", Active: true},
		{League: "xfl", Active: false, SourcesConfigured: 1},
	}
	got := map[string]LeagueFreshness{}
	for _, h := range LeagueFreshnessReport(runs, leagues, now, 75*time.Minute) {
		got[h.League] = h
	}
	want := map[string]LeagueFreshnessState{
		"nfl": LeagueFresh, "cfl": LeagueFailing, "ncaa-fbs": LeagueStale,
		"ncaa-fcs": LeagueNever, "ufl": LeagueUncovered, "xfl": LeagueInactive,
	}
	for l, st := range want {
		if got[l].State != st {
			t.Errorf("%s state = %s, want %s (%+v)", l, got[l].State, st, got[l])
		}
	}
	if h := got["nfl"]; h.Age != "10m0s" || h.LastAttempt == nil || h.LastAttempt.Accepted != 3 {
		t.Errorf("nfl = %+v (age %q)", h, h.Age)
	}
	// The CFL failed in its latest attempt but refreshed 40 minutes ago.
	if h := got["cfl"]; h.LastSuccessAt == nil || !h.LastSuccessAt.Equal(now.Add(-40*time.Minute)) ||
		h.LastAttemptAt == nil || !h.LastAttemptAt.Equal(now.Add(-10*time.Minute)) {
		t.Errorf("cfl = %+v", h)
	}
	if h := got["ncaa-fcs"]; h.LastSuccessAt != nil || h.LastAttempt != nil || h.Age != "" {
		t.Errorf("fcs = %+v", h)
	}
	if !LeagueFresh.Healthy() || !LeagueInactive.Healthy() || LeagueStale.Healthy() || LeagueFailing.Healthy() {
		t.Error("Healthy")
	}
	// Without a threshold an old refresh is still fresh; clock skew gives age 0.
	h := LeagueFreshnessReport(runs, leagues[2:3], now.Add(-6*time.Hour), 0)[0]
	if h.State != LeagueFresh || h.Age != "0s" {
		t.Errorf("no threshold = %+v", h)
	}
}

func TestLeagueRunOutcomes_AdmissionCounts(t *testing.T) {
	rec := RunRecord{Sources: []SourceRunStatus{
		{SourceID: "mixed", Relevance: &RelevanceCounts{Classified: 10, Accepted: 6, Rejected: 3, Ambiguous: 1}},
		{SourceID: "cfl", Relevance: &RelevanceCounts{Classified: 4, Accepted: 4}},
		{SourceID: "down", Errors: []error{errors.New("503")}},
	}}
	leagues := map[string][]string{"mixed": {"nfl", "cfl"}, "cfl": {"cfl"}, "down": {"nfl"}}
	got := map[string]LeagueRunOutcome{}
	for _, o := range LeagueRunOutcomes(rec, func(id string) []string { return leagues[id] }, []string{"nfl", "cfl"}) {
		got[o.League] = o
	}
	if o := got["nfl"]; o.Classified != 10 || o.Accepted != 6 || o.Rejected != 3 || o.Ambiguous != 1 || o.Status != IngestRunPartial {
		t.Errorf("nfl = %+v", o)
	}
	if o := got["cfl"]; o.Classified != 14 || o.Accepted != 10 || o.Rejected != 3 || o.Ambiguous != 1 || o.Status != IngestRunOK {
		t.Errorf("cfl = %+v", o)
	}
}
