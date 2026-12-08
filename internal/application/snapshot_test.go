package application

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

func TestRunSnapshot_Empty(t *testing.T) {
	repo := storage.NewMemoryRepository()
	teamReg := domain.NewTeamRegistry()
	clustering := domain.NewClusterer()
	scorer := domain.NewScorer()

	app := New(
		withRecordedRepo(repo),
		WithTeamRegistry(teamReg),
		WithClusterer(clustering),
		WithScorer(scorer),
	)

	now := time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC)
	result := app.RunSnapshot(context.Background(), now)

	if result.StoriesBuilt != 0 {
		t.Errorf("StoriesBuilt = %d; want 0", result.StoriesBuilt)
	}
	if !result.PubResult.Committed {
		t.Error("PubResult.Committed should be true (empty snapshot committed)")
	}
	if len(result.Errors) > 0 {
		t.Errorf("Errors should be empty: %v", result.Errors)
	}
}

func TestRunSnapshot_Scenario(t *testing.T) {
	repo := storage.NewMemoryRepository()
	teamReg := domain.NewTeamRegistry()
	clustering := domain.NewClusterer()
	scorer := domain.NewScorer()

	// Add some stories with different titles that won't cluster together
	stories := []domain.Story{
		{
			ID:          "s1",
			Title:       "Story about Eagles winning Super Bowl",
			Source:      "test-feed",
			PublishedAt: time.Date(2024, 1, 10, 10, 0, 0, 0, time.UTC),
			Summary:     "Summary 1",
			URL:         "http://example.com/s1",
		},
		{
			ID:          "s2",
			Title:       "Different story about Giants draft picks",
			Source:      "test-feed",
			PublishedAt: time.Date(2024, 1, 11, 10, 0, 0, 0, time.UTC),
			Summary:     "Summary 2",
			URL:         "http://example.com/s2",
		},
	}

	for _, s := range stories {
		if _, err := repo.Upsert(s); err != nil {
			t.Fatalf("Upsert failed: %v", err)
		}
	}

	app := New(
		withRecordedRepo(repo),
		WithTeamRegistry(teamReg),
		WithClusterer(clustering),
		WithScorer(scorer),
	)

	now := time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC)
	result := app.RunSnapshot(context.Background(), now)

	t.Logf("Snapshot: Stories=%v (nil? %v, len? %d), Latest=%v (nil? %v, len? %d), Teams=%v (nil? %v, len? %d)",
		result.Snapshot.Stories, result.Snapshot.Stories == nil, len(result.Snapshot.Stories),
		result.Snapshot.Latest, result.Snapshot.Latest == nil, len(result.Snapshot.Latest),
		result.Snapshot.Teams, result.Snapshot.Teams == nil, len(result.Snapshot.Teams))

	// With 2 stories that don't cluster together, we expect 2 groups
	// (one story per cluster since they have different titles)
	if len(result.Snapshot.Stories) == 0 {
		t.Error("Stories should exist")
	}
	if !result.PubResult.Committed {
		t.Error("PubResult.Committed should be true")
	}
	if len(result.Errors) > 0 {
		t.Errorf("Errors should be empty: %v", result.Errors)
	}
}

