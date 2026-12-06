package cli

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #317 (ML-12): per-league freshness and the competition catalog in
// `ingest status`.

// historyRunRepo is a run repository that also lists recent runs.
type historyRunRepo struct {
	fakeIngestRunRepo
	runs []domain.IngestRun
	err  error
}

func (h *historyRunRepo) RecentRuns(context.Context, int) ([]domain.IngestRun, error) {
	return h.runs, h.err
}

func statusLeagueRuns(now time.Time) []domain.IngestRun {
	at := func(d time.Duration) *time.Time { v := now.Add(-d); return &v }
	return []domain.IngestRun{
		{RunID: "latest", Status: domain.IngestRunPartial, StartedAt: now.Add(-11 * time.Minute), FinishedAt: at(10 * time.Minute),
			CompetitionRuleset: "3", CatalogDigest: "old",
			Leagues: []domain.LeagueRunOutcome{
				{League: "nfl", Status: domain.IngestRunOK, SourcesChecked: 1, SourcesSucceeded: 1, Classified: 20, Accepted: 18, Rejected: 1, Ambiguous: 1},
				{League: "cfl", Status: domain.IngestRunFailed, SourcesChecked: 1},
			}},
		{RunID: "older", Status: domain.IngestRunOK, StartedAt: now.Add(-3 * time.Hour), FinishedAt: at(3 * time.Hour),
			Leagues: []domain.LeagueRunOutcome{{League: "cfl", Status: domain.IngestRunOK, SourcesChecked: 1, SourcesSucceeded: 1}}},
	}
}

func TestIngestStatus_LeagueFreshnessJSON(t *testing.T) {
	now := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
	runs := statusLeagueRuns(now)
	repo := &historyRunRepo{fakeIngestRunRepo: fakeIngestRunRepo{lastAttempt: &runs[0], lastSuccess: &runs[0]}, runs: runs}
	d := depsWithRuns(leagueHealthConfig(t), repo, now)

	stdout, _, err := execIngest(t, d, "status", "--output", "json")
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Catalog     catalogJSON              `json:"catalog"`
		Leagues     []domain.LeagueFreshness `json:"league_freshness"`
		LastAttempt map[string]any           `json:"last_attempt"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	states := map[string]domain.LeagueFreshnessState{}
	for _, h := range payload.Leagues {
		states[h.League] = h.State
	}
	want := map[string]domain.LeagueFreshnessState{
		"nfl": domain.LeagueFresh, "cfl": domain.LeagueFailing, "ufl": domain.LeagueNever, "xfl": domain.LeagueInactive,
	}
	for l, st := range want {
		if states[l] != st {
			t.Errorf("%s = %s, want %s (%s)", l, states[l], st, stdout)
		}
	}
	if payload.LastAttempt["catalog_digest"] != "old" || payload.LastAttempt["competition_ruleset"] != "3" {
		t.Errorf("last attempt catalog = %v", payload.LastAttempt)
	}
	// Without a competition ruleset, no catalog is configured.
	if payload.Catalog != (catalogJSON{}) {
		t.Errorf("catalog = %+v", payload.Catalog)
	}

	// --stale-after: the NFL refreshed 10 minutes ago.
	stdout, _, err = execIngest(t, d, "status", "--output", "json", "--stale-after", "5m", "--league", "nfl")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Leagues) != 1 || payload.Leagues[0].State != domain.LeagueStale {
		t.Errorf("stale-after 5m = %+v", payload.Leagues)
	}
	if _, _, err := execIngest(t, d, "status", "--stale-after", "soon"); err == nil {
		t.Error("an invalid --stale-after must fail")
	}
}

func TestIngestStatus_LeagueFreshnessText(t *testing.T) {
	now := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
	runs := statusLeagueRuns(now)
	cfg := leagueHealthConfig(t)
	cfg.Relevance = &domain.RelevanceRules{Version: "r1", NFLTerms: []string{"nfl"}}
	cfg.CompetitionRules = &domain.CompetitionRules{Version: "4", RelevanceLeague: "nfl",
		Competitions: []domain.CompetitionTermSet{{ID: "cfl", Terms: []string{"cfl"}}}}
	repo := &historyRunRepo{fakeIngestRunRepo: fakeIngestRunRepo{lastAttempt: &runs[0], lastSuccess: &runs[0]}, runs: runs}

	stdout, _, err := execIngest(t, depsWithRuns(cfg, repo, now), "status")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Catalog:       competition_ruleset=4 catalog_digest=",
		"(last attempt ran with competition_ruleset=3 catalog_digest=old)",
		"League freshness:",
		"  nfl: state=fresh sources_configured=1 last_success=2026-10-15T11:50:00Z age=10m0s last_attempt=ok sources=1/1 accepted=18 rejected=1 ambiguous=1",
		"  cfl: state=failing sources_configured=1 last_success=2026-10-15T09:00:00Z age=3h0m0s last_attempt=failed sources=0/1",
		"  ufl: state=never sources_configured=1\n",
		"  xfl: state=inactive sources_configured=0\n", // its sources are not polled while it is disabled
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("status misses %q:\n%s", want, stdout)
		}
	}

	// A broken ruleset is an error, not a silent empty catalog.
	cfg.CompetitionRules = &domain.CompetitionRules{Version: "4", RelevanceLeague: "nfl",
		Competitions: []domain.CompetitionTermSet{{ID: "nope", Terms: []string{"x"}}}}
	if _, _, err := execIngest(t, depsWithRuns(cfg, repo, now), "status"); err == nil {
		t.Error("an invalid competition ruleset must fail")
	}
}

func TestIngestStatus_LeagueFreshnessErrors(t *testing.T) {
	now := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
	runs := statusLeagueRuns(now)
	repo := &historyRunRepo{fakeIngestRunRepo: fakeIngestRunRepo{lastAttempt: &runs[0]}, err: errors.New("db down")}
	if _, _, err := execIngest(t, depsWithRuns(leagueHealthConfig(t), repo, now), "status"); err == nil || !strings.Contains(err.Error(), "recent runs") {
		t.Fatalf("a history failure must fail closed, got %v", err)
	}
	// Legacy single-league mode: no league report.
	plain := &historyRunRepo{fakeIngestRunRepo: fakeIngestRunRepo{lastAttempt: &runs[0]}, runs: runs}
	stdout, _, err := execIngest(t, depsWithRuns(config.Config{StorageBackend: "turso"}, plain, now), "status")
	if err != nil || strings.Contains(stdout, "League freshness") || strings.Contains(stdout, "Catalog:") {
		t.Fatalf("legacy status = %q, %v", stdout, err)
	}
}
