package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Ingest generation commit (issue #453 / SNAP-04): the in-memory diff of one
// generation persists atomically — changed stories, the generation record and
// the pending-snapshot marker in ONE transaction — fenced by the ingest lease
// and checked against the committed revision.

// commitMaxStories bounds one generation's statement batch: a commit writes
// at most this many story statements. Exceeding it fails the request instead
// of silently splitting the logical commit (the bounded working set already
// caps the realistic size).
const commitMaxStories = 5000

// CommitIngest implements domain.IngestCommitter.
//
// Transaction order (all inside one tx, rolled back on any failure):
//  1. Idempotency: an existing generation returns AlreadyExists, writing
//     nothing (a retry never duplicates articles or story IDs).
//  2. Fence: the lease row (when the lease table exists and the request
//     carries a fencing token) must still belong to the holder and not be
//     expired, evaluated by SQL 'now' — a skewed clock cannot pass.
//  3. Revision: no committed generation may be newer than this generation's
//     as-of: a stale writer is superseded, never ahead.
//  4. Supersede: any earlier pending snapshot is explicitly marked
//     superseded by this generation — the older delivery is never relabeled.
//  5. Stories: each changed story through the same transactional merge the
//     single-story upsert uses (identity, merge, primary-key updates); no
//     delete/reinsert of unchanged links, no write for unchanged rows.
//  6. Record + outbox: the generation row and its pending marker commit
//     with the data; nothing is published before this commit.
func CommitIngestDB(ctx context.Context, db *sql.DB, req domain.IngestCommitRequest) (*domain.IngestCommitResult, error) {
	if strings.TrimSpace(req.GenerationID) == "" {
		return nil, fmt.Errorf("commit ingest: generation ID required")
	}
	if len(req.Stories) > commitMaxStories {
		return nil, fmt.Errorf("commit ingest: %d stories exceeds the batch bound %d", len(req.Stories), commitMaxStories)
	}
	ctx, cancel := opCtx(ctx)
	defer cancel()

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin ingest commit: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// (1) Idempotent retry detection.
	var existing string
	err = tx.QueryRowContext(ctx, `SELECT status FROM ingest_generations WHERE generation_id = ?`, req.GenerationID).Scan(&existing)
	switch {
	case err == nil:
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit ingest (retry): %w", err)
		}
		return &domain.IngestCommitResult{GenerationID: req.GenerationID, Status: existing, AlreadyExists: true}, nil
	case !errors.Is(err, sql.ErrNoRows):
		return nil, fmt.Errorf("read generation %s: %w", req.GenerationID, err)
	}

	// (2) Lease fence: when a fencing token is presented, the lease row must
	// still be the caller's and unexpired (SQL 'now', never the client clock).
	if req.FencingToken > 0 {
		fenced, ferr := leaseFenced(ctx, tx, req.HolderID, req.FencingToken)
		if ferr != nil {
			return nil, ferr
		}
		if fenced {
			return nil, fmt.Errorf("%w: holder %q token %d no longer holds the ingest lease",
				domain.ErrGenerationFenced, req.HolderID, req.FencingToken)
		}
	}

	// (3) Committed-revision check: no generation may have committed a state
	// newer than this generation's as-of. A writer whose working state is
	// stale (another generation committed while it worked) is superseded,
	// never ahead. The as-of is the instant of the generation's working-set
	// load, so sequential generations (whose as-ofs advance) always pass.
	latest, err := latestCommittedAsOfTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	if !latest.IsZero() && latest.After(req.AsOf) {
		return nil, fmt.Errorf("%w: a generation committed at %s is newer than this generation's as-of %s",
			domain.ErrGenerationSuperseded, latest.Format(time.RFC3339), req.AsOf.UTC().Format(time.RFC3339))
	}

	now := req.AsOf.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}

	// (4) Supersede earlier pending deliveries explicitly.
	res, err := tx.ExecContext(ctx, `
		UPDATE snapshot_outbox SET status = 'superseded', superseded_by = ?, updated_at = ?
		WHERE status = 'pending'`, req.GenerationID, now.Format(time.RFC3339))
	if err != nil {
		return nil, fmt.Errorf("supersede pending snapshot: %w", err)
	}
	superseded, _ := res.RowsAffected()
	var supersededIDs []string
	if superseded > 0 {
		rows, qerr := tx.QueryContext(ctx, `SELECT generation_id FROM snapshot_outbox WHERE status = 'superseded' AND superseded_by = ?`, req.GenerationID)
		if qerr != nil {
			return nil, fmt.Errorf("list superseded: %w", qerr)
		}
		for rows.Next() {
			var id string
			if serr := rows.Scan(&id); serr != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("scan superseded: %w", serr)
			}
			supersededIDs = append(supersededIDs, id)
		}
		_ = rows.Close()
		if rerr := rows.Err(); rerr != nil {
			return nil, fmt.Errorf("superseded rows: %w", rerr)
		}
	}

	// (5) Persist the changed stories through the same transactional merge
	// the single-story path uses. Consolidated by primary key: each story is
	// resolved by identity and written only when its stored state changes.
	created, updated, unchanged := 0, 0, 0
	for _, story := range req.Stories {
		status, uerr := upsertStoryTx(tx, story)
		if uerr != nil {
			return nil, fmt.Errorf("commit story %s: %w", story.ID, uerr)
		}
		switch status {
		case domain.UpsertCreated:
			created++
		case domain.UpsertUpdated:
			updated++
		default:
			unchanged++
		}
	}
	written := created + updated
	if written != req.StoriesCreate+req.StoriesUpdate && (req.StoriesCreate > 0 || req.StoriesUpdate > 0) {
		return nil, fmt.Errorf("commit ingest: wrote %d stories, expected %d", written, req.StoriesCreate+req.StoriesUpdate)
	}

	// (6) Generation record + pending-snapshot marker, same commit.
	meta := string(req.Heartbeat)
	if len(meta) > 4096 {
		meta = meta[:4096]
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO ingest_generations
			(generation_id, base_revision, as_of, holder_id, fencing_token, status,
			 stories_created, stories_updated, stories_skipped, metadata, committed_at)
		VALUES (?, ?, ?, ?, ?, 'committed', ?, ?, ?, ?, ?)`,
		req.GenerationID, req.BaseRevision, now.Format(time.RFC3339), req.HolderID, req.FencingToken,
		req.StoriesCreate, req.StoriesUpdate, req.StoriesSkip, meta, now.Format(time.RFC3339)); err != nil {
		return nil, fmt.Errorf("insert generation %s: %w", req.GenerationID, err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO snapshot_outbox (generation_id, revision, as_of, status, updated_at)
		VALUES (?, ?, ?, 'pending', ?)`,
		req.GenerationID, req.BaseRevision, now.Format(time.RFC3339), now.Format(time.RFC3339)); err != nil {
		return nil, fmt.Errorf("insert outbox %s: %w", req.GenerationID, err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit ingest %s: %w", req.GenerationID, err)
	}
	return &domain.IngestCommitResult{
		GenerationID:  req.GenerationID,
		Status:        domain.IngestGenerationCommitted.String(),
		Created:       created,
		Updated:       updated,
		Written:       written,
		Unchanged:     unchanged,
		NoOp:          written == 0,
		SupersededIDs: supersededIDs,
	}, nil
}

