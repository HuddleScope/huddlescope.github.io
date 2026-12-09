// Package runner: story-load budget of the ingest and export commands (issue #428).
package runner

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/rss"
	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// loadCountingRepo counts the story-catalogue loads (full history and
// content window) that reach the repository.
type loadCountingRepo struct {
	*storage.MemoryRepository
	lists  int
	scoped int
}

func (r *loadCountingRepo) List() ([]domain.Story, error) {
	r.lists++
	return r.MemoryRepository.List()
}

func (r *loadCountingRepo) ListScoped(ctx context.Context, scope domain.StoryScope) ([]domain.Story, error) {
	r.scoped++
	return r.MemoryRepository.ListScoped(ctx, scope)
}

// TestIngestRun_PerformsNoStoryLoads: primary, backup (--force) and selective
// ingest persist entries and the run outcome without reading the catalogue.
func TestIngestRun_PerformsNoStoryLoads(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode string
	}{{"primary", "primary"}, {"backup", "backup"}} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := exportTestConfig(t, "false", "dev")
			cfg.Sources = []config.Source{{ID: "src-1", Name: "Test Feed", URL: "https://example.invalid/feed.xml", Enabled: true,
				Admission: domain.AdmissionNFLDedicated, AdmissionReason: "test NFL feed"}}
			cfg.Relevance = &domain.RelevanceRules{Version: "test", NFLTerms: []string{"nfl"}}
			repo := &loadCountingRepo{MemoryRepository: storage.NewMemoryRepository()}
			runs := storage.NewMemoryIngestRunRepository()
			r := exportTestRunner(t, cfg, runs)
			r.newRepository = func(config.StorageConfig) (domain.Repository, error) { return repo, nil }
			// Issue #446: the entry carries the run's pinned clock (the
			// shared fastFetcher dates entries at the real now, which the
			// publication timestamp policy would withhold as future).
			r.newFetcher = func(source domain.FeedSource, _ ...rss.Option) domain.FeedFetcher {
				return fastFetcher{entry: domain.FeedEntry{
					Title:       "Test story",
					Source:      source.ID,
					PublishedAt: time.Date(2024, 1, 15, 11, 0, 0, 0, time.UTC),
					Summary:     "A test summary",
					URL:         "https://example.invalid/story-1",
					GUID:        "guid-1",
				}}
			}

			result := r.RunIngest(context.Background(), tc.mode, 75*time.Minute, true)

			require.NoError(t, result.Error)
			assert.Equal(t, 0, result.ExitCode)
			require.NotNil(t, result.Result)
			assert.True(t, result.Result.Committed, "the ingest outcome is committed")
			assert.Nil(t, result.Result.Homepage, "ingest never builds a homepage")
			assert.Zero(t, repo.lists+repo.scoped, "ingest story loads (List %d, ListScoped %d)", repo.lists, repo.scoped)
			assert.Zero(t, result.StoryReads)
			assert.Contains(t, result.Summary, "Ingest committed successfully")
			stored, err := repo.MemoryRepository.List()
			require.NoError(t, err)
			assert.Len(t, stored, 1, "the fetched entry is persisted")

			last, ok, err := runs.LastSuccess(context.Background())
			require.NoError(t, err)
			require.True(t, ok, "a successful ingest-only run is the last success (freshness)")
			assert.Equal(t, domain.IngestRunOK, last.Status)
		})
	}
}

// TestExportRun_OneCoherentStoryLoad: a live export with site data reads the
// content window once and publishes each story page once.
func TestExportRun_OneCoherentStoryLoad(t *testing.T) {
	cfg := exportTestConfig(t, "true", "dev")
	repo := &loadCountingRepo{MemoryRepository: storage.NewMemoryRepository()}
	_, err := repo.Upsert(domain.Story{ID: "s1", Title: "Chiefs sign a veteran safety", Source: "src-1", Summary: "Summary.",
		URL: "https://example.invalid/s1", PublishedAt: time.Date(2024, 1, 15, 11, 0, 0, 0, time.UTC), Admission: recordedStrict()})
	require.NoError(t, err)

	r := exportTestRunner(t, cfg, &exportFakeIngestRunRepo{})
	r.newRepository = func(config.StorageConfig) (domain.Repository, error) { return repo, nil }

	result := r.RunExport(context.Background(), false, cfg.DataDir, "homepage.json", cfg.HugoContentDir)

	require.NoError(t, result.Error)
	assert.Equal(t, 0, result.ExitCode)
	assert.Equal(t, 1, repo.scoped, "export must read the content window exactly once")
	assert.Zero(t, repo.lists, "export must not read the full history")
	assert.Equal(t, 1, result.StoryReads)
	require.Len(t, result.SnapshotResult.Snapshot.Stories, 1)
	assert.Equal(t, 1, result.StoryPagesResult.PagesBuilt)
	assert.Equal(t, 1, result.StoryPagesResult.PagesPublished)
	_, err = os.Stat(filepath.Join(cfg.DataDir, "homepage.json"))
	assert.NoError(t, err, "homepage.json must be written")
}

// TestExportDryRun_OneCoherentStoryLoad: the preview also reads once.
func TestExportDryRun_OneCoherentStoryLoad(t *testing.T) {
	cfg := exportTestConfig(t, "false", "dev")
	repo := &loadCountingRepo{MemoryRepository: storage.NewMemoryRepository()}
	r := exportTestRunner(t, cfg, &exportFakeIngestRunRepo{})
	r.newRepository = func(config.StorageConfig) (domain.Repository, error) { return repo, nil }

	result := r.RunExport(context.Background(), true, cfg.DataDir, "homepage.json", cfg.HugoContentDir)

	assert.Equal(t, 1, repo.scoped)
	assert.Zero(t, repo.lists)
	assert.Equal(t, 1, result.StoryReads)
}
