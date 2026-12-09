package application

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestBuildSnapshot_SiteSections (issue #313): with a competition registry,
// the export adds the grouping sections, places every team in its league
// conference and division, and builds the competitions index; the story
// pages carry the same leagues as their snapshot stories.
func TestBuildSnapshot_SiteSections(t *testing.T) {
	repo := storage.NewMemoryRepository()
	now := time.Date(2026, 9, 12, 18, 0, 0, 0, time.UTC)
	member := func(primary string, related ...string) *domain.CompetitionMembership {
		return &domain.CompetitionMembership{Primary: primary, Related: related}
	}
	for _, s := range []domain.Story{
		{ID: "nfl-1", Title: "chiefs agree to extension with star quarterback", Source: "nfl-wire", Summary: "Kansas City extends its quarterback.", URL: "https://nfl.example/chiefs", PublishedAt: now.Add(-time.Hour), Teams: []string{"chiefs"}, Competitions: member("nfl")},
		{ID: "fbs-1", Title: "alabama names new defensive coordinator", Source: "cfb-wire", Summary: "The Crimson Tide fill a coaching role.", URL: "https://cfb.example/alabama", PublishedAt: now.Add(-2 * time.Hour), Competitions: member("ncaa-fbs")},
	} {
		if _, err := repo.Upsert(s); err != nil {
			t.Fatalf("Upsert: %v", err)
		}
	}
	competitions, err := domain.NewCompetitionRegistry([]string{"nfl"},
		domain.Competition{ID: "nfl", Name: "National Football League", ShortName: "NFL", Kind: domain.CompetitionLeague, Enabled: true,
			Conferences: []domain.Conference{{ID: "afc", Name: "American Football Conference", Divisions: []domain.Division{{ID: "afc-west", Name: "AFC West"}}}}},
		domain.Competition{ID: "ncaa", Name: "NCAA Division I Football", ShortName: "NCAA", Kind: domain.CompetitionGrouping, Enabled: true},
		domain.Competition{ID: "ncaa-fbs", Name: "NCAA Division I FBS", ShortName: "FBS", Kind: domain.CompetitionLeague, Parent: "ncaa", Enabled: true},
		domain.Competition{ID: "ncaa-fcs", Name: "NCAA Division I FCS", ShortName: "FCS", Kind: domain.CompetitionLeague, Parent: "ncaa", Enabled: false},
	)
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	teams := domain.NewTeamRegistry(domain.Team{Slug: "chiefs", Name: "Kansas City Chiefs", ShortName: "Chiefs", Abbreviation: "KC", Division: "afc west", League: "nfl", Aliases: []string{"chiefs"}})
	app := New(withRecordedRepo(repo), WithClusterer(domain.NewClusterer()), WithScorer(domain.NewScorer()),
		WithTeamRegistry(teams), WithCompetitionRegistry(competitions))
	snap, quarantined, _, _, err := app.buildSnapshot(context.Background(), now)
	if err != nil || len(quarantined) > 0 {
		t.Fatalf("buildSnapshot: %v (quarantined %v)", err, quarantined)
	}
	if err := snap.Validate(); err != nil {
		t.Fatalf("snapshot invalid: %v", err)
	}
	var sectionIDs []string
	for _, l := range snap.Leagues {
		sectionIDs = append(sectionIDs, l.ID)
	}
	if !slices.Equal(sectionIDs, []string{"ncaa", "ncaa-fbs", "nfl"}) {
		t.Errorf("sections = %v, want the NCAA grouping section beside its league", sectionIDs)
	}
	if len(snap.Teams) != 1 || snap.Teams[0].League != "nfl" || snap.Teams[0].Conference != "afc" || snap.Teams[0].DivisionID != "afc-west" {
		t.Errorf("teams = %+v, want the Chiefs placed in nfl/afc/afc-west", snap.Teams)
	}
	states := map[string]string{}
	for _, c := range snap.Competitions {
		states[c.ID] = c.State
	}
	want := map[string]string{"nfl": "active", "ncaa": "active", "ncaa-fbs": "active", "ncaa-fcs": "disabled"}
	for id, st := range want {
		if states[id] != st {
			t.Errorf("competition %s state = %q, want %q (all: %v)", id, states[id], st, states)
		}
	}

	// Story pages carry the same leagues as their snapshot stories.
	app.publishedGroups, app.publishedAsOf = app.builtGroups, now
	pub := &sectionPagesRecorder{}
	app.RunStoryPages(context.Background(), now, pub)
	leagues := map[string][]string{}
	for _, st := range snap.Stories {
		leagues[st.ID] = st.Leagues
	}
	if len(pub.pages) != 2 {
		t.Fatalf("published %d story pages, want 2", len(pub.pages))
	}
	for _, p := range pub.pages {
		if !slices.Equal(p.Leagues, leagues[p.StoryID]) || len(p.Leagues) == 0 {
			t.Errorf("story page %s leagues = %v, want %v", p.StoryID, p.Leagues, leagues[p.StoryID])
		}
	}
}

// TestBuildSnapshot_EmptyKeepsCompetitions: an empty export still explains
// every section (issue #313).
func TestBuildSnapshot_EmptyKeepsCompetitions(t *testing.T) {
	competitions, err := domain.NewCompetitionRegistry([]string{"nfl"},
		domain.Competition{ID: "nfl", Name: "National Football League", ShortName: "NFL", Kind: domain.CompetitionLeague, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	app := New(withRecordedRepo(storage.NewMemoryRepository()), WithClusterer(domain.NewClusterer()), WithScorer(domain.NewScorer()),
		WithCompetitionRegistry(competitions))
	snap, _, _, _, err := app.buildSnapshot(context.Background(), time.Date(2026, 9, 12, 18, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("buildSnapshot: %v", err)
	}
	if len(snap.Competitions) != 1 || snap.Competitions[0].State != domain.CompetitionStateQuiet || !snap.Competitions[0].Section {
		t.Fatalf("competitions = %+v, want a quiet NFL section", snap.Competitions)
	}
	if err := snap.Validate(); err != nil {
		t.Fatalf("empty snapshot invalid: %v", err)
	}
}

// sectionPagesRecorder records the published story pages.
type sectionPagesRecorder struct{ pages []domain.StoryDetailPage }

func (p *sectionPagesRecorder) Publish(_ context.Context, page domain.StoryDetailPage) error {
	p.pages = append(p.pages, page)
	return nil
}
