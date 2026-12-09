package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #451 / SNAP-02: the publication path loads one coherent bounded
// working set per call — never a table dump, never a cached cross-cycle
// set — and its instrumentation is recorded.

// workingSetFakeRepo is a working-set-capable repository fixture: it counts
// loads and serves a fixed working set (or fails).
type workingSetFakeRepo struct {
	domain.Repository
	loads   int
	fail    bool
	stories []domain.Story
	scope   domain.StoryScope
	asOf    time.Time
}

func (r *workingSetFakeRepo) LoadWorkingSet(_ context.Context, scope domain.StoryScope, asOf time.Time) (*domain.WorkingSet, error) {
	r.loads++
	r.scope, r.asOf = scope, asOf
	if r.fail {
		return nil, errors.New("storage unavailable")
	}
	ws, err := domain.NewWorkingSet(asOf, scope, r.stories, nil, nil, nil, nil, nil,
		domain.WorkingSetStats{Queries: 7, Bytes: 4096, BilledReads: false})
	if err != nil {
		return nil, err
	}
	return ws, nil
}

// TestPublishableStoriesOneWorkingSetLoad: every publication read is exactly
// one working-set load, bounded to the routine content window, and its stats
// are recorded for the operator.
func TestPublishableStoriesOneWorkingSetLoad(t *testing.T) {
	now := time.Now().UTC()
	repo := &workingSetFakeRepo{stories: []domain.Story{{
		ID: "st-1", Source: "s", Title: "NFL notes", URL: "https://example.com/nfl",
		CanonicalURL: "https://example.com/nfl", DedupeKey: "s|nfl",
		PublishedAt: now.Add(-time.Hour),
	}}}
	app := New(WithRepository(repo), WithRelevanceClassifier(gateTestClassifier(t)))

	stories, _, err := app.publishableStories(context.Background(), now)
	if err != nil {
		t.Fatalf("publishableStories: %v", err)
	}
	if repo.loads != 1 {
		t.Errorf("loads = %d; want exactly one per publication read", repo.loads)
	}
	// The load is bounded to the routine content window, not the full
	// history: the window's lower bound must reach the loader.
	if repo.scope.From.IsZero() {
		t.Error("the working-set load must be bounded to the content window")
	}
	if !repo.asOf.Equal(now) {
		t.Errorf("asOf = %v; want %v", repo.asOf, now)
	}
	stats := app.LastWorkingSetStats()
	if stats == nil {
		t.Fatal("LastWorkingSetStats must record the load instrumentation")
	}
	if stats.Queries != 7 || stats.Bytes != 4096 || stats.BilledReads {
		t.Errorf("stats = %+v; want the loader's engine-side counters", *stats)
	}
	if app.StoryReads() != 1 {
		t.Errorf("storyReads = %d; want 1", app.StoryReads())
	}
	// Stories returned by the gate come from the working set, in window.
	for _, s := range stories {
		if repo.stories[0].ID != s.ID {
			t.Errorf("story %q is not in the working set", s.ID)
		}
	}
}

// TestPublishableStoriesFailClosed: a failed working-set load surfaces as an
// error — it never degrades to an empty catalogue or a stale set.
func TestPublishableStoriesFailClosed(t *testing.T) {
	repo := &workingSetFakeRepo{fail: true}
	app := New(WithRepository(repo), WithRelevanceClassifier(gateTestClassifier(t)))
	stories, _, err := app.publishableStories(context.Background(), time.Now().UTC())
	if err == nil {
		t.Fatalf("a failed load must fail the read; got %d stories", len(stories))
	}
	if stories != nil {
		t.Errorf("stories = %v; want none on failure", stories)
	}
	if app.LastWorkingSetStats() != nil {
		t.Error("a failed load must not record stats")
	}
}

// TestPublishableStoriesNoCrossCycleCache: two generation reads are two
// loads; nothing is retained between cycles.
func TestPublishableStoriesNoCrossCycleCache(t *testing.T) {
	repo := &workingSetFakeRepo{stories: []domain.Story{{
		ID: "st-1", Source: "s", Title: "NFL notes", URL: "https://example.com/nfl",
		CanonicalURL: "https://example.com/nfl", DedupeKey: "s|nfl",
		PublishedAt: time.Now().UTC().Add(-time.Hour),
	}}}
	app := New(WithRepository(repo), WithRelevanceClassifier(gateTestClassifier(t)))
	if _, _, err := app.publishableStories(context.Background(), time.Now().UTC()); err != nil {
		t.Fatalf("first read: %v", err)
	}
	if _, _, err := app.publishableStories(context.Background(), time.Now().UTC()); err != nil {
		t.Fatalf("second read: %v", err)
	}
	if repo.loads != 2 {
		t.Errorf("loads = %d; want one per cycle (2), no caching", repo.loads)
	}
	if app.StoryReads() != 2 {
		t.Errorf("storyReads = %d; want 2", app.StoryReads())
	}
}
