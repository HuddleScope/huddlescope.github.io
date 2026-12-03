package turso

import (
	"context"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestTursoRankHistory_RoundTrip (#29): the Turso repository keeps the
// ranking history through the migrated story_rank_history table.
func TestTursoRankHistory_RoundTrip(t *testing.T) {
	repo, err := NewRepository("file:"+t.TempDir()+"/rank.db", "")
	if err != nil {
		t.Fatalf("NewRepository: %v", err)
	}
	t.Cleanup(func() { _ = repo.(*Repository).Close() })
	store, ok := repo.(domain.RankHistoryStore)
	if !ok {
		t.Fatal("turso repository is not a RankHistoryStore")
	}
	ctx := context.Background()
	at := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	obs := domain.RankObservation{ObservedAt: at, Entries: []domain.RankEntry{{StoryID: "a", Rank: 1, Score: 9.5}}}
	if err := store.SaveRankObservation(ctx, obs, at.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err := store.LoadRankObservations(ctx, at, at.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got[0].Entries) != 1 || got[0].Entries[0] != obs.Entries[0] || !got[0].ObservedAt.Equal(at) {
		t.Errorf("Load = %+v", got)
	}
}
