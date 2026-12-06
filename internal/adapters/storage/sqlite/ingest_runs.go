package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// IngestRunRepositoryTimeout bounds each repository operation so an unresponsive
// backend (e.g., a stalled Turso) surfaces as an error instead of blocking the
// caller (AC-3: fail closed).
const IngestRunRepositoryTimeout = 30 * time.Second

// IngestRunRepository implements domain.IngestRunRepository over an existing
// *sql.DB handle (driver-agnostic: modernc sqlite locally, libsql for Turso).
// The caller owns the handle and its migrations.
type IngestRunRepository struct {
	db *sql.DB
}

// NewIngestRunRepoFromDB wraps an existing *sql.DB handle. It does not open
// or migrate the database.
func NewIngestRunRepoFromDB(db *sql.DB) *IngestRunRepository {
	return &IngestRunRepository{db: db}
}

func opCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, IngestRunRepositoryTimeout)
}

// formatTime stores timestamps as UTC RFC3339 with second precision (the
// project-wide storage format: `YYYY-MM-DDTHH:MM:SSZ`, 20 chars).
func formatTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05Z")
}

func parseTime(s string) (time.Time, error) {
	return time.Parse("2006-01-02T15:04:05Z", s)
}

var ingestRunColumns = `run_id, origin, started_at, finished_at, status,
	sources_checked, sources_succeeded, entries_fetched, stories_created, stories_updated, error_summary,
	league_outcomes, league_scope, competition_ruleset, catalog_digest`

// marshalLeagueScope encodes a selective run's leagues (issue #310); a full
// run is stored as "".
func marshalLeagueScope(scope []string) string {
	return strings.Join(scope, ",")
}

func parseLeagueScope(raw string) []string {
	if raw == "" {
		return nil
	}
	return strings.Split(raw, ",")
}

// marshalLeagueOutcomes encodes a run's per-league outcomes (issue #307);
// none is stored as "".
func marshalLeagueOutcomes(o []domain.LeagueRunOutcome) string {
	if len(o) == 0 {
		return ""
	}
	b, err := json.Marshal(o)
	if err != nil {
		return ""
	}
	return string(b)
}

// scanIngestRun scans one row of ingest_runs (column order = ingestRunColumns).
func scanIngestRun(row interface{ Scan(...any) error }) (domain.IngestRun, error) {
	var (
		run        domain.IngestRun
		startedAt  string
		finishedAt sql.NullString
		status     string
		checked    int
		succeeded  int
		fetched    int
		created    int
		updated    int
		errSummary string
		leagues    string
		scope      string
	)
	err := row.Scan(&run.RunID, &run.Origin, &startedAt, &finishedAt, &status,
		&checked, &succeeded, &fetched, &created, &updated, &errSummary, &leagues, &scope,
		&run.CompetitionRuleset, &run.CatalogDigest)
	if err != nil {
		return domain.IngestRun{}, err
	}
	t, err := parseTime(startedAt)
	if err != nil {
		return domain.IngestRun{}, fmt.Errorf("parse started_at %q: %w", startedAt, err)
	}
	st, err := domain.ParseIngestRunStatus(status)
	if err != nil {
		return domain.IngestRun{}, err
	}
	run.StartedAt = t
	run.Status = st
	run.SourcesChecked = checked
	run.SourcesSucceeded = succeeded
	run.EntriesFetched = fetched
	run.StoriesCreated = created
	run.StoriesUpdated = updated
	run.ErrorSummary = errSummary
	run.LeagueScope = parseLeagueScope(scope)
	if leagues != "" {
		if err := json.Unmarshal([]byte(leagues), &run.Leagues); err != nil {
			return domain.IngestRun{}, fmt.Errorf("parse league_outcomes: %w", err)
		}
	}
	if finishedAt.Valid && finishedAt.String != "" {
		ft, err := parseTime(finishedAt.String)
		if err != nil {
			return domain.IngestRun{}, fmt.Errorf("parse finished_at %q: %w", finishedAt.String, err)
		}
		run.FinishedAt = &ft
	}
	return run, nil
}

// Create implements domain.IngestRunRepository. The status is forced to
// running: Create registers a run that just started (AC-6). INSERT OR REPLACE
// makes duplicate run_id registration idempotent.
func (r *IngestRunRepository) Create(ctx context.Context, run domain.IngestRun) error {
	ctx, cancel := opCtx(ctx)
	defer cancel()

	_, err := r.db.ExecContext(ctx, `
		INSERT OR REPLACE INTO ingest_runs (`+ingestRunColumns+`)
		VALUES (?, ?, ?, NULL, 'running', ?, ?, ?, ?, ?, '', '', ?, ?, ?)`,
		run.RunID, run.Origin, formatTime(run.StartedAt),
		run.SourcesChecked, run.SourcesSucceeded, run.EntriesFetched,
		run.StoriesCreated, run.StoriesUpdated, marshalLeagueScope(run.LeagueScope),
		run.CompetitionRuleset, run.CatalogDigest)
	if err != nil {
		return fmt.Errorf("create ingest run %s: %w", run.RunID, err)
	}
	return nil
}

