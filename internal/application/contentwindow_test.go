package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #427: routine clustering, ranking and publication read the content
// window, never the full history.

func seedWindowStories(t *testing.T, repo *storage.MemoryRepository, asOf time.Time) {
	t.Helper()
	for _, s := range []domain.Story{
		{ID: "recent", Title: "Chiefs sign a veteran safety", Source: "s1", URL: "https://example.com/recent", PublishedAt: asOf.Add(-time.Hour)},
		{ID: "expired", Title: "Packers release a guard", Source: "s2", URL: "https://example.com/expired", PublishedAt: asOf.Add(-40 * 24 * time.Hour)},
		{ID: "future", Title: "Bills hire a coordinator", Source: "s3", URL: "https://example.com/future", PublishedAt: asOf.Add(48 * time.Hour)},
	} {
		if _, err := repo.Upsert(s); err != nil {
			t.Fatalf("upsert %s: %v", s.ID, err)
		}
	}
}

func TestPublishableStories_UsesContentWindow(t *testing.T) {
	repo := storage.NewMemoryRepository()
	asOf := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	seedWindowStories(t, repo, asOf)

	app := New(withRecordedRepo(repo), WithClusterer(domain.NewClusterer()), WithScorer(domain.NewScorer()))

	stories, _, err := app.publishableStories(context.Background(), asOf)
	if err != nil {
		t.Fatalf("publishableStories: %v", err)
	}
	if len(stories) != 1 || stories[0].ID != "recent" {
		t.Fatalf("routine window = %v; want only the recent story", storyIDsForTest(stories))
	}

	// The explicit full-history read still sees everything.
	all, err := repo.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(all) != 3 {
		t.Errorf("full history = %d; want 3", len(all))
	}

	// Retention is configurable: a wider window includes the expired story.
	wide := New(withRecordedRepo(repo), WithContentRetention(60), WithClusterer(domain.NewClusterer()), WithScorer(domain.NewScorer()))
	stories, _, err = wide.publishableStories(context.Background(), asOf)
	if err != nil {
		t.Fatalf("publishableStories wide: %v", err)
	}
	if len(stories) != 2 {
		t.Errorf("60-day window = %v; want recent and expired", storyIDsForTest(stories))
	}
}

func TestSnapshotAndStoryPagesShareTheWindow(t *testing.T) {
	repo := storage.NewMemoryRepository()
	asOf := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	seedWindowStories(t, repo, asOf)

	app := New(
		withRecordedRepo(repo),
		WithClusterer(domain.NewClusterer()),
		WithScorer(domain.NewScorer()),
		WithTeamRegistry(domain.NewTeamRegistry()),
	)
	snap := app.RunSnapshotPreview(context.Background(), asOf)
	if len(snap.Errors) > 0 {
		t.Fatalf("snapshot: %v", snap.Errors)
	}
	if len(snap.Snapshot.Stories) != 1 || snap.Snapshot.Stories[0].Title != "Chiefs sign a veteran safety" {
		t.Fatalf("snapshot stories = %v; want only the recent story", snapshotTitles(snap.Snapshot.Stories))
	}
	if !snap.Window.AsOf.Equal(asOf) {
		t.Errorf("snapshot window as-of = %v; want %v", snap.Window.AsOf, asOf)
	}

	captured := &capturingPagePublisher{}
	if res := app.RunStoryPages(context.Background(), asOf, captured); len(res.Errors) > 0 {
		t.Fatalf("story pages: %v", res.Errors)
	}
	if len(captured.pages) != 1 {
		t.Fatalf("story pages = %d; want 1 (same eligible set)", len(captured.pages))
	}
}

func TestPublishableStories_NoUnboundedFallback(t *testing.T) {
	app := New(WithRepository(&listOnlyRepo{}), WithClusterer(domain.NewClusterer()), WithScorer(domain.NewScorer()))
	if _, _, err := app.publishableStories(context.Background(), time.Now()); err == nil {
		t.Fatal("a repository without scoped listing must fail, not fall back to the full history")
	}
	result := app.RunSnapshotPreview(context.Background(), time.Now())
	if len(result.Errors) == 0 {
		t.Fatal("the snapshot must report the missing bounded read")
	}
}

func TestStoryWindowReport(t *testing.T) {
	repo := storage.NewMemoryRepository()
	asOf := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	seedWindowStories(t, repo, asOf)
	app := New(withRecordedRepo(repo), WithClusterer(domain.NewClusterer()), WithScorer(domain.NewScorer()))

	report, err := app.StoryWindowReport(context.Background(), asOf)
	if err != nil {
		t.Fatalf("StoryWindowReport: %v", err)
	}
	if report.Stored != 3 || report.InWindow != 1 || report.Expired != 1 || report.Future != 1 {
		t.Errorf("report = %+v; want stored=3 inWindow=1 expired=1 future=1", report)
	}
	if !report.From.Equal(asOf.Add(-14 * 24 * time.Hour)) {
		t.Errorf("report from = %v; want the 14-day window start", report.From)
	}
}

// listOnlyRepo implements domain.Repository but not the scoped lister.
type listOnlyRepo struct{}

func (listOnlyRepo) Upsert(domain.Story) (domain.UpsertStatus, error) {
	return domain.UpsertCreated, nil
}
func (listOnlyRepo) UpsertArticle(domain.Article) error { return nil }
func (listOnlyRepo) List() ([]domain.Story, error)      { return nil, errors.New("must not be called") }
func (listOnlyRepo) Count() (int, error)                { return 0, nil }

func storyIDsForTest(stories []domain.Story) []string {
	ids := make([]string, 0, len(stories))
	for _, s := range stories {
		ids = append(ids, s.ID)
	}
	return ids
}

func snapshotTitles(stories []domain.SnapshotStory) []string {
	titles := make([]string, 0, len(stories))
	for _, s := range stories {
		titles = append(titles, s.Title)
	}
	return titles
}