func TestRunSnapshot_IdempotentNoop(t *testing.T) {
	repo := storage.NewMemoryRepository()
	teamReg := domain.NewTeamRegistry()
	clustering := domain.NewClusterer()
	// Use a fixed scorer time so scoring is deterministic
	scorer := domain.NewScorer().WithTime(time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC))

	// Add a story
	if _, err := repo.Upsert(domain.Story{
		ID:          "s1",
		Title:       "Test Story",
		Source:      "test-feed",
		PublishedAt: time.Date(2024, 1, 10, 10, 0, 0, 0, time.UTC),
		Summary:     "Summary",
		URL:         "http://example.com/s1",
	}); err != nil {
		t.Fatalf("Upsert failed: %v", err)
	}

	app := New(
		withRecordedRepo(repo),
		WithTeamRegistry(teamReg),
		WithClusterer(clustering),
		WithScorer(scorer),
	)

	// First run
	now1 := time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC)
	result1 := app.RunSnapshot(context.Background(), now1)
	if len(result1.Errors) > 0 {
		t.Fatalf("First run failed: %v", result1.Errors)
	}

	// Second run with different time
	now2 := time.Date(2024, 1, 16, 12, 0, 0, 0, time.UTC)
	result2 := app.RunSnapshot(context.Background(), now2)
	if len(result2.Errors) > 0 {
		t.Fatalf("Second run failed: %v", result2.Errors)
	}

	// Content comparison should exclude score (which depends on time)
	// Check all other fields match
	if result1.Snapshot.Version != result2.Snapshot.Version {
		t.Errorf("Version differs: %s vs %s", result1.Snapshot.Version, result2.Snapshot.Version)
	}
	if len(result1.Snapshot.Stories) != len(result2.Snapshot.Stories) {
		t.Errorf("Stories count differs: %d vs %d", len(result1.Snapshot.Stories), len(result2.Snapshot.Stories))
	}
	// Check each story matches (excluding score)
	for i := range result1.Snapshot.Stories {
		s1 := result1.Snapshot.Stories[i]
		s2 := result2.Snapshot.Stories[i]
		if s1.ID != s2.ID || s1.Title != s2.Title || s1.Summary != s2.Summary ||
			s1.FirstPublishedAt != s2.FirstPublishedAt || s1.LastPublishedAt != s2.LastPublishedAt ||
			s1.EvidenceLevel != s2.EvidenceLevel {
			t.Errorf("Story %d differs (ignoring score): %v vs %v", i, s1, s2)
		}
		if len(s1.Publishers) != len(s2.Publishers) {
			t.Errorf("Publishers count differs for story %d: %d vs %d", i, len(s1.Publishers), len(s2.Publishers))
		}
	}
	if len(result1.Snapshot.Latest) != len(result2.Snapshot.Latest) {
		t.Errorf("Latest count differs: %d vs %d", len(result1.Snapshot.Latest), len(result2.Snapshot.Latest))
	}
	if len(result1.Snapshot.Teams) != len(result2.Snapshot.Teams) {
		t.Errorf("Teams count differs: %d vs %d", len(result1.Snapshot.Teams), len(result2.Snapshot.Teams))
	}
}

func TestRunSnapshot_NoScorer(t *testing.T) {
	repo := storage.NewMemoryRepository()
	teamReg := domain.NewTeamRegistry()
	clustering := domain.NewClusterer()

	app := New(
		withRecordedRepo(repo),
		WithTeamRegistry(teamReg),
		WithClusterer(clustering),
		// No scorer set
	)

	now := time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC)
	result := app.RunSnapshot(context.Background(), now)

	if len(result.Errors) == 0 {
		t.Error("Should have error when scorer not configured")
	}
	// When error occurs during build, PubResult should have Committed=false
	// But the default publisher returns Committed=true for offline mode
	// So we just check that errors are present
}

// TestRunSnapshot_NoClustering tests that missing clustering engine is handled
func TestRunSnapshot_NoClustering(t *testing.T) {
	repo := storage.NewMemoryRepository()
	teamReg := domain.NewTeamRegistry()
	scorer := domain.NewScorer()

	app := New(
		withRecordedRepo(repo),
		WithTeamRegistry(teamReg),
		// No clustering engine
		WithScorer(scorer),
	)

	now := time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC)
	result := app.RunSnapshot(context.Background(), now)

	if len(result.Errors) == 0 {
		t.Error("Should have error when clustering engine not configured")
	}
}

