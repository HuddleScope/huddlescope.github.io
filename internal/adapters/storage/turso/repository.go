package turso

import (
	"context"
	"database/sql"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage/sqlite"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// NewRepository opens a Turso database and returns a domain.Repository.
// It runs schema migrations against the database.
func NewRepository(databaseURL, authToken string) (domain.Repository, error) {
	if databaseURL == "" {
		return nil, &ConfigError{
			Msg:    "TURSO_DATABASE_URL is required",
			Solve:  "set TURSO_DATABASE_URL to a Turso database URL (e.g., libsql://org-db.turso.io)",
			Secret: false,
		}
	}

	dsn, err := buildDSN(databaseURL, authToken)
	if err != nil {
		return nil, err
	}

	db, err := sql.Open("libsql", dsn)
	if err != nil {
		return nil, wrapError(err, dsn)
	}

	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, wrapError(err, dsn)
	}

	// Apply migrations on the open handle
	if _, err := sqlite.MigrateDB(db); err != nil {
		_ = db.Close()
		return nil, err
	}

	return &Repository{db: db}, nil
}

// Repository implements domain.Repository using Turso via the libsql driver.
type Repository struct {
	db *sql.DB
	// workingSetLimits configures the bounded working-set loads this
	// repository serves (issue #451); zero uses the domain defaults.
	workingSetLimits domain.WorkingSetLimits
}

// Upsert implements domain.Repository.Upsert.
func (r *Repository) Upsert(story domain.Story) (domain.UpsertStatus, error) {
	return sqlite.Upsert(r.db, story)
}

// UpsertArticle implements domain.Repository.UpsertArticle.
func (r *Repository) UpsertArticle(article domain.Article) error {
	return sqlite.UpsertArticle(r.db, article)
}

// List implements domain.Repository.List.
func (r *Repository) List() ([]domain.Story, error) {
	return sqlite.List(r.db)
}

// ListScoped implements domain.ScopedStoryLister (issue #307).
func (r *Repository) ListScoped(ctx context.Context, scope domain.StoryScope) ([]domain.Story, error) {
	return sqlite.ListScopedDB(ctx, r.db, scope)
}

// ReportStoryWindow implements domain.StoryWindowReporter (issue #427).
func (r *Repository) ReportStoryWindow(ctx context.Context, scope domain.StoryScope) (domain.StoryWindowReport, error) {
	return sqlite.ReportStoryWindowDB(ctx, r.db, scope)
}

// LoadWorkingSet implements domain.WorkingSetLoader (issue #451): the same
// bounded, single-transaction load as the SQLite adapter over libsql. The
// libSQL HTTP driver rejects read-only transaction options, so the load
// starts its transaction with the defaults (issue #480).
func (r *Repository) LoadWorkingSet(ctx context.Context, scope domain.StoryScope, asOf time.Time) (*domain.WorkingSet, error) {
	return sqlite.LoadWorkingSetDB(ctx, r.db, sqlite.ReadTxDefault, scope, asOf, r.workingSetLimits)
}

// SetWorkingSetLimits configures the capacity guardrails of the bounded
// working-set loads this repository serves (issue #451). Zero values use
// the documented defaults; negative values fail every load.
func (r *Repository) SetWorkingSetLimits(limits domain.WorkingSetLimits) {
	r.workingSetLimits = limits
}

// CommitIngest implements domain.IngestCommitter (issue #453 / SNAP-04): the
// same atomic generation commit as the SQLite adapter over libsql.
func (r *Repository) CommitIngest(ctx context.Context, req domain.IngestCommitRequest) (*domain.IngestCommitResult, error) {
	return sqlite.CommitIngestDB(ctx, r.db, req)
}

// LatestCommittedRevision implements domain.IngestCommitter.
func (r *Repository) LatestCommittedRevision(ctx context.Context) (string, error) {
	return sqlite.LatestCommittedRevisionDB(ctx, r.db, sqlite.ReadTxDefault)
}

// LatestCommittedAsOf implements domain.CommittedStateAsOf (issue #580 /
// SNAP-11): the committed state's anchor for the published snapshot identity —
// the newest successful ingest run that changed content.
func (r *Repository) LatestCommittedAsOf(ctx context.Context) (time.Time, error) {
	return sqlite.LatestContentChangeAtDB(ctx, r.db, sqlite.ReadTxDefault)
}

// ListPendingSnapshots implements domain.IngestCommitter.
func (r *Repository) ListPendingSnapshots(ctx context.Context) ([]domain.PendingSnapshot, error) {
	return sqlite.ListPendingSnapshotsDB(ctx, r.db)
}

// MarkSnapshotDelivered implements domain.IngestCommitter.
func (r *Repository) MarkSnapshotDelivered(ctx context.Context, generationID string) error {
	return sqlite.MarkSnapshotDeliveredDB(ctx, r.db, generationID)
}

// MarkSnapshotSuperseded implements domain.IngestCommitter.
func (r *Repository) MarkSnapshotSuperseded(ctx context.Context, generationID, supersededBy string) error {
	return sqlite.MarkSnapshotSupersededDB(ctx, r.db, generationID, supersededBy)
}

var _ domain.WorkingSetLoader = (*Repository)(nil)

var _ domain.IngestCommitter = (*Repository)(nil)

var _ domain.StoryWindowReporter = (*Repository)(nil)

// Count implements domain.Repository.Count.
func (r *Repository) Count() (int, error) {
	return sqlite.Count(r.db)
}

// Migrate applies schema migrations.
func (r *Repository) Migrate() error {
	_, err := sqlite.MigrateDB(r.db)
	return err
}

// Close closes the database connection.
func (r *Repository) Close() error {
	return r.db.Close()
}

// DB returns the underlying *sql.DB handle so companion repositories (e.g. the
// correction-rule repository) can share the connection.
func (r *Repository) DB() *sql.DB {
	return r.db
}

// Issue #29: the Turso repository keeps the ranking history in the same
// database, sharing the SQLite implementation.
var _ domain.RankHistoryStore = (*Repository)(nil)

// SaveRankObservation implements domain.RankHistoryStore.
func (r *Repository) SaveRankObservation(ctx context.Context, obs domain.RankObservation, pruneBefore time.Time) error {
	return sqlite.SaveRankObservation(ctx, r.db, obs, pruneBefore)
}

// LoadRankObservations implements domain.RankHistoryStore.
func (r *Repository) LoadRankObservations(ctx context.Context, from, to time.Time) ([]domain.RankObservation, error) {
	return sqlite.LoadRankObservations(ctx, r.db, from, to)
}

// LoadRankObservationsFor implements domain.ScopedRankHistoryStore (issue #427).
func (r *Repository) LoadRankObservationsFor(ctx context.Context, from, to time.Time, storyIDs []string) ([]domain.RankObservation, error) {
	return sqlite.LoadRankObservationsFor(ctx, r.db, from, to, storyIDs)
}
