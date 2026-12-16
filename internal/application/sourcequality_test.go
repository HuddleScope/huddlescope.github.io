package application

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// qualityFetcher is a FeedFetcher that also reports HTTP status and fetch
// diagnostics (issue #27).
type qualityFetcher struct {
	entries []domain.FeedEntry
	err     error
	status  int
	diag    domain.FetchDiagnostics
	// mu guards calls: ingest fetches run through a bounded pool
	// (issue #581), so a double that counts calls is written concurrently.
	mu    sync.Mutex
	calls int
}

func (f *qualityFetcher) Fetch(context.Context, string) ([]domain.FeedEntry, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	return f.entries, f.err
}

// callCount reports how many times this fetcher was asked for a feed.
func (f *qualityFetcher) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}
func (f *qualityFetcher) LastHTTPStatus() int                           { return f.status }
func (f *qualityFetcher) LastFetchDiagnostics() domain.FetchDiagnostics { return f.diag }

func qualityApp(t *testing.T, fetchers map[string]*qualityFetcher, sources []domain.FeedSource, opts ...Option) *Application {
	t.Helper()
	registry, err := domain.NewFeedRegistry(sources...)
	if err != nil {
		t.Fatal(err)
	}
	fm := make(map[string]domain.FeedFetcher, len(fetchers))
	for id, f := range fetchers {
		fm[id] = f
	}
	base := []Option{
		WithRepository(storage.NewMemoryRepository()),
		WithRegistry(registry),
		WithFetcherMap(fm),
		WithLookback(72 * time.Hour),
		WithClusterer(domain.NewClusterer()),
		WithScorer(domain.NewScorer()),
		// Issue #334: every source is gated; pass
		// WithRelevanceClassifier(nil) to test a missing ruleset.
		withTestGate(t),
	}
	return New(append(base, opts...)...)
}

func TestPipeline_SourceQualitySignals(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	ok := &qualityFetcher{
		status: 200,
		diag:   domain.FetchDiagnostics{Malformed: 2},
		entries: []domain.FeedEntry{{
			Title: "Bills sign a new kicker", Source: "ok", PublishedAt: now.Add(-time.Hour),
			URL: "https://ok.example/1", GUID: "1",
		}},
	}
	unchanged := &qualityFetcher{status: 304, diag: domain.FetchDiagnostics{NotModified: true}}
	down := &qualityFetcher{status: 503, err: errors.New("request failed with status 503")}
	sources := []domain.FeedSource{
		{ID: "ok", URL: "https://ok.example/rss", Enabled: true, Admission: domain.AdmissionNFLDedicated},
		{ID: "unchanged", URL: "https://u.example/rss", Enabled: true},
		{ID: "down", URL: "https://d.example/rss", Enabled: true},
		{ID: "off", URL: "https://off.example/rss", Enabled: false},
	}
	app := qualityApp(t, map[string]*qualityFetcher{"ok": ok, "unchanged": unchanged, "down": down}, sources,
		WithSourceHealth(nil, nil))

	rec := app.RunPipeline(context.Background(), now)

	byID := map[string]domain.SourceRunStatus{}
	for _, s := range rec.Sources {
		byID[s.SourceID] = s
	}
	if s := byID["ok"]; s.CheckedAt == nil || s.SucceededAt == nil || s.Malformed != 2 || s.HTTPStatus != 200 {
		t.Errorf("ok source signals wrong: %+v", s)
	}
	if s := byID["unchanged"]; !s.NotModified || s.CheckedAt == nil {
		t.Errorf("304 not recorded: %+v", s)
	}
	if s := byID["down"]; s.CheckedAt == nil || s.SucceededAt != nil || len(s.Errors) == 0 {
		t.Errorf("failed source must be checked, not succeeded: %+v", s)
	}

	states := app.SourceHealth()
	if states["ok"].MalformedLast != 2 || states["ok"].LastNewItemsAt == nil {
		t.Errorf("ok state: %+v", states["ok"])
	}
	if states["unchanged"].ConsecutiveNotModified != 1 {
		t.Errorf("unchanged state: %+v", states["unchanged"])
	}
	if states["down"].ConsecutiveFailures != 1 || states["down"].LastSuccessAt != nil {
		t.Errorf("down state: %+v", states["down"])
	}
	if _, ok := states["off"]; ok {
		t.Error("a disabled source is never fetched, so it has no state")
	}

	fh := app.BuildFeedHealth(rec, now)
	if len(fh.Sources) != 4 {
		t.Fatalf("every configured source must be listed, got %d", len(fh.Sources))
	}
	diag := map[string]domain.SourceDiagnosis{}
	for _, f := range fh.Sources {
		diag[f.SourceID] = f.Diagnosis
	}
	if diag["ok"] != domain.DiagnosisDegraded || diag["unchanged"] != domain.DiagnosisQuiet ||
		diag["down"] != domain.DiagnosisOutage || diag["off"] != domain.DiagnosisDisabled {
		t.Errorf("diagnoses = %v", diag)
	}
	if fh.Summary.Failed != 1 || fh.Summary.Disabled != 1 || fh.Summary.Outages != 1 || fh.Summary.Processed != 3 {
		t.Errorf("summary = %+v", fh.Summary)
	}
	if err := fh.Validate(); err != nil {
		t.Errorf("feed health must validate: %v", err)
	}
}