// TestBuildSnapshotWithStoriesAndClustering tests building with stories and clustering
func TestBuildSnapshotWithStoriesAndClustering(t *testing.T) {
	repo := storage.NewMemoryRepository()
	teamReg := domain.NewTeamRegistry()
	clustering := domain.NewClusterer()
	scorer := domain.NewScorer()

	// Add a story
	if _, err := repo.Upsert(domain.Story{
		ID:          "s1",
		Title:       "Test Story",
		Source:      "test-feed",
		PublishedAt: time.Date(2024, 1, 10, 10, 0, 0, 0, time.UTC),
		Summary:     "Summary",
		URL:         "http://example.com/s1",
	}); err != nil {
		t.Fatalf("Upsert failed: %v", err)
	}

	app := New(
		withRecordedRepo(repo),
		WithTeamRegistry(teamReg),
		WithClusterer(clustering),
		WithScorer(scorer),
	)

	now := time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC)
	result := app.RunSnapshot(context.Background(), now)

	t.Logf("Stories count: %d, Errors: %v", len(result.Snapshot.Stories), result.Errors)
	t.Logf("Snapshot: Stories=%v (nil? %v, len? %d)", result.Snapshot.Stories, result.Snapshot.Stories == nil, len(result.Snapshot.Stories))

	// With clustering, the story should be grouped
	if len(result.Snapshot.Stories) != 1 {
		t.Errorf("Stories count = %d; want 1", len(result.Snapshot.Stories))
	}
	if result.Snapshot.Version != domain.SnapshotVersion {
		t.Errorf("Snapshot version = %q; want %q", result.Snapshot.Version, domain.SnapshotVersion)
	}
	if !result.PubResult.Committed {
		t.Error("PubResult.Committed should be true")
	}
	if len(result.Errors) > 0 {
		t.Errorf("Errors should be empty: %v", result.Errors)
	}
}

// TestRunSnapshotPreview tests that preview builds snapshot without writing.
func TestRunSnapshotPreview(t *testing.T) {
	repo := storage.NewMemoryRepository()
	teamReg := domain.NewTeamRegistry()
	clustering := domain.NewClusterer()
	scorer := domain.NewScorer()

	// Add a story
	if _, err := repo.Upsert(domain.Story{
		ID:          "s1",
		Title:       "Test Story",
		Source:      "test-feed",
		PublishedAt: time.Date(2024, 1, 10, 10, 0, 0, 0, time.UTC),
		Summary:     "Summary",
		URL:         "http://example.com/s1",
	}); err != nil {
		t.Fatalf("Upsert failed: %v", err)
	}

	app := New(
		withRecordedRepo(repo),
		WithTeamRegistry(teamReg),
		WithClusterer(clustering),
		WithScorer(scorer),
	)

	now := time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC)
	result := app.RunSnapshotPreview(context.Background(), now)

	// Snapshot should be built
	if result.StoriesBuilt != 1 {
		t.Errorf("StoriesBuilt = %d; want 1", result.StoriesBuilt)
	}
	if result.Snapshot.Version != domain.SnapshotVersion {
		t.Errorf("Snapshot version = %q; want %q", result.Snapshot.Version, domain.SnapshotVersion)
	}
	// Preview should not commit (no write)
	if result.PubResult.Committed {
		t.Error("PubResult.Committed should be false for preview")
	}
	if len(result.Errors) > 0 {
		t.Errorf("Errors should be empty for preview: %v", result.Errors)
	}
}

// TestRunSnapshotPreviewEmpty tests preview with no stories.
func TestRunSnapshotPreviewEmpty(t *testing.T) {
	repo := storage.NewMemoryRepository()
	teamReg := domain.NewTeamRegistry()
	clustering := domain.NewClusterer()
	scorer := domain.NewScorer()

	app := New(
		withRecordedRepo(repo),
		WithTeamRegistry(teamReg),
		WithClusterer(clustering),
		WithScorer(scorer),
	)

	now := time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC)
	result := app.RunSnapshotPreview(context.Background(), now)

	// Empty snapshot built
	if result.StoriesBuilt != 0 {
		t.Errorf("StoriesBuilt = %d; want 0", result.StoriesBuilt)
	}
	// Preview should not commit
	if result.PubResult.Committed {
		t.Error("PubResult.Committed should be false for preview")
	}
	if len(result.Errors) > 0 {
		t.Errorf("Errors should be empty: %v", result.Errors)
	}
}

