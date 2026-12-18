package domain

import (
	"testing"
	"time"
)

// Global person identity across competitions (issue #376): teams carry
// namespaced IDs and leagues (#308), and a person identity is stable across
// NCAA, CFL and NFL moves.
func identityTeams() *TeamRegistry {
	return NewTeamRegistry(
		Team{Slug: "alabama-crimson-tide", Name: "Alabama Crimson Tide", ShortName: "Crimson Tide", League: "ncaa-fbs", ID: "ncaa:alabama"},
		Team{Slug: "detroit-lions", Name: "Detroit Lions", ShortName: "Lions", League: "nfl", ID: "nfl:detroit-lions"},
		Team{Slug: "kansas-city-chiefs", Name: "Kansas City Chiefs", ShortName: "Chiefs", League: "nfl", ID: "nfl:kansas-city-chiefs"},
		Team{Slug: "bc-lions", Name: "BC Lions", ShortName: "Lions", League: "cfl", ID: "cfl:bc-lions"},
	)
}

func identityRegistry(t *testing.T) *EntityRegistry {
	t.Helper()
	r, err := NewEntityRegistryWithTeams([]RegistryEntity{
		{
			// One identity across an NCAA -> NFL move.
			Name: "Jaylen Daniels", Kind: EntityPlayer,
			Aliases: []string{"Daniels", "J. Daniels"},
			Teams: []EntityTeamSpan{
				{Team: "ncaa:alabama", From: 2021, To: 2022},
				{Team: "detroit-lions", From: 2023},
			},
		},
		{
			// A homonym: a different person sharing the "Daniels" alias, in
			// another competition (CFL).
			Name: "Curtis Daniels", Kind: EntityCoach, Aliases: []string{"Daniels"},
			Teams: []EntityTeamSpan{{Team: "bc-lions", From: 2015, To: 2026}},
		},
		{
			Name: "Édouard Hénin", Kind: EntityCoach,
			Aliases: []string{"Hénin"},
			Teams:   []EntityTeamSpan{{Team: "detroit-lions", From: 2020}},
		},
	}, identityTeams())
	if err != nil {
		t.Fatalf("NewEntityRegistryWithTeams: %v", err)
	}
	return r
}

func TestEntityRegistrySpansCarryLeagueAndID(t *testing.T) {
	e, ok := identityRegistry(t).Get("jaylen-daniels")
	if !ok {
		t.Fatal("Get(jaylen-daniels) not found")
	}
	if len(e.Teams) != 2 {
		t.Fatalf("spans = %+v", e.Teams)
	}
	college, pro := e.Teams[0], e.Teams[1]
	if college.TeamID != "ncaa:alabama" || college.League != "ncaa-fbs" {
		t.Errorf("college span = %+v", college)
	}
	if pro.TeamID != "nfl:detroit-lions" || pro.League != "nfl" {
		t.Errorf("pro span = %+v", pro)
	}
}

