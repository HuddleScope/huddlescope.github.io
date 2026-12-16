// Package runner: feed quality persistence tests (issue #27 / HS-027).
package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/publish"
	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/rss"
	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/application"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// countingFailFetcher always fails and counts its calls.
type countingFailFetcher struct{ calls *int }

func (f countingFailFetcher) Fetch(context.Context, string) ([]domain.FeedEntry, error) {
	// Issue #581: ingest fetches run through a bounded pool.
	fetchCallMu.Lock()
	*f.calls++
	fetchCallMu.Unlock()
	return nil, errors.New("request failed with status 503")
}

// healthStoreRepo is an ingest-run repository whose feed quality store can be
// made to fail.
type healthStoreRepo struct {
	*storage.MemoryIngestRunRepository
	loadErr error
	saved   int
}

func (h *healthStoreRepo) LoadSourceHealth(ctx context.Context) (map[string]domain.SourceHealthState, error) {
	if h.loadErr != nil {
		return nil, h.loadErr
	}
	return h.MemoryIngestRunRepository.LoadSourceHealth(ctx)
}

func (h *healthStoreRepo) SaveSourceHealth(ctx context.Context, s []domain.SourceHealthState) error {
	h.saved++
	return h.MemoryIngestRunRepository.SaveSourceHealth(ctx, s)
}

func sourceHealthRunner(t *testing.T, cfg config.Config, repo domain.IngestRunRepository, calls *int, now *time.Time, errOut *bytes.Buffer) *Runner {
	t.Helper()
	return NewRunner(
		WithOutput(&bytes.Buffer{}),
		WithErrorOutput(errOut),
		WithLoadConfig(func(string, config.Overrides) (config.Config, error) { return cfg, nil }),
		WithNewRepository(func(config.StorageConfig) (domain.Repository, error) { return storage.NewMemoryRepository(), nil }),
		WithNewIngestRunRepo(func(config.StorageConfig) (domain.IngestRunRepository, error) { return repo, nil }),
		WithNewApp(func(opts []application.Option) *application.Application { return application.New(opts...) }),
		WithNewPublisher(func() *publish.LogPublisher { return publish.NewLogPublisher() }),
		WithNewFetcher(func(domain.FeedSource, ...rss.Option) domain.FeedFetcher { return countingFailFetcher{calls: calls} }),
		WithNow(func() time.Time { return *now }),
	)
}

func TestRunIngest_PersistsSourceHealthAndBacksOff(t *testing.T) {
	cfg := exportTestConfig(t, "false", "dev")
	policy := domain.DefaultSourceHealthPolicy()
	policy.BackoffAfter = 1
	cfg.HealthPolicy = &policy
	repo := &healthStoreRepo{MemoryIngestRunRepository: storage.NewMemoryIngestRunRepository()}
	calls := 0
	now := time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC)
	errOut := &bytes.Buffer{}
	r := sourceHealthRunner(t, cfg, repo, &calls, &now, errOut)

	r.RunIngest(context.Background(), "primary", 75*time.Minute, true)
	require.Equal(t, 1, calls, "first run fetches the source")
	states, err := repo.LoadSourceHealth(context.Background())
	require.NoError(t, err)
	st := states["src-1"]
	require.Equal(t, 1, st.ConsecutiveFailures, "the failure is persisted")
	require.NotNil(t, st.BackoffUntil, "one failure triggers backoff with backoff_after=1")

	// Second run inside the backoff window: the source is skipped.
	now = now.Add(10 * time.Minute)
	r.RunIngest(context.Background(), "primary", 75*time.Minute, true)
	assert.Equal(t, 1, calls, "a source backing off must not be fetched")
	states, _ = repo.LoadSourceHealth(context.Background())
	assert.Equal(t, 1, states["src-1"].ConsecutiveFailures, "a skip does not count as a failure")
	assert.Equal(t, 2, repo.saved)

	// After the backoff expires the source is fetched again.
	now = st.BackoffUntil.Add(time.Minute)
	r.RunIngest(context.Background(), "primary", 75*time.Minute, true)
	assert.Equal(t, 2, calls)
	states, _ = repo.LoadSourceHealth(context.Background())
	assert.Equal(t, 2, states["src-1"].ConsecutiveFailures)
	assert.Equal(t, "ff", states["src-1"].Recent)
}

