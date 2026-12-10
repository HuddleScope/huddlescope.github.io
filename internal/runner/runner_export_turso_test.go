package runner

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/publish"
	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/rss"
	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage/sqlite"
	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage/turso"
	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage/turso/hranatest"
	"github.com/HuddleScope/huddlescope.github.io/internal/application"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #480: the production export reads its working set from Turso over
// the libSQL HTTP driver. These tests run RunExport against the real Turso
// repository and driver, talking to an in-process Hrana v2 server.

var tursoExportNow = time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC)

// newTursoExportFixture migrates the fixture database and commits one
// generation of in-window stories through the backing handle.
func newTursoExportFixture(t *testing.T) *hranatest.Server {
	t.Helper()
	f := hranatest.New(t)
	if _, err := sqlite.MigrateDB(f.DB()); err != nil {
		t.Fatalf("migrate fixture: %v", err)
	}
	at := tursoExportNow.Add(-2 * time.Hour)
	story := domain.Story{
		ID: "st-turso", Source: "src-1", Title: "Turso export story", Summary: "A summary",
		URL: "https://example.invalid/turso", CanonicalURL: "https://example.invalid/turso",
		DedupeKey: "src-1|st-turso", PublishedAt: at, FirstSeenAt: at,
		Admission: &domain.AdmissionRecord{
			RulesetVersion: "r1", Policy: domain.AdmissionStrict, Decision: domain.RelevanceAcceptNFL,
		},
	}
	if _, err := sqlite.CommitIngestDB(context.Background(), f.DB(), domain.IngestCommitRequest{
		GenerationID: "gen-1", BaseRevision: "rev-1", AsOf: at, Stories: []domain.Story{story},
	}); err != nil {
		t.Fatalf("seed generation: %v", err)
	}
	f.ResetTranscript()
	return f
}

func tursoExportRunner(t *testing.T, cfg config.Config, f *hranatest.Server) *Runner {
	t.Helper()
	return NewRunner(
		WithOutput(&bytes.Buffer{}),
		WithErrorOutput(&bytes.Buffer{}),
		WithLoadConfig(func(path string, _ config.Overrides) (config.Config, error) { return cfg, nil }),
		WithNewRepository(func(config.StorageConfig) (domain.Repository, error) {
			repo, err := turso.NewRepository(f.URL(), "")
			if c, ok := repo.(interface{ Close() error }); ok && err == nil {
				t.Cleanup(func() { _ = c.Close() })
			}
			return repo, err
		}),
		WithNewIngestRunRepo(func(config.StorageConfig) (domain.IngestRunRepository, error) {
			return &exportFakeIngestRunRepo{}, nil
		}),
		WithNewApp(func(opts []application.Option) *application.Application { return application.New(opts...) }),
		WithNewPublisher(func() *publish.LogPublisher { return publish.NewLogPublisher() }),
		WithNewFetcher(func(source domain.FeedSource, opts ...rss.Option) domain.FeedFetcher {
			return fastFetcher{}
		}),
		WithNow(func() time.Time { return tursoExportNow }),
	)
}

// TestExportReadsWorkingSetFromTursoHTTP is the #480 export regression: the
// export succeeds over the pinned libSQL HTTP driver and its working set is
// read in one plain-BEGIN, SELECT-only transaction.
func TestExportReadsWorkingSetFromTursoHTTP(t *testing.T) {
	f := newTursoExportFixture(t)
	cfg := exportTestConfig(t, "false", "")
	r := tursoExportRunner(t, cfg, f)

	result := r.RunExport(context.Background(), false, cfg.DataDir, cfg.DataFile, cfg.HugoContentDir)
	if result.Error != nil {
		t.Fatalf("export over libSQL HTTP: %v", result.Error)
	}
	data, err := os.ReadFile(filepath.Join(cfg.DataDir, cfg.DataFile))
	if err != nil {
		t.Fatalf("read exported snapshot: %v", err)
	}
	if !strings.Contains(string(data), "Turso export story") {
		t.Errorf("exported snapshot does not contain the stored story:\n%s", data)
	}

	var reads int
	for _, tx := range f.Transactions() {
		if strings.ToUpper(strings.TrimSpace(tx.Begin)) != "BEGIN" {
			t.Errorf("transaction began with %q; want a plain BEGIN", tx.Begin)
		}
		readOnly := true
		for _, stmt := range tx.Stmts {
			if w := strings.ToUpper(hranatest.FirstWord(stmt)); w != "SELECT" && w != "WITH" {
				readOnly = false
			}
		}
		if readOnly && tx.End == "COMMIT" && len(tx.Stmts) >= 5 {
			reads++
		}
	}
	if reads == 0 {
		t.Errorf("no committed SELECT-only working-set transaction observed: %+v", f.Transactions())
	}
}

// TestExportTursoHTTPReadFailureKeepsLastSnapshot: a read failure during the
// Turso working-set load fails the export, rolls the read back and leaves
// the last valid snapshot untouched.
func TestExportTursoHTTPReadFailureKeepsLastSnapshot(t *testing.T) {
	f := newTursoExportFixture(t)
	cfg := exportTestConfig(t, "false", "")
	snapshot := filepath.Join(cfg.DataDir, cfg.DataFile)
	const lastValid = `{"last":"valid"}`
	if err := os.WriteFile(snapshot, []byte(lastValid), 0o600); err != nil {
		t.Fatalf("write last snapshot: %v", err)
	}
	f.SetBeforeStmt(func(_ string, inTx bool, stmt string) error {
		if inTx && strings.Contains(stmt, "correction_rules") {
			return errors.New("injected read failure")
		}
		return nil
	})

	r := tursoExportRunner(t, cfg, f)
	result := r.RunExport(context.Background(), false, cfg.DataDir, cfg.DataFile, cfg.HugoContentDir)
	if result.Error == nil {
		t.Fatal("export succeeded although the working-set read failed")
	}
	got, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	if string(got) != lastValid {
		t.Errorf("snapshot = %s; a failed export must not replace the last valid snapshot", got)
	}
	var rolledBack bool
	for _, tx := range f.Transactions() {
		if tx.End == "ROLLBACK" {
			rolledBack = true
		}
		if tx.End == "COMMIT" {
			for _, stmt := range tx.Stmts {
				if strings.Contains(stmt, "correction_rules") {
					t.Errorf("the failed read transaction committed: %+v", tx)
				}
			}
		}
	}
	if !rolledBack {
		t.Errorf("the failed read was not rolled back: %+v", f.Transactions())
	}
}
