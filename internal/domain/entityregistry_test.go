package domain

import (
	"testing"
	"time"
)

// registryTeams is the team context used by the entity registry tests
// (issue #32 / HS-032).
func registryTeams() *TeamRegistry {
	return NewTeamRegistry(
		Team{Slug: "kansas-city-chiefs", Name: "Kansas City Chiefs", ShortName: "Chiefs"},
		Team{Slug: "tennessee-titans", Name: "Tennessee Titans", ShortName: "Titans"},
	)
}

func testRegistry(t *testing.T) *EntityRegistry {
	t.Helper()
	r, err := NewEntityRegistryWithTeams([]RegistryEntity{
		{
			Name: "Patrick Mahomes", Kind: EntityPlayer, Aliases: []string{"Mahomes"},
			Teams: []EntityTeamSpan{{Team: "Kansas City Chiefs", From: 2017}},
		},
		{
			// A shared alias: "Smith" alone is ambiguous until the team
			// context and time decide.
			Name: "Mike Smith", Kind: EntityCoach, Aliases: []string{"Smith"},
			Teams: []EntityTeamSpan{{Team: "kansas-city-chiefs", From: 2012, To: 2019}},
		},
		{
			Name: "Brian Smith", Kind: EntityCoach, Aliases: []string{"Smith"},
			Teams: []EntityTeamSpan{{Team: "tennessee-titans", From: 2020}},
		},
	}, registryTeams())
	if err != nil {
		t.Fatalf("NewEntityRegistry: %v", err)
	}
	return r
}

