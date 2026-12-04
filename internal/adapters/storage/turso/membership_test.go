package turso

import (
	"context"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage/sqlite"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestTurso_LeagueMemberships runs the ML-02 contract through the Turso
// adapter (libsql driver): one URL identity from two feeds with both
// memberships, filtered reads without duplicates, a safe migration rerun,
// and a backfill/validate pass on the same handle.
func TestTurso_LeagueMemberships(t *testing.T) {
	ctx := context.Background()
	repo, err := NewRepository("file:"+t.TempDir()+"/ml02.db", "")
	if err != nil {
		t.Fatalf("NewRepository: %v", err)
	}
	r := repo.(*Repository)
	defer func() { _ = r.Close() }()

	at := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	entry := func(id, src, url string, leagues ...string) domain.Story {
		return domain.Story{ID: id, Source: src, DedupeKey: src + "|" + url, Title: "t", Summary: "s",
			URL: url, CanonicalURL: url, PublishedAt: at, Competitions: domain.SourceHintMembership(leagues)}
	}
	for _, s := range []domain.Story{
		entry("a|nfl-feed", "nfl-feed", "https://www.example.com/a/", "nfl"),
		entry("a|cfl-feed", "cfl-feed", "https://example.com/a?utm_source=rss", "cfl"),
		entry("b|legacy", "legacy", "https://example.com/b"), // no membership yet
	} {
		if _, err := r.Upsert(s); err != nil {
			t.Fatalf("Upsert %s: %v", s.ID, err)
		}
	}
	cfl, err := r.ListScoped(ctx, domain.StoryScope{Competitions: []string{"cfl"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfl) != 1 || cfl[0].Competitions == nil || !cfl[0].Competitions.Concerns("nfl") || !cfl[0].Competitions.Concerns("cfl") {
		t.Fatalf("cfl scope = %+v; want the shared URL once with nfl and cfl", cfl)
	}
	both, err := r.ListScoped(ctx, domain.StoryScope{Competitions: []string{"nfl", "cfl"}})
	if err != nil || len(both) != 1 {
		t.Fatalf("nfl+cfl scope = %d stories, %v; want 1 (no fan-out)", len(both), err)
	}
	global, err := r.ListScoped(ctx, domain.StoryScope{})
	if err != nil || len(global) != 2 {
		t.Fatalf("global scope = %d stories, %v; want 2", len(global), err)
	}

	if v, err := sqlite.MigrateDB(r.DB()); err != nil || len(v) != 0 {
		t.Fatalf("migration rerun = %v, %v; want none", v, err)
	}

	store := sqlite.NewMembershipStoreFromDB(r.DB())
	plan, err := store.PlanBackfill(ctx, "nfl")
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Changes) != 1 || plan.Changes[0].Next.Status != domain.MembershipReview {
		t.Fatalf("plan = %+v; want only the gate-less legacy row flagged for review", plan.Changes)
	}
	if _, _, err := store.ApplyBackfill(ctx, plan.Changes, 10, nil); err != nil {
		t.Fatal(err)
	}
	v, err := store.Validate(ctx, []string{"nfl", "cfl"})
	if err != nil || len(v.Problems()) != 0 {
		t.Fatalf("Validate = %v, %v", v.Problems(), err)
	}
}