// TestRunSnapshot_EmptySummaryRowStored (#122): a row persisted before the
// fix with an empty summary (production incident, run 44089554701) must not
// fail the snapshot export; the snapshot falls back to the title.
func TestRunSnapshot_EmptySummaryRowStored(t *testing.T) {
	repo := storage.NewMemoryRepository()
	teamReg := domain.NewTeamRegistry()
	clustering := domain.NewClusterer()
	scorer := domain.NewScorer()

	stories := []domain.Story{
		{
			// Mirrors the failing production row: description-less feed item
			ID:          "0a46e1fa099c319a",
			Title:       "young players factor in vikings win at packers",
			Source:      "official-min",
			PublishedAt: time.Date(2026, 11, 16, 22, 18, 58, 0, time.UTC),
			Summary:     "",
			URL:         "https://www.vikings.com/news/young-players-factor-packers-win-dallas-turner-week-10",
		},
		{
			ID:          "healthy",
			Title:       "bears hoping to hit the ground running",
			Source:      "official-chi",
			PublishedAt: time.Date(2026, 11, 16, 23, 30, 45, 0, time.UTC),
			Summary:     "The Bears were back at practice Monday.",
			URL:         "https://www.chicagobears.com/news/bears-hoping-to-hit-the-ground-running-after-bye-week",
		},
	}
	for _, s := range stories {
		if _, err := repo.Upsert(s); err != nil {
			t.Fatalf("Upsert failed: %v", err)
		}
	}

	app := New(
		withRecordedRepo(repo),
		WithTeamRegistry(teamReg),
		WithClusterer(clustering),
		WithScorer(scorer),
	)

	now := time.Date(2026, 11, 17, 13, 0, 0, 0, time.UTC)
	result := app.RunSnapshot(context.Background(), now)

	if len(result.Errors) > 0 {
		t.Fatalf("RunSnapshot must not fail with a stored empty-summary row: %v", result.Errors)
	}
	if !result.PubResult.Committed {
		t.Error("PubResult.Committed should be true")
	}
	if len(result.PubResult.Errors) > 0 {
		t.Errorf("PubResult.Errors should be empty: %v", result.PubResult.Errors)
	}
	if err := result.Snapshot.Validate(); err != nil {
		t.Fatalf("published snapshot must validate: %v", err)
	}

	for _, story := range result.Snapshot.Stories {
		if story.ID == "0a46e1fa099c319a" {
			if got := strings.TrimSpace(story.Summary); got == "" {
				t.Error("poisoned row must get a non-empty fallback summary")
			}
			if got := story.Summary; got != story.Title {
				t.Errorf("poisoned row summary = %q; want title %q", got, story.Title)
			}
		}
		if story.ID == "healthy" && story.Summary != "The Bears were back at practice Monday." {
			t.Errorf("healthy row summary changed: %q", story.Summary)
		}
	}
}

// TestRunSnapshot_DisplayTitleEndToEnd (#201, AC-1): a story upserted with a
// display title (original casing) must flow through RunSnapshot into the
// snapshot story title and the latest article title, while the identity remains
// case-stable.
func TestRunSnapshot_DisplayTitleEndToEnd(t *testing.T) {
	repo := storage.NewMemoryRepository()
	teamReg := domain.NewTeamRegistry()
	clustering := domain.NewClusterer()
	scorer := domain.NewScorer().WithTime(time.Date(2026, 11, 17, 13, 0, 0, 0, time.UTC))

	// A story whose normalized Title is lowercase and whose DisplayTitle keeps
	// the original feed casing.
	story := domain.Story{
		ID:           "display-e2e-1",
		Title:        "chiefs sign rb james cook",
		DisplayTitle: "Chiefs sign RB James Cook",
		Source:       "official-min",
		PublishedAt:  time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC),
		Summary:      "Chiefs sign RB James Cook.",
		URL:          "https://example.com/chiefs-cook",
	}
	if _, err := repo.Upsert(story); err != nil {
		t.Fatalf("Upsert failed: %v", err)
	}

	app := New(
		withRecordedRepo(repo),
		WithTeamRegistry(teamReg),
		WithClusterer(clustering),
		WithScorer(scorer),
	)

	now := time.Date(2026, 11, 17, 13, 0, 0, 0, time.UTC)
	result := app.RunSnapshot(context.Background(), now)

	if len(result.Errors) > 0 {
		t.Fatalf("RunSnapshot failed: %v", result.Errors)
	}
	if err := result.Snapshot.Validate(); err != nil {
		t.Fatalf("snapshot must validate: %v", err)
	}

	// Find the story in the snapshot and verify the display casing.
	found := false
	for _, s := range result.Snapshot.Stories {
		if s.Title == "Chiefs sign RB James Cook" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("snapshot story title missing display casing; got stories: %v", titlesOfStories(result.Snapshot.Stories))
	}

	// The latest article must also carry the display casing.
	articleFound := false
	for _, a := range result.Snapshot.Latest {
		if a.Title == "Chiefs sign RB James Cook" {
			articleFound = true
			break
		}
	}
	if !articleFound {
		t.Errorf("snapshot latest article title missing display casing; got articles: %v", titlesOfArticles(result.Snapshot.Latest))
	}
}

