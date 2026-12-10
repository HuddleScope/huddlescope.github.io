package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #484: two titleless feed items of one source were stored as separate
// rows; the feed later re-reported both with the same publication time, the
// dedupe-key updates wrote the copies' recomputed (identical)
// "|source|published" ID into story_data, and every working-set load failed
// with "working set holds story ... twice". An update must keep each row's
// stored story ID.
func TestUpsertKeepsStoredStoryIDOnRedatedCopy(t *testing.T) {
	repo := newMembershipRepo(t)
	asOf := wsAsOf()
	first := asOf.Add(-6 * time.Hour)
	second := asOf.Add(-5 * time.Hour)
	redated := asOf.Add(-time.Hour)

	// Rows as stored before the fix: titleless, keyed by the bare
	// "|source|published" ID of their first publication.
	titleless := func(url string, published time.Time) domain.Story {
		s := wsStory(domain.ComputeStoryID("", "yahoo", published), "yahoo", url, published, "nfl")
		s.Title = ""
		return s
	}
	a := titleless("https://example.com/video/a", first)
	b := titleless("https://example.com/video/b", second)
	wsSeed(t, repo, a, b)

	// The feed re-reports both items at the same second: each copy's
	// recomputed ID is the same.
	for _, s := range []domain.Story{a, b} {
		copy := s
		copy.PublishedAt = redated
		copy.ID = domain.ComputeStoryID("", "yahoo", redated)
		if st, err := repo.Upsert(copy); err != nil || st != domain.UpsertUpdated {
			t.Fatalf("re-dated upsert of %s: status=%v err=%v", s.URL, st, err)
		}
	}

	ws, err := repo.LoadWorkingSet(context.Background(), domain.StoryScope{From: asOf.Add(-14 * 24 * time.Hour), Until: asOf}, asOf)
	if err != nil {
		t.Fatalf("LoadWorkingSet after re-dated copies: %v", err)
	}
	assertIDs(t, ws.Stories, a.ID, b.ID)
	for _, s := range ws.Stories {
		if !s.PublishedAt.Equal(redated) {
			t.Errorf("story %s published at %v; the update must still apply the copy (%v)", s.ID, s.PublishedAt, redated)
		}
	}
}
