package domain

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// Issue #310 (ML-05): league-aware feed registration and health.

func TestNormalizeEndpoint(t *testing.T) {
	same := []string{
		"https://Feeds.Example.com/nfl/",
		"https://feeds.example.com:443/nfl",
		"HTTPS://feeds.example.com/nfl#top",
		"https://feeds.example.com/nfl//",
	}
	want := NormalizeEndpoint(same[0])
	for _, u := range same[1:] {
		if got := NormalizeEndpoint(u); got != want {
			t.Errorf("NormalizeEndpoint(%q) = %q, want %q", u, got, want)
		}
	}
	if NormalizeEndpoint("https://x.example/rss?tags=nfl") == NormalizeEndpoint("https://x.example/rss?tags=cfl") {
		t.Error("the query selects the feed and must be kept")
	}
	if NormalizeEndpoint("http://x.example/rss") == NormalizeEndpoint("https://x.example/rss") {
		t.Error("the scheme is part of the endpoint")
	}
}

func TestDuplicateEndpoints(t *testing.T) {
	dups := DuplicateEndpoints([]FeedSource{
		{ID: "a", URL: "https://x.example/rss"},
		{ID: "b", URL: "https://X.example/rss/"},
		{ID: "c", URL: "https://y.example/rss"},
	})
	if len(dups) != 1 || !strings.Contains(dups[0], "sources a, b") {
		t.Fatalf("DuplicateEndpoints = %v", dups)
	}
}

func TestFeedSource_CoversAndPriorityFor(t *testing.T) {
	wire := FeedSource{ID: "wire", Priority: 9, Leagues: []string{"nfl", "cfl"}, LeaguePriority: map[string]int{"cfl": 1}}
	if !wire.Covers(nil) || !wire.Covers([]string{"cfl"}) || wire.Covers([]string{"ncaa-fbs"}) {
		t.Error("Covers mismatch")
	}
	if got := wire.PriorityFor([]string{"nfl"}); got != 9 {
		t.Errorf("PriorityFor(nfl) = %d, want the default priority 9", got)
	}
	if got := wire.PriorityFor([]string{"cfl"}); got != 1 {
		t.Errorf("PriorityFor(cfl) = %d, want 1", got)
	}
	if got := wire.PriorityFor(nil); got != 1 {
		t.Errorf("PriorityFor(all) = %d, want the best league priority 1", got)
	}
	selected := SelectSources([]FeedSource{wire, {ID: "nfl-only", Priority: 2, Leagues: []string{"nfl"}}}, []string{"cfl"})
	if len(selected) != 1 || selected[0].ID != "wire" || selected[0].Priority != 1 {
		t.Errorf("SelectSources(cfl) = %+v", selected)
	}
	if wire.Priority != 9 {
		t.Error("SelectSources must not modify its input")
	}
}

func TestFeedSource_ValidateRegistration(t *testing.T) {
	base := FeedSource{ID: "a", URL: "https://a.example/rss", Leagues: []string{"nfl"}}
	for name, mutate := range map[string]func(*FeedSource){
		"bad scope":           func(f *FeedSource) { f.Scope = "partial" },
		"bad language":        func(f *FeedSource) { f.Language = "english" },
		"foreign league prio": func(f *FeedSource) { f.LeaguePriority = map[string]int{"cfl": 1} },
		"negative prio":       func(f *FeedSource) { f.LeaguePriority = map[string]int{"nfl": -1} },
	} {
		fs := base
		mutate(&fs)
		if err := fs.Validate(); err == nil {
			t.Errorf("%s: Validate accepted %+v", name, fs)
		}
	}
	ok := base
	ok.Scope, ok.Language, ok.LeaguePriority = ScopeDedicated, "fr-CA", map[string]int{"nfl": 0}
	if err := ok.Validate(); err != nil {
		t.Errorf("valid registration rejected: %v", err)
	}
}

