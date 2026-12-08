package runner

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestExportRecordsRankHistory (#29): export records the published ranking
// in the story repository's history; a dry run only reads it.
func TestExportRecordsRankHistory(t *testing.T) {
	r, _, cfg := storyPageFailureRunner(t, 0.5)
	repo, err := r.newRepository(cfg.Storage())
	require.NoError(t, err)
	history := repo.(*storage.MemoryRepository)

	dry := r.RunExport(context.Background(), true, cfg.DataDir, "homepage.json", cfg.HugoContentDir)
	assert.True(t, dry.SnapshotResult.Trends.Enabled)
	assert.Equal(t, 0, history.Len(), "a dry run must not record history")

	live := r.RunExport(context.Background(), false, cfg.DataDir, "homepage.json", cfg.HugoContentDir)
	assert.True(t, live.SnapshotResult.Trends.Recorded)
	assert.Equal(t, 1, history.Len())
}

// historyErrorRepo is a story repository whose ranking history is down.
type historyErrorRepo struct{ *storage.MemoryRepository }

func (historyErrorRepo) SaveRankObservation(context.Context, domain.RankObservation, time.Time) error {
	return errors.New("history table unavailable")
}

func (historyErrorRepo) LoadRankObservations(context.Context, time.Time, time.Time) ([]domain.RankObservation, error) {
	return nil, errors.New("history table unavailable")
}

func (historyErrorRepo) LoadRankObservationsFor(context.Context, time.Time, time.Time, []string) ([]domain.RankObservation, error) {
	return nil, errors.New("history table unavailable")
}

// TestExportRankHistoryFailureWarns (#29): a ranking history failure is a
// warning; the export still succeeds.
func TestExportRankHistoryFailureWarns(t *testing.T) {
	r, errOut, cfg := storyPageFailureRunner(t, 0.5)
	inner, err := r.newRepository(cfg.Storage())
	require.NoError(t, err)
	r.newRepository = func(config.StorageConfig) (domain.Repository, error) {
		return historyErrorRepo{inner.(*storage.MemoryRepository)}, nil
	}
	r.err = errOut

	result := r.RunExport(context.Background(), false, cfg.DataDir, "homepage.json", cfg.HugoContentDir)
	require.NoError(t, result.Error)
	assert.Equal(t, 0, result.ExitCode)
	assert.Contains(t, errOut.String(), "load ranking history")
	assert.Contains(t, errOut.String(), "record ranking history")
}
