package turso

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage/sqlite"
	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage/turso/hranatest"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #480: SNAP-02 made the Turso adapter start its working-set read with
// TxOptions{ReadOnly: true}, which the pinned libSQL HTTP driver rejects
// before issuing any SQL, so production export failed with "begin working
// set: read only transactions are not supported". These tests drive the real
// driver against an in-process Hrana v2 server (package hranatest).

var httpAsOf = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

func httpScope() domain.StoryScope {
	return domain.StoryScope{From: httpAsOf.Add(-14 * 24 * time.Hour), Until: httpAsOf}
}

// newHTTPRepo migrates the fixture database, commits one generation through
// the backing SQLite handle and returns a Turso repository connected to the
// fixture over HTTP through the production constructor.
func newHTTPRepo(t *testing.T) (*hranatest.Server, *Repository, *Repository) {
	t.Helper()
	f := hranatest.New(t)
	if _, err := sqlite.MigrateDB(f.DB()); err != nil {
		t.Fatalf("migrate fixture: %v", err)
	}
	direct := &Repository{db: f.DB()}
	if _, err := direct.CommitIngest(context.Background(), domain.IngestCommitRequest{
		GenerationID: "gen-1", BaseRevision: "rev-1", AsOf: httpAsOf.Add(-2 * time.Hour),
		Stories: []domain.Story{tursoCommitStory("st-a", "https://example.com/a", httpAsOf.Add(-3*time.Hour))},
	}); err != nil {
		t.Fatalf("seed generation: %v", err)
	}

	r, err := NewRepository(f.URL(), "")
	if err != nil {
		t.Fatalf("open turso over HTTP: %v", err)
	}
	repo := r.(*Repository)
	t.Cleanup(func() { _ = repo.Close() })
	f.ResetTranscript()
	return f, repo, direct
}

// assertReadOnlyTransactions: every transaction the client opened since the
// last reset is a plain BEGIN that ran SELECTs only and ended as wantEnd.
func assertReadOnlyTransactions(t *testing.T, f *hranatest.Server, wantEnd string) []hranatest.Tx {
	t.Helper()
	txs := f.Transactions()
	if len(txs) == 0 {
		t.Fatal("no transaction reached the server; the read must run in one transaction")
	}
	for _, tx := range txs {
		if strings.ToUpper(strings.TrimSpace(tx.Begin)) != "BEGIN" {
			t.Errorf("transaction began with %q; want a plain BEGIN", tx.Begin)
		}
		if tx.End != wantEnd {
			t.Errorf("transaction ended with %q; want %s (statements %q)", tx.End, wantEnd, tx.Stmts)
		}
		for _, stmt := range tx.Stmts {
			if w := strings.ToUpper(hranatest.FirstWord(stmt)); w != "SELECT" && w != "WITH" {
				t.Errorf("read transaction ran a non-SELECT statement: %q", stmt)
			}
		}
	}
	return txs
}

// TestTursoHTTPReadPathsStartSupportedTransactions is the #480 regression:
// the working-set load and the committed-revision read succeed over the
// pinned HTTP driver, each in one consistent SELECT-only transaction.
func TestTursoHTTPReadPathsStartSupportedTransactions(t *testing.T) {
	f, repo, _ := newHTTPRepo(t)
	ctx := context.Background()

	ws, err := repo.LoadWorkingSet(ctx, httpScope(), httpAsOf)
	if err != nil {
		t.Fatalf("LoadWorkingSet over libSQL HTTP: %v", err)
	}
	if len(ws.Stories) != 1 || ws.Stories[0].ID != "st-a" {
		t.Fatalf("stories = %+v; want st-a", ws.Stories)
	}
	if ws.Revision == "" || ws.Stats.Queries < 5 {
		t.Errorf("working set = revision %q stats %+v; want a full load", ws.Revision, ws.Stats)
	}
	txs := assertReadOnlyTransactions(t, f, "COMMIT")
	if len(txs) != 1 {
		t.Errorf("working set used %d transactions; want exactly one", len(txs))
	}
	if len(txs) > 0 && len(txs[0].Stmts) < ws.Stats.Queries {
		t.Errorf("transaction ran %d statements; the %d load queries must all share it", len(txs[0].Stmts), ws.Stats.Queries)
	}

	f.ResetTranscript()
	rev, err := repo.LatestCommittedRevision(ctx)
	if err != nil {
		t.Fatalf("LatestCommittedRevision over libSQL HTTP: %v", err)
	}
	if rev != "rev-1" {
		t.Errorf("revision = %q; want rev-1", rev)
	}
	assertReadOnlyTransactions(t, f, "COMMIT")
}

