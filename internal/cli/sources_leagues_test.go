package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #310: per-league health in `ingest sources` and league scope in
// `ingest status`.

func leagueHealthConfig(t *testing.T) config.Config {
	t.Helper()
	reg, err := domain.NewCompetitionRegistry([]string{"nfl"},
		domain.Competition{ID: "nfl", Name: "NFL", Kind: domain.CompetitionLeague, Enabled: true},
		domain.Competition{ID: "cfl", Name: "CFL", Kind: domain.CompetitionLeague, Enabled: true, SeasonMonths: []int{6, 7, 8, 9, 10, 11}},
		domain.Competition{ID: "ufl", Name: "UFL", Kind: domain.CompetitionLeague, Enabled: true, SeasonMonths: []int{3, 4, 5, 6}},
		domain.Competition{ID: "xfl", Name: "XFL", Kind: domain.CompetitionLeague, Enabled: false},
	)
	if err != nil {
		t.Fatal(err)
	}
	return config.Config{StorageBackend: "turso", Competitions: reg, Sources: []config.Source{
		{ID: "nfl-wire", URL: "https://nfl.example/rss", Enabled: true, Leagues: []string{"nfl"}, Scope: domain.ScopeDedicated},
		{ID: "cfl-down", URL: "https://cfl.example/rss", Enabled: true, Leagues: []string{"cfl"}, Scope: domain.ScopeDedicated},
		{ID: "ufl-quiet", URL: "https://ufl.example/rss", Enabled: true, Leagues: []string{"ufl"}, Scope: domain.ScopeDedicated},
		{ID: "cfl-retired", URL: "https://old.example/rss", Enabled: false, Leagues: []string{"cfl"}},
		{ID: "xfl-site", URL: "https://xfl.example/rss", Enabled: true, Leagues: []string{"xfl"}},
	}}
}

func TestIngestSources_PerLeagueHealth(t *testing.T) {
	// December: the UFL is off-season, the CFL too.
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) *time.Time { v := now.Add(-d); return &v }
	repo := &healthRunRepo{states: map[string]domain.SourceHealthState{
		"nfl-wire":  {SourceID: "nfl-wire", LastAttemptAt: ago(time.Hour), LastSuccessAt: ago(time.Hour), LastNewItemsAt: ago(time.Hour), Recent: "o"},
		"cfl-down":  {SourceID: "cfl-down", LastAttemptAt: ago(time.Hour), ConsecutiveFailures: 2, Recent: "ff", LastNewItemsAt: ago(60 * 24 * time.Hour)},
		"ufl-quiet": {SourceID: "ufl-quiet", LastAttemptAt: ago(time.Hour), LastSuccessAt: ago(time.Hour), LastNewItemsAt: ago(90 * 24 * time.Hour), Recent: "o"},
	}}
	d := depsWithRuns(leagueHealthConfig(t), repo, now)

	stdout, _, err := execIngest(t, d, "sources", "--output", "json")
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Sources []sourceDiagnosticsJSON `json:"sources"`
		Leagues []domain.LeagueHealth   `json:"leagues"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	diag := map[string]string{}
	for _, r := range payload.Sources {
		diag[r.SourceID] = r.Diagnosis
	}
	wantDiag := map[string]string{
		"nfl-wire":    "healthy",
		"cfl-down":    "outage", // off-season never excuses a failure
		"ufl-quiet":   "off_season",
		"cfl-retired": "disabled", // listed although not polled
		"xfl-site":    "disabled", // its only league is disabled
	}
	for id, want := range wantDiag {
		if diag[id] != want {
			t.Errorf("%s diagnosis = %q, want %q", id, diag[id], want)
		}
	}
	verdict := map[string]domain.LeagueHealthVerdict{}
	for _, l := range payload.Leagues {
		verdict[l.League] = l.Verdict
	}
	wantVerdict := map[string]domain.LeagueHealthVerdict{
		"nfl": domain.LeagueHealthy, // unaffected by the CFL outage
		"cfl": domain.LeagueOutage,
		"ufl": domain.LeagueOffSeason,
		"xfl": domain.LeagueDisabled,
	}
	for l, want := range wantVerdict {
		if verdict[l] != want {
			t.Errorf("league %s verdict = %q, want %q", l, verdict[l], want)
		}
	}

	// --league limits sources and leagues.
	stdout, _, err = execIngest(t, d, "sources", "--league", "cfl")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stdout, "nfl-wire") || !strings.Contains(stdout, "cfl-retired") || !strings.Contains(stdout, "LEAGUE") {
		t.Errorf("--league cfl text output:\n%s", stdout)
	}
	if _, _, err := execIngest(t, d, "sources", "--league", "nope"); err == nil {
		t.Error("an unknown league must be rejected")
	}
}

func TestIngestStatus_ShowsLeagueScope(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	fin := now.Add(-time.Minute)
	full := now.Add(-time.Hour)
	repo := &fakeIngestRunRepo{
		lastAttempt: &domain.IngestRun{RunID: "sel", Origin: "local", StartedAt: fin, FinishedAt: &fin, Status: domain.IngestRunPartial,
			LeagueScope: []string{"cfl"},
			Leagues:     []domain.LeagueRunOutcome{{League: "cfl", Status: domain.IngestRunFailed, SourcesChecked: 1}}},
		lastSuccess: &domain.IngestRun{RunID: "full", Origin: "local", StartedAt: full, FinishedAt: &full, Status: domain.IngestRunOK},
	}
	d := depsWithRuns(leagueHealthConfig(t), repo, now)
	stdout, _, err := execIngest(t, d, "status")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"leagues=cfl", "league cfl: status=failed"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("status output missing %q:\n%s", want, stdout)
		}
	}
	stdout, _, err = execIngest(t, d, "status", "--output", "json", "--league", "nfl")
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		LastAttempt map[string]any `json:"last_attempt"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatal(err)
	}
	if scope := payload.LastAttempt["league_scope"].([]any); len(scope) != 1 || scope[0] != "cfl" {
		t.Errorf("league_scope = %v", scope)
	}
	if leagues := payload.LastAttempt["leagues"].([]any); len(leagues) != 0 {
		t.Errorf("--league nfl must filter out the cfl outcome: %v", leagues)
	}
}
