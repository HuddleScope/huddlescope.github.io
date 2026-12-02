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
		// Ruleset 3 (issue #335): an /nfl/ section accepts only when a team
		// name corroborates it (here the "giants" slug).
		{Title: "Week 9 notes", Source: source, PublishedAt: at, URL: "https://mixed.example/nfl/giants-d", GUID: "d", Categories: []string{"Analysis"}},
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
		// Issue #334: a team-dedicated feed is gated too, but trusts its
		// scope: a weak-only title the strict policy withholds is admitted,
		// while explicit other-sport content is not.
		{Title: "Giants rally late", Source: "team", PublishedAt: now.Add(-time.Hour), URL: "https://team.example/1", GUID: "t1"},
		{Title: "Team owner courtside as Lakers win in NBA overtime", Source: "team", PublishedAt: now.Add(-time.Hour), URL: "https://team.example/2", GUID: "t2"},
	}}
	sources := []domain.FeedSource{
		{ID: "mixed", URL: "https://mixed.example/rss", Enabled: true, Category: domain.CategoryAllSports},
		{ID: "team", URL: "https://team.example/rss", Enabled: true, Category: "team-official", Admission: domain.AdmissionTeamDedicated},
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
	want := domain.RelevanceCounts{RulesetVersion: "test-1", Policy: "strict", Classified: 5, Accepted: 3, Rejected: 1, Ambiguous: 1}
	if mixedStatus.Relevance == nil || *mixedStatus.Relevance != want {
		t.Fatalf("gate counts = %+v, want %+v", mixedStatus.Relevance, want)
	}
	if mixedStatus.EntriesFetched != 5 || mixedStatus.StoriesCreated != 3 {
		t.Errorf("mixed fetched/created = %d/%d, want 5/3", mixedStatus.EntriesFetched, mixedStatus.StoriesCreated)
	}
	wantTeam := domain.RelevanceCounts{RulesetVersion: "test-1", Policy: "team_dedicated", Classified: 2, Accepted: 1, Rejected: 1}
	if teamStatus.Relevance == nil || *teamStatus.Relevance != wantTeam {
		t.Errorf("team gate counts = %+v, want %+v", teamStatus.Relevance, wantTeam)
	}

	// Rejected and ambiguous entries never reach storage, groups or the
	// homepage.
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
		t.Errorf("stories created = %d, want 4 (3 strict + 1 team-dedicated)", created)
	}

	// Feed health exposes the counters of every source.
	fh := app.BuildFeedHealth(rec, now)
	for _, f := range fh.Sources {
		switch f.SourceID {
		case "mixed":
			if f.NFLGate == nil || *f.NFLGate != want {
				t.Errorf("feed health gate = %+v, want %+v", f.NFLGate, want)
			}
		case "team":
			if f.NFLGate == nil || *f.NFLGate != wantTeam {
				t.Errorf("team feed health gate = %+v, want %+v", f.NFLGate, wantTeam)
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
	app := qualityApp(t, map[string]*qualityFetcher{"mixed": mixed}, sources, WithRepository(repo), WithRelevanceClassifier(nil))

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
	// Issue #334: withheld entries are not a transport failure. The fetch
	// succeeded, so the source keeps its health; the run reports the
	// missing ruleset.
	if len(s.Errors) != 0 || s.SucceededAt == nil {
		t.Errorf("an unavailable gate must not count as a source failure: %+v", s)
	}
	if rec.Status != domain.RunStatusPartial || len(rec.Errors) == 0 || !errors.Is(rec.Errors[0], ErrRelevanceGateUnavailable) {
		t.Errorf("run must report the unavailable gate: status %s, errors %v", rec.Status, rec.Errors)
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
	app := qualityApp(t, map[string]*qualityFetcher{"mixed": mixed}, sources, WithRepository(repo), WithRelevanceClassifier(nil))

	res := app.RunIngest(context.Background())
	if n, _ := repo.Count(); n != 0 || len(res.Errors) == 0 {
		t.Fatalf("stored = %d, errors = %v; want 0 stored and a gate error", n, res.Errors)
	}
}

// Issue #334: no source bypasses the gate. Unknown sources, sources without
// a declared policy and legacy fetchers (no registry) are classified
// strictly; dedicated feeds still get the negative-content check; a missing
// ruleset withholds every entry, whatever the policy.
func TestAdmitEntries_NoSourceBypassesTheGate(t *testing.T) {
	registry, err := domain.NewFeedRegistry(
		domain.FeedSource{ID: "undeclared", URL: "https://u.example/rss", Enabled: true},
		domain.FeedSource{ID: "invalid", URL: "https://i.example/rss", Enabled: true, Admission: "trusted"},
		domain.FeedSource{ID: "nfl", URL: "https://n.example/rss", Enabled: true, Admission: domain.AdmissionNFLDedicated},
		domain.FeedSource{ID: "team", URL: "https://t.example/rss", Enabled: true, Admission: domain.AdmissionTeamDedicated},
		// A dedicated declaration on a mixed-sport source is overridden.
		domain.FeedSource{ID: "allsports", URL: "https://a.example/rss", Enabled: true, Category: domain.CategoryAllSports, Admission: domain.AdmissionNFLDedicated},
		domain.FeedSource{ID: "flagged", URL: "https://f.example/rss", Enabled: true, RequiresNFLFilter: true, Admission: domain.AdmissionNFLDedicated},
	)
	if err != nil {
		t.Fatal(err)
	}
	entries := mixedEntries("x", time.Now())
	titles := func(es []domain.FeedEntry) []string {
		out := make([]string, 0, len(es))
		for _, e := range es {
			out = append(out, e.Title)
		}
		return out
	}
	strict := []string{"New York Giants sign a kicker", "Week 9 notes", "Weekend notes"}
	dedicated := []string{"New York Giants sign a kicker", "Giants rally late", "Week 9 notes", "Weekend notes"}

	gated := New(WithRegistry(registry), withTestGate(t))
	legacy := New(withTestGate(t))
	for _, tc := range []struct {
		app    *Application
		id     string
		policy domain.AdmissionPolicy
		want   []string
	}{
		{gated, "unknown", domain.AdmissionStrict, strict},
		{gated, "undeclared", domain.AdmissionStrict, strict},
		{gated, "invalid", domain.AdmissionStrict, strict},
		{gated, "allsports", domain.AdmissionStrict, strict},
		{gated, "flagged", domain.AdmissionStrict, strict},
		{legacy, "nfl", domain.AdmissionStrict, strict},
		{gated, "nfl", domain.AdmissionNFLDedicated, dedicated},
		{gated, "team", domain.AdmissionTeamDedicated, dedicated},
	} {
		got, counts, err := tc.app.admitEntries(tc.id, entries)
		if err != nil || counts == nil {
			t.Fatalf("%s: counts %+v, err %v", tc.id, counts, err)
		}
		if counts.Policy != string(tc.policy) || counts.Classified != len(entries) || counts.Accepted != len(tc.want) {
			t.Errorf("%s: counts %+v, want policy %s and %d accepted", tc.id, counts, tc.policy, len(tc.want))
		}
		if g := titles(got); strings.Join(g, "|") != strings.Join(tc.want, "|") {
			t.Errorf("%s: admitted %q, want %q", tc.id, g, tc.want)
		}
		// Issue #337: every admitted entry carries its versioned decision.
		for _, e := range got {
			if e.Admission == nil || e.Admission.Decision != domain.RelevanceAcceptNFL ||
				e.Admission.Policy != tc.policy || e.Admission.RulesetVersion != "test-1" {
				t.Errorf("%s: %q admission record %+v", tc.id, e.Title, e.Admission)
			}
		}
		// The NBA entry is withheld under every policy.
		for _, title := range titles(got) {
			if strings.Contains(title, "NBA") {
				t.Errorf("%s: admitted %q", tc.id, title)
			}
		}
	}

	noRuleset := New(WithRegistry(registry))
	for _, id := range []string{"nfl", "team", "undeclared", "unknown"} {
		got, counts, err := noRuleset.admitEntries(id, entries)
		if !errors.Is(err, ErrRelevanceGateUnavailable) || len(got) != 0 || counts == nil || counts.Ambiguous != len(entries) {
			t.Errorf("%s without ruleset: got %d entries, counts %+v, err %v; want all withheld", id, len(got), counts, err)
		}
	}
}

// Issue #334: the legacy fetcher path is gated like the registry path.
func TestRunIngest_LegacyPathIsGated(t *testing.T) {
	repo := storage.NewMemoryRepository()
	app := New(withTestGate(t), WithRepository(repo), WithFeedFetchers(&mockFetcher{entries: mixedEntries("legacy", time.Now().UTC())}))

	res := app.RunIngest(context.Background())
	if res.StoriesCreated != 3 {
		t.Fatalf("created = %d, want 3 strict admissions", res.StoriesCreated)
	}
	for _, title := range storedTitles(t, repo) {
		if strings.Contains(title, "NBA") || title == "Giants rally late" {
			t.Errorf("legacy path stored withheld entry %q", title)
		}
	}

	repo = storage.NewMemoryRepository()
	app = New(WithRepository(repo), WithFeedFetchers(&mockFetcher{entries: mixedEntries("legacy", time.Now().UTC())}))
	res = app.RunIngest(context.Background())
	if n, _ := repo.Count(); n != 0 || len(res.Errors) == 0 {
		t.Fatalf("legacy path without ruleset stored %d, errors %v; want fail closed", n, res.Errors)
	}
}

// withTestGate wires the test ruleset. Every ingest path classifies every
// entry (issue #334), so tests that are not about the gate still need one.
func withTestGate(t *testing.T) Option {
	t.Helper()
	return WithRelevanceClassifier(gateTestClassifier(t))
}
