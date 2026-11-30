package domain

import (
	"reflect"
	"sort"
	"testing"
)

func testPersonExtractor() *PersonExtractor {
	cfg := PeopleConfig{
		MinSources:   2,
		RolePrefixes: []string{"QB", "coach", "K"},
		Stopwords:    []string{"Week", "NFL", "Monday", "Night", "Football", "Injury", "Why"},
		BlockedNames: []string{"Sky Sports"},
		Aliases:      map[string]string{"Pat Mahomes": "Patrick Mahomes"},
	}
	teams := NewTeamRegistry(
		Team{Slug: "kansas-city-chiefs", Name: "Kansas City Chiefs", ShortName: "Chiefs"},
		Team{Slug: "tennessee-titans", Name: "Tennessee Titans", ShortName: "Titans"},
		Team{Slug: "green-bay-packers", Name: "Green Bay Packers", ShortName: "Packers"},
	)
	return NewPersonExtractor(cfg, teams, []string{"Arrowhead Pride"})
}

func candidateNames(cands []PersonCandidate) map[string]PersonStrength {
	out := map[string]PersonStrength{}
	for _, c := range cands {
		out[c.Ref.Name] = c.Strength
	}
	return out
}

func TestPersonCandidates(t *testing.T) {
	e := testPersonExtractor()
	tests := []struct {
		name, title, summary string
		want                 map[string]PersonStrength
	}{
		{"role prefix is strong", "", "The team said QB Joe Burrow will start on Sunday.", map[string]PersonStrength{"Joe Burrow": PersonStrong}},
		{"team possessive is strong", "", "The loss dropped Titans' Cam Ward to 4-24 as a starter.", map[string]PersonStrength{"Cam Ward": PersonStrong}},
		{"quote attribution is strong", "", "We will be fine, said Andy Reid after the game.", map[string]PersonStrength{"Andy Reid": PersonStrong}},
		{"mid-sentence proper noun is normal", "", "Fans took aim at Jesse Minter after the loss.", map[string]PersonStrength{"Jesse Minter": PersonNormal}},
		{"sentence start is weak", "", "Jesse Minter defended the decision.", map[string]PersonStrength{"Jesse Minter": PersonWeak}},
		{"title case truncates the run", "Chiefs To Bench K Harrison Butker Before Thanksgiving Game", "", map[string]PersonStrength{"Harrison Butker": PersonStrong}},
		{"suffix and initials", "", "Rookie review: we watched Will Anderson Jr. and C.J. Stroud closely.", map[string]PersonStrength{"Will Anderson Jr.": PersonNormal, "C.J. Stroud": PersonNormal}},
		{"html entities and possessive", "", "Fans debated Kirk Cousins&#8217;s couch on Sunday.", map[string]PersonStrength{"Kirk Cousins": PersonNormal}},
		{"alias maps to canonical", "", "Everyone watched Pat Mahomes again.", map[string]PersonStrength{"Patrick Mahomes": PersonNormal}},
		{"teams, cities and sources are never people", "", "Writers at Arrowhead Pride praised Kansas City and the Green Bay Packers.", map[string]PersonStrength{}},
		{"blocked names and stopwords", "", "The game airs on Sky Sports during Monday Night Football in Week 12.", map[string]PersonStrength{}},
		{"missing space in feed text", "", "A big night for Fernando Mendoza.Raiders fans cheered.", map[string]PersonStrength{"Fernando Mendoza": PersonNormal}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := candidateNames(e.Candidates(tt.title, tt.summary))
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Candidates(%q, %q) = %v; want %v", tt.title, tt.summary, got, tt.want)
			}
		})
	}
}

func TestAssignPeoplePublicationRule(t *testing.T) {
	e := testPersonExtractor()
	stories := []Story{
		// Strong in sentence-cased text: published from one story.
		{ID: "s1", Source: "a", Title: "Chiefs notebook", Summary: "Coach Andy Reid praised the defense."},
		// Normal mentions from two distinct sources: published.
		{ID: "s2", Source: "a", Title: "Ravens notebook", Summary: "Fans took aim at Jesse Minter after the loss."},
		{ID: "s3", Source: "b", Title: "Ravens recap", Summary: "Pressure is on Jesse Minter this week."},
		// Normal mention from a single source: not published.
		{ID: "s4", Source: "a", Title: "Bears notebook", Summary: "Everyone asked about Ben Johnson today."},
		// Title-case only mention of a published person: attached.
		{ID: "s5", Source: "c", Title: "Why Andy Reid Keeps Winning Big Games", Summary: "A look at the record."},
		// Title-case strong from two sources: published.
		{ID: "s6", Source: "a", Title: "Chiefs To Bench K Harrison Butker This Week", Summary: "A change at kicker."},
		{ID: "s7", Source: "b", Title: "Chiefs Cut K Harrison Butker After Misses", Summary: "Another change."},
		// Title-case strong from one source only: not published.
		{ID: "s8", Source: "a", Title: "Packers Promote QB Taylor Elgersma Ahead Of Game", Summary: "Depth move."},
	}
	assigned, decisions := e.AssignPeople(stories)

	names := func(id string) []string {
		var out []string
		for _, r := range assigned[id] {
			out = append(out, r.Name)
		}
		sort.Strings(out)
		return out
	}
	want := map[string][]string{
		"s1": {"Andy Reid"},
		"s2": {"Jesse Minter"},
		"s3": {"Jesse Minter"},
		"s5": {"Andy Reid"},
		"s6": {"Harrison Butker"},
		"s7": {"Harrison Butker"},
	}
	for _, id := range []string{"s1", "s2", "s3", "s4", "s5", "s6", "s7", "s8"} {
		if got := names(id); !reflect.DeepEqual(got, want[id]) {
			t.Errorf("story %s people = %v; want %v", id, got, want[id])
		}
	}
	for _, d := range decisions {
		if d.Ref.Name == "Ben Johnson" && d.Published {
			t.Error("a single-source normal mention must not be published")
		}
	}

	again, _ := e.AssignPeople(stories)
	if !reflect.DeepEqual(assigned, again) {
		t.Error("AssignPeople must be deterministic")
	}
}
