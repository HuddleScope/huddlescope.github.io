package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #29 (HS-029): the story repository also keeps the bounded ranking
// history (domain.RankHistoryStore) in the same database. The functions take
// a *sql.DB so the Turso repository shares them.

var _ domain.RankHistoryStore = (*Repository)(nil)

// SaveRankObservation implements domain.RankHistoryStore.
func (r *Repository) SaveRankObservation(ctx context.Context, obs domain.RankObservation, pruneBefore time.Time) error {
	return SaveRankObservation(ctx, r.db, obs, pruneBefore)
}

// LoadRankObservations implements domain.RankHistoryStore.
func (r *Repository) LoadRankObservations(ctx context.Context, from, to time.Time) ([]domain.RankObservation, error) {
	return LoadRankObservations(ctx, r.db, from, to)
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
func LoadRankObservations(ctx context.Context, db *sql.DB, from, to time.Time) ([]domain.RankObservation, error) {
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