func TestEntityRegistryValidation(t *testing.T) {
	tests := []struct {
		name    string
		entries []RegistryEntity
	}{
		{"no name", []RegistryEntity{{Kind: EntityPlayer}}},
		{"unknown kind", []RegistryEntity{{Name: "A B", Kind: "referee"}}},
		{
			"duplicate slug",
			[]RegistryEntity{
				{Name: "Patrick Mahomes", Slug: "patrick-mahomes", Kind: EntityPlayer},
				{Name: "Patrick Mahomes II", Slug: "patrick-mahomes", Kind: EntityPlayer},
			},
		},
		{
			"alias used twice",
			[]RegistryEntity{
				{Name: "Patrick Mahomes", Kind: EntityPlayer, Aliases: []string{"Mahomes"}},
				{Name: "Patrick Mahomes", Kind: EntityCoach},
			},
		},
		{
			"reversed span",
			[]RegistryEntity{{Name: "A B", Kind: EntityPlayer, Teams: []EntityTeamSpan{{Team: "kansas-city-chiefs", From: 2020, To: 2017}}}},
		},
		{
			"team span without team",
			[]RegistryEntity{{Name: "A B", Kind: EntityPlayer, Teams: []EntityTeamSpan{{From: 2020}}}},
		},
		{
			"unknown team",
			[]RegistryEntity{{Name: "A B", Kind: EntityPlayer, Teams: []EntityTeamSpan{{Team: "sleepy-deer"}}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			teams := registryTeams()
			if tt.name == "unknown team" {
				teams = NewTeamRegistry(
					Team{Slug: "kansas-city-chiefs", Name: "Kansas City Chiefs", ShortName: "Chiefs"},
				)
			}
			if _, err := NewEntityRegistryWithTeams(tt.entries, teams); err == nil {
				t.Error("want an error")
			}
		})
	}
}

func TestEntityRegistryResolve(t *testing.T) {
	r := testRegistry(t)
	in := time.Date(2026, 12, 8, 17, 0, 0, 0, time.UTC)

	t.Run("unique alias resolves case-insensitively", func(t *testing.T) {
		e, ok := r.Resolve("mahomes", "", in)
		if !ok || e.Name != "Patrick Mahomes" || e.Kind != EntityPlayer {
			t.Fatalf("Resolve = %+v, %v", e, ok)
		}
	})

	t.Run("slug is derived from the canonical name", func(t *testing.T) {
		e, _ := r.Get("patrick-mahomes")
		if e == nil || e.Name != "Patrick Mahomes" {
			t.Fatalf("Get patrick-mahomes = %+v", e)
		}
	})

	t.Run("shared alias without context is ambiguous", func(t *testing.T) {
		if _, ok := r.Resolve("Smith", "", in); ok {
			t.Error("a bare shared alias must not resolve")
		}
		if !r.Knows("Smith") {
			t.Error("Knows(Smith) = false")
		}
	})

	t.Run("shared alias resolves by team context in span", func(t *testing.T) {
		e, ok := r.Resolve("Smith", "kansas-city-chiefs", time.Date(2018, 5, 1, 0, 0, 0, 0, time.UTC))
		if !ok || e.Name != "Mike Smith" {
			t.Fatalf("chiefs 2018 = %+v, %v", e, ok)
		}
		e, ok = r.Resolve("Smith", "tennessee-titans", time.Date(2023, 5, 1, 0, 0, 0, 0, time.UTC))
		if !ok || e.Name != "Brian Smith" {
			t.Fatalf("titans 2023 = %+v, %v", e, ok)
		}
	})

	t.Run("shared alias outside every span stays ambiguous", func(t *testing.T) {
		if _, ok := r.Resolve("Smith", "kansas-city-chiefs", time.Date(2024, 5, 1, 0, 0, 0, 0, time.UTC)); ok {
			t.Error("the chiefs span ended in 2019")
		}
		if _, ok := r.Resolve("Smith", "green-bay-packers", in); ok {
			t.Error("unaffiliated team must not resolve")
		}
	})

	t.Run("unknown name resolves to nothing", func(t *testing.T) {
		if _, ok := r.Resolve("Nobody Atall", "", in); ok {
			t.Error("want no resolution")
		}
	})
}

// Issue #32: registry matches publish from a single mention, carry the
// canonical stable identity, and a shared alias without context is never
// attached — the dynamic min_sources rule still governs unregistered names.
func TestAssignPeopleWithRegistry(t *testing.T) {
	e := testPersonExtractor()
	r := testRegistry(t)
	e.SetEntityRegistry(r)

	stories := []Story{
		// A registry alias, one sentence-cased mention: published with the
		// canonical identity (dynamic rules would need two sources).
		{ID: "s1", Source: "a", Title: "Chiefs notebook", Teams: []string{"kansas-city-chiefs"},
			PublishedAt: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC),
			Summary:     "Mahomes looked sharp at practice."},
		// The same person under a different alias keeps one identity.
		{ID: "s2", Source: "b", Title: "Chiefs recap", Teams: []string{"kansas-city-chiefs"},
			PublishedAt: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC),
			Summary:     "Patrick Mahomes completed 30 of 35 passes."},
		// A bare shared alias without team context: never attached.
		{ID: "s3", Source: "c", Title: "Ravens notebook",
			PublishedAt: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
			Summary:     "Everyone keeps asking about Smith this week."},
		// An unregistered name keeps the dynamic behavior (single source:
		// not published).
		{ID: "s4", Source: "a", Title: "Bears notebook",
			PublishedAt: time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC),
			Summary:     "Everyone asked about Ben Johnson today."},
	}

	first, decisions := e.AssignPeople(stories)
	second, decisions2 := e.AssignPeople(stories)

	// Idempotent: the same stories always produce the same assignment.
	if len(first) != len(second) {
		t.Fatalf("assignment is not idempotent")
	}
	if len(decisions) != len(decisions2) {
		t.Fatalf("decisions are not idempotent")
	}

	bySlug := map[string]PersonDecision{}
	for _, d := range decisions {
		bySlug[d.Ref.Slug] = d
	}
	mahomes, ok := bySlug["patrick-mahomes"]
	if !ok {
		t.Fatalf("decisions = %+v", decisions)
	}
	if !ok || !mahomes.Published || !mahomes.Registry || mahomes.Ref.Name != "Patrick Mahomes" {
		t.Errorf("mahomes decision = %+v", mahomes)
	}
	if mahomes.Stories != 2 {
		t.Errorf("mahomes stories = %d; both aliases are one identity", mahomes.Stories)
	}
	for _, id := range []string{"s1", "s2"} {
		refs := first[id]
		found := false
		for _, ref := range refs {
			if ref.Slug == "patrick-mahomes" {
				found = true
			}
		}
		if !found {
			t.Errorf("%s refs = %+v; want patrick-mahomes", id, refs)
		}
	}
	for _, d := range decisions {
		if d.Ref.Name == "Smith" || d.Ref.Name == "Mike Smith" || d.Ref.Name == "Brian Smith" {
			t.Errorf("the ambiguous mention was attached: %+v", d)
		}
	}
	ben, ok := bySlug["ben-johnson"]
	if !ok || ben.Published || ben.Registry {
		t.Errorf("ben-johnson decision = %+v, %v; the dynamic rule stands", ben, ok)
	}
}

// A registry mention inside a title-cased headline is still confidently
// identified and published (registry identity, not capitalization, decides).
func TestAssignPeopleRegistryTitleCase(t *testing.T) {
	e := testPersonExtractor()
	e.SetEntityRegistry(testRegistry(t))
	stories := []Story{{
		ID: "s1", Source: "a",
		Title:       "Chiefs Notebook: Mahomes Leads Practice",
		Teams:       []string{"kansas-city-chiefs"},
		PublishedAt: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC),
	}}
	assigned, decisions := e.AssignPeople(stories)
	var found *PersonDecision
	for i := range decisions {
		if decisions[i].Ref.Slug == "patrick-mahomes" {
			found = &decisions[i]
		}
	}
	if found == nil || !found.Published || !found.Registry {
		t.Fatalf("decisions = %+v", decisions)
	}
	if len(assigned["s1"]) != 1 || assigned["s1"][0].Slug != "patrick-mahomes" {
		t.Errorf("refs = %+v", assigned["s1"])
	}
}
