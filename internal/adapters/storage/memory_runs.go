package storage

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// MemoryIngestRunRepository is a per-host, mutex-guarded in-memory
// implementation of domain.IngestRunRepository. It exists for the `memory`
// backend and unit tests; freshness commands over it must fail closed (a
// volatile per-host store cannot make a cross-host decision, plan §1.8).
type MemoryIngestRunRepository struct {
	mu     sync.RWMutex
	runs   map[string]domain.IngestRun
	health map[string]domain.SourceHealthState // issue #27
}

// NewMemoryIngestRunRepository creates an empty in-memory run store.
func NewMemoryIngestRunRepository() *MemoryIngestRunRepository {
	return &MemoryIngestRunRepository{runs: make(map[string]domain.IngestRun)}
}

// Create implements domain.IngestRunRepository (status forced to running).
func (r *MemoryIngestRunRepository) Create(_ context.Context, run domain.IngestRun) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	copied := run
	copied.Status = domain.IngestRunRunning
	copied.FinishedAt = nil
	copied.ErrorSummary = ""
	r.runs[run.RunID] = copied
	return nil
}

// Finish implements domain.IngestRunRepository (upsert by run_id).
func (r *MemoryIngestRunRepository) Finish(_ context.Context, run domain.IngestRun) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.runs[run.RunID] = run
	return nil
}

// LastSuccess implements domain.IngestRunRepository (AC-2): most recent full
// (non-selective, issue #310) run with status ok/partial and a FinishedAt.
func (r *MemoryIngestRunRepository) LastSuccess(_ context.Context) (*domain.IngestRun, bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var best *domain.IngestRun
	for i := range r.runs {
		run := r.runs[i]
		if !run.IsSuccess() || run.FinishedAt == nil || run.Selective() {
			continue
		}
		if best == nil || run.FinishedAt.After(*best.FinishedAt) {
			c := run
			best = &c
		}
	}
	if best == nil {
		return nil, false, nil
	}
	return best, true, nil
}

// LastAttempt implements domain.IngestRunRepository: most recent run of any
// status by COALESCE(FinishedAt, StartedAt).
func (r *MemoryIngestRunRepository) LastAttempt(_ context.Context) (*domain.IngestRun, bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.runs) == 0 {
		return nil, false, nil
	}
	keys := make([]string, 0, len(r.runs))
	for k := range r.runs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var best domain.IngestRun
	var bestTS time.Time
	first := true
	for _, k := range keys {
		run := r.runs[k]
		ts := run.StartedAt
		if run.FinishedAt != nil && run.FinishedAt.After(ts) {
			ts = *run.FinishedAt
		}
		if first || ts.After(bestTS) {
			best = run
			bestTS = ts
			first = false
		}
	}
	c := best
	return &c, true, nil
}

// RecentRuns implements domain.IngestRunHistory (issue #317): at most limit
// runs, newest first by COALESCE(FinishedAt, StartedAt), then StartedAt.
func (r *MemoryIngestRunRepository) RecentRuns(_ context.Context, limit int) ([]domain.IngestRun, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if limit <= 0 {
		return nil, nil
	}
	runs := make([]domain.IngestRun, 0, len(r.runs))
	for _, run := range r.runs {
		runs = append(runs, run)
	}
	at := func(run domain.IngestRun) time.Time {
		if run.FinishedAt != nil {
			return *run.FinishedAt
		}
		return run.StartedAt
	}
	sort.SliceStable(runs, func(i, j int) bool {
		ai, aj := at(runs[i]), at(runs[j])
		if !ai.Equal(aj) {
			return ai.After(aj)
		}
		if !runs[i].StartedAt.Equal(runs[j].StartedAt) {
			return runs[i].StartedAt.After(runs[j].StartedAt)
		}
		return runs[i].RunID > runs[j].RunID
	})
	if len(runs) > limit {
		runs = runs[:limit]
	}
	return runs, nil
}

var _ domain.IngestRunHistory = (*MemoryIngestRunRepository)(nil)

// Close implements domain.IngestRunRepository (nothing to release).
func (r *MemoryIngestRunRepository) Close() error {
	return nil
}

var _ domain.SourceHealthStore = (*MemoryIngestRunRepository)(nil)

// LoadSourceHealth implements domain.SourceHealthStore (issue #27).
func (r *MemoryIngestRunRepository) LoadSourceHealth(_ context.Context) (map[string]domain.SourceHealthState, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]domain.SourceHealthState, len(r.health))
	for k, v := range r.health {
		out[k] = v
	}
	return out, nil
}

// SaveSourceHealth implements domain.SourceHealthStore (issue #27).
func (r *MemoryIngestRunRepository) SaveSourceHealth(_ context.Context, states []domain.SourceHealthState) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.health == nil {
		r.health = make(map[string]domain.SourceHealthState)
	}
	for _, st := range states {
		if st.SourceID != "" {
			r.health[st.SourceID] = st
		}
	}
	return nil
}
