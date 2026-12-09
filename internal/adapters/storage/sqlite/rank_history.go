package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #29 (HS-029): the story repository also keeps the bounded ranking
// history (domain.RankHistoryStore) in the same database. The functions take
// a *sql.DB so the Turso repository shares them.

var _ domain.ScopedRankHistoryStore = (*Repository)(nil)

// SaveRankObservation implements domain.RankHistoryStore.
func (r *Repository) SaveRankObservation(ctx context.Context, obs domain.RankObservation, pruneBefore time.Time) error {
	return SaveRankObservation(ctx, r.db, obs, pruneBefore)
}

// LoadRankObservations implements domain.RankHistoryStore.
func (r *Repository) LoadRankObservations(ctx context.Context, from, to time.Time) ([]domain.RankObservation, error) {
	return LoadRankObservations(ctx, r.db, from, to)
}

// LoadRankObservationsFor implements domain.ScopedRankHistoryStore (issue #427).
func (r *Repository) LoadRankObservationsFor(ctx context.Context, from, to time.Time, storyIDs []string) ([]domain.RankObservation, error) {
	return LoadRankObservationsFor(ctx, r.db, from, to, storyIDs)
}

// SaveRankObservation replaces the rows of obs.ObservedAt with obs.Entries
// and prunes rows observed before pruneBefore, in one transaction.
func SaveRankObservation(ctx context.Context, db *sql.DB, obs domain.RankObservation, pruneBefore time.Time) error {
	ctx, cancel := opCtx(ctx)
	defer cancel()

	if obs.ObservedAt.IsZero() {
		return fmt.Errorf("save rank observation: missing observation time")
	}
	at := formatTime(obs.ObservedAt)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("save rank observation: %w", err)
	}
	fail := func(step string, err error) error {
		_ = tx.Rollback()
		return fmt.Errorf("save rank observation (%s): %w", step, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM story_rank_history WHERE observed_at = ?`, at); err != nil {
		return fail("replace", err)
	}
	for _, e := range obs.Entries {
		if e.StoryID == "" || e.Rank < 1 {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT OR REPLACE INTO story_rank_history (observed_at, story_id, rank, score) VALUES (?, ?, ?, ?)`,
			at, e.StoryID, e.Rank, e.Score); err != nil {
			return fail("insert "+e.StoryID, err)
		}
	}
	if !pruneBefore.IsZero() {
		if _, err := tx.ExecContext(ctx, `DELETE FROM story_rank_history WHERE observed_at < ?`, formatTime(pruneBefore)); err != nil {
			return fail("prune", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit rank observation: %w", err)
	}
	return nil
}

// LoadRankObservations returns the observations with from <= observed_at <
// to, oldest first, each with its entries in rank order.
func LoadRankObservations(ctx context.Context, db storyQuerier, from, to time.Time) ([]domain.RankObservation, error) {
	ctx, cancel := opCtx(ctx)
	defer cancel()

	rows, err := db.QueryContext(ctx, `
		SELECT observed_at, story_id, rank, score FROM story_rank_history
		WHERE observed_at >= ? AND observed_at < ?
		ORDER BY observed_at, rank, story_id`, formatTime(from), formatTime(to))
	if err != nil {
		return nil, fmt.Errorf("load rank history: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []domain.RankObservation
	for rows.Next() {
		var (
			raw string
			e   domain.RankEntry
		)
		if err := rows.Scan(&raw, &e.StoryID, &e.Rank, &e.Score); err != nil {
			return nil, fmt.Errorf("scan rank history: %w", err)
		}
		at, err := parseTime(raw)
		if err != nil {
			return nil, fmt.Errorf("rank history observed_at %q: %w", raw, err)
		}
		if n := len(out); n == 0 || !out[n-1].ObservedAt.Equal(at) {
			out = append(out, domain.RankObservation{ObservedAt: at})
		}
		out[len(out)-1].Entries = append(out[len(out)-1].Entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate rank history: %w", err)
	}
	return out, nil
}

// LoadRankObservationsFor returns the observations with from <= observed_at <
// to that rank one of storyIDs (issue #427), oldest first. Every bucket in the
// range that holds any observation is returned, including buckets that rank
// none of the requested stories: trend staleness is computed from the real
// bucket set, not from the buckets that happen to mention a requested story.
// An empty storyIDs reads all entries, like LoadRankObservations.
func LoadRankObservationsFor(ctx context.Context, db storyQuerier, from, to time.Time, storyIDs []string) ([]domain.RankObservation, error) {
	if len(storyIDs) == 0 {
		return LoadRankObservations(ctx, db, from, to)
	}
	ctx, cancel := opCtx(ctx)
	defer cancel()

	bucketRows, err := db.QueryContext(ctx, `
		SELECT DISTINCT observed_at FROM story_rank_history
		WHERE observed_at >= ? AND observed_at < ?
		ORDER BY observed_at`, formatTime(from), formatTime(to))
	if err != nil {
		return nil, fmt.Errorf("load rank history buckets: %w", err)
	}
	var buckets []time.Time
	for bucketRows.Next() {
		var raw string
		if err := bucketRows.Scan(&raw); err != nil {
			_ = bucketRows.Close()
			return nil, fmt.Errorf("scan rank history bucket: %w", err)
		}
		at, perr := parseTime(raw)
		if perr != nil {
			_ = bucketRows.Close()
			return nil, fmt.Errorf("rank history observed_at %q: %w", raw, perr)
		}
		buckets = append(buckets, at)
	}
	_ = bucketRows.Close()
	if err := bucketRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate rank history buckets: %w", err)
	}
	if len(buckets) == 0 {
		return nil, nil
	}

	ph := strings.TrimSuffix(strings.Repeat("?,", len(storyIDs)), ",")
	args := make([]any, 0, 2+len(storyIDs))
	args = append(args, formatTime(from), formatTime(to))
	for _, id := range storyIDs {
		args = append(args, id)
	}
	// #nosec G202: only static "?" placeholders are concatenated
	entryRows, err := db.QueryContext(ctx, `
		SELECT observed_at, story_id, rank, score FROM story_rank_history
		WHERE observed_at >= ? AND observed_at < ? AND story_id IN (`+ph+`)
		ORDER BY observed_at, rank, story_id`, args...)
	if err != nil {
		return nil, fmt.Errorf("load rank history entries: %w", err)
	}
	defer func() { _ = entryRows.Close() }()

	byBucket := map[string][]domain.RankEntry{}
	for entryRows.Next() {
		var (
			raw string
			e   domain.RankEntry
		)
		if err := entryRows.Scan(&raw, &e.StoryID, &e.Rank, &e.Score); err != nil {
			return nil, fmt.Errorf("scan rank history entry: %w", err)
		}
		byBucket[raw] = append(byBucket[raw], e)
	}
	if err := entryRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate rank history entries: %w", err)
	}
	out := make([]domain.RankObservation, 0, len(buckets))
	for _, at := range buckets {
		out = append(out, domain.RankObservation{ObservedAt: at, Entries: byBucket[formatTime(at)]})
	}
	return out, nil
}
