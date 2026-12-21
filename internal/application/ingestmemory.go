package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	start := time.Now()
	ws, err := loader.LoadWorkingSet(ctx, a.contentWindow(now()).Scope(nil), now())
	if err != nil {
		return nil, fmt.Errorf("load ingest working set: %w", err)
	}
	a.storyReads.Add(1)
	// Parent issue #431: instrument the ingest working-set load.
	a.recordStatement(workingSetRows(ws), 0, time.Since(start))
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

// ingestBatch prepares the generation's batch commit (issue #453 / SNAP-04).
// It returns the pending-stories buffer and whether the batch path is active:
// the committer must exist and the in-memory state must have loaded. Without
// both, the per-entry durable path runs unchanged.
func (a *Application) ingestBatch() (*[]domain.Story, bool) {
	committer, ok := a.repo.(domain.IngestCommitter)
	if !ok || a.ingestMemory == nil {
		return nil, false
	}
	_ = committer
	stories := []domain.Story{}
	return &stories, true
}

// commitIngestBatch persists the generation's changed stories in ONE atomic
// commit: changed stories, the generation record and the pending-snapshot
// marker share the transaction, fenced by the lease identity and checked
// against the committed generation. A failure before commit rolls everything
// back — nothing is published — and the error surfaces in the result; a
// retry of the whole run is idempotent (the generation record detects it).
//
// A generation with zero changed stories writes nothing at all: an identical
// ingest causes zero editorial row/link writes.
func (a *Application) commitIngestBatch(ctx context.Context, stories []domain.Story, result *domain.IngestionResult) {
	if len(stories) == 0 {
		return
	}
	committer, ok := a.repo.(domain.IngestCommitter)
	if !ok {
		return
	}
	req := domain.IngestCommitRequest{
		GenerationID: a.generationID(),
		BaseRevision: a.ingestMemory.Revision,
		AsOf:         a.ingestMemory.AsOf,
		HolderID:     a.ingestHolderID,
		FencingToken: a.ingestFencingToken,
		Stories:      stories,
		StoriesSkip:  result.StoriesSkipped,
	}
	start := time.Now()
	res, err := committer.CommitIngest(ctx, req)
	// Parent issue #431: instrument the generation commit (a failed commit's
	// rows are unknown; only completed statements are recorded).
	if err == nil {
		a.recordStatement(0, int64(len(req.Stories)), time.Since(start))
	}
	if err != nil {
		result.Errors = append(result.Errors, fmt.Errorf("commit ingest generation: %w", err))
		return
	}
	if res.AlreadyExists {
		// An idempotent retry: the generation already committed; its counts
		// are not re-applied.
		return
	}
	result.StoriesCreated += res.Created
	result.StoriesUpdated += res.Updated
	result.StoriesSkipped += res.Unchanged
}

// generationID derives the generation's deterministic identity from its base
// revision and fixed as-of: the same input state and clock always produce the
// same generation, so a retry is detected instead of duplicated.
func (a *Application) generationID() string {
	if a.ingestMemory == nil {
		return ""
	}
	sum := sha256.Sum256([]byte(a.ingestMemory.Revision + "|" + a.ingestMemory.AsOf.UTC().Format(time.RFC3339Nano)))
	return hex.EncodeToString(sum[:])[:32]
}
