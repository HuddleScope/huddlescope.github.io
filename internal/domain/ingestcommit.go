package domain

import (
	"context"
	"errors"
	"time"
)

// Ingest generation persistence (issue #453 / SNAP-04): the in-memory diff
// of one generation is persisted atomically — changed stories, the
// generation record and the pending-snapshot marker in ONE transaction —
// fenced by the distributed lease and checked against the committed
// revision, so a stale writer can never advance the generation or publish
// partially committed state.

var (
	// ErrGenerationFenced: the caller's lease identity (holder + fencing
	// token) no longer matches the lease row, or the lease has expired. The
	// commit rolled back; the caller must stop all work.
	ErrGenerationFenced = errors.New("ingest generation fenced")
	// ErrGenerationSuperseded: a generation newer than this request's as-of
	// has committed: this writer's working state is stale. The commit rolled
	// back; the caller must rebuild from the new state (never relabel newer
	// data as the old revision).
	ErrGenerationSuperseded = errors.New("ingest generation superseded")
)

// IngestGenerationStatus is the lifecycle of a persisted generation. The
// strings are the persistence contract (ingest_generations.status).
type IngestGenerationStatus int

const (
	// IngestGenerationCommitted: the generation's stories, record and
	// pending-snapshot marker committed together.
	IngestGenerationCommitted IngestGenerationStatus = iota
	// IngestGenerationSuperseded: a newer generation committed and this
	// generation's pending delivery was explicitly superseded. It is never
	// relabeled or delivered as the newer revision.
	IngestGenerationSuperseded
	// IngestGenerationDelivered: the generation's snapshot was delivered.
	IngestGenerationDelivered
)

// String returns the stable persistence/JSON string form.
func (s IngestGenerationStatus) String() string {
	switch s {
	case IngestGenerationCommitted:
		return "committed"
	case IngestGenerationSuperseded:
		return "superseded"
	case IngestGenerationDelivered:
		return "delivered"
	default:
		return "unknown"
	}
}

// ParseIngestGenerationStatus parses a persisted status string.
func ParseIngestGenerationStatus(s string) (IngestGenerationStatus, error) {
	switch s {
	case "committed":
		return IngestGenerationCommitted, nil
	case "superseded":
		return IngestGenerationSuperseded, nil
	case "delivered":
		return IngestGenerationDelivered, nil
	default:
		return IngestGenerationCommitted, errors.New("unknown ingest generation status: " + s)
	}
}

// IngestCommitRequest is one generation's atomic persistence request.
//
// Identity: the generation carries the working-set-derived IDs and the fixed
// as-of; the writer identity is the lease holder and its fencing token, so
// the transaction can verify ownership before it writes anything.
type IngestCommitRequest struct {
	// GenerationID is the deterministic identity of this generation
	// (derived from the base revision and as-of), never random: a retry of
	// the same generation reuses it and is detected as a no-op.
	GenerationID string
	// BaseRevision is the working-set revision the generation was built
	// from: the exact revision a pending generation is reconstructible from.
	// The commit's stale-writer check compares as-of instants, so sequential
	// generations chain correctly.
	BaseRevision string
	// AsOf is the generation's fixed as-of instant.
	AsOf time.Time
	// HolderID and FencingToken identify the lease holder. Zero fencing
	// means "no lease enforcement" (single-host dev); the row still records
	// them for audit.
	HolderID      string
	FencingToken  int64
	Stories       []Story  // the changed stories to persist (created+updated)
	StableIDs     []string // expected stable story IDs, for row-count checks
	StoriesCreate int      // expected created count (no-op detection)
	StoriesUpdate int      // expected updated count
	StoriesSkip   int      // expected skipped count
	Heartbeat     []byte   // optional bounded operational metadata (secret-free)
}

// IngestCommitResult reports what one committed generation did.
type IngestCommitResult struct {
	GenerationID  string   `json:"generation_id"`
	Status        string   `json:"status"`
	Created       int      `json:"created"`
	Updated       int      `json:"updated"`
	Written       int      `json:"written"`
	Unchanged     int      `json:"unchanged"`
	NoOp          bool     `json:"no_op"`          // zero editorial rows written
	AlreadyExists bool     `json:"already_exists"` // idempotent retry detected
	SupersededIDs []string `json:"superseded_ids,omitempty"`
}

// PendingSnapshot is one generation awaiting snapshot delivery.
type PendingSnapshot struct {
	GenerationID string    `json:"generation_id"`
	Revision     string    `json:"revision"`
	AsOf         time.Time `json:"as_of"`
	Attempts     int       `json:"attempts"`
	Status       string    `json:"status"`
}

// CommittedStateAsOf is implemented by repositories that can report the as-of
// instant of the committed editorial state (issue #580 / SNAP-11).
//
// It is deliberately a SEPARATE optional interface from IngestCommitter: the
// published snapshot's content identity must be a function of the committed
// state, never of the moment it was packaged.
//
// The anchor is the start of the most recent successful ingest run that
// CHANGED editorial content (stories created or updated). A run that fetches
// the same feeds and finds nothing new changes nothing, so the anchor stays
// put across quiet cycles — which is exactly what lets the publication gate
// quiesce instead of redeploying identical content every cycle. The shared
// run history is what the production ingest path actually writes
// (Application.RunIngestOnly → ingest_runs); the generation commit of issue
// #453 is not on that path, so it cannot serve as the anchor.
//
// The zero time means "no run has changed content yet": the caller must not
// invent an anchor, it degrades explicitly.
type CommittedStateAsOf interface {
	// LatestCommittedAsOf returns the as-of of the committed state, or the
	// zero time when no content-changing run is recorded.
	LatestCommittedAsOf(ctx context.Context) (time.Time, error)
}

// IngestCommitter is the batch change-set persistence contract (issue #453).
// Implementations: sqlite (driver-agnostic over *sql.DB) and turso. The
// memory backend has no lease/revision state and does not implement it; the
// application keeps the per-entry path there.
//
// Contract (fail closed):
//   - CommitIngest writes the changed stories, the generation record and the
//     pending-snapshot marker in ONE transaction. A failure before commit
//     rolls everything back: no row is visible and nothing may be published.
//   - The transaction verifies the lease identity (holder + fencing token,
//     not expired) and that no newer generation has committed since this
//     generation's as-of. Both checks failing roll back; the errors are
//     ErrGenerationFenced and ErrGenerationSuperseded.
//   - Commits are idempotent per generation: re-committing an existing
//     generation ID returns AlreadyExists without writing anything.
//   - Committing a new generation explicitly supersedes any earlier pending
//     snapshot; the old delivery is marked superseded, never delivered as
//     the newer revision.
type IngestCommitter interface {
	CommitIngest(ctx context.Context, req IngestCommitRequest) (*IngestCommitResult, error)
	// LatestCommittedGeneration returns the most recent committed
	// generation's base revision, or "" when none exists.
	LatestCommittedRevision(ctx context.Context) (string, error)
	ListPendingSnapshots(ctx context.Context) ([]PendingSnapshot, error)
	MarkSnapshotDelivered(ctx context.Context, generationID string) error
	MarkSnapshotSuperseded(ctx context.Context, generationID, supersededBy string) error
}
