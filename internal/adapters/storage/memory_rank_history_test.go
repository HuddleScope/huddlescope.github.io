package storage

import (
	"context"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestMemoryRankHistory (#29): replace per bucket, prune, load [from, to)
// oldest first; the memory repository exposes it.
func TestMemoryRankHistory(t *testing.T) {
	var store domain.RankHistoryStore = NewMemoryRepository()
	ctx := context.Background()
	t0 := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		at := t0.Add(time.Duration(i) * time.Hour)
		obs := domain.RankObservation{ObservedAt: at, Entries: []domain.RankEntry{{StoryID: "a", Rank: i + 1}}}
		if err := store.SaveRankObservation(ctx, obs, at.Add(-2*time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := store.SaveRankObservation(ctx, obs, at.Add(-2*time.Hour)); err != nil { // same bucket again
			t.Fatal(err)
		}
	}
	got, err := store.LoadRankObservations(ctx, t0, t0.Add(4*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !got[0].ObservedAt.Equal(t0.Add(2*time.Hour)) || got[1].Entries[0].Rank != 4 {
		t.Errorf("Load = %+v; want buckets 2h and 3h", got)
	}
	if n := store.(*MemoryRepository).Len(); n != 3 {
		t.Errorf("stored = %d; want 3 after pruning", n)
	}
}

// TestMemoryRankHistoryScopedRead (issue #427): every bucket of the window is
// returned, with only the entries of the requested stories.
func TestMemoryRankHistoryScopedRead(t *testing.T) {
	var store domain.ScopedRankHistoryStore = NewMemoryRepository()
	ctx := context.Background()
	t0 := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	for i, ids := range [][]string{{"other"}, {"a", "other"}} {
		obs := domain.RankObservation{ObservedAt: t0.Add(time.Duration(i) * time.Hour)}
		for j, id := range ids {
			obs.Entries = append(obs.Entries, domain.RankEntry{StoryID: id, Rank: j + 1})
		}
		if err := store.SaveRankObservation(ctx, obs, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.LoadRankObservationsFor(ctx, t0, t0.Add(2*time.Hour), []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("observations = %d; want 2 buckets", len(got))
	}
	if len(got[0].Entries) != 0 || len(got[1].Entries) != 1 || got[1].Entries[0].StoryID != "a" {
		t.Errorf("scoped read = %+v; want only a in bucket 1, bucket 0 empty", got)
	}
}