func TestPipeline_BackoffSkipsSourceWithoutFetching(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	until := now.Add(time.Hour)
	last := now.Add(-time.Hour)
	down := &qualityFetcher{err: errors.New("authentication failed: 403")}
	sources := []domain.FeedSource{{ID: "down", URL: "https://d.example/rss", Enabled: true}}
	prev := map[string]domain.SourceHealthState{"down": {
		SourceID: "down", LastRunID: "old", LastAttemptAt: &last, ConsecutiveFailures: 3, Recent: "fff", BackoffUntil: &until,
	}}
	app := qualityApp(t, map[string]*qualityFetcher{"down": down}, sources, WithSourceHealth(prev, nil))

	rec := app.RunPipeline(context.Background(), now)

	if down.callCount() != 0 {
		t.Fatalf("a source in backoff must not be fetched (%d calls)", down.callCount())
	}
	if len(rec.Sources) != 1 || rec.Sources[0].BackoffUntil == nil || !rec.Sources[0].BackoffUntil.Equal(until) {
		t.Fatalf("skip not recorded: %+v", rec.Sources)
	}
	st := app.SourceHealth()["down"]
	if st.ConsecutiveFailures != 3 || st.Recent != "fff" || !st.BackoffUntil.Equal(until) {
		t.Fatalf("a skip must not change the failure history: %+v", st)
	}
	if prev["down"].LastRunID != "old" {
		t.Fatal("WithSourceHealth must copy the input map")
	}

	fh := app.BuildFeedHealth(rec, now)
	if f := fh.Sources[0]; f.Status != domain.FeedStatusNotChecked || f.Diagnosis != domain.DiagnosisBackingOff || f.LastChecked != nil {
		t.Fatalf("backed-off feed row: %+v", f)
	}
	if fh.Summary.BackingOff != 1 || fh.Summary.Processed != 0 {
		t.Fatalf("summary = %+v", fh.Summary)
	}

	// Once the backoff expires the source is fetched again.
	app2 := qualityApp(t, map[string]*qualityFetcher{"down": down}, sources, WithSourceHealth(app.SourceHealth(), nil))
	app2.RunPipeline(context.Background(), until)
	if down.callCount() != 1 {
		t.Fatalf("expired backoff must allow a fetch (%d calls)", down.callCount())
	}
}

func TestSourceHealth_DisabledWithoutOption(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	f := &qualityFetcher{err: errors.New("boom")}
	app := qualityApp(t, map[string]*qualityFetcher{"a": f}, []domain.FeedSource{{ID: "a", URL: "https://a.example", Enabled: true}})
	rec := app.RunPipeline(context.Background(), now)
	if app.SourceHealth() != nil {
		t.Fatal("no state is kept without WithSourceHealth")
	}
	// Diagnostics still come from the run alone.
	fh := app.BuildFeedHealth(rec, now)
	if fh.Sources[0].Diagnosis != domain.DiagnosisOutage || fh.Sources[0].Status != domain.FeedStatusFailed {
		t.Fatalf("run-local diagnosis: %+v", fh.Sources[0])
	}
	if p := app.HealthPolicy("a"); p != domain.DefaultSourceHealthPolicy() {
		t.Fatalf("default policy expected, got %+v", p)
	}
}

func TestWithSourceHealth_PolicyResolver(t *testing.T) {
	custom := domain.DefaultSourceHealthPolicy()
	custom.BackoffAfter = 1
	app := New(WithSourceHealth(map[string]domain.SourceHealthState{}, func(id string) domain.SourceHealthPolicy {
		if id == "x" {
			return custom
		}
		return domain.DefaultSourceHealthPolicy()
	}))
	if app.HealthPolicy("x").BackoffAfter != 1 || app.HealthPolicy("y").BackoffAfter != 3 {
		t.Fatal("per-source policy resolver not used")
	}
	if app.SourceHealth() == nil {
		t.Fatal("an empty initial state still enables tracking")
	}
}