// leaseFenced reports whether the presented lease identity is no longer the
// live holder (deposed, expired or absent). The expiry comparison uses SQL
// 'now', so a skewed client clock can never pass the fence.
func leaseFenced(ctx context.Context, tx *sql.Tx, holderID string, token int64) (bool, error) {
	var (
		currentHolder string
		currentToken  int64
	)
	err := tx.QueryRowContext(ctx, `
		SELECT holder_id, fencing_token
		FROM ingest_lease WHERE lease_key = ?`, LeaseKeyIngest).
		Scan(&currentHolder, &currentToken)
	if errors.Is(err, sql.ErrNoRows) {
		// No lease row at all: the presented identity cannot be live.
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("read lease fence: %w", err)
	}
	var expired int64
	if err := tx.QueryRowContext(ctx, `
		SELECT (strftime('%Y-%m-%dT%H:%M:%SZ','now') >= lease_until)
		FROM ingest_lease WHERE lease_key = ?`, LeaseKeyIngest).Scan(&expired); err != nil {
		return false, fmt.Errorf("evaluate lease expiry: %w", err)
	}
	if expired != 0 {
		return true, nil
	}
	return currentHolder != holderID || currentToken != token, nil
}

// latestCommittedAsOfTx returns the as-of of the most recent committed
// generation, or the zero time when none exists.
func latestCommittedAsOfTx(ctx context.Context, tx *sql.Tx) (time.Time, error) {
	var asOf string
	err := tx.QueryRowContext(ctx, `
		SELECT as_of FROM ingest_generations
		ORDER BY committed_at DESC, generation_id DESC LIMIT 1`).Scan(&asOf)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("read committed generation: %w", err)
	}
	t, perr := time.Parse(time.RFC3339, asOf)
	if perr != nil {
		return time.Time{}, fmt.Errorf("parse committed as_of %q: %w", asOf, perr)
	}
	return t.UTC(), nil
}

