package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

func TestSourceHealth_SaveLoadRoundTrip(t *testing.T) {
	repo, db := newIngestRunsTestDB(t)
	ctx := context.Background()

	empty, err := repo.LoadSourceHealth(ctx)
	if err != nil || len(empty) != 0 {
		t.Fatalf("fresh DB: %v, %v", empty, err)
	}

	at := utcTime("2026-11-20T12:00:00Z")
	until := at.Add(2 * time.Hour)
	full := domain.SourceHealthState{
		SourceID: "down", LastRunID: "run-1", LastAttemptAt: &at, LastSuccessAt: &at, LastNewItemsAt: &at,
		ConsecutiveFailures: 3, ConsecutiveNotModified: 0, Recent: "offf", MalformedLast: 1, MalformedTotal: 7,
		LastHTTPStatus: 503, LastError: "request failed with status 503", BackoffUntil: &until,
		LastReason: domain.ReasonUnavailable,
	}
	sparse := domain.SourceHealthState{SourceID: "never", LastRunID: "run-1"}
	if err := repo.SaveSourceHealth(ctx, []domain.SourceHealthState{full, sparse, {}}); err != nil {
		t.Fatal(err)
	}

	got, err := repo.LoadSourceHealth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("rows = %d, want 2 (empty source id skipped)", len(got))
	}
	d := got["down"]
	if d.LastRunID != "run-1" || d.ConsecutiveFailures != 3 || d.Recent != "offf" || d.MalformedLast != 1 ||
		d.MalformedTotal != 7 || d.LastHTTPStatus != 503 || d.LastError != full.LastError ||
		!d.LastAttemptAt.Equal(at) || !d.LastSuccessAt.Equal(at) || !d.LastNewItemsAt.Equal(at) || !d.BackoffUntil.Equal(until) || d.LastReason != domain.ReasonUnavailable {
		t.Fatalf("round trip mismatch: %+v", d)
	}
	n := got["never"]
	if n.LastAttemptAt != nil || n.LastSuccessAt != nil || n.LastNewItemsAt != nil || n.BackoffUntil != nil || n.LastReason != "" {
		t.Fatalf("nil timestamps must stay nil: %+v", n)
	}

	// Upsert by source id.
	d.ConsecutiveFailures, d.BackoffUntil, d.LastRunID = 0, nil, "run-2"
	if err := repo.SaveSourceHealth(ctx, []domain.SourceHealthState{d}); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.LoadSourceHealth(ctx)
	if len(got) != 2 || got["down"].ConsecutiveFailures != 0 || got["down"].BackoffUntil != nil || got["down"].LastRunID != "run-2" {
		t.Fatalf("upsert failed: %+v", got["down"])
	}

	// A malformed stored timestamp surfaces as an error.
	if _, err := db.Exec(`UPDATE source_health SET last_attempt_at = 'yesterday' WHERE source_id = 'down'`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.LoadSourceHealth(ctx); err == nil {
		t.Fatal("expected a parse error for a corrupt timestamp")
	}

	// Errors from a closed handle.
	_ = db.Close()
	if _, err := repo.LoadSourceHealth(ctx); err == nil {
		t.Fatal("expected an error on a closed DB (load)")
	}
	if err := repo.SaveSourceHealth(ctx, []domain.SourceHealthState{d}); err == nil {
		t.Fatal("expected an error on a closed DB (save)")
	}
}

// TestSourceHealth_GateCountersRoundTrip (#178, migration 014): the NFL gate
// counters of a gated source survive a save/load; an ungated source reads
// back without counters.
func TestSourceHealth_GateCountersRoundTrip(t *testing.T) {
	repo, _ := newIngestRunsTestDB(t)
	ctx := context.Background()
	gate := domain.RelevanceCounts{RulesetVersion: "2", Classified: 9, Accepted: 2, Rejected: 6, Ambiguous: 1}
	if err := repo.SaveSourceHealth(ctx, []domain.SourceHealthState{
		{SourceID: "mixed", LastRunID: "run-1", LastGate: &gate},
		{SourceID: "team", LastRunID: "run-1"},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := repo.LoadSourceHealth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if g := got["mixed"].LastGate; g == nil || *g != gate {
		t.Errorf("mixed gate = %+v, want %+v", g, gate)
	}
	if g := got["team"].LastGate; g != nil {
		t.Errorf("ungated source read back gate counters: %+v", g)
	}
}
