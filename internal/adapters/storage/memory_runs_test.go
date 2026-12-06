package storage

import (
	"context"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

func TestMemoryIngestRunRepository(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryIngestRunRepository()
	defer func() { _ = repo.Close() }()

	// Empty: no attempts, no success.
	if _, ok, err := repo.LastAttempt(ctx); err != nil || ok {
		t.Errorf("LastAttempt on empty = ok=%v err=%v, want false/nil", ok, err)
	}
	if _, ok, err := repo.LastSuccess(ctx); err != nil || ok {
		t.Errorf("LastSuccess on empty = ok=%v err=%v, want false/nil", ok, err)
	}

	started := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	finished := started.Add(5 * time.Minute)
	run := domain.IngestRun{RunID: "mem-1", Origin: "local", StartedAt: started}

	// Create -> running.
	if err := repo.Create(ctx, run); err != nil {
		t.Fatalf("Create: %v", err)
	}
	attempt, ok, err := repo.LastAttempt(ctx)
	if err != nil || !ok || attempt.Status != domain.IngestRunRunning {
		t.Errorf("after create: %v ok=%v err=%v", attempt, ok, err)
	}

	// Finish -> ok.
	run.Status = domain.IngestRunOK
	run.FinishedAt = &finished
	run.SourcesChecked = 2
	run.SourcesSucceeded = 2
	if err := repo.Finish(ctx, run); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	success, ok, err := repo.LastSuccess(ctx)
	if err != nil || !ok || success.Status != domain.IngestRunOK {
		t.Errorf("after finish: %v ok=%v err=%v", success, ok, err)
	}
}

func TestMemoryIngestRunRepository_FailedNotSuccess(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryIngestRunRepository()
	defer func() { _ = repo.Close() }()

	finished := time.Now().UTC()
	run := domain.IngestRun{RunID: "mem-f", Origin: "local", StartedAt: finished, Status: domain.IngestRunFailed, FinishedAt: &finished}
	if err := repo.Create(ctx, run); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := repo.Finish(ctx, run); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if _, ok, _ := repo.LastSuccess(ctx); ok {
		t.Error("failed run must not be a success")
	}
}

func TestNewIngestRunRepository_Factory(t *testing.T) {
	// memory backend
	repo, err := NewIngestRunRepository(config.StorageConfig{Backend: "memory"})
	if err != nil {
		t.Fatalf("NewIngestRunRepository(memory): %v", err)
	}
	if _, ok := repo.(*MemoryIngestRunRepository); !ok {
		t.Errorf("memory backend returned %T, want *MemoryIngestRunRepository", repo)
	}
	defer func() { _ = repo.Close() }()

	// turso backend with a file: DSN (no network)
	tmpfile := t.TempDir() + "/ingest.db"
	repo, err = NewIngestRunRepository(config.StorageConfig{Backend: "turso", TursoURL: "file:" + tmpfile})
	if err != nil {
		t.Fatalf("NewIngestRunRepository(turso file:): %v", err)
	}
	defer func() { _ = repo.Close() }()

	// sqlite-file backend
	dbPath := t.TempDir() + "/ingest-file.db"
	repo, err = NewIngestRunRepository(config.StorageConfig{Backend: "sqlite-file", Path: dbPath})
	if err != nil {
		t.Fatalf("NewIngestRunRepository(sqlite-file): %v", err)
	}
	defer func() { _ = repo.Close() }()

	// unknown backend
	if _, err := NewIngestRunRepository(config.StorageConfig{Backend: "redis"}); err == nil {
		t.Error("expected error for unknown backend")
	}
}

func TestMemoryIngestRunRepository_SourceHealth(t *testing.T) {
	repo := NewMemoryIngestRunRepository()
	ctx := context.Background()
	got, err := repo.LoadSourceHealth(ctx)
	if err != nil || len(got) != 0 {
		t.Fatalf("empty store: %v %v", got, err)
	}
	if err := repo.SaveSourceHealth(ctx, []domain.SourceHealthState{{SourceID: "a", Recent: "o"}, {}}); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.LoadSourceHealth(ctx)
	if len(got) != 1 || got["a"].Recent != "o" {
		t.Fatalf("got %+v", got)
	}
	got["a"] = domain.SourceHealthState{SourceID: "a", Recent: "mutated"}
	again, _ := repo.LoadSourceHealth(ctx)
	if again["a"].Recent != "o" {
		t.Fatal("Load must return a copy")
	}
}

// TestMemoryLastSuccessIgnoresSelectiveRuns (issue #310).
func TestMemoryLastSuccessIgnoresSelectiveRuns(t *testing.T) {
	repo := NewMemoryIngestRunRepository()
	ctx := context.Background()
	at := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	later := at.Add(time.Hour)
	_ = repo.Finish(ctx, domain.IngestRun{RunID: "full", StartedAt: at, FinishedAt: &at, Status: domain.IngestRunOK})
	_ = repo.Finish(ctx, domain.IngestRun{RunID: "cfl", StartedAt: later, FinishedAt: &later, Status: domain.IngestRunOK, LeagueScope: []string{"cfl"}})
	got, ok, err := repo.LastSuccess(ctx)
	if err != nil || !ok || got.RunID != "full" {
		t.Fatalf("LastSuccess = %+v, %v, %v; want the full run", got, ok, err)
	}
}

func TestMemoryRecentRuns(t *testing.T) {
	r := NewMemoryIngestRunRepository()
	ctx := context.Background()
	base := time.Date(2026, 10, 15, 10, 0, 0, 0, time.UTC)
	f1, f3 := base.Add(time.Minute), base.Add(61*time.Minute)
	_ = r.Finish(ctx, domain.IngestRun{RunID: "a", StartedAt: base, FinishedAt: &f1, Status: domain.IngestRunOK})
	_ = r.Create(ctx, domain.IngestRun{RunID: "b", StartedAt: base.Add(30 * time.Minute)})
	_ = r.Finish(ctx, domain.IngestRun{RunID: "c", StartedAt: base.Add(60 * time.Minute), FinishedAt: &f3, Status: domain.IngestRunFailed})
	_ = r.Finish(ctx, domain.IngestRun{RunID: "d", StartedAt: base.Add(30 * time.Minute), FinishedAt: nil, Status: domain.IngestRunRunning})
	runs, err := r.RecentRuns(ctx, 3)
	if err != nil || len(runs) != 3 {
		t.Fatalf("RecentRuns = %v, %v", runs, err)
	}
	if runs[0].RunID != "c" || runs[1].RunID != "d" || runs[2].RunID != "b" {
		t.Fatalf("order = %s %s %s", runs[0].RunID, runs[1].RunID, runs[2].RunID)
	}
	if runs, _ := r.RecentRuns(ctx, 0); runs != nil {
		t.Fatal("limit 0")
	}
}