// CommitIngest implements domain.IngestCommitter over the repository handle.
func (r *Repository) CommitIngest(ctx context.Context, req domain.IngestCommitRequest) (*domain.IngestCommitResult, error) {
	return CommitIngestDB(ctx, r.db, req)
}

// LatestCommittedRevision implements domain.IngestCommitter.
func (r *Repository) LatestCommittedRevision(ctx context.Context) (string, error) {
	return LatestCommittedRevisionDB(ctx, r.db, ReadTxReadOnly)
}

// LatestCommittedAsOf implements domain.CommittedStateAsOf (issue #580 /
// SNAP-11): the as-of of the committed editorial state — the newest successful
// ingest run that changed content — the anchor the published snapshot's
// content identity derives from. The zero time means no content-changing run
// is recorded yet.
func (r *Repository) LatestCommittedAsOf(ctx context.Context) (time.Time, error) {
	return LatestContentChangeAtDB(ctx, r.db, ReadTxReadOnly)
}

// ListPendingSnapshots implements domain.IngestCommitter.
func (r *Repository) ListPendingSnapshots(ctx context.Context) ([]domain.PendingSnapshot, error) {
	return ListPendingSnapshotsDB(ctx, r.db)
}

// MarkSnapshotDelivered implements domain.IngestCommitter.
func (r *Repository) MarkSnapshotDelivered(ctx context.Context, generationID string) error {
	return MarkSnapshotDeliveredDB(ctx, r.db, generationID)
}

// MarkSnapshotSuperseded implements domain.IngestCommitter.
func (r *Repository) MarkSnapshotSuperseded(ctx context.Context, generationID, supersededBy string) error {
	return MarkSnapshotSupersededDB(ctx, r.db, generationID, supersededBy)
}

var _ domain.IngestCommitter = (*Repository)(nil)

// LatestCommittedRevisionDB returns the base revision of the most recent
// committed generation over an arbitrary handle, in a read transaction
// started for mode (issue #480).
func LatestCommittedRevisionDB(ctx context.Context, db *sql.DB, mode ReadTxMode) (string, error) {
	ctx, cancel := opCtx(ctx)
	defer cancel()
	tx, err := BeginReadTx(ctx, db, mode)
	if err != nil {
		return "", fmt.Errorf("begin revision read: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	rev, err := latestCommittedRevisionTx(ctx, tx)
	if err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("commit revision read: %w", err)
	}
	return rev, nil
}

// latestCommittedRevisionTx reads the base revision of the most recent
// generation (audit/reconstruction: the exact revision a pending generation
// is reconstructible from).
func latestCommittedRevisionTx(ctx context.Context, tx *sql.Tx) (string, error) {
	var rev string
	err := tx.QueryRowContext(ctx, `
		SELECT base_revision FROM ingest_generations
		ORDER BY committed_at DESC, generation_id DESC LIMIT 1`).Scan(&rev)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read committed revision: %w", err)
	}
	return rev, nil
}

