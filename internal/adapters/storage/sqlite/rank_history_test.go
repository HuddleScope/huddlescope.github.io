package sqlite

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

func newRankHistoryRepo(t *testing.T) *Repository {
	t.Helper()
	repo, err := NewRepository(filepath.Join(t.TempDir(), "rank.db"))
	if err != nil {
		t.Fatalf("NewRepository: %v", err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	return repo
}

func rankObservation(at time.Time, ids ...string) domain.RankObservation {
	obs := domain.RankObservation{ObservedAt: at}
	for i, id := range ids {
		obs.Entries = append(obs.Entries, domain.RankEntry{StoryID: id, Rank: i + 1, Score: float64(100 - i)})
	}
	return obs
}

// TestRankHistory_RoundTrip (#29): observations come back oldest first,
// entries in rank order, within [from, to).
func TestRankHistory_RoundTrip(t *testing.T) {
	repo := newRankHistoryRepo(t)
	ctx := context.Background()
	t0 := utcTime("2026-12-03T10:00:00Z")
	for i, ids := range [][]string{{"a", "b"}, {"b", "a"}, {"c"}} {
		if err := repo.SaveRankObservation(ctx, rankObservation(t0.Add(time.Duration(i)*time.Hour), ids...), time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := repo.LoadRankObservations(ctx, t0, t0.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.RankObservation{rankObservation(t0, "a", "b"), rankObservation(t0.Add(time.Hour), "b", "a")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Load = %+v\nwant %+v", got, want)
	}
}

// TestRankHistory_SameBucketReplaces (#29): a rerun in the same bucket
// replaces the observation instead of adding to it (idempotency), and a
// story that left the ranking does not linger.
func TestRankHistory_SameBucketReplaces(t *testing.T) {
	repo := newRankHistoryRepo(t)
	ctx := context.Background()
	at := utcTime("2026-12-03T10:00:00Z")
	for _, ids := range [][]string{{"a", "b", "c"}, {"b", "a"}, {"b", "a"}} {
		if err := repo.SaveRankObservation(ctx, rankObservation(at, ids...), time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := repo.LoadRankObservations(ctx, at, at.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if want := []domain.RankObservation{rankObservation(at, "b", "a")}; !reflect.DeepEqual(got, want) {
		t.Errorf("Load = %+v\nwant %+v", got, want)
	}
}

// TestRankHistory_ScopedReadKeepsBuckets (issue #427): the ID-scoped read
// returns only the requested stories' entries but every bucket of the window,
// including buckets that rank none of them, so trend staleness is unchanged.
func TestRankHistory_ScopedReadKeepsBuckets(t *testing.T) {
	repo := newRankHistoryRepo(t)
	ctx := context.Background()
	t0 := utcTime("2026-12-03T10:00:00Z")
	// Bucket 0 ranks only "other"; bucket 1 ranks "a"; bucket 2 ranks "other".
	for i, ids := range [][]string{{"other"}, {"a", "other"}, {"other"}} {
		if err := repo.SaveRankObservation(ctx, rankObservation(t0.Add(time.Duration(i)*time.Hour), ids...), time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := repo.LoadRankObservationsFor(ctx, t0, t0.Add(3*time.Hour), []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("observations = %d; want 3 (every bucket of the window)", len(got))
	}
	if len(got[0].Entries) != 0 || len(got[2].Entries) != 0 {
		t.Errorf("buckets ranking none of the ids must keep no entries: %+v", got)
	}
	if len(got[1].Entries) != 1 || got[1].Entries[0].StoryID != "a" {
		t.Errorf("bucket 1 entries = %+v; want only a", got[1].Entries)
	}
	// Empty ids read every entry, like the unscoped read.
	all, err := repo.LoadRankObservationsFor(ctx, t0, t0.Add(3*time.Hour), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || len(all[1].Entries) != 2 {
		t.Errorf("unscoped read = %+v; want all entries", all)
	}
}

// TestRankHistory_Prunes (#29): each save deletes rows older than
// pruneBefore, so the table stays bounded.
func TestRankHistory_Prunes(t *testing.T) {
	repo := newRankHistoryRepo(t)
	ctx := context.Background()
	t0 := utcTime("2026-12-01T00:00:00Z")
	for i := 0; i < 48; i++ {
		at := t0.Add(time.Duration(i) * time.Hour)
		if err := repo.SaveRankObservation(ctx, rankObservation(at, "a", "b"), at.Add(-24*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	var rows int
	if err := repo.db.QueryRow(`SELECT count(*) FROM story_rank_history`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 25*2 { // the last save's bucket and the 24 before it
		t.Errorf("rows = %d; want %d", rows, 25*2)
	}
}

// TestRankHistory_Failures (#29): a missing observation time and a closed
// database are reported, never silently ignored.
func TestRankHistory_Failures(t *testing.T) {
	repo := newRankHistoryRepo(t)
	ctx := context.Background()
	if err := repo.SaveRankObservation(ctx, domain.RankObservation{}, time.Time{}); err == nil {
		t.Error("save without time: want error")
	}
	_ = repo.Close()
	if err := repo.SaveRankObservation(ctx, rankObservation(utcTime("2026-12-03T10:00:00Z"), "a"), time.Time{}); err == nil {
		t.Error("save on closed db: want error")
	}
	if _, err := repo.LoadRankObservations(ctx, time.Time{}, time.Now()); err == nil || !strings.Contains(err.Error(), "rank history") {
		t.Errorf("load on closed db: err = %v", err)
	}
}
