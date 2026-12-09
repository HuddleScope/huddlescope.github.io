package turso

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage/sqlite"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #453 / SNAP-04: the Turso adapter contract tests. The committer is
// driver-agnostic: the same queries that run over libsql in production run
// here over a modernc sqlite handle (the network-free test pattern used by
// the lease and ingest-run tests).

func newCommitTestRepo(t *testing.T) *Repository {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "turso-commit.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := db.Exec("PRAGMA foreign_keys = ON"); err != nil {
		t.Fatalf("foreign keys: %v", err)
	}
	if _, err := sqlite.MigrateDB(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &Repository{db: db}
}

func tursoCommitStory(id, url string, at time.Time) domain.Story {
	return domain.Story{
		ID: id, Source: "s", Title: "T " + id, Summary: "sum",
		URL: url, CanonicalURL: url, DedupeKey: "s|" + id,
		PublishedAt: at, FirstSeenAt: at,
	}
}

// TestTursoCommitIngestContract: the atomic generation commit, fencing,
// revision check and outbox recovery over the Turso repository.
func TestTursoCommitIngestContract(t *testing.T) {
	repo := newCommitTestRepo(t)
	var committer domain.IngestCommitter = repo
	ctx := context.Background()
	now := time.Now().UTC()

	req := domain.IngestCommitRequest{
		GenerationID: "gen-1", BaseRevision: "rev-0", AsOf: now,
		Stories: []domain.Story{tursoCommitStory("s1", "https://example.com/1", now.Add(-time.Hour))},
	}
	res, err := committer.CommitIngest(ctx, req)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if res.Created != 1 {
		t.Errorf("result = %+v; want 1 created", res)
	}
	pending, err := committer.ListPendingSnapshots(ctx)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if len(pending) != 1 || pending[0].Revision != "rev-0" {
		t.Errorf("pending = %+v; want gen-1/rev-0", pending)
	}
	rev, err := committer.LatestCommittedRevision(ctx)
	if err != nil || rev != "rev-0" {
		t.Errorf("revision = %q err=%v; want rev-0", rev, err)
	}

	// Idempotent retry.
	res, err = committer.CommitIngest(ctx, req)
	if err != nil || !res.AlreadyExists {
		t.Fatalf("retry = %+v err=%v; want already_exists", res, err)
	}

	// Fencing: a presented identity without a live lease is fenced.
	fenced := req
	fenced.GenerationID = "gen-f"
	fenced.HolderID, fenced.FencingToken = "host-a", 3
	fenced.AsOf = now.Add(time.Minute)
	if _, err := committer.CommitIngest(ctx, fenced); !errors.Is(err, domain.ErrGenerationFenced) {
		t.Errorf("fenced commit err = %v; want fenced", err)
	}

	// Stale writer: an as-of older than the committed generation is
	// superseded.
	stale := req
	stale.GenerationID = "gen-stale"
	stale.AsOf = now.Add(-time.Hour)
	if _, err := committer.CommitIngest(ctx, stale); !errors.Is(err, domain.ErrGenerationSuperseded) {
		t.Errorf("stale commit err = %v; want superseded", err)
	}

	// Outbox recovery: delivery is recorded against the exact revision and
	// is idempotent.
	if err := committer.MarkSnapshotDelivered(ctx, "gen-1"); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if err := committer.MarkSnapshotDelivered(ctx, "gen-1"); err != nil {
		t.Fatalf("re-deliver: %v", err)
	}
	pending, err = committer.ListPendingSnapshots(ctx)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if len(pending) != 0 {
		t.Errorf("pending = %d; delivery must retire the marker", len(pending))
	}
}
