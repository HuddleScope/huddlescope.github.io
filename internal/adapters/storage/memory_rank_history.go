package storage

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// MemoryRankHistory is an in-memory domain.RankHistoryStore (issue #29) for
// tests and the memory backend. It keeps the history for the life of the
// process only.
type MemoryRankHistory struct {
	mu  sync.Mutex
	obs map[time.Time][]domain.RankEntry
}

var _ domain.ScopedRankHistoryStore = (*MemoryRankHistory)(nil)

// NewMemoryRankHistory returns an empty in-memory ranking history.
func NewMemoryRankHistory() *MemoryRankHistory {
	return &MemoryRankHistory{obs: map[time.Time][]domain.RankEntry{}}
}

// SaveRankObservation implements domain.RankHistoryStore.
func (m *MemoryRankHistory) SaveRankObservation(_ context.Context, obs domain.RankObservation, pruneBefore time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.obs[obs.ObservedAt.UTC()] = append([]domain.RankEntry(nil), obs.Entries...)
	for at := range m.obs {
		if !pruneBefore.IsZero() && at.Before(pruneBefore) {
			delete(m.obs, at)
		}
	}
	return nil
}

// LoadRankObservations implements domain.RankHistoryStore.
func (m *MemoryRankHistory) LoadRankObservations(_ context.Context, from, to time.Time) ([]domain.RankObservation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.RankObservation
	for at, entries := range m.obs {
		if !at.Before(from) && at.Before(to) {
			out = append(out, domain.RankObservation{ObservedAt: at, Entries: append([]domain.RankEntry(nil), entries...)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ObservedAt.Before(out[j].ObservedAt) })
	return out, nil
}

// LoadRankObservationsFor implements domain.ScopedRankHistoryStore (issue #427).
// Every bucket in the range is returned, with only the entries of storyIDs;
// a bucket that ranks none of them keeps no entries.
func (m *MemoryRankHistory) LoadRankObservationsFor(_ context.Context, from, to time.Time, storyIDs []string) ([]domain.RankObservation, error) {
	if len(storyIDs) == 0 {
		return m.LoadRankObservations(context.Background(), from, to)
	}
	wanted := make(map[string]bool, len(storyIDs))
	for _, id := range storyIDs {
		wanted[id] = true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.RankObservation
	for at, entries := range m.obs {
		if at.Before(from) || !at.Before(to) {
			continue
		}
		obs := domain.RankObservation{ObservedAt: at}
		for _, e := range entries {
			if wanted[e.StoryID] {
				obs.Entries = append(obs.Entries, e)
			}
		}
		out = append(out, obs)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ObservedAt.Before(out[j].ObservedAt) })
	return out, nil
}

// Len returns the number of stored observations.
func (m *MemoryRankHistory) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.obs)
}
