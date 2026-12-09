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

func exportApp(repo domain.Repository, pages StoryPagePublisher) *Application {
	opts := []Option{
		withRecordedRepo(repo),
		WithClusterer(domain.NewClusterer()),
		WithScorer(domain.NewScorer()),
		WithTeamRegistry(domain.NewTeamRegistry()),
		WithSnapshotPublisher(&committingSnapshotPublisher{}),
	}
	if pages != nil {
		opts = append(opts, WithStoryPagePublisher(pages))
	}
	return New(opts...)
}

func pageIDs(pages []domain.StoryDetailPage) []string {
	out := make([]string, 0, len(pages))
	for _, p := range pages {
		out = append(out, p.StoryID)
	}
	return out
}

func TestRunSnapshot_OneCoherentStoryLoad(t *testing.T) {
	asOf := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	repo := &countingRepo{Repository: exportFixture(t, asOf)}
	pages := &capturingPagePublisher{}
	app := exportApp(repo, pages)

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
	if res.StoryPages == nil || res.StoryPages.PagesPublished != len(pages.pages) || len(pages.pages) == 0 {
		t.Fatalf("snapshot story pages = %+v, captured %d; want the published page run", res.StoryPages, len(pages.pages))
	}

	// Story pages for the same as-of reuse the published working set.
	again := &capturingPagePublisher{}
	app.RunStoryPages(context.Background(), asOf, again)
	if repo.scoped != 1 {
		t.Errorf("story pages for the same as-of read the window again (%d loads)", repo.scoped)
	}
	if !reflect.DeepEqual(pageIDs(again.pages), pageIDs(pages.pages)) {
		t.Errorf("reused story pages = %v; want %v", pageIDs(again.pages), pageIDs(pages.pages))
	}

	// A different as-of is a different working set: never served stale.
	app.RunStoryPages(context.Background(), asOf.Add(time.Hour), &capturingPagePublisher{})
	if repo.scoped != 2 {
		t.Errorf("story pages for a new as-of loads = %d; want a fresh read (2)", repo.scoped)
	}
}

// The single-load export produces the same snapshot and story pages, in the
// same order, as the previous paths: a separate preview build and a story
// page run that clustered on its own.
func TestRunSnapshot_SingleLoadMatchesBaseline(t *testing.T) {
	asOf := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	pages := &capturingPagePublisher{}
	got := exportApp(exportFixture(t, asOf), pages).RunSnapshot(context.Background(), asOf)
	if len(got.Errors) > 0 {
		t.Fatalf("snapshot: %v", got.Errors)
	}

	preview := exportApp(exportFixture(t, asOf), nil).RunSnapshotPreview(context.Background(), asOf)
	if len(preview.Errors) > 0 {
		t.Fatalf("baseline preview: %v", preview.Errors)
	}
	if !reflect.DeepEqual(got.Snapshot, preview.Snapshot) {
		t.Errorf("snapshot differs from the baseline preview build:\n got %+v\nwant %+v", got.Snapshot.Stories, preview.Snapshot.Stories)
	}

	basePages := &capturingPagePublisher{}
	exportApp(exportFixture(t, asOf), nil).RunStoryPages(context.Background(), asOf, basePages)
	if !reflect.DeepEqual(pageIDs(pages.pages), pageIDs(basePages.pages)) {
		t.Errorf("story pages = %v; want baseline %v", pageIDs(pages.pages), pageIDs(basePages.pages))
	}
}
