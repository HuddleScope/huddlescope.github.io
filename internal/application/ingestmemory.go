package application

import (
	"context"
	"fmt"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// In-memory ingest orchestration (issue #452 / SNAP-03): the per-entry
// identity decisions — created, updated, unchanged, quarantined — run against
// one working-set-derived IngestMemory with no SQL in the hot path. The
// durable write still happens per changed story through the repository (its
// transactional merge stays authoritative); unchanged replays and
// quarantined identities skip the write entirely.
//
// A repository without the working-set contract keeps the legacy per-entry
// path; a failed working-set load is reported, never treated as empty state.

// ingestMemory wires the generation's in-memory state. It returns the graph
// and any failure that must surface in the ingest errors; a nil graph means
// the legacy path runs.
func (a *Application) beginIngestMemory(ctx context.Context, now func() time.Time) (*domain.IngestMemory, error) {
	loader, ok := a.repo.(domain.WorkingSetLoader)
	if !ok {
		return nil, nil
	}
	ws, err := loader.LoadWorkingSet(ctx, a.contentWindow(now()).Scope(nil), now())
	if err != nil {
		return nil, fmt.Errorf("load ingest working set: %w", err)
	}
	a.storyReads.Add(1)
	a.recordWorkingSet(ws)
	mem, err := domain.NewIngestMemory(ws, now)
	if err != nil {
		return nil, fmt.Errorf("build ingest memory: %w", err)
	}
	a.ingestMemory = mem
	return mem, nil
}

// ingestDecision runs the in-memory identity decision for one canonicalized
// story. write reports whether the durable path must run: quarantined and
// unchanged stories never reach storage in this generation.
func (a *Application) ingestDecision(story domain.Story) (domain.IngestDecision, bool, error) {
	if a.ingestMemory == nil {
		return domain.IngestDecision{}, true, nil
	}
	d, err := a.ingestMemory.Apply(story)
	if err != nil {
		return d, false, err
	}
	if d.Quarantined || d.Status == domain.UpsertUnchanged {
		return d, false, nil
	}
	return d, true, nil
}

// IngestChanges returns the last generation's deterministic change set, or
// nil when the in-memory path did not run.
func (a *Application) IngestChanges() []domain.IngestChange {
	if a.ingestMemory == nil {
		return nil
	}
	return a.ingestMemory.ChangesByID()
}