// Finish implements domain.IngestRunRepository. It finalizes the run row by
// run_id with the derived status, finished_at, counters, and sanitized error
// summary. If no matching row exists (e.g., the runner process died before
// Create persisted), the row is inserted in finished form so history is not
// lost.
func (r *IngestRunRepository) Finish(ctx context.Context, run domain.IngestRun) error {
	ctx, cancel := opCtx(ctx)
	defer cancel()

	var finishedAt any
	if run.FinishedAt != nil {
		finishedAt = formatTime(*run.FinishedAt)
	}
	res, err := r.db.ExecContext(ctx, `
		UPDATE ingest_runs
		SET status = ?, finished_at = ?, sources_checked = ?, sources_succeeded = ?,
			entries_fetched = ?, stories_created = ?, stories_updated = ?, error_summary = ?,
			league_outcomes = ?, league_scope = ?, competition_ruleset = ?, catalog_digest = ?
		WHERE run_id = ?`,
		run.Status.String(), finishedAt, run.SourcesChecked, run.SourcesSucceeded,
		run.EntriesFetched, run.StoriesCreated, run.StoriesUpdated, run.ErrorSummary,
		marshalLeagueOutcomes(run.Leagues), marshalLeagueScope(run.LeagueScope),
		run.CompetitionRuleset, run.CatalogDigest, run.RunID)
	if err != nil {
		return fmt.Errorf("finish ingest run %s: %w", run.RunID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("finish ingest run %s: %w", run.RunID, err)
	}
	if n == 0 {
		// No row to update: record the finished run instead of losing it.
		_, err = r.db.ExecContext(ctx, `
			INSERT OR REPLACE INTO ingest_runs (`+ingestRunColumns+`)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			run.RunID, run.Origin, formatTime(run.StartedAt), finishedAt, run.Status.String(),
			run.SourcesChecked, run.SourcesSucceeded, run.EntriesFetched,
			run.StoriesCreated, run.StoriesUpdated, run.ErrorSummary, marshalLeagueOutcomes(run.Leagues),
			marshalLeagueScope(run.LeagueScope), run.CompetitionRuleset, run.CatalogDigest)
		if err != nil {
			return fmt.Errorf("finish ingest run %s (insert): %w", run.RunID, err)
		}
	}
	return nil
}

// LastSuccess implements domain.IngestRunRepository (AC-2): the most recent
// run with status ok/partial and a finished_at. Abandoned running rows,
// failed runs and selective runs (issue #310) never qualify.
func (r *IngestRunRepository) LastSuccess(ctx context.Context) (*domain.IngestRun, bool, error) {
	ctx, cancel := opCtx(ctx)
	defer cancel()

	rows, err := r.db.QueryContext(ctx, `
		SELECT `+ingestRunColumns+`
		FROM ingest_runs
		WHERE status IN ('ok', 'partial') AND finished_at IS NOT NULL AND finished_at != ''
			AND league_scope = ''
		ORDER BY finished_at DESC, started_at DESC
		LIMIT 1`)
	if err != nil {
		return nil, false, fmt.Errorf("query last success: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, false, fmt.Errorf("query last success: %w", err)
		}
		return nil, false, nil
	}
	run, err := scanIngestRun(rows)
	if err != nil {
		return nil, false, err
	}
	return &run, true, nil
}

// LastAttempt implements domain.IngestRunRepository: the most recent run of
// any status, including abandoned running rows (ordered by
// COALESCE(finished_at, started_at) DESC).
func (r *IngestRunRepository) LastAttempt(ctx context.Context) (*domain.IngestRun, bool, error) {
	ctx, cancel := opCtx(ctx)
	defer cancel()

	rows, err := r.db.QueryContext(ctx, `
		SELECT `+ingestRunColumns+`
		FROM ingest_runs
		ORDER BY COALESCE(finished_at, started_at) DESC, started_at DESC
		LIMIT 1`)
	if err != nil {
		return nil, false, fmt.Errorf("query last attempt: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, false, fmt.Errorf("query last attempt: %w", err)
		}
		return nil, false, nil
	}
	run, err := scanIngestRun(rows)
	if err != nil {
		return nil, false, err
	}
	return &run, true, nil
}

// RecentRuns implements domain.IngestRunHistory (issue #317): at most limit
// runs of any status and scope, newest first, ordered like LastAttempt.
func (r *IngestRunRepository) RecentRuns(ctx context.Context, limit int) ([]domain.IngestRun, error) {
	if limit <= 0 {
		return nil, nil
	}
	ctx, cancel := opCtx(ctx)
	defer cancel()

	rows, err := r.db.QueryContext(ctx, `
		SELECT `+ingestRunColumns+`
		FROM ingest_runs
		ORDER BY COALESCE(finished_at, started_at) DESC, started_at DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("query recent runs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var runs []domain.IngestRun
	for rows.Next() {
		run, err := scanIngestRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("query recent runs: %w", err)
	}
	return runs, nil
}

// Close satisfies the domain.IngestRunRepository contract. The repository
// does not own the handle (it was provided by the caller), so closing the
// shared handle here would break sibling repositories; only the reference is
// released.
func (r *IngestRunRepository) Close() error {
	return nil
}
