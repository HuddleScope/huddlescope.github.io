package domain

import (
	"testing"
	"time"
)

// Extractor-level identity behaviour (issue #376 acceptance criteria): a
// player keeps one identity across an NCAA -> NFL move when the story
// evidence supports it, homonyms stay separate, and an unresolved mention is
// never attached. News storage keeps only the story reference (slug) and the
// canonical display name (EntityRef).
func identityPersonExtractor(t *testing.T) *PersonExtractor {
	t.Helper()
	e := NewPersonExtractor(
		PeopleConfig{MinSources: 2, RolePrefixes: []string{"QB", "coach"}},
		identityTeams(), nil,
	)
	e.SetEntityRegistry(identityRegistry(t))
	return e
}

func TestAssignPeopleIdentityAcrossCompetitions(t *testing.T) {
	e := identityPersonExtractor(t)
	stories := []Story{
		{
			ID: "ncaa", Source: "a", Title: "Crimson Tide notebook",
			Summary:      "Quarterback Jaylen Daniels completed 30 of 35 passes.",
			Teams:        []string{"alabama-crimson-tide"},
			Competitions: &CompetitionMembership{Primary: "ncaa-fbs"},
			PublishedAt:  time.Date(2022, 9, 1, 12, 0, 0, 0, time.UTC),
		},
		{
			ID: "pro", Source: "b", Title: "Lions notebook",
			// The initials variant is the same identity: one slug, two spellings.
			Summary:      "Coach said J. Daniels will start for the Lions.",
			Teams:        []string{"detroit-lions"},
			Competitions: &CompetitionMembership{Primary: "nfl"},
			PublishedAt:  time.Date(2024, 9, 1, 12, 0, 0, 0, time.UTC),
		},
		{
			ID: "cfl", Source: "c", Title: "Lions notebook",
			// A homonym in another competition: a different identity.
			Summary:      "The Lions promoted defensive coordinator Daniels.",
			Teams:        []string{"bc-lions"},
			Competitions: &CompetitionMembership{Primary: "cfl"},
			PublishedAt:  time.Date(2024, 9, 2, 12, 0, 0, 0, time.UTC),
		},
		{
			ID: "bare", Source: "d", Title: "Football week",
			// No team and no competition: the homonym stays unresolved and
			// is never attached, never merged into either identity.
			Summary:     "Everyone keeps asking about Daniels this week.",
			PublishedAt: time.Date(2024, 9, 3, 12, 0, 0, 0, time.UTC),
		},
	}

	assigned, decisions := e.AssignPeople(stories)

	bySlug := map[string]PersonDecision{}
	for _, d := range decisions {
		bySlug[d.Ref.Slug] = d
	}

	// The NCAA and NFL stories are one identity; storage keeps only the
	// story reference and the canonical display name.
	for _, id := range []string{"ncaa", "pro"} {
		refs := assigned[id]
		if len(refs) != 1 || refs[0].Slug != "jaylen-daniels" || refs[0].Name != "Jaylen Daniels" {
			t.Errorf("%s refs = %+v; want the single jaylen-daniels identity", id, refs)
		}
	}
	if d := bySlug["jaylen-daniels"]; !d.Published || !d.Registry || d.Stories != 2 {
		t.Errorf("jaylen-daniels decision = %+v; want published, registry, 2 stories", d)
	}

	// The CFL story is the homonym: a separate identity.
	cfl := assigned["cfl"]
	if len(cfl) != 1 || cfl[0].Slug != "curtis-daniels" {
		t.Errorf("cfl refs = %+v; want curtis-daniels", cfl)
	}

	// The unresolved mention is attached to nothing.
	if refs := assigned["bare"]; len(refs) != 0 {
		t.Errorf("bare refs = %+v; want none", refs)
	}
}

func TestAssignPeopleSpellingVariantsOneIdentity(t *testing.T) {
	e := identityPersonExtractor(t)
	stories := []Story{
		{
			ID: "s1", Source: "a", Title: "Lions notebook",
			// The accented alias, mid-sentence: one identity.
			Summary:     "Coach Hénin praised the special teams.",
			Teams:       []string{"detroit-lions"},
			PublishedAt: time.Date(2024, 9, 1, 12, 0, 0, 0, time.UTC),
		},
		{
			ID: "s2", Source: "b", Title: "Lions notebook",
			// The unaccented spelling of the same alias: same identity.
			Summary:     "Coach Henin said the plan has not changed.",
			Teams:       []string{"detroit-lions"},
			PublishedAt: time.Date(2024, 9, 2, 12, 0, 0, 0, time.UTC),
		},
	}
	assigned, decisions := e.AssignPeople(stories)
	for _, id := range []string{"s1", "s2"} {
		refs := assigned[id]
		if len(refs) != 1 || refs[0].Name != "Édouard Hénin" {
			t.Errorf("%s refs = %+v; want the canonical accented name", id, refs)
		}
	}
	var henin *PersonDecision
	for i := range decisions {
		if decisions[i].Ref.Name == "Édouard Hénin" {
			henin = &decisions[i]
		}
	}
	if henin == nil || !henin.Published || !henin.Registry || henin.Stories != 2 {
		t.Errorf("henin decision = %+v; want one published identity across both spellings", henin)
	}
}