func TestEntityRegistryIdentityAcrossCompetitions(t *testing.T) {
	r := identityRegistry(t)
	collegeTime := time.Date(2022, 9, 1, 0, 0, 0, 0, time.UTC)
	proTime := time.Date(2024, 9, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name    string
		mention string
		ev      PersonEvidence
		want    string // want slug, "" means unresolved
	}{
		{"college team slug", "Daniels", PersonEvidence{Teams: []string{"alabama-crimson-tide"}, At: collegeTime}, "jaylen-daniels"},
		{"pro team slug", "Daniels", PersonEvidence{Teams: []string{"detroit-lions"}, At: proTime}, "jaylen-daniels"},
		{"namespaced team ID", "Daniels", PersonEvidence{Teams: []string{"ncaa:alabama"}, At: collegeTime}, "jaylen-daniels"},
		{"league evidence: college", "Daniels", PersonEvidence{Leagues: []string{"ncaa-fbs"}, At: collegeTime}, "jaylen-daniels"},
		{"league grouping namespace", "Daniels", PersonEvidence{Leagues: []string{"ncaa"}, At: collegeTime}, "jaylen-daniels"},
		{"league evidence: pro", "Daniels", PersonEvidence{Leagues: []string{"nfl"}, At: proTime}, "jaylen-daniels"},
		{"league evidence: cfl homonym", "Daniels", PersonEvidence{Leagues: []string{"cfl"}, At: proTime}, "curtis-daniels"},
		{"initials variant", "J. Daniels", PersonEvidence{Leagues: []string{"nfl"}, At: proTime}, "jaylen-daniels"},
		{"suffix fallback: no exact entry", "Daniels Jr.", PersonEvidence{Leagues: []string{"ncaa-fbs"}, At: collegeTime}, "jaylen-daniels"},
		{"no evidence: the homonym stays unresolved", "Daniels", PersonEvidence{}, ""},
		{"contradictory teams: both entities covered", "Daniels", PersonEvidence{Teams: []string{"alabama-crimson-tide", "bc-lions"}, At: time.Date(2022, 9, 1, 0, 0, 0, 0, time.UTC)}, ""},
		{"wrong time in the college span", "Daniels", PersonEvidence{Teams: []string{"alabama-crimson-tide"}, At: proTime}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, ok := r.ResolveIn(tt.mention, tt.ev)
			if tt.want == "" {
				if ok {
					t.Errorf("ResolveIn(%q, %+v) = %+v; want unresolved", tt.mention, tt.ev, e)
				}
				return
			}
			if !ok || e.Slug != tt.want {
				t.Errorf("ResolveIn(%q, %+v) = %+v, %v; want %s", tt.mention, tt.ev, e, ok, tt.want)
			}
		})
	}

	// Accented and unaccented spellings of an alias are one identity, even
	// though the display slug is derived from the canonical name as written.
	t.Run("spelling variants of an accented alias are one identity", func(t *testing.T) {
		a, ok1 := r.ResolveIn("Hénin", PersonEvidence{})
		b, ok2 := r.ResolveIn("Henin", PersonEvidence{})
		if !ok1 || !ok2 || a.Slug != b.Slug || a.Name != b.Name {
			t.Errorf("Hénin = %+v (%v); Henin = %+v (%v)", a, ok1, b, ok2)
		}
		if a.Name != "Édouard Hénin" {
			t.Errorf("entity = %+v", a)
		}
	})
}

func TestEntityRegistrySuffixDoesNotOverrideExactMatch(t *testing.T) {
	r, err := NewEntityRegistryWithTeams([]RegistryEntity{
		{Name: "John Smith", Kind: EntityCoach, Teams: []EntityTeamSpan{{Team: "kansas-city-chiefs", From: 2010}}},
		{Name: "John Smith II", Slug: "john-smith-ii", Kind: EntityCoach,
			Teams: []EntityTeamSpan{{Team: "detroit-lions", From: 2024}}},
	}, identityTeams())
	if err != nil {
		t.Fatalf("NewEntityRegistryWithTeams: %v", err)
	}
	// The entry carrying the suffix wins over the suffix-stripped fallback.
	e, ok := r.Resolve("John Smith II", "", time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	if !ok || e.Slug != "john-smith-ii" {
		t.Errorf("Resolve(John Smith II) = %+v, %v", e, ok)
	}
	// The bare name keeps resolving to the bare entry.
	e, ok = r.Resolve("John Smith", "", time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	if !ok || e.Slug != "john-smith" {
		t.Errorf("Resolve(John Smith) = %+v, %v", e, ok)
	}
}

func TestEntityRegistryUnknownTeamIDSpan(t *testing.T) {
	_, err := NewEntityRegistryWithTeams([]RegistryEntity{
		{Name: "A B", Kind: EntityPlayer, Teams: []EntityTeamSpan{{Team: "nfl:sleepy-deer"}}},
	}, identityTeams())
	if err == nil {
		t.Error("a span pointing at an unknown namespaced ID must be rejected")
	}
}

func TestEntityRegistryAliasWithoutLetters(t *testing.T) {
	_, err := NewEntityRegistry([]RegistryEntity{
		{Name: "A B", Kind: EntityPlayer, Aliases: []string{"..."}},
	})
	if err == nil {
		t.Error("an alias with no letters or digits must be rejected")
	}
}