// titlesOfStories is a test helper extracting story titles.
func titlesOfStories(stories []domain.SnapshotStory) []string {
	out := make([]string, 0, len(stories))
	for _, s := range stories {
		out = append(out, s.Title)
	}
	return out
}

// titlesOfArticles is a test helper extracting article titles.
func titlesOfArticles(articles []domain.SnapshotArticle) []string {
	out := make([]string, 0, len(articles))
	for _, a := range articles {
		out = append(out, a.Title)
	}
	return out
}

// TestRunSnapshot_EmptyTitleRowStored (#270): untitled rows already stored in
// the DB (yahoo-sports-nfl video items) must be excluded from the snapshot
// instead of invalidating it, so homepage.json is still written.
func TestRunSnapshot_EmptyTitleRowStored(t *testing.T) {
	repo := storage.NewMemoryRepository()

	stories := []domain.Story{
		{
			ID:          "f1a59125-52c0-4ca5-9bba-6b0ce3e93a15",
			Title:       "",
			Source:      "yahoo-sports-nfl",
			PublishedAt: time.Date(2026, 11, 29, 18, 8, 6, 0, time.UTC),
			Summary:     "",
			URL:         "https://sports.yahoo.com/video/is-jakobi-meyers-a-must-start-in-week-12-163621114.html",
		},
		{
			ID:          "healthy",
			Title:       "bears hoping to hit the ground running",
			Source:      "official-chi",
			PublishedAt: time.Date(2026, 11, 29, 19, 30, 45, 0, time.UTC),
			Summary:     "The Bears were back at practice Monday.",
			URL:         "https://www.chicagobears.com/news/bears-hoping-to-hit-the-ground-running-after-bye-week",
		},
	}
	for _, s := range stories {
		if _, err := repo.Upsert(s); err != nil {
			t.Fatalf("Upsert failed: %v", err)
		}
	}

	app := New(
		withRecordedRepo(repo),
		WithTeamRegistry(domain.NewTeamRegistry()),
		WithClusterer(domain.NewClusterer()),
		WithScorer(domain.NewScorer()),
	)

	result := app.RunSnapshot(context.Background(), time.Date(2026, 11, 30, 11, 0, 0, 0, time.UTC))

	if len(result.Errors) > 0 {
		t.Fatalf("RunSnapshot must not fail with a stored untitled row: %v", result.Errors)
	}
	if err := result.Snapshot.Validate(); err != nil {
		t.Fatalf("published snapshot must validate: %v", err)
	}
	if len(result.Snapshot.Stories) != 1 {
		t.Fatalf("want only the titled story in the snapshot, got %d", len(result.Snapshot.Stories))
	}
	for _, a := range result.Snapshot.Latest {
		if strings.TrimSpace(a.Title) == "" {
			t.Errorf("latest must not include untitled articles: %+v", a)
		}
	}
}

// quarantineFixture stores one story whose summary fails per-story snapshot
// validation (too long) next to one healthy story (#262).
func quarantineFixture(t *testing.T) *storage.MemoryRepository {
	t.Helper()
	repo := storage.NewMemoryRepository()
	stories := []domain.Story{
		{
			ID:          "bad",
			Title:       "chiefs sign veteran safety after injury",
			Source:      "src-a",
			PublishedAt: time.Date(2026, 11, 29, 18, 0, 0, 0, time.UTC),
			Summary:     strings.Repeat("full article body leaked into the summary ", 40),
			URL:         "https://example.com/chiefs-safety",
		},
		{
			ID:          "healthy",
			Title:       "bears hoping to hit the ground running",
			Source:      "src-b",
			PublishedAt: time.Date(2026, 11, 29, 19, 0, 0, 0, time.UTC),
			Summary:     "The Bears were back at practice Monday.",
			URL:         "https://example.com/bears",
		},
	}
	for _, s := range stories {
		if _, err := repo.Upsert(s); err != nil {
			t.Fatalf("Upsert failed: %v", err)
		}
	}
	return repo
}