// LatestContentChangeAtDB returns the as-of of the committed editorial state
// over an arbitrary handle, in a read transaction started for mode
// (issue #580 / SNAP-11): the started_at of the most recent successful ingest
// run that CHANGED content (stories created or updated).
//
// A run that fetches the same feeds and changes nothing does not qualify, so
// the anchor is stable across quiet cycles — the property that lets the
// publication gate quiesce. It reads the shared run history, which is what the
// production ingest path writes (Application.RunIngestOnly finishes an
// ingest_runs row with its counters); the issue #453 generation commit is not
// on that path and therefore cannot anchor publication.
//
// started_at (not finished_at) is the anchor: it is the instant the run's
// content window was fixed, it is monotonic across hosts, and it can never
// postdate a later export. The zero time means no content-changing run is
// recorded yet.
func LatestContentChangeAtDB(ctx context.Context, db *sql.DB, mode ReadTxMode) (time.Time, error) {
	ctx, cancel := opCtx(ctx)
	defer cancel()
	tx, err := BeginReadTx(ctx, db, mode)
	if err != nil {
		return time.Time{}, fmt.Errorf("begin committed as-of read: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	asOf, err := latestContentChangeAtTx(ctx, tx)
	if err != nil {
		return time.Time{}, err
	}
	if err := tx.Commit(); err != nil {
		return time.Time{}, fmt.Errorf("commit committed as-of read: %w", err)
	}
	return asOf, nil
}

// latestContentChangeAtTx reads the anchor described by
// LatestContentChangeAtDB. Selective runs (issue #310) qualify: they change
// content too. Abandoned 'running' rows and failed runs never do.
func latestContentChangeAtTx(ctx context.Context, tx *sql.Tx) (time.Time, error) {
	var started string
	err := tx.QueryRowContext(ctx, `
		SELECT started_at FROM ingest_runs
		WHERE status IN ('ok', 'partial')
			AND (stories_created > 0 OR stories_updated > 0)
		ORDER BY started_at DESC, run_id DESC LIMIT 1`).Scan(&started)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("read committed as-of: %w", err)
	}
	at, perr := parseTime(started)
	if perr != nil {
		return time.Time{}, fmt.Errorf("parse committed as-of %q: %w", started, perr)
	}
	return at.UTC(), nil
}

// ListPendingSnapshotsDB returns the outbox rows awaiting delivery over an
// arbitrary handle, oldest first. A crash before delivery leaves the marker
// behind; the pending generation is reconstructible from its exact revision.
func ListPendingSnapshotsDB(ctx context.Context, db *sql.DB) ([]domain.PendingSnapshot, error) {
	ctx, cancel := opCtx(ctx)
	defer cancel()
	rows, err := db.QueryContext(ctx, `
		SELECT generation_id, revision, as_of, attempts, status
		FROM snapshot_outbox WHERE status = 'pending'
		ORDER BY updated_at ASC, generation_id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list pending snapshots: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []domain.PendingSnapshot
	for rows.Next() {
		var (
			p    domain.PendingSnapshot
			asOf string
		)
		if serr := rows.Scan(&p.GenerationID, &p.Revision, &asOf, &p.Attempts, &p.Status); serr != nil {
			return nil, fmt.Errorf("scan pending snapshot: %w", serr)
		}
		t, perr := time.Parse(time.RFC3339, asOf)
		if perr != nil {
			return nil, fmt.Errorf("parse as_of %q: %w", asOf, perr)
		}
		p.AsOf = t.UTC()
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("pending snapshots: %w", err)
	}
	return out, nil
}

// MarkSnapshotDeliveredDB records the delivery over an arbitrary handle:
// against the generation's exact revision; an already-delivered marker is
// not an error (idempotent), but delivering a superseded generation is
// refused — newer data must never be labeled as the old revision.
func MarkSnapshotDeliveredDB(ctx context.Context, db *sql.DB, generationID string) error {
	ctx, cancel := opCtx(ctx)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delivery: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var status string
	err = tx.QueryRowContext(ctx, `SELECT status FROM snapshot_outbox WHERE generation_id = ?`, generationID).Scan(&status)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("snapshot %s has no outbox marker", generationID)
	case err != nil:
		return fmt.Errorf("read outbox %s: %w", generationID, err)
	case status == domain.IngestGenerationDelivered.String():
		return tx.Commit() // idempotent
	case status != domain.IngestGenerationCommitted.String() && status != "pending":
		return fmt.Errorf("%w: snapshot %s is %s and can never be delivered", domain.ErrGenerationSuperseded, generationID, status)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := tx.ExecContext(ctx, `
		UPDATE snapshot_outbox SET status = 'delivered', updated_at = ? WHERE generation_id = ?`,
		now, generationID); err != nil {
		return fmt.Errorf("mark delivered %s: %w", generationID, err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE ingest_generations SET status = 'delivered' WHERE generation_id = ?`, generationID); err != nil {
		return fmt.Errorf("mark generation delivered %s: %w", generationID, err)
	}
	return tx.Commit()
}

// MarkSnapshotSupersededDB records an explicit supersede over an arbitrary
// handle — the generation's data stays, its delivery is retired.
func MarkSnapshotSupersededDB(ctx context.Context, db *sql.DB, generationID, supersededBy string) error {
	ctx, cancel := opCtx(ctx)
	defer cancel()
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := db.ExecContext(ctx, `
		UPDATE snapshot_outbox SET status = 'superseded', superseded_by = ?, updated_at = ?
		WHERE generation_id = ? AND status = 'pending'`, supersededBy, now, generationID)
	if err != nil {
		return fmt.Errorf("supersede snapshot %s: %w", generationID, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var status string
		if qerr := db.QueryRowContext(ctx, `SELECT status FROM snapshot_outbox WHERE generation_id = ?`, generationID).Scan(&status); qerr != nil {
			return fmt.Errorf("read outbox %s: %w", generationID, qerr)
		}
		return fmt.Errorf("snapshot %s is not pending (%s)", generationID, status)
	}
	if _, err := db.ExecContext(ctx, `
		UPDATE ingest_generations SET status = 'superseded' WHERE generation_id = ?`, generationID); err != nil {
		return fmt.Errorf("mark generation superseded %s: %w", generationID, err)
	}
	return nil
}
