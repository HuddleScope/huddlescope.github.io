package application

import (
	"context"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #309 (ML-04): the competition classifier is the admission gate.

func competitionGateRegistry(t *testing.T, enableOthers bool) *domain.CompetitionRegistry {
	t.Helper()
	r, err := domain.NewCompetitionRegistry([]string{"nfl"},
		domain.Competition{ID: "nfl", Name: "NFL", Kind: domain.CompetitionLeague, Enabled: true},
		domain.Competition{ID: "cfl", Name: "CFL", Kind: domain.CompetitionLeague, Enabled: enableOthers},
		domain.Competition{ID: "ncaa", Name: "NCAA", Kind: domain.CompetitionGrouping, Enabled: true},
		domain.Competition{ID: "ncaa-fbs", Name: "FBS", Kind: domain.CompetitionLeague, Parent: "ncaa", Enabled: enableOthers},
		domain.Competition{ID: "ncaa-fcs", Name: "FCS", Kind: domain.CompetitionLeague, Parent: "ncaa", Enabled: enableOthers},
	)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func competitionGateClassifier(t *testing.T, reg *domain.CompetitionRegistry) *domain.CompetitionClassifier {
	t.Helper()
	c, err := domain.NewCompetitionClassifier(domain.CompetitionRules{
		Version:         "comp-test-1",
		RelevanceLeague: "nfl",
		Competitions: []domain.CompetitionTermSet{
			{ID: "cfl", Terms: []string{"cfl", "grey cup"}, PathSegments: []string{"cfl"}},
			{ID: "ncaa", Terms: []string{"college football"}},
			{ID: "ncaa-fbs", Terms: []string{"fbs"}},
			{ID: "ncaa-fcs", Terms: []string{"fcs"}},
		},
	}, domain.RelevanceRules{
		Version:            "test-1",
		NFLPathSegments:    []string{"nfl"},
		NonNFLPathSegments: []string{"nba"},
		NFLTerms:           []string{"nfl"},
		NonNFLTerms:        []string{"nba", "mlb", "cfl", "college football"},
		FootballTerms:      []string{"football"},
	}, reg, []domain.Team{{Name: "New York Giants", ShortName: "Giants", Abbreviation: "NYG", League: "nfl"}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func competitionEntries(source string, now time.Time) []domain.FeedEntry {
	at := now.Add(-time.Hour)
	e := func(guid, title string) domain.FeedEntry {
		return domain.FeedEntry{Title: title, Source: source, PublishedAt: at, URL: "https://mixed.example/" + guid, GUID: guid}
	}
	return []domain.FeedEntry{
		e("nfl", "New York Giants sign a kicker"),
		e("cfl", "Grey Cup set after the CFL division finals"),
		e("mixed", "New York Giants sign CFL sack leader"),
		e("nba", "Lakers win in NBA overtime"),
		e("college", "College football coaching carousel heats up"),
		e("weak", "Giants rally late"),
	}
}

func storedByGUID(t *testing.T, repo domain.Repository) map[string]domain.Story {
	t.Helper()
	stories, err := repo.List()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]domain.Story{}
	for _, s := range stories {
		out[s.GUID] = s
	}
	return out
}

func TestRunIngest_CompetitionGateAssignsLeagues(t *testing.T) {
	now := time.Now().UTC()
	repo := storage.NewMemoryRepository()
	mixed := &qualityFetcher{status: 200, entries: competitionEntries("mixed", now)}
	sources := []domain.FeedSource{{
		ID: "mixed", URL: "https://mixed.example/rss", Enabled: true, Category: domain.CategoryAllSports,
		Leagues: []string{"nfl", "cfl", "ncaa-fbs", "ncaa-fcs"},
	}}
	app := qualityApp(t, map[string]*qualityFetcher{"mixed": mixed}, sources, WithRepository(repo),
		WithCompetitionClassifier(competitionGateClassifier(t, competitionGateRegistry(t, true))))

	res := app.RunIngest(context.Background())
	if len(res.Errors) != 0 {
		t.Fatalf("errors: %v", res.Errors)
	}
	stored := storedByGUID(t, repo)
	var guids []string
	for g := range stored {
		guids = append(guids, g)
	}
	sort.Strings(guids)
	// The NBA story is unsupported; the college-only and nickname-only
	// stories are ambiguous: none of them is stored.
	if want := []string{"cfl", "mixed", "nfl"}; !reflect.DeepEqual(guids, want) {
		t.Fatalf("stored %v, want %v", guids, want)
	}
	for guid, want := range map[string]struct {
		classified []string
		primary    string
		decision   domain.RelevanceDecision
	}{
		"nfl":   {[]string{"nfl"}, "nfl", domain.RelevanceAcceptNFL},
		"cfl":   {[]string{"cfl"}, "cfl", domain.RelevanceRejectNonNFL},
		"mixed": {[]string{"nfl", "cfl"}, "nfl", domain.RelevanceAcceptNFL},
	} {
		s := stored[guid]
		if s.Competitions == nil || !reflect.DeepEqual(s.Competitions.Classified, want.classified) || s.Competitions.Primary != want.primary {
			t.Errorf("%s: membership %+v, want classified %v primary %s", guid, s.Competitions, want.classified, want.primary)
			continue
		}
		if !reflect.DeepEqual(s.Competitions.Hints, sources[0].Leagues) {
			t.Errorf("%s: hints %v, want the source's leagues", guid, s.Competitions.Hints)
		}
		rec := s.Admission
		if rec == nil || rec.Decision != want.decision || rec.Competition == nil ||
			rec.Competition.Outcome != domain.CompetitionAccepted || rec.Competition.RulesetVersion != "comp-test-1" ||
			!reflect.DeepEqual(rec.Competition.Leagues, want.classified) || !domain.ValidAdmissionRecord(rec) {
			t.Errorf("%s: admission record %+v", guid, rec)
		}
	}
	if !stored["cfl"].Competitions.Concerns("cfl") || stored["cfl"].Competitions.Concerns("nfl") {
		t.Errorf("cfl story concerns the wrong leagues: %+v", stored["cfl"].Competitions)
	}
}

// NFL-only mode: the competition gate admits exactly what the NFL gate
// admits, and every admitted story is an NFL story.
func TestAdmitEntries_CompetitionGateNFLOnly(t *testing.T) {
	registry, err := domain.NewFeedRegistry(domain.FeedSource{
		ID: "mixed", URL: "https://mixed.example/rss", Enabled: true, Category: domain.CategoryAllSports, Leagues: []string{"nfl"},
	})
	if err != nil {
		t.Fatal(err)
	}
	entries := append(competitionEntries("mixed", time.Now()), mixedEntries("mixed", time.Now())...)
	comp := competitionGateClassifier(t, competitionGateRegistry(t, false))
	// With only the NFL active nothing is released from the NFL ruleset, so
	// the competition classifier's relevance leg is the NFL-only gate.
	legacy := New(WithRegistry(registry), WithRelevanceClassifier(comp.Relevance()))
	gated := New(WithRegistry(registry), WithRelevanceClassifier(comp.Relevance()), WithCompetitionClassifier(comp))

	want, wantCounts, err := legacy.admitEntries("mixed", entries)
	if err != nil {
		t.Fatal(err)
	}
	got, counts, err := gated.admitEntries("mixed", entries)
	if err != nil {
		t.Fatal(err)
	}
	if *counts != *wantCounts {
		t.Errorf("counts %+v, want %+v", *counts, *wantCounts)
	}
	if len(got) != len(want) {
		t.Fatalf("admitted %d, want %d", len(got), len(want))
	}
	for i := range got {
		if got[i].GUID != want[i].GUID {
			t.Errorf("admitted #%d = %s, want %s", i, got[i].GUID, want[i].GUID)
		}
		if got[i].Competitions == nil || got[i].Competitions.Primary != "nfl" || !reflect.DeepEqual(got[i].Competitions.Classified, []string{"nfl"}) {
			t.Errorf("%s: membership %+v, want nfl", got[i].GUID, got[i].Competitions)
		}
		if got[i].Admission.Decision != want[i].Admission.Decision || !reflect.DeepEqual(got[i].Admission.Reasons, want[i].Admission.Reasons) {
			t.Errorf("%s: record %+v, want %+v", got[i].GUID, got[i].Admission, want[i].Admission)
		}
	}
}
