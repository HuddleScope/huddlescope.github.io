package application

import (
	"context"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #428: an ingestion-only run performs zero story-catalogue loads and a
// normal export performs exactly one coherent content-window load, with the
// same output as the previous (multi-read) paths.

// countingRepo counts the full-history (List) and content-window
// (ListScoped) story loads that reach the repository.
type countingRepo struct {
	domain.Repository
	lists  int
	scoped int
}

func (r *countingRepo) List() ([]domain.Story, error) {
	r.lists++
	return r.Repository.List()
}

func (r *countingRepo) ListScoped(ctx context.Context, scope domain.StoryScope) ([]domain.Story, error) {
	r.scoped++
	return r.Repository.(domain.ScopedStoryLister).ListScoped(ctx, scope)
}

func (r *countingRepo) loads() int { return r.lists + r.scoped }

// committingSnapshotPublisher commits every snapshot without touching disk.
type committingSnapshotPublisher struct{ published int }

func (p *committingSnapshotPublisher) Publish(context.Context, domain.Snapshot) (domain.PublicationResult, error) {
	p.published++
	return domain.PublicationResult{Committed: true, Changed: true}, nil
}

func ingestFixture(t *testing.T, repo domain.Repository, now time.Time) *Application {
	t.Helper()
	sources := []domain.FeedSource{
		{ID: "mixed", URL: "https://mixed.example/rss", Enabled: true, Category: domain.CategoryAllSports},
	}
	fetcher := &qualityFetcher{status: 200, entries: mixedEntries("mixed", now)}
	return qualityApp(t, map[string]*qualityFetcher{"mixed": fetcher}, sources,
		WithRepository(repo), WithRelevanceClassifier(gateTestClassifier(t)),
		WithSourceHealth(map[string]domain.SourceHealthState{}, nil))
}

func TestRunIngestOnly_PerformsNoStoryLoads(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	repo := &countingRepo{Repository: storage.NewMemoryRepository()}
	app := ingestFixture(t, repo, now)

	rec := app.RunIngestOnly(context.Background(), now)

	if n := repo.loads(); n != 0 {
		t.Errorf("ingest-only story loads = %d (List %d, ListScoped %d); want 0", n, repo.lists, repo.scoped)
	}
	if app.StoryReads() != 0 {
		t.Errorf("StoryReads = %d; want 0", app.StoryReads())
	}
	if rec.Status == domain.RunStatusFailed || !rec.Committed {
		t.Errorf("status=%s committed=%v; want a committed ingest outcome", rec.Status, rec.Committed)
	}
	if rec.Homepage != nil || rec.GroupsCreated != 0 {
		t.Errorf("ingest-only built a homepage (%v) or groups (%d)", rec.Homepage, rec.GroupsCreated)
	}
	if rec.EndedAt == nil {
		t.Error("ingest-only run must record its end time")
	}
	if st, ok := app.SourceHealth()["mixed"]; !ok || st.LastSuccessAt == nil {
		t.Errorf("source health = %+v; want the run applied to the source", st)
	}
}

// The ingestion-only run persists exactly what the legacy combined pipeline
// persisted, with the same per-source outcome.
func TestRunIngestOnly_MatchesCombinedPipelineIngest(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

	baselineRepo := &countingRepo{Repository: storage.NewMemoryRepository()}
	baseline := ingestFixture(t, baselineRepo, now).RunPipeline(context.Background(), now)
	if baselineRepo.scoped != 1 {
		t.Fatalf("combined pipeline story loads = %d; want the legacy single window read", baselineRepo.scoped)
	}

	repo := &countingRepo{Repository: storage.NewMemoryRepository()}
	got := ingestFixture(t, repo, now).RunIngestOnly(context.Background(), now)

	if got.Status != baseline.Status || got.Committed != baseline.Committed {
		t.Errorf("status/committed = %s/%v; want %s/%v", got.Status, got.Committed, baseline.Status, baseline.Committed)
	}
	if got.StoriesCreated != baseline.StoriesCreated || got.EntriesFetched != baseline.EntriesFetched {
		t.Errorf("created/fetched = %d/%d; want %d/%d", got.StoriesCreated, got.EntriesFetched, baseline.StoriesCreated, baseline.EntriesFetched)
	}
	if !reflect.DeepEqual(sourceOutcomes(got), sourceOutcomes(baseline)) {
		t.Errorf("source outcomes = %v; want %v", sourceOutcomes(got), sourceOutcomes(baseline))
	}
	if g, w := storedIDs(t, repo), storedIDs(t, baselineRepo); !reflect.DeepEqual(g, w) {
		t.Errorf("stored stories = %v; want %v", g, w)
	}
}

func sourceOutcomes(rec domain.RunRecord) []string {
	out := make([]string, 0, len(rec.Sources))
	for _, s := range rec.Sources {
		out = append(out, s.SourceID)
	}
	return out
}

func storedIDs(t *testing.T, repo domain.Repository) []string {
	t.Helper()
	stories, err := repo.List()
	if err != nil {
		t.Fatal(err)
	}
	ids := storyIDsForTest(stories)
	sort.Strings(ids)
	return ids
}

func exportFixture(t *testing.T, asOf time.Time) *storage.MemoryRepository {
	t.Helper()
	repo := storage.NewMemoryRepository()
	for _, s := range []domain.Story{
		{ID: "a1", Title: "Chiefs sign veteran safety Smith", Source: "s1", URL: "https://one.example/a1", PublishedAt: asOf.Add(-time.Hour)},
		{ID: "a2", Title: "Chiefs sign veteran safety Smith to deal", Source: "s2", URL: "https://two.example/a2", PublishedAt: asOf.Add(-2 * time.Hour)},
		{ID: "b1", Title: "Packers release a guard", Source: "s1", URL: "https://one.example/b1", PublishedAt: asOf.Add(-3 * time.Hour)},
		{ID: "old", Title: "Bills hire a coordinator", Source: "s3", URL: "https://three.example/old", PublishedAt: asOf.Add(-40 * 24 * time.Hour)},
	} {
		if _, err := repo.Upsert(s); err != nil {
			t.Fatalf("upsert %s: %v", s.ID, err)
		}
	}
	return repo
}

func exportApp(repo domain.Repository) *Application {
	return New(
		withRecordedRepo(repo),
		WithClusterer(domain.NewClusterer()),
		WithScorer(domain.NewScorer()),
		WithTeamRegistry(domain.NewTeamRegistry()),
		WithSnapshotPublisher(&committingSnapshotPublisher{}),
	)
}

func TestRunSnapshot_OneCoherentStoryLoad(t *testing.T) {
	asOf := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	repo := &countingRepo{Repository: exportFixture(t, asOf)}
	app := exportApp(repo)

	res := app.RunSnapshot(context.Background(), asOf)
	if len(res.Errors) > 0 {
		t.Fatalf("snapshot: %v", res.Errors)
	}
	if repo.scoped != 1 || repo.lists != 0 {
		t.Errorf("export story loads: ListScoped %d, List %d; want exactly one window load", repo.scoped, repo.lists)
	}
	if app.StoryReads() != 1 {
		t.Errorf("StoryReads = %d; want 1", app.StoryReads())
	}
	// Issue #456 / SNAP-07: the story pages travel with the snapshot itself;
	// the export reads the story catalogue exactly once and projects both the
	// cards and the pages from that single working set.
	if res.StoryPages == nil || res.StoryPages.PagesPublished != len(res.Snapshot.StoryPages) || len(res.Snapshot.StoryPages) == 0 {
		t.Fatalf("snapshot story pages = %+v, projected %d; want the story page projection", res.StoryPages, len(res.Snapshot.StoryPages))
	}
}

// The single-load export produces the same snapshot as the previous paths:
// a separate preview build. The story page projection is part of that
// snapshot (issue #456 / SNAP-07).
func TestRunSnapshot_SingleLoadMatchesBaseline(t *testing.T) {
	asOf := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	got := exportApp(exportFixture(t, asOf)).RunSnapshot(context.Background(), asOf)
	if len(got.Errors) > 0 {
		t.Fatalf("snapshot: %v", got.Errors)
	}

	preview := exportApp(exportFixture(t, asOf)).RunSnapshotPreview(context.Background(), asOf)
	if len(preview.Errors) > 0 {
		t.Fatalf("baseline preview: %v", preview.Errors)
	}
	if !reflect.DeepEqual(got.Snapshot, preview.Snapshot) {
		t.Errorf("snapshot differs from the baseline preview build:\n got %+v\nwant %+v", got.Snapshot.Stories, preview.Snapshot.Stories)
	}
	if len(got.Snapshot.StoryPages) == 0 {
		t.Error("the export snapshot must carry the story page projection")
	}
}
