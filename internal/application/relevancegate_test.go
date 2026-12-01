package application

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

func gateTestClassifier(t *testing.T) *domain.RelevanceClassifier {
	t.Helper()
	c, err := domain.NewRelevanceClassifier(domain.RelevanceRules{
		Version:            "test-1",
		NFLPathSegments:    []string{"nfl"},
		NonNFLPathSegments: []string{"nba"},
		NFLTerms:           []string{"nfl"},
		NonNFLTerms:        []string{"nba", "mlb"},
		FootballTerms:      []string{"football"},
	}, []domain.Team{{Name: "New York Giants", ShortName: "Giants", Abbreviation: "NYG"}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// mixedEntries holds one entry per decision for an all-sports source.
func mixedEntries(source string, now time.Time) []domain.FeedEntry {
	at := now.Add(-time.Hour)
	return []domain.FeedEntry{
		{Title: "New York Giants sign a kicker", Source: source, PublishedAt: at, URL: "https://mixed.example/a", GUID: "a"},
		{Title: "Lakers win in NBA overtime", Source: source, PublishedAt: at, URL: "https://mixed.example/b", GUID: "b"},
		{Title: "Giants rally late", Source: source, PublishedAt: at, URL: "https://mixed.example/c", GUID: "c"},
		{Title: "Week 9 notes", Source: source, PublishedAt: at, URL: "https://mixed.example/nfl/d", GUID: "d", Categories: []string{"Analysis"}},
		{Title: "Weekend notes", Source: source, PublishedAt: at, URL: "https://mixed.example/e", GUID: "e", Categories: []string{"NFL"}},
	}
}

func storedTitles(t *testing.T, repo domain.Repository) []string {
	t.Helper()
	stories, err := repo.List()
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(stories))
	for _, s := range stories {
		out = append(out, s.Title)
	}
	return out
}

func TestPipeline_RelevanceGateWithholdsBeforeStorage(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	repo := storage.NewMemoryRepository()
	mixed := &qualityFetcher{status: 200, entries: mixedEntries("mixed", now)}
	nflOnly := &qualityFetcher{status: 200, entries: []domain.FeedEntry{
		// Not gated: a dedicated NFL feed keeps its pre-#177 behavior even
		// for a title the gate would withhold.
		{Title: "Giants rally late", Source: "team", PublishedAt: now.Add(-time.Hour), URL: "https://team.example/1", GUID: "t1"},
	}}
	sources := []domain.FeedSource{
		{ID: "mixed", URL: "https://mixed.example/rss", Enabled: true, Category: domain.CategoryAllSports},
		{ID: "team", URL: "https://team.example/rss", Enabled: true, Category: "team-official"},
	}
	app := qualityApp(t, map[string]*qualityFetcher{"mixed": mixed, "team": nflOnly}, sources,
		WithRepository(repo), WithRelevanceClassifier(gateTestClassifier(t)))

	rec := app.RunPipeline(context.Background(), now)
	if rec.Status == domain.RunStatusFailed {
		t.Fatalf("run failed: %v", rec.Errors)
	}

	var mixedStatus, teamStatus domain.SourceRunStatus
	for _, s := range rec.Sources {
		switch s.SourceID {
		case "mixed":
			mixedStatus = s
		case "team":
			teamStatus = s
		}
	}
	want := domain.RelevanceCounts{RulesetVersion: "test-1", Classified: 5, Accepted: 3, Rejected: 1, Ambiguous: 1}
	if mixedStatus.Relevance == nil || *mixedStatus.Relevance != want {
		t.Fatalf("gate counts = %+v, want %+v", mixedStatus.Relevance, want)
	}
	if mixedStatus.EntriesFetched != 5 || mixedStatus.StoriesCreated != 3 {
		t.Errorf("mixed fetched/created = %d/%d, want 5/3", mixedStatus.EntriesFetched, mixedStatus.StoriesCreated)
	}
	if teamStatus.Relevance != nil {
		t.Errorf("ungated source must carry no gate counts: %+v", teamStatus.Relevance)
	}

	// Rejected and ambiguous entries never reach storage, groups or the
	// homepage; the ungated team feed is unaffected.
	for _, title := range storedTitles(t, repo) {
		if strings.Contains(title, "lakers") {
			t.Errorf("rejected entry was stored: %q", title)
		}
	}
	if rec.Homepage == nil {
		t.Fatal("no homepage built")
	}
	for _, s := range rec.Homepage.RankedStories {
		for _, url := range append([]string{s.URL}, s.CanonicalURL) {
			if url == "https://mixed.example/b" || url == "https://mixed.example/c" {
				t.Errorf("withheld entry reached the homepage: %s", url)
			}
		}
	}
	created := 0
	for _, s := range rec.Sources {
		created += s.StoriesCreated
	}
	if created != 4 {
		t.Errorf("stories created = %d, want 4 (3 accepted + 1 ungated)", created)
	}

	// Feed health exposes the counters for the gated source only.
	fh := app.BuildFeedHealth(rec, now)
	for _, f := range fh.Sources {
		switch f.SourceID {
		case "mixed":
			if f.NFLGate == nil || *f.NFLGate != want {
				t.Errorf("feed health gate = %+v, want %+v", f.NFLGate, want)
			}
		case "team":
			if f.NFLGate != nil {
				t.Errorf("ungated feed exposes gate counts: %+v", f.NFLGate)
			}
		}
	}
}

func TestPipeline_RelevanceGateFailsClosedWithoutRuleset(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	repo := storage.NewMemoryRepository()
	mixed := &qualityFetcher{status: 200, entries: mixedEntries("mixed", now)}
	sources := []domain.FeedSource{
		{ID: "mixed", URL: "https://mixed.example/rss", Enabled: true, Category: "national", RequiresNFLFilter: true},
	}
	app := qualityApp(t, map[string]*qualityFetcher{"mixed": mixed}, sources, WithRepository(repo))

	rec := app.RunPipeline(context.Background(), now)

	if n, _ := repo.Count(); n != 0 {
		t.Fatalf("gated source stored %d stories without a ruleset", n)
	}
	if len(rec.Sources) != 1 {
		t.Fatalf("sources = %+v", rec.Sources)
	}
	s := rec.Sources[0]
	if s.Relevance == nil || s.Relevance.Ambiguous != 5 || s.Relevance.Accepted != 0 {
		t.Errorf("gate counts = %+v, want 5 ambiguous", s.Relevance)
	}
	if len(s.Errors) == 0 || !errors.Is(s.Errors[0], ErrRelevanceGateUnavailable) || s.SucceededAt != nil {
		t.Errorf("source must report the unavailable gate as a failure: %+v", s)
	}
}

func TestRunIngest_RegistryPathIsGated(t *testing.T) {
	now := time.Now().UTC()
	repo := storage.NewMemoryRepository()
	mixed := &qualityFetcher{status: 200, entries: mixedEntries("mixed", now)}
	sources := []domain.FeedSource{
		{ID: "mixed", URL: "https://mixed.example/rss", Enabled: true, Category: domain.CategoryAllSports},
	}
	app := qualityApp(t, map[string]*qualityFetcher{"mixed": mixed}, sources,
		WithRepository(repo), WithRelevanceClassifier(gateTestClassifier(t)))

	res := app.RunIngest(context.Background())
	if res.EntriesFetched != 5 || res.StoriesCreated != 3 {
		t.Fatalf("fetched/created = %d/%d, want 5/3", res.EntriesFetched, res.StoriesCreated)
	}
	if n, _ := repo.Count(); n != 3 {
		t.Fatalf("stored = %d, want 3", n)
	}
}

func TestRunIngest_RegistryPathFailsClosed(t *testing.T) {
	repo := storage.NewMemoryRepository()
	mixed := &qualityFetcher{status: 200, entries: mixedEntries("mixed", time.Now().UTC())}
	sources := []domain.FeedSource{
		{ID: "mixed", URL: "https://mixed.example/rss", Enabled: true, Category: domain.CategoryAllSports},
	}
	app := qualityApp(t, map[string]*qualityFetcher{"mixed": mixed}, sources, WithRepository(repo))

	res := app.RunIngest(context.Background())
	if n, _ := repo.Count(); n != 0 || len(res.Errors) == 0 {
		t.Fatalf("stored = %d, errors = %v; want 0 stored and a gate error", n, res.Errors)
	}
}

func TestAdmitEntries_UngatedAndUnknownSourcesPassThrough(t *testing.T) {
	registry, err := domain.NewFeedRegistry(domain.FeedSource{ID: "team", URL: "https://team.example/rss", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	app := New(WithRegistry(registry))
	entries := mixedEntries("team", time.Now())
	for _, id := range []string{"team", "unknown"} {
		got, counts, err := app.admitEntries(id, entries)
		if err != nil || counts != nil || len(got) != len(entries) {
			t.Errorf("%s: got %d entries, counts %+v, err %v; want passthrough", id, len(got), counts, err)
		}
	}
}