// TestRunSnapshot_QuarantinesInvalidStoryWithinRatio (#262): an individually
// invalid story is quarantined (reported, not published) and the rest of the
// snapshot is still published when the failure ratio is within the limit.
func TestRunSnapshot_QuarantinesInvalidStoryWithinRatio(t *testing.T) {
	app := New(
		withRecordedRepo(quarantineFixture(t)),
		WithTeamRegistry(domain.NewTeamRegistry()),
		WithClusterer(domain.NewClusterer()),
		WithScorer(domain.NewScorer()),
		WithMaxStoryFailureRatio(0.5),
	)

	result := app.RunSnapshot(context.Background(), time.Date(2026, 11, 30, 11, 0, 0, 0, time.UTC))

	if len(result.Errors) > 0 {
		t.Fatalf("RunSnapshot must not fail within the failure ratio: %v", result.Errors)
	}
	if !result.PubResult.Committed {
		t.Error("snapshot must be published")
	}
	if len(result.Snapshot.Stories) != 1 || result.Snapshot.Stories[0].Title != "bears hoping to hit the ground running" {
		t.Fatalf("want only the healthy story, got %+v", result.Snapshot.Stories)
	}
	if len(result.Quarantined) != 1 {
		t.Fatalf("want 1 quarantined story, got %+v", result.Quarantined)
	}
	if q := result.Quarantined[0]; q.ID == "" || !strings.Contains(q.Reason, "summary too long") {
		t.Errorf("quarantine entry must carry the story ID and reason: %+v", q)
	}
	if err := result.Snapshot.Validate(); err != nil {
		t.Fatalf("published snapshot must validate: %v", err)
	}
}

// TestRunSnapshot_FailsAboveRatio (#262): when the quarantined fraction
// exceeds the limit, the snapshot is not published and an error is returned.
func TestRunSnapshot_FailsAboveRatio(t *testing.T) {
	pub := &countingSnapshotPublisher{}
	app := New(
		withRecordedRepo(quarantineFixture(t)),
		WithTeamRegistry(domain.NewTeamRegistry()),
		WithClusterer(domain.NewClusterer()),
		WithScorer(domain.NewScorer()),
		WithSnapshotPublisher(pub),
		WithMaxStoryFailureRatio(0.05),
	)

	result := app.RunSnapshot(context.Background(), time.Date(2026, 11, 30, 11, 0, 0, 0, time.UTC))

	if len(result.Errors) == 0 {
		t.Fatal("RunSnapshot must fail when quarantined stories exceed the ratio")
	}
	if !strings.Contains(result.Errors[0].Error(), "quarantined") {
		t.Errorf("error should explain the quarantine: %v", result.Errors[0])
	}
	if pub.calls != 0 {
		t.Errorf("snapshot must not be published above the ratio; publish calls = %d", pub.calls)
	}
	if len(result.Quarantined) != 1 {
		t.Errorf("quarantined stories must still be reported, got %+v", result.Quarantined)
	}
}

type countingSnapshotPublisher struct{ calls int }

func (p *countingSnapshotPublisher) Publish(_ context.Context, s domain.Snapshot) (domain.PublicationResult, error) {
	p.calls++
	return domain.PublicationResult{Committed: true, Version: s.Version}, nil
}

