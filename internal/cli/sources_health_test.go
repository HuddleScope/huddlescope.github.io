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

// healthRunRepo is a fakeIngestRunRepo that also stores feed quality.
type healthRunRepo struct {
	fakeIngestRunRepo
	states  map[string]domain.SourceHealthState
	loadErr error
}

func (h *healthRunRepo) LoadSourceHealth(context.Context) (map[string]domain.SourceHealthState, error) {
	return h.states, h.loadErr
}
func (h *healthRunRepo) SaveSourceHealth(context.Context, []domain.SourceHealthState) error {
	return nil
}

func sourcesHealthConfig() config.Config {
	return config.Config{StorageBackend: "turso", Sources: []config.Source{
		{ID: "up", URL: "https://up.example/rss", Enabled: true},
		{ID: "down", URL: "https://down.example/rss", Enabled: true},
		{ID: "quiet", URL: "https://quiet.example/rss", Enabled: true},
		{ID: "off", URL: "https://off.example/rss", Enabled: false},
		{ID: "never", URL: "https://never.example/rss", Enabled: true},
	}}
}

func TestIngestSources(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) *time.Time { v := now.Add(-d); return &v }
	until := now.Add(time.Hour)
	repo := &healthRunRepo{states: map[string]domain.SourceHealthState{
		"up":   {SourceID: "up", LastAttemptAt: ago(time.Hour), LastSuccessAt: ago(time.Hour), LastNewItemsAt: ago(time.Hour), Recent: "fooo"},
		"down": {SourceID: "down", LastAttemptAt: ago(time.Hour), ConsecutiveFailures: 3, Recent: "fff", BackoffUntil: &until, LastError: "status 403", LastHTTPStatus: 403},
		"quiet": {SourceID: "quiet", LastAttemptAt: ago(time.Hour), LastSuccessAt: ago(time.Hour),
			LastNewItemsAt: ago(10 * 24 * time.Hour), Recent: "o"},
	}}
	d := depsWithRuns(sourcesHealthConfig(), repo, now)

	stdout, _, err := execIngest(t, d, "sources", "--output", "json")
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Sources []sourceDiagnosticsJSON `json:"sources"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	got := map[string]sourceDiagnosticsJSON{}
	for _, r := range payload.Sources {
		got[r.SourceID] = r
	}
	want := map[string]string{"up": "healthy", "down": "backing_off", "quiet": "quiet", "off": "disabled", "never": "unknown"}
	for id, diag := range want {
		if got[id].Diagnosis != diag {
			t.Errorf("%s: diagnosis %q, want %q", id, got[id].Diagnosis, diag)
		}
	}
	if got["up"].FailureRate != 0.25 || got["up"].Attempts != 4 {
		t.Errorf("up failure rate: %+v", got["up"])
	}
	if got["down"].BackoffUntil == nil || got["down"].LastError != "status 403" || got["down"].LastHTTPStatus != 403 {
		t.Errorf("down row: %+v", got["down"])
	}
	if got["never"].LastAttemptAt != nil {
		t.Errorf("never-attempted source must have no timestamps")
	}
	if !repo.closed {
		t.Error("repository must be closed")
	}

	text, _, err := execIngest(t, d, "sources")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"SOURCE", "DIAGNOSIS", "backing_off", "quiet", "25% (4)", until.Format(time.RFC3339)} {
		if !strings.Contains(text, s) {
			t.Errorf("text output missing %q:\n%s", s, text)
		}
	}
}

func TestIngestSources_Errors(t *testing.T) {
	now := time.Now()
	// A repository without feed quality support.
	d := depsWithRuns(sourcesHealthConfig(), &fakeIngestRunRepo{}, now)
	if _, _, err := execIngest(t, d, "sources"); err == nil || !strings.Contains(err.Error(), "does not record feed quality") {
		t.Fatalf("want unsupported error, got %v", err)
	}
	// A load failure exits non-zero without a verdict.
	d = depsWithRuns(sourcesHealthConfig(), &healthRunRepo{loadErr: errors.New("db down")}, now)
	stdout, _, err := execIngest(t, d, "sources")
	if err == nil || stdout != "" {
		t.Fatalf("want error and no output, got %v / %q", err, stdout)
	}
	// The memory backend is rejected like 'ingest status'.
	cfg := sourcesHealthConfig()
	cfg.StorageBackend = "memory"
	d = depsWithRuns(cfg, &healthRunRepo{}, now)
	if _, _, err := execIngest(t, d, "sources"); err == nil {
		t.Fatal("memory backend must be rejected")
	}
}
