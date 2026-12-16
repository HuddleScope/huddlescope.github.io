package application

import (
	"context"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestBuildSnapshot_LeagueSafeClusteringAndSections (issue #311): through the
// whole export, NFL and CFL "Lions" stories stay separate, a genuine
// CFL-to-NFL transaction is one story listed in both league sections, and
// every league gets its own ranking and latest news.
func TestBuildSnapshot_LeagueSafeClusteringAndSections(t *testing.T) {
	repo := storage.NewMemoryRepository()
	now := time.Date(2026, 9, 12, 18, 0, 0, 0, time.UTC)
	member := func(primary string, related ...string) *domain.CompetitionMembership {
		return &domain.CompetitionMembership{Primary: primary, Related: related}
	}
	for _, s := range []domain.Story{
		{ID: "nfl-lions", Title: "lions sign veteran quarterback to one-year deal", Source: "nfl-wire", Summary: "The Lions added depth at quarterback.", URL: "https://nfl.example/lions-qb", PublishedAt: now.Add(-2 * time.Hour), Competitions: member("nfl")},
		{ID: "cfl-lions", Title: "lions sign veteran quarterback to two-year deal", Source: "cfl-wire", Summary: "The Lions added depth at quarterback.", URL: "https://cfl.example/lions-qb", PublishedAt: now.Add(-time.Hour), Competitions: member("cfl")},
		{ID: "move-both", Title: "cfl star receiver signs with nfl team", Source: "wire", Summary: "A CFL all-star receiver signed an NFL contract.", URL: "https://wire.example/move", PublishedAt: now.Add(-3 * time.Hour), Competitions: member("nfl", "cfl")},
		{ID: "move-cfl", Title: "cfl star receiver signs with nfl team after season", Source: "cfl-wire", Summary: "A CFL all-star receiver signed an NFL contract.", URL: "https://cfl.example/move", PublishedAt: now.Add(-150 * time.Minute), Competitions: member("cfl")},
	} {
		if _, err := repo.Upsert(s); err != nil {
			t.Fatalf("Upsert: %v", err)
		}
	}
	app := New(withRecordedRepo(repo), WithClusterer(domain.NewClusterer()), WithScorer(domain.NewScorer()), WithTeamRegistry(domain.DefaultTeamRegistry()))
	snap, quarantined, _, _, err := app.buildSnapshot(context.Background(), now, time.Time{})
	if err != nil || len(quarantined) > 0 {
		t.Fatalf("buildSnapshot: %v (quarantined %v)", err, quarantined)
	}
	if len(snap.Stories) != 3 {
		t.Fatalf("got %d stories, want 3 (two Lions stories kept apart, one cross-league story)", len(snap.Stories))
	}
	leaguesOf := map[string][]string{}
	for _, st := range snap.Stories {
		leaguesOf[st.ID] = st.Leagues
	}
	sections := map[string]domain.SnapshotLeague{}
	for _, l := range snap.Leagues {
		sections[l.ID] = l
	}
	if len(sections) != 2 {
		t.Fatalf("league sections = %+v, want nfl and cfl", snap.Leagues)
	}
	var cross string
	for id, ls := range leaguesOf {
		if len(ls) == 2 {
			cross = id
		}
	}
	if cross == "" {
		t.Fatalf("no story concerns both leagues: %v", leaguesOf)
	}
	for _, l := range []string{"nfl", "cfl"} {
		sec := sections[l]
		if len(sec.Stories) != 2 {
			t.Errorf("%s section stories = %v, want its own story and the cross-league one", l, sec.Stories)
		}
		found := false
		for _, id := range sec.Stories {
			found = found || id == cross
		}
		if !found {
			t.Errorf("%s section misses the cross-league story", l)
		}
		if len(sec.Latest) == 0 {
			t.Errorf("%s section has no latest news", l)
		}
	}
	if err := snap.Validate(); err != nil {
		t.Fatalf("snapshot invalid: %v", err)
	}
}
