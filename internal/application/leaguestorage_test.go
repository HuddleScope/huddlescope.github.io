package application

import (
	"context"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestRunIngest_PersistsSourceLeagueHints (issue #307): an entry ingested
// from a source configured for one league is stored with that league as its
// hint and primary competition; a source without leagues (legacy mode)
// stores none.
func TestRunIngest_PersistsSourceLeagueHints(t *testing.T) {
	repo := storage.NewMemoryRepository()
	src := func(id string, leagues ...string) domain.FeedSource {
		return domain.FeedSource{
			Admission: domain.AdmissionNFLDedicated, AdmissionReason: "test", ID: id,
			URL: "https://example.com/" + id, Publication: id, Priority: 1, Enabled: true,
			Language: "en", License: "test", AcceptableUse: domain.AcceptanceAllowed, Leagues: leagues,
		}
	}
	registry, err := domain.NewFeedRegistry(src("league-feed", "nfl"), src("legacy-feed"))
	if err != nil {
		t.Fatal(err)
	}
	entry := func(source, url string) *mockFetcher {
		return &mockFetcher{entries: []domain.FeedEntry{{
			Title: "Chiefs sign a receiver " + source, Source: source, PublishedAt: time.Now().UTC(),
			Summary: "Kansas City Chiefs signing", URL: url, GUID: url,
		}}}
	}
	app := New(
		withTestGate(t),
		withRecordedRepo(repo),
		WithRegistry(registry),
		WithFetcherMap(map[string]domain.FeedFetcher{
			"league-feed": entry("league-feed", "https://example.com/1"),
			"legacy-feed": entry("legacy-feed", "https://example.com/2"),
		}),
	)
	if res := app.RunIngest(context.Background()); len(res.Errors) != 0 || res.StoriesCreated != 2 {
		t.Fatalf("ingest = %+v", res)
	}
	stories, _ := repo.List()
	bySource := map[string]domain.Story{}
	for _, s := range stories {
		bySource[s.Source] = s
	}
	if m := bySource["league-feed"].Competitions; m == nil || m.Primary != "nfl" {
		t.Fatalf("league-feed membership = %+v; want primary nfl", m)
	}
	if m := bySource["legacy-feed"].Competitions; m != nil {
		t.Fatalf("legacy-feed membership = %+v; want none", m)
	}
	arts := app.storiesToArticles(stories)
	for _, a := range arts {
		if a.SourceID == "league-feed" && a.Competitions.Primary != "nfl" {
			t.Fatalf("article lost its membership: %+v", a.Competitions)
		}
	}
}