// TestTursoHTTPWorkingSetIsolatedFromConcurrentGeneration: a generation and
// a correction rule committed by another connection while the load is in
// progress (after its first read, before the rules read) are not mixed into
// it; the next load observes both.
func TestTursoHTTPWorkingSetIsolatedFromConcurrentGeneration(t *testing.T) {
	f, repo, direct := newHTTPRepo(t)
	ctx := context.Background()

	var once sync.Once
	var writeErr error
	f.SetAfterStmt(func(_ string, inTx bool, stmt string) {
		// After the load's first read has pinned its snapshot, a concurrent
		// writer commits generation 2 with a new in-window story.
		if !inTx || strings.ToUpper(hranatest.FirstWord(stmt)) != "SELECT" {
			return
		}
		once.Do(func() {
			if writeErr = sqlite.NewRuleRepository(direct.db).SaveRule(domain.CorrectionRule{
				ID: "rule-late", Kind: domain.CorrectionMerge, StoryID: "st-b", IntoStoryID: "st-a",
			}); writeErr != nil {
				return
			}
			_, writeErr = direct.CommitIngest(ctx, domain.IngestCommitRequest{
				GenerationID: "gen-2", BaseRevision: "rev-2", AsOf: httpAsOf.Add(-time.Hour),
				Stories: []domain.Story{
					tursoCommitStory("st-b", "https://example.com/b", httpAsOf.Add(-90*time.Minute)),
				},
			})
		})
	})

	first, err := repo.LoadWorkingSet(ctx, httpScope(), httpAsOf)
	if err != nil {
		t.Fatalf("first load: %v", err)
	}
	if writeErr != nil {
		t.Fatalf("concurrent generation commit: %v", writeErr)
	}
	if first.Story("st-b") != nil || len(first.Stories) != 1 {
		t.Errorf("first load = %d stories; a generation committed during the load must not be mixed in", len(first.Stories))
	}
	if len(first.Rules) != 0 {
		t.Errorf("first load rules = %+v; a rule committed during the load must not be mixed in", first.Rules)
	}

	f.SetAfterStmt(nil)
	second, err := repo.LoadWorkingSet(ctx, httpScope(), httpAsOf)
	if err != nil {
		t.Fatalf("second load: %v", err)
	}
	if second.Story("st-a") == nil || second.Story("st-b") == nil {
		t.Errorf("second load = %+v; want st-a and st-b", second.Stories)
	}
	if len(second.Rules) != 1 || second.Rules[0].ID != "rule-late" {
		t.Errorf("second load rules = %+v; want rule-late", second.Rules)
	}
	if first.Revision == second.Revision {
		t.Error("the new generation must change the working-set revision")
	}
	rev, err := repo.LatestCommittedRevision(ctx)
	if err != nil || rev != "rev-2" {
		t.Errorf("revision = %q err=%v; want rev-2", rev, err)
	}
}

// TestTursoHTTPWorkingSetFailsClosedAndRollsBack: a read error mid-load
// rolls the transaction back and returns an error — never a partial or
// empty working set that could replace the last valid snapshot.
func TestTursoHTTPWorkingSetFailsClosedAndRollsBack(t *testing.T) {
	f, repo, _ := newHTTPRepo(t)
	ctx := context.Background()

	f.SetBeforeStmt(func(_ string, inTx bool, stmt string) error {
		if inTx && strings.Contains(stmt, "correction_rules") {
			return errors.New("injected read failure")
		}
		return nil
	})

	ws, err := repo.LoadWorkingSet(ctx, httpScope(), httpAsOf)
	if err == nil {
		t.Fatalf("load succeeded with %d stories; a read failure must fail the load", len(ws.Stories))
	}
	if ws != nil {
		t.Errorf("a failed load returned a working set: %+v", ws)
	}
	if !strings.Contains(err.Error(), "injected read failure") {
		t.Errorf("err = %v; want the injected failure", err)
	}
	assertReadOnlyTransactions(t, f, "ROLLBACK")

	// The failure left nothing behind: the next load reads the same data.
	f.SetBeforeStmt(nil)
	again, err := repo.LoadWorkingSet(ctx, httpScope(), httpAsOf)
	if err != nil || len(again.Stories) != 1 {
		t.Fatalf("reload after failure = %v, err %v", again, err)
	}
}