func TestRunIngest_SourceHealthLoadFailureDisablesSave(t *testing.T) {
	cfg := exportTestConfig(t, "false", "dev")
	repo := &healthStoreRepo{MemoryIngestRunRepository: storage.NewMemoryIngestRunRepository(), loadErr: errors.New("db down")}
	calls := 0
	now := time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC)
	errOut := &bytes.Buffer{}
	r := sourceHealthRunner(t, cfg, repo, &calls, &now, errOut)

	r.RunIngest(context.Background(), "primary", 75*time.Minute, true)
	assert.Equal(t, 1, calls, "ingest still runs without the quality state")
	assert.Equal(t, 0, repo.saved, "never overwrite history that could not be read")
	assert.Contains(t, errOut.String(), "feed quality state unavailable")
}

// exportHealthRepo adds a feed quality store to the export fake.
type exportHealthRepo struct {
	exportFakeIngestRunRepo
	states map[string]domain.SourceHealthState
}

func (e *exportHealthRepo) LoadSourceHealth(context.Context) (map[string]domain.SourceHealthState, error) {
	return e.states, nil
}
func (e *exportHealthRepo) SaveSourceHealth(context.Context, []domain.SourceHealthState) error {
	return nil
}

func TestExportSiteData_ListsFeedsFromSourceHealth(t *testing.T) {
	cfg := exportTestConfig(t, "true", "dev")
	cfg.Sources = append(cfg.Sources,
		config.Source{ID: "src-2", Name: "Down Feed", URL: "https://down.invalid/feed.xml", Enabled: true},
		config.Source{ID: "src-off", Name: "Paused", URL: "https://off.invalid/feed.xml", Enabled: false})
	now := time.Date(2024, 1, 15, 11, 0, 0, 0, time.UTC)
	ok := now.Add(-time.Hour)
	run := &domain.IngestRun{RunID: "db-run", StartedAt: now.Add(-5 * time.Minute), FinishedAt: &now,
		Status: domain.IngestRunPartial, SourcesChecked: 2, SourcesSucceeded: 1}
	repo := &exportHealthRepo{
		exportFakeIngestRunRepo: exportFakeIngestRunRepo{lastAttempt: run, lastSuccess: run},
		states: map[string]domain.SourceHealthState{
			"src-1": {SourceID: "src-1", LastAttemptAt: &now, LastSuccessAt: &now, LastNewItemsAt: &now, Recent: "o"},
			"src-2": {SourceID: "src-2", LastAttemptAt: &now, LastSuccessAt: &ok, ConsecutiveFailures: 1, Recent: "of",
				LastHTTPStatus: 503, LastError: "request failed with status 503"},
		},
	}

	r := exportTestRunner(t, cfg, repo)
	result := r.RunExport(context.Background(), false, cfg.DataDir, "homepage.json")
	require.NoError(t, result.Error)

	data, err := os.ReadFile(cfg.FeedsFile) //nolint:gosec
	require.NoError(t, err)
	var fh domain.FeedHealth
	require.NoError(t, json.Unmarshal(data, &fh))
	require.Len(t, fh.Sources, 3, "every configured feed is listed")
	byID := map[string]domain.FeedHealthFeed{}
	for _, f := range fh.Sources {
		byID[f.SourceID] = f
	}
	assert.Equal(t, domain.DiagnosisHealthy, byID["src-1"].Diagnosis)
	assert.Equal(t, domain.FeedStatusHealthy, byID["src-1"].Status)
	assert.Equal(t, domain.DiagnosisOutage, byID["src-2"].Diagnosis)
	assert.Equal(t, domain.FeedStatusFailed, byID["src-2"].Status)
	assert.Equal(t, 0.5, byID["src-2"].FailureRate)
	assert.True(t, byID["src-2"].LastSucceeded.Equal(ok), "last success is independent of the latest attempt")
	assert.Equal(t, domain.DiagnosisDisabled, byID["src-off"].Diagnosis)
	assert.Equal(t, 1, fh.Summary.Outages)
	assert.Equal(t, 3, fh.Summary.Configured)
	assert.False(t, strings.Contains(string(data), "authToken"))
}