func TestCompetitionRegistry_OffSeason(t *testing.T) {
	reg, err := NewCompetitionRegistry([]string{"nfl"},
		Competition{ID: "nfl", Name: "NFL", Kind: CompetitionLeague, Enabled: true},
		Competition{ID: "cfl", Name: "CFL", Kind: CompetitionLeague, Enabled: true, SeasonMonths: []int{6, 7, 8, 9, 10, 11}},
		Competition{ID: "fbs", Name: "FBS", Kind: CompetitionLeague, Enabled: true, SeasonMonths: []int{8, 9, 10, 11, 12, 1}},
	)
	if err != nil {
		t.Fatal(err)
	}
	march := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	july := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	if !reg.InSeason("nfl", march) {
		t.Error("a league without season_months is always in season")
	}
	if reg.InSeason("cfl", march) || !reg.InSeason("cfl", july) {
		t.Error("CFL season months ignored")
	}
	if !reg.OffSeason([]string{"cfl", "fbs"}, march) {
		t.Error("CFL and FBS are both off-season in March")
	}
	if reg.OffSeason([]string{"cfl", "fbs"}, july) || reg.OffSeason([]string{"nfl", "cfl"}, march) || reg.OffSeason(nil, march) {
		t.Error("a source with one league in season is not off-season")
	}

	for _, bad := range []Competition{
		{ID: "x", Name: "X", Kind: CompetitionLeague, Enabled: true, SeasonMonths: []int{13}},
		{ID: "x", Name: "X", Kind: CompetitionLeague, Enabled: true, SeasonMonths: []int{5, 5}},
	} {
		if _, err := NewCompetitionRegistry([]string{"x"}, bad); err == nil {
			t.Errorf("season months %v accepted", bad.SeasonMonths)
		}
	}
}

func TestDiagnoseSourceInSeason_OffSeasonIsNotAnError(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	p := DefaultSourceHealthPolicy()
	attempt := now.Add(-time.Hour)
	old := now.Add(-30 * 24 * time.Hour)
	quiet := &SourceHealthState{SourceID: "cfl", LastAttemptAt: &attempt, LastSuccessAt: &attempt, LastNewItemsAt: &old}
	if got := DiagnoseSourceInSeason(true, quiet, p, now, true); got != DiagnosisOffSeason {
		t.Errorf("quiet off-season source = %s, want off_season", got)
	}
	if got := DiagnoseSourceInSeason(true, quiet, p, now, false); got != DiagnosisQuiet {
		t.Errorf("quiet in-season source = %s, want quiet", got)
	}
	failing := &SourceHealthState{SourceID: "cfl", LastAttemptAt: &attempt, ConsecutiveFailures: 1, LastNewItemsAt: &old}
	if got := DiagnoseSourceInSeason(true, failing, p, now, true); got != DiagnosisOutage {
		t.Errorf("failing off-season source = %s, want outage (the calendar never excuses errors)", got)
	}
}

func TestSummarizeLeagueHealth(t *testing.T) {
	cases := []struct {
		name      string
		active    bool
		offSeason bool
		diags     []SourceDiagnosis
		want      LeagueHealthVerdict
	}{
		{"disabled league", false, false, []SourceDiagnosis{DiagnosisDisabled}, LeagueDisabled},
		{"only disabled sources", true, false, []SourceDiagnosis{DiagnosisDisabled}, LeagueNoSources},
		{"never attempted", true, false, []SourceDiagnosis{DiagnosisUnknown}, LeagueUnknown},
		{"all failing", true, false, []SourceDiagnosis{DiagnosisOutage, DiagnosisBackingOff, DiagnosisDisabled}, LeagueOutage},
		{"some failing", true, false, []SourceDiagnosis{DiagnosisOutage, DiagnosisHealthy}, LeagueDegraded},
		{"off-season quiet", true, true, []SourceDiagnosis{DiagnosisOffSeason, DiagnosisQuiet}, LeagueOffSeason},
		{"quiet", true, false, []SourceDiagnosis{DiagnosisQuiet, DiagnosisFiltered}, LeagueQuiet},
		{"healthy", true, false, []SourceDiagnosis{DiagnosisHealthy, DiagnosisQuiet, DiagnosisDisabled}, LeagueHealthy},
	}
	for _, tc := range cases {
		h := SummarizeLeagueHealth("l", tc.active, tc.offSeason, tc.diags)
		if h.Verdict != tc.want {
			t.Errorf("%s: verdict = %s, want %s", tc.name, h.Verdict, tc.want)
		}
	}
	h := SummarizeLeagueHealth("nfl", true, false, []SourceDiagnosis{DiagnosisHealthy, DiagnosisDisabled, DiagnosisHealthy})
	if want := map[SourceDiagnosis]int{DiagnosisHealthy: 2, DiagnosisDisabled: 1}; !reflect.DeepEqual(h.Sources, want) {
		t.Errorf("counts = %v, want %v (disabled sources stay visible)", h.Sources, want)
	}
}

func TestValidLanguageTag(t *testing.T) {
	for _, ok := range []string{"en", "en-CA", "fr-CA", "es-419", "pt-BR"} {
		if !ValidLanguageTag(ok) {
			t.Errorf("%q rejected", ok)
		}
	}
	for _, bad := range []string{"", "EN", "english", "en_CA", "e"} {
		if ValidLanguageTag(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}