// TestRunSnapshot_StructuredEntities (#263): teams, people and tags stored on
// a story flow into the snapshot; teams outside conf/teams.yaml are dropped.
func TestRunSnapshot_StructuredEntities(t *testing.T) {
	repo := storage.NewMemoryRepository()
	mahomes := domain.EntityRef{Slug: "patrick-mahomes", Name: "Patrick Mahomes"}
	if _, err := repo.Upsert(domain.Story{
		ID:          "s1",
		Title:       "chiefs rally late",
		Source:      "src-a",
		PublishedAt: time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC),
		Summary:     "Kansas City rallied.",
		URL:         "https://example.com/chiefs",
		Teams:       []string{"chiefs", "not-a-configured-team"},
		People:      []domain.EntityRef{mahomes},
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	app := New(
		withRecordedRepo(repo),
		WithTeamRegistry(domain.NewTeamRegistry(domain.GetTestTeams()...)),
		WithClusterer(domain.NewClusterer()),
		WithScorer(domain.NewScorer()),
	)
	result := app.RunSnapshot(context.Background(), time.Date(2026, 11, 30, 11, 0, 0, 0, time.UTC))
	if len(result.Errors) > 0 {
		t.Fatalf("RunSnapshot: %v", result.Errors)
	}
	if len(result.Snapshot.Stories) != 1 {
		t.Fatalf("want 1 story, got %d", len(result.Snapshot.Stories))
	}
	st := result.Snapshot.Stories[0]
	if len(st.Teams) != 1 || st.Teams[0] != "chiefs" {
		t.Errorf("Teams = %v; want [chiefs]", st.Teams)
	}
	if len(st.People) != 1 || st.People[0] != mahomes {
		t.Errorf("People = %+v; want [%+v]", st.People, mahomes)
	}
}

// TestRunSnapshot_DynamicPeople (#264): with a person extractor, published
// people are attached to snapshot stories at export time (no stored roster).
func TestRunSnapshot_DynamicPeople(t *testing.T) {
	repo := storage.NewMemoryRepository()
	pub := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	for _, s := range []domain.Story{
		{ID: "s1", Title: "bengals notebook", Source: "src-a", Summary: "Bengals quarterback Joe Burrow hurt his ankle.", URL: "https://example.com/1", PublishedAt: pub},
		{ID: "s2", Title: "ravens notebook", Source: "src-b", Summary: "Fans took aim at Jesse Minter after the loss.", URL: "https://example.com/2", PublishedAt: pub.Add(time.Hour)},
	} {
		if _, err := repo.Upsert(s); err != nil {
			t.Fatalf("Upsert: %v", err)
		}
	}
	extractor := domain.NewPersonExtractor(domain.PeopleConfig{MinSources: 2, RolePrefixes: []string{"quarterback"}}, domain.NewTeamRegistry(), nil)
	app := New(
		withRecordedRepo(repo),
		WithTeamRegistry(domain.NewTeamRegistry()),
		WithClusterer(domain.NewClusterer()),
		WithScorer(domain.NewScorer()),
		WithPersonExtractor(extractor),
	)
	result := app.RunSnapshot(context.Background(), pub.Add(2*time.Hour))
	if len(result.Errors) > 0 {
		t.Fatalf("RunSnapshot: %v", result.Errors)
	}
	people := map[string][]domain.EntityRef{}
	for _, st := range result.Snapshot.Stories {
		people[st.Title] = st.People
	}
	if got := people["bengals notebook"]; len(got) != 1 || got[0].Name != "Joe Burrow" {
		t.Errorf("bengals story people = %+v; want Joe Burrow (strong role signal)", got)
	}
	if got := people["ravens notebook"]; len(got) != 0 {
		t.Errorf("ravens story people = %+v; want none (single-source normal mention)", got)
	}
}

// TestRunSnapshot_TopicsIndexesAndCloud (#265): topics are attached at export
// time and the snapshot carries the people/tag indexes and the tag cloud.
func TestRunSnapshot_TopicsIndexesAndCloud(t *testing.T) {
	repo := storage.NewMemoryRepository()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	titles := []string{"Practice squad shuffle", "New practice squad signing", "Practice squad moves"}
	for i, title := range titles {
		_, err := repo.Upsert(domain.Story{
			ID: fmt.Sprintf("s%d", i), Title: title, Source: fmt.Sprintf("src-%d", i),
			Summary: "Bengals quarterback Joe Burrow watched.", URL: fmt.Sprintf("https://example.com/%d", i),
			PublishedAt: now.Add(-time.Duration(i+1) * time.Hour),
		})
		if err != nil {
			t.Fatalf("Upsert: %v", err)
		}
	}
	app := New(
		withRecordedRepo(repo),
		WithTeamRegistry(domain.NewTeamRegistry()),
		WithClusterer(domain.NewClusterer()),
		WithScorer(domain.NewScorer()),
		WithPersonExtractor(domain.NewPersonExtractor(domain.PeopleConfig{RolePrefixes: []string{"quarterback"}}, domain.NewTeamRegistry(), nil)),
		WithTopicExtractor(domain.NewTopicExtractor(domain.TopicConfig{MinStories: 2, MinSources: 2, MinStoriesSingle: 10, CloudSize: 10, CloudWindow: 48 * time.Hour}, domain.NewTeamRegistry())),
	)
	result := app.RunSnapshot(context.Background(), now)
	if len(result.Errors) > 0 {
		t.Fatalf("RunSnapshot: %v", result.Errors)
	}
	snap := result.Snapshot
	if len(snap.Tags) != 1 || snap.Tags[0].Slug != "practice-squad" {
		t.Errorf("tag index = %+v; want [practice-squad]", snap.Tags)
	}
	if len(snap.People) != 1 || snap.People[0].Slug != "joe-burrow" {
		t.Errorf("people index = %+v; want [joe-burrow]", snap.People)
	}
	kinds := map[string]bool{}
	for _, c := range snap.TagCloud {
		kinds[c.Kind+":"+c.Slug] = true
	}
	if !kinds["topic:practice-squad"] || !kinds["person:joe-burrow"] {
		t.Errorf("tag cloud = %+v; want practice squad and Joe Burrow", snap.TagCloud)
	}
	if err := snap.Validate(); err != nil {
		t.Fatalf("snapshot must validate: %v", err)
	}
}

// TestRunSnapshot_DiversifiesScores (#28): the exported homepage score
// diversifies repeated subject teams, and explains the adjustment.
func TestRunSnapshot_DiversifiesScores(t *testing.T) {
	repo := storage.NewMemoryRepository()
	now := time.Date(2026, 11, 30, 11, 0, 0, 0, time.UTC)
	for i, title := range []string{
		"chiefs rally late to beat raiders in overtime thriller",
		"kansas city signs veteran linebacker to practice squad",
	} {
		if _, err := repo.Upsert(domain.Story{
			ID:          fmt.Sprintf("s%d", i),
			Title:       title,
			Source:      fmt.Sprintf("src-%d", i),
			PublishedAt: now.Add(-time.Duration(i+1) * time.Hour),
			Summary:     title + ".",
			URL:         fmt.Sprintf("https://example.com/chiefs-%d", i),
			Teams:       []string{"chiefs"},
		}); err != nil {
			t.Fatalf("Upsert: %v", err)
		}
	}
	app := New(
		withRecordedRepo(repo),
		WithTeamRegistry(domain.NewTeamRegistry(domain.GetTestTeams()...)),
		WithClusterer(domain.NewClusterer()),
		WithScorer(domain.NewScorer()),
	)
	result := app.RunSnapshot(context.Background(), now)
	if len(result.Errors) > 0 {
		t.Fatalf("RunSnapshot: %v", result.Errors)
	}
	if len(result.Snapshot.Stories) != 2 {
		t.Fatalf("want 2 stories, got %d (quarantined %+v, eligibility %+v)", len(result.Snapshot.Stories), result.Quarantined, result.Eligibility)
	}
	adjusted := 0
	for _, st := range result.Snapshot.Stories {
		if st.ScoreBase == 0 {
			continue
		}
		adjusted++
		if st.Score >= st.ScoreBase || len(st.RankingReasons) != 1 || st.RankingReasons[0] != "topic_repeat:chiefs:1" {
			t.Errorf("adjusted story %s: score %v base %v reasons %v", st.ID, st.Score, st.ScoreBase, st.RankingReasons)
		}
	}
	if adjusted != 1 {
		t.Errorf("adjusted %d stories; want exactly the lower-ranked Chiefs story", adjusted)
	}
}
