package sqlite

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #453 / SNAP-04: SQLite/Turso adapter contract tests for the atomic
// generation commit — bounded writes, referential integrity, fencing, the
// committed-revision check, idempotent retries and outbox recovery.

func commitRepo(t *testing.T) *Repository {
	t.Helper()
	repo, err := NewRepository(filepath.Join(t.TempDir(), "commit.db"))
	if err != nil {
		t.Fatalf("NewRepository: %v", err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	return repo
}

func commitStory(id, url string, at time.Time) domain.Story {
	return domain.Story{
		ID: id, Source: "s", Title: "T " + id, Summary: "sum",
		URL: url, CanonicalURL: url, DedupeKey: "s|" + id,
		PublishedAt: at, FirstSeenAt: at,
	}
}

func commitRequest(t *testing.T, genID, base string, asOf time.Time, stories ...domain.Story) domain.IngestCommitRequest {
	t.Helper()
	return domain.IngestCommitRequest{
		GenerationID: genID, BaseRevision: base, AsOf: asOf,
		Stories: stories,
	}
}

// grantLease inserts a live lease row for the given holder and token.
func grantLease(t *testing.T, repo *Repository, holder string, token int64, ttl time.Duration) {
	t.Helper()
	_, err := repo.db.ExecContext(context.Background(), `
		INSERT INTO ingest_lease (lease_key, holder_id, fencing_token, lease_until, updated_at)
		VALUES (?, ?, 1, strftime('%Y-%m-%dT%H:%M:%SZ','now', ?), strftime('%Y-%m-%dT%H:%M:%SZ','now'))
		ON CONFLICT(lease_key) DO UPDATE SET
			holder_id = excluded.holder_id, fencing_token = 1,
			lease_until = excluded.lease_until, updated_at = excluded.updated_at`,
		LeaseKeyIngest, holder, fmt.Sprintf("%+d seconds", int64(ttl.Seconds())))
	if err != nil {
		t.Fatalf("grant lease: %v", err)
	}
}

func generationCount(t *testing.T, repo *Repository) int {
	t.Helper()
	var n int
	if err := repo.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM ingest_generations`).Scan(&n); err != nil {
		t.Fatalf("count generations: %v", err)
	}
	return n
}

// TestCommitIngestAtomicHappyPath: changed stories, the generation record and
// the pending-snapshot marker commit together; the stories are visible.
func TestCommitIngestAtomicHappyPath(t *testing.T) {
	repo := commitRepo(t)
	now := time.Now().UTC()
	req := commitRequest(t, "gen-1", "rev-0", now, commitStory("s1", "https://example.com/1", now.Add(-time.Hour)))

	res, err := CommitIngestDB(context.Background(), repo.db, req)
	if err != nil {
		t.Fatalf("CommitIngest: %v", err)
	}
	if res.Created != 1 || res.NoOp {
		t.Errorf("result = %+v; want 1 created", res)
	}
	stories, err := repo.List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(stories) != 1 || stories[0].ID != "s1" {
		t.Errorf("stored = %+v; want s1", stories)
	}
	pending, err := ListPendingSnapshotsDB(context.Background(), repo.db)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if len(pending) != 1 || pending[0].GenerationID != "gen-1" || pending[0].Revision != "rev-0" {
		t.Errorf("pending = %+v; want gen-1/rev-0", pending)
	}
	rev, err := LatestCommittedRevisionDB(context.Background(), repo.db, ReadTxReadOnly)
	if err != nil {
		t.Fatalf("revision: %v", err)
	}
	if rev != "rev-0" {
		t.Errorf("committed revision = %q; want rev-0", rev)
	}
}

// TestCommitIngestZeroEditorialWritesOnIdenticalInput: an identical ingest
// writes zero editorial rows; the operational generation record remains
// observable.
func TestCommitIngestZeroEditorialWritesOnIdenticalInput(t *testing.T) {
	repo := commitRepo(t)
	now := time.Now().UTC()
	story := commitStory("s1", "https://example.com/1", now.Add(-time.Hour))

	if _, err := CommitIngestDB(context.Background(), repo.db, commitRequest(t, "gen-1", "rev-0", now, story)); err != nil {
		t.Fatalf("first commit: %v", err)
	}
	res, err := CommitIngestDB(context.Background(), repo.db,
		commitRequest(t, "gen-2", "rev-1", now.Add(time.Minute), story))
	if err != nil {
		t.Fatalf("second commit: %v", err)
	}
	if !res.NoOp || res.Created != 0 || res.Updated != 0 {
		t.Errorf("result = %+v; want no-op", res)
	}
	stories, err := repo.List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(stories) != 1 {
		t.Errorf("stories = %d; the identical ingest must not duplicate", len(stories))
	}
	if generationCount(t, repo) != 2 {
		t.Error("the operational generation record must remain observable")
	}
}

// TestCommitIngestFenced: a deposed or expired lease holder can never commit;
// the live holder's token passes.
func TestCommitIngestFenced(t *testing.T) {
	repo := commitRepo(t)
	now := time.Now().UTC()
	req := commitRequest(t, "gen-1", "rev-0", now, commitStory("s1", "https://example.com/1", now.Add(-time.Hour)))
	req.HolderID = "host-a"
	req.FencingToken = 7

	// No lease row at all: the presented identity cannot be live.
	if _, err := CommitIngestDB(context.Background(), repo.db, req); !errors.Is(err, domain.ErrGenerationFenced) {
		t.Fatalf("no-lease commit err = %v; want fenced", err)
	}

	// A different holder: fenced.
	grantLease(t, repo, "host-b", 99, time.Hour)
	if _, err := CommitIngestDB(context.Background(), repo.db, req); !errors.Is(err, domain.ErrGenerationFenced) {
		t.Fatalf("other-holder commit err = %v; want fenced", err)
	}

	// The lease holder with the live token: commits.
	req.HolderID, req.FencingToken = "host-b", 1
	if _, err := CommitIngestDB(context.Background(), repo.db, req); err != nil {
		t.Fatalf("live-holder commit: %v", err)
	}

	// An expired lease: fenced even for the right holder.
	grantLease(t, repo, "host-b", 1, -time.Minute)
	req.GenerationID = "gen-2"
	req.AsOf = now.Add(time.Minute)
	if _, err := CommitIngestDB(context.Background(), repo.db, req); !errors.Is(err, domain.ErrGenerationFenced) {
		t.Fatalf("expired-lease commit err = %v; want fenced", err)
	}
}

// TestCommitIngestSupersededStaleWriter: a generation whose as-of predates a
// committed generation is superseded — a stale writer never advances.
func TestCommitIngestSupersededStaleWriter(t *testing.T) {
	repo := commitRepo(t)
	now := time.Now().UTC()
	if _, err := CommitIngestDB(context.Background(), repo.db,
		commitRequest(t, "gen-2", "rev-1", now.Add(time.Minute), commitStory("s2", "https://example.com/2", now))); err != nil {
		t.Fatalf("newer commit: %v", err)
	}
	_, err := CommitIngestDB(context.Background(), repo.db,
		commitRequest(t, "gen-1", "rev-0", now, commitStory("s1", "https://example.com/1", now)))
	if !errors.Is(err, domain.ErrGenerationSuperseded) {
		t.Fatalf("stale commit err = %v; want superseded", err)
	}
}

// TestCommitIngestSupersedesPendingExplicitly: committing a newer generation
// explicitly supersedes the earlier pending snapshot; the old delivery is
// never relabeled.
func TestCommitIngestSupersedesPendingExplicitly(t *testing.T) {
	repo := commitRepo(t)
	now := time.Now().UTC()
	if _, err := CommitIngestDB(context.Background(), repo.db,
		commitRequest(t, "gen-1", "rev-0", now, commitStory("s1", "https://example.com/1", now.Add(-time.Hour)))); err != nil {
		t.Fatalf("gen-1: %v", err)
	}
	res, err := CommitIngestDB(context.Background(), repo.db,
		commitRequest(t, "gen-2", "rev-1", now.Add(time.Minute), commitStory("s2", "https://example.com/2", now)))
	if err != nil {
		t.Fatalf("gen-2: %v", err)
	}
	if len(res.SupersededIDs) != 1 || res.SupersededIDs[0] != "gen-1" {
		t.Errorf("superseded = %v; want [gen-1]", res.SupersededIDs)
	}
	if err := MarkSnapshotDeliveredDB(context.Background(), repo.db, "gen-1"); !errors.Is(err, domain.ErrGenerationSuperseded) {
		t.Errorf("delivering the superseded generation err = %v; want superseded", err)
	}
}

// TestCommitIngestIdempotentRetry: re-committing an existing generation
// writes nothing and reports AlreadyExists — no duplicate articles or IDs.
func TestCommitIngestIdempotentRetry(t *testing.T) {
	repo := commitRepo(t)
	now := time.Now().UTC()
	req := commitRequest(t, "gen-1", "rev-0", now, commitStory("s1", "https://example.com/1", now.Add(-time.Hour)))
	if _, err := CommitIngestDB(context.Background(), repo.db, req); err != nil {
		t.Fatalf("first commit: %v", err)
	}
	res, err := CommitIngestDB(context.Background(), repo.db, req)
	if err != nil {
		t.Fatalf("retry commit: %v", err)
	}
	if !res.AlreadyExists {
		t.Errorf("result = %+v; want already_exists", res)
	}
	if generationCount(t, repo) != 1 {
		t.Error("the retry must not add a generation")
	}
	stories, err := repo.List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(stories) != 1 {
		t.Errorf("stories = %d; the retry must not duplicate", len(stories))
	}
}

// TestCommitIngestRollbackOnFailure: a failure before commit rolls back
// everything — no story, no generation, no outbox marker.
func TestCommitIngestRollbackOnFailure(t *testing.T) {
	repo := commitRepo(t)
	now := time.Now().UTC()
	// The expected-row-count check runs inside the transaction after the
	// story writes and before the generation record: a mismatch fails the
	// commit and everything rolls back.
	req := commitRequest(t, "gen-1", "rev-0", now,
		commitStory("s-ok", "https://example.com/ok", now.Add(-time.Hour)))
	req.StoriesCreate = 99
	if _, err := CommitIngestDB(context.Background(), repo.db, req); err == nil {
		t.Fatal("the expected-row-count mismatch must fail the commit")
	}
	if generationCount(t, repo) != 0 {
		t.Error("a rolled-back commit must leave no generation record")
	}
	pending, err := ListPendingSnapshotsDB(context.Background(), repo.db)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if len(pending) != 0 {
		t.Errorf("pending = %d; a rolled-back commit must leave no marker", len(pending))
	}
	stories, err := repo.List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(stories) != 0 {
		t.Errorf("stories = %d; a rolled-back commit must write nothing", len(stories))
	}
}

// TestCommitIngestBoundedBatch: an over-sized batch fails instead of
// silently splitting the logical commit.
func TestCommitIngestBoundedBatch(t *testing.T) {
	repo := commitRepo(t)
	now := time.Now().UTC()
	stories := make([]domain.Story, 0, commitMaxStories+1)
	for i := 0; i <= commitMaxStories; i++ {
		stories = append(stories, commitStory(string(rune('a'+i%26))+string(rune('0'+i/26)), "https://example.com/"+string(rune(i)), now))
	}
	req := commitRequest(t, "gen-1", "rev-0", now, stories...)
	if _, err := CommitIngestDB(context.Background(), repo.db, req); err == nil {
		t.Fatal("an over-sized batch must fail")
	}
}

// TestOutboxRecovery: a crash before delivery leaves the pending marker; the
// generation is reconstructible from its exact revision; delivery is
// idempotent and never relabels superseded data.
func TestOutboxRecovery(t *testing.T) {
	repo := commitRepo(t)
	now := time.Now().UTC()
	if _, err := CommitIngestDB(context.Background(), repo.db,
		commitRequest(t, "gen-1", "rev-0", now, commitStory("s1", "https://example.com/1", now.Add(-time.Hour)))); err != nil {
		t.Fatalf("commit: %v", err)
	}

	pending, err := ListPendingSnapshotsDB(context.Background(), repo.db)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if len(pending) != 1 || pending[0].Revision != "rev-0" || pending[0].Status != "pending" {
		t.Fatalf("pending = %+v", pending)
	}

	if err := MarkSnapshotDeliveredDB(context.Background(), repo.db, "gen-1"); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	// Idempotent re-delivery.
	if err := MarkSnapshotDeliveredDB(context.Background(), repo.db, "gen-1"); err != nil {
		t.Fatalf("re-deliver: %v", err)
	}
	pending, err = ListPendingSnapshotsDB(context.Background(), repo.db)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if len(pending) != 0 {
		t.Errorf("pending = %d; delivery must retire the marker", len(pending))
	}
	// An unknown marker is an error.
	if err := MarkSnapshotDeliveredDB(context.Background(), repo.db, "gen-x"); err == nil {
		t.Error("an unknown generation must not be deliverable")
	}
	// Supersede on a delivered marker is refused.
	if err := MarkSnapshotSupersededDB(context.Background(), repo.db, "gen-1", "gen-2"); err == nil {
		t.Error("superseding a delivered snapshot must fail")
	}
}

// TestCommitIngestRepositoryWiring: the Repository satisfies the committer
// contract and its methods behave identically over the handle.
func TestCommitIngestRepositoryWiring(t *testing.T) {
	repo := commitRepo(t)
	var committer domain.IngestCommitter = repo
	now := time.Now().UTC()
	req := commitRequest(t, "gen-1", "rev-0", now, commitStory("s1", "https://example.com/1", now.Add(-time.Hour)))
	if _, err := committer.CommitIngest(context.Background(), req); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if err := committer.MarkSnapshotDelivered(context.Background(), "gen-1"); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if repo.DB() == nil {
		t.Fatal("nil handle")
	}
}

// TestLatestCommittedAsOfAnchorsToTheCommittedState (issue #580 / SNAP-11):
// the committed state's anchor is the started_at of the newest successful run
// that CHANGED editorial content. A quiet run, a failed run and an abandoned
// running row never move it, and it is the zero time until a content-changing
// run is recorded — the export must never invent an anchor.
func TestLatestCommittedAsOfAnchorsToTheCommittedState(t *testing.T) {
	repo := commitRepo(t)
	ctx := context.Background()
	runs := NewIngestRunRepoFromDB(repo.db)

	finish := func(id string, started time.Time, status domain.IngestRunStatus, created, updated int) {
		t.Helper()
		fin := started.Add(40 * time.Second)
		run := domain.IngestRun{
			RunID: id, Origin: "test", StartedAt: started, FinishedAt: &fin,
			Status: status, EntriesFetched: created + updated,
			StoriesCreated: created, StoriesUpdated: updated,
		}
		if err := runs.Finish(ctx, run); err != nil {
			t.Fatalf("finish %s: %v", id, err)
		}
	}

	var stamper domain.CommittedStateAsOf = repo
	at, err := stamper.LatestCommittedAsOf(ctx)
	if err != nil {
		t.Fatalf("LatestCommittedAsOf: %v", err)
	}
	if !at.IsZero() {
		t.Fatalf("anchor before any run = %s; want the zero time", at)
	}

	base := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)

	// A quiet run (fetched, changed nothing) must not create an anchor, even
	// though it is the most recent successful run.
	finish("run-quiet", base.Add(60*time.Minute), domain.IngestRunOK, 0, 0)
	if at, err = stamper.LatestCommittedAsOf(ctx); err != nil || !at.IsZero() {
		t.Fatalf("anchor after a quiet run = %s (err %v); want the zero time", at, err)
	}

	// A failed run that would have changed content never qualifies.
	finish("run-failed", base.Add(90*time.Minute), domain.IngestRunFailed, 3, 0)
	if at, err = stamper.LatestCommittedAsOf(ctx); err != nil || !at.IsZero() {
		t.Fatalf("anchor after a failed run = %s (err %v); want the zero time", at, err)
	}

	// An abandoned running row never qualifies either.
	running := domain.IngestRun{RunID: "run-running", Origin: "test", StartedAt: base.Add(120 * time.Minute), Status: domain.IngestRunRunning}
	if err := runs.Create(ctx, running); err != nil {
		t.Fatalf("create running: %v", err)
	}
	if at, err = stamper.LatestCommittedAsOf(ctx); err != nil || !at.IsZero() {
		t.Fatalf("anchor after an abandoned run = %s (err %v); want the zero time", at, err)
	}

	// The first content-changing run anchors the state.
	content := base.Add(30 * time.Minute)
	finish("run-news", content, domain.IngestRunOK, 4, 1)
	if at, err = stamper.LatestCommittedAsOf(ctx); err != nil {
		t.Fatalf("LatestCommittedAsOf: %v", err)
	}
	if !at.Equal(content) {
		t.Fatalf("anchor = %s; want %s", at.Format(time.RFC3339), content.Format(time.RFC3339))
	}

	// A later quiet cycle leaves it untouched: this is what quiesces
	// publication.
	finish("run-quiet-2", base.Add(90*time.Minute), domain.IngestRunOK, 0, 0)
	if at, err = stamper.LatestCommittedAsOf(ctx); err != nil || !at.Equal(content) {
		t.Fatalf("anchor after a quiet cycle = %s (err %v); want it to stay at %s", at, err, content.Format(time.RFC3339))
	}

	// New news advances it.
	newer := base.Add(120 * time.Minute)
	finish("run-news-2", newer, domain.IngestRunPartial, 0, 2)
	if at, err = repo.LatestCommittedAsOf(ctx); err != nil || !at.Equal(newer) {
		t.Fatalf("anchor after new news = %s (err %v); want %s", at, err, newer.Format(time.RFC3339))
	}

	// The anchor read is independent of the generation revision contract.
	if _, err := CommitIngestDB(ctx, repo.db,
		commitRequest(t, "gen-1", "rev-0", content, commitStory("s1", "https://example.com/1", content.Add(-time.Hour)))); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if at, err = stamper.LatestCommittedAsOf(ctx); err != nil || !at.Equal(newer) {
		t.Fatalf("anchor after a generation commit = %s (err %v); want %s", at, err, newer.Format(time.RFC3339))
	}
}
