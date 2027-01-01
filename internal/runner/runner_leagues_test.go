package runner

import (
	"bytes"
	"context"
	"os"
	"sync"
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

// fetchCallMu guards the per-test fetch counters shared by the fetcher doubles
// below. Ingest now fetches its enabled sources through a bounded pool
// (issue #581), so a double that counts calls is written from several
// goroutines. One mutex for the package is enough and cheapest: the counters
// are only read back after a cycle has finished.
var fetchCallMu sync.Mutex

// emptyFetcher succeeds with no entries and counts its calls per source.
type emptyFetcher struct {
	id    string
	calls map[string]int
}

func (f emptyFetcher) Fetch(context.Context, string) ([]domain.FeedEntry, error) {
	fetchCallMu.Lock()
	f.calls[f.id]++
	fetchCallMu.Unlock()
	return nil, nil
}

func leagueTestConfig(t *testing.T) config.Config {
	t.Helper()
	cfg := exportTestConfig(t, "true", "dev")
	reg, err := domain.NewCompetitionRegistry([]string{"nfl"},
		domain.Competition{ID: "nfl", Name: "NFL", Kind: domain.CompetitionLeague, Enabled: true},
		domain.Competition{ID: "cfl", Name: "CFL", Kind: domain.CompetitionLeague, Enabled: true},
		domain.Competition{ID: "xfl", Name: "XFL", Kind: domain.CompetitionLeague, Enabled: false},
	)
	require.NoError(t, err)
	cfg.Competitions = reg
	cfg.Relevance = &domain.RelevanceRules{Version: "test", NFLTerms: []string{"nfl"}}
	cfg.Sources = []config.Source{
		{ID: "nfl-wire", Name: "NFL", URL: "https://nfl.example/rss", Enabled: true, Leagues: []string{"nfl"}},
		{ID: "cfl-wire", Name: "CFL", URL: "https://cfl.example/rss", Enabled: true, Leagues: []string{"cfl"}},
		{ID: "both", Name: "Both", URL: "https://both.example/rss", Enabled: true, Leagues: []string{"nfl", "cfl"}},
	}
	return cfg
}

func leagueTestRunner(cfg config.Config, repo domain.IngestRunRepository, calls map[string]int, errOut *bytes.Buffer) *Runner {
	return leagueTestRunnerAt(cfg, repo, calls, errOut, time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC))
}

// leagueTestRunnerAt builds a runner pinned to an explicit clock. Tests that
// run RunIngestLeagues more than once against one ingest-run repository must
// pass an ADVANCING clock: the repositories order runs by
// max(StartedAt, FinishedAt), and a pinned clock ties every run, leaving
// LastAttempt to resolve the tie by run-ID order (random UUIDs) — the same
// hazard degradation_test.go documents for the budget-skip cycle.
func leagueTestRunnerAt(cfg config.Config, repo domain.IngestRunRepository, calls map[string]int, errOut *bytes.Buffer, now time.Time) *Runner {
	return NewRunner(
		WithOutput(&bytes.Buffer{}),
		WithErrorOutput(errOut),
		WithLoadConfig(func(string, config.Overrides) (config.Config, error) { return cfg, nil }),
		WithNewRepository(func(config.StorageConfig) (domain.Repository, error) { return storage.NewMemoryRepository(), nil }),
		WithNewIngestRunRepo(func(config.StorageConfig) (domain.IngestRunRepository, error) { return repo, nil }),
		WithNewApp(func(opts []application.Option) *application.Application { return application.New(opts...) }),
		WithNewPublisher(func() *publish.LogPublisher { return publish.NewLogPublisher() }),
		WithNewFetcher(func(src domain.FeedSource, _ ...rss.Option) domain.FeedFetcher {
			return emptyFetcher{id: src.ID, calls: calls}
		}),
		WithNow(func() time.Time { return now }),
	)
}

// TestRunIngestLeagues_SelectiveRunIsNotAFullRefresh (issue #310): a
// --league run polls only the selected leagues' sources (each once),
// records its scope, publishes no site-wide heartbeat, and never becomes
// the last successful ingest the freshness checks rely on.
func TestRunIngestLeagues_SelectiveRunIsNotAFullRefresh(t *testing.T) {
	cfg := leagueTestConfig(t)
	repo := storage.NewMemoryIngestRunRepository()
	calls := map[string]int{}
	errOut := &bytes.Buffer{}
	// Advance the clock across the three runs so LastAttempt is deterministic
	// (see leagueTestRunnerAt).
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

	res := leagueTestRunnerAt(cfg, repo, calls, errOut, now).RunIngestLeagues(context.Background(), "primary", 75*time.Minute, true, []string{"cfl"})
	require.NoError(t, res.Error)
	assert.Equal(t, map[string]int{"cfl-wire": 1, "both": 1}, calls, "only the CFL sources are polled, each once")
	assert.Contains(t, errOut.String(), "Selective ingest: leagues cfl")

	last, ok, err := repo.LastAttempt(context.Background())
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, []string{"cfl"}, last.LeagueScope)
	assert.True(t, last.IsSuccess(), "the selective run itself succeeded: %v", last.Status)

	_, ok, err = repo.LastSuccess(context.Background())
	require.NoError(t, err)
	assert.False(t, ok, "a selective run must not count as the last successful ingest")
	_, statErr := os.Stat(cfg.HeartbeatFile)
	assert.True(t, os.IsNotExist(statErr), "a selective run must not publish the site-wide heartbeat")

	// The default (every active league) is a full run.
	now = now.Add(time.Minute)
	res = leagueTestRunnerAt(cfg, repo, calls, errOut, now).RunIngestLeagues(context.Background(), "primary", 75*time.Minute, true, nil)
	require.NoError(t, res.Error)
	assert.Equal(t, map[string]int{"cfl-wire": 2, "both": 2, "nfl-wire": 1}, calls)
	full, ok, err := repo.LastSuccess(context.Background())
	require.NoError(t, err)
	require.True(t, ok)
	assert.Empty(t, full.LeagueScope)
	_, statErr = os.Stat(cfg.HeartbeatFile)
	assert.NoError(t, statErr, "a full run publishes the heartbeat")

	// Naming every active league explicitly is a full run too.
	now = now.Add(time.Minute)
	res = leagueTestRunnerAt(cfg, repo, calls, errOut, now).RunIngestLeagues(context.Background(), "primary", 75*time.Minute, true, []string{"nfl,cfl"})
	require.NoError(t, res.Error)
	last, _, _ = repo.LastAttempt(context.Background())
	assert.Empty(t, last.LeagueScope)
}

func TestRunIngestLeagues_RejectsUnknownAndDisabledLeagues(t *testing.T) {
	cfg := leagueTestConfig(t)
	for _, league := range []string{"xfl", "ufl"} {
		calls := map[string]int{}
		res := leagueTestRunner(cfg, storage.NewMemoryIngestRunRepository(), calls, &bytes.Buffer{}).
			RunIngestLeagues(context.Background(), "primary", 75*time.Minute, true, []string{league})
		require.Error(t, res.Error, league)
		assert.Equal(t, 1, res.ExitCode)
		assert.Empty(t, calls, "nothing is polled for an invalid selection")
	}
}