// Issue #408 (UX-07): export writes sources.json from the full registry,
// independent of the last run and of HSC_PUBLISH_SITE_DATA; health is only
// joined, and stored health of a removed source never resurrects it.
func TestExport_WritesSourceDirectoryFromRegistry(t *testing.T) {
	cfg := exportTestConfig(t, "false", "dev")
	cfg.Sources = append(cfg.Sources,
		config.Source{ID: "src-2", Name: "Down Feed", Publication: "Down Media", URL: "https://down.invalid/feed.xml", Enabled: true},
		config.Source{ID: "src-new", Name: "New Feed", Publication: "Down Media", URL: "https://down.invalid/new.xml", Enabled: true},
		config.Source{ID: "src-off", Name: "Paused", URL: "https://off.invalid/feed.xml?apiKey=0123456789abcdef0123", Enabled: false})
	now := time.Date(2024, 1, 15, 11, 0, 0, 0, time.UTC)
	repo := &exportHealthRepo{states: map[string]domain.SourceHealthState{
		"src-1":   {SourceID: "src-1", LastAttemptAt: &now, LastSuccessAt: &now, LastNewItemsAt: &now, Recent: "o"},
		"src-2":   {SourceID: "src-2", LastAttemptAt: &now, ConsecutiveFailures: 2, Recent: "ff"},
		"retired": {SourceID: "retired", LastAttemptAt: &now, LastSuccessAt: &now, Recent: "o"},
	}}

	r := exportTestRunner(t, cfg, repo)
	result := r.RunExport(context.Background(), false, cfg.DataDir, "homepage.json")
	require.NoError(t, result.Error)

	data, err := os.ReadFile(cfg.DataDir + "/sources.json") //nolint:gosec
	require.NoError(t, err)
	var dir domain.SourceDirectory
	require.NoError(t, json.Unmarshal(data, &dir))
	require.NoError(t, dir.Validate())
	assert.True(t, dir.HealthAvailable)
	assert.Equal(t, 4, dir.Summary.Feeds)
	assert.Equal(t, 3, dir.Summary.Publishers)
	status := map[string]domain.FeedStatus{}
	for _, p := range dir.Publishers {
		for _, f := range p.Items {
			status[f.ID] = f.Health.Status
		}
	}
	assert.Equal(t, map[string]domain.FeedStatus{
		"src-1": domain.FeedStatusHealthy, "src-2": domain.FeedStatusFailed,
		"src-new": domain.FeedStatusNotChecked, "src-off": domain.FeedStatusDisabled,
	}, status)
	assert.NotContains(t, string(data), "apiKey")
	assert.NotContains(t, string(data), "retired")
	_, err = os.Stat(cfg.FeedsFile)
	assert.True(t, os.IsNotExist(err), "feeds.json stays gated by HSC_PUBLISH_SITE_DATA")
}

func TestExport_SourceDirectoryWithoutHealthStore(t *testing.T) {
	cfg := exportTestConfig(t, "true", "dev")
	cfg.Sources = append(cfg.Sources, config.Source{ID: "src-off", Name: "Paused", URL: "https://off.invalid/feed.xml", Enabled: false})
	r := exportTestRunner(t, cfg, &exportFakeIngestRunRepo{})
	result := r.RunExport(context.Background(), false, cfg.DataDir, "homepage.json")
	require.NoError(t, result.Error)

	data, err := os.ReadFile(cfg.DataDir + "/sources.json") //nolint:gosec
	require.NoError(t, err)
	var dir domain.SourceDirectory
	require.NoError(t, json.Unmarshal(data, &dir))
	assert.False(t, dir.HealthAvailable)
	assert.Equal(t, 2, dir.Summary.Feeds, "every configured feed is listed without any health data")
	assert.Equal(t, 1, dir.Summary.NotChecked)
	assert.Equal(t, 1, dir.Summary.Disabled)
}
