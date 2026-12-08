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

// TestSourceHealth_LogoRoundTrip (#407, migration 022): the publisher logo
// metadata survives a save/load, is replaced and cleared in place (one row
// per source, no history), and unsafe or unknown values are never stored.
func TestSourceHealth_LogoRoundTrip(t *testing.T) {
	repo, db := newIngestRunsTestDB(t)
	ctx := context.Background()
	at := utcTime("2026-12-08T09:00:00Z")
	logo := domain.PublisherLogo{URL: "https://img.example.com/logo.png", Provenance: domain.LogoFromRSSImage, Width: 144, Height: 40, ObservedAt: at}
	if err := repo.SaveSourceHealth(ctx, []domain.SourceHealthState{
		{SourceID: "with", LastRunID: "r1", Logo: &logo},
		{SourceID: "without", LastRunID: "r1"},
		{SourceID: "unsafe", LastRunID: "r1", Logo: &domain.PublisherLogo{URL: "javascript:alert(1)", Provenance: domain.LogoFromAtomLogo}},
		{SourceID: "badprov", LastRunID: "r1", Logo: &domain.PublisherLogo{URL: "https://img.example.com/x.png", Provenance: "og_image"}},
		{SourceID: "baddims", LastRunID: "r1", Logo: &domain.PublisherLogo{URL: "https://img.example.com/y.png", Provenance: domain.LogoFromAtomIcon, Width: -1, Height: 1 << 30}},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := repo.LoadSourceHealth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if l := got["with"].Logo; l == nil || *l != logo {
		t.Fatalf("with = %+v, want %+v", l, logo)
	}
	for _, id := range []string{"without", "unsafe", "badprov"} {
		if l := got[id].Logo; l != nil {
			t.Errorf("%s stored a logo: %+v", id, l)
		}
	}
	if l := got["baddims"].Logo; l == nil || l.Width != 0 || l.Height != 0 || !l.ObservedAt.IsZero() {
		t.Errorf("baddims = %+v, want bounded dimensions and no observed time", l)
	}

	// Replace, then clear: still one row per source.
	next := got["with"]
	next.Logo = &domain.PublisherLogo{URL: "https://img.example.com/new.svg", Provenance: domain.LogoFromAtomLogo, ObservedAt: at.Add(time.Hour)}
	if err := repo.SaveSourceHealth(ctx, []domain.SourceHealthState{next}); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.LoadSourceHealth(ctx)
	if l := got["with"].Logo; l == nil || l.URL != "https://img.example.com/new.svg" || l.Width != 0 {
		t.Fatalf("replaced = %+v", l)
	}
	next.Logo = nil
	if err := repo.SaveSourceHealth(ctx, []domain.SourceHealthState{next}); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.LoadSourceHealth(ctx)
	if got["with"].Logo != nil {
		t.Fatalf("cleared logo read back: %+v", got["with"].Logo)
	}
	var rows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM source_health WHERE source_id = 'with'`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("rows for source = %d (%v), want 1", rows, err)
	}

	// A corrupt observed timestamp surfaces as an error.
	if _, err := db.Exec(`UPDATE source_health SET logo_url = 'https://img.example.com/z.png', logo_observed_at = 'soon' WHERE source_id = 'with'`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.LoadSourceHealth(ctx); err == nil {
		t.Fatal("expected a parse error for a corrupt logo timestamp")
	}
}

// TestSourceHealth_LogoMigrationCompat (#407): a database at schema 021
// with existing source health rows migrates to 022 additively, and the
// existing rows read back without a logo.
func TestSourceHealth_LogoMigrationCompat(t *testing.T) {
	repo, db := newIngestRunsTestDB(t)
	ctx := context.Background()
	for _, col := range []string{"logo_url", "logo_provenance", "logo_width", "logo_height", "logo_observed_at"} {
		if _, err := db.Exec(`ALTER TABLE source_health DROP COLUMN ` + col); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`DELETE FROM schema_migrations WHERE version = 22`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO source_health (source_id, recent_outcomes, consecutive_failures) VALUES ('legacy', 'oof', 1)`); err != nil {
		t.Fatal(err)
	}
	versions, err := MigrateDB(db)
	if err != nil || len(versions) != 1 || versions[0] != 22 {
		t.Fatalf("MigrateDB = %v, %v; want [22]", versions, err)
	}
	got, err := repo.LoadSourceHealth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st := got["legacy"]; st.Recent != "oof" || st.ConsecutiveFailures != 1 || st.Logo != nil {
		t.Fatalf("legacy row = %+v", st)
	}
}
