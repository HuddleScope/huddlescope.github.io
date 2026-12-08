package turso

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

func TestTursoSourceHealth_RoundTrip(t *testing.T) {
	repo := newTestIngestRunRepo(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	in := domain.SourceHealthState{SourceID: "a", LastRunID: "r", LastAttemptAt: &at, Recent: "o"}
	if err := repo.SaveSourceHealth(ctx, []domain.SourceHealthState{in}); err != nil {
		t.Fatal(err)
	}
	got, err := repo.LoadSourceHealth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got["a"].Recent != "o" || !got["a"].LastAttemptAt.Equal(at) {
		t.Fatalf("got %+v", got["a"])
	}
}

// TestTursoSourceHealth_LogoRoundTrip (#407): the Turso adapter persists the
// bounded publisher logo metadata through the shared schema.
func TestTursoSourceHealth_LogoRoundTrip(t *testing.T) {
	repo := newTestIngestRunRepo(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	logo := domain.PublisherLogo{URL: "https://img.example.com/logo.svg", Provenance: domain.LogoFromAtomLogo, ObservedAt: at}
	if err := repo.SaveSourceHealth(ctx, []domain.SourceHealthState{{SourceID: "a", LastRunID: "r", Logo: &logo}}); err != nil {
		t.Fatal(err)
	}
	got, err := repo.LoadSourceHealth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if l := got["a"].Logo; l == nil || *l != logo {
		t.Fatalf("logo = %+v, want %+v", l, logo)
	}
}

func TestTursoSourceHealth_InitErrorPropagates(t *testing.T) {
	dsn := "libsql://h.turso.io?authToken=tok123456"
	repo := newIngestRunRepoFromDB(nil, dsn)
	repo.initErr = repo.wrapInitError(&ingestRedactProbeErr{msg: "dial " + dsn + ": refused"})
	repo.initOnce.Do(func() {})
	if _, err := repo.LoadSourceHealth(context.Background()); err == nil || strings.Contains(err.Error(), "tok123456") {
		t.Fatalf("load: want redacted init error, got %v", err)
	}
	if err := repo.SaveSourceHealth(context.Background(), nil); err == nil {
		t.Fatal("save: want init error")
	}
}
