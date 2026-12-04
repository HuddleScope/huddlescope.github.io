package domain

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func testCompetitions() []Competition {
	return []Competition{
		{ID: "nfl", Name: "National Football League", Kind: CompetitionLeague, Enabled: true, Seasons: []string{"2026"},
			Conferences: []Conference{{ID: "afc", Name: "AFC", Divisions: []Division{{ID: "afc-east", Name: "AFC East"}}}}},
		{ID: "cfl", Name: "Canadian Football League", Kind: CompetitionLeague, Enabled: false},
		{ID: "ncaa", Name: "NCAA", Kind: CompetitionGrouping, Enabled: true},
		{ID: "ncaa-fbs", Name: "FBS", Kind: CompetitionLeague, Parent: "ncaa", Enabled: false},
		{ID: "ncaa-fcs", Name: "FCS", Kind: CompetitionLeague, Parent: "ncaa", Enabled: false},
	}
}

func mustRegistry(t *testing.T, comps []Competition) *CompetitionRegistry {
	t.Helper()
	r, err := NewCompetitionRegistry([]string{"nfl"}, comps...)
	if err != nil {
		t.Fatalf("NewCompetitionRegistry: %v", err)
	}
	return r
}

func TestCompetitionRegistry_NFLOnlyActive(t *testing.T) {
	r := mustRegistry(t, testCompetitions())
	if got := r.Active(); !reflect.DeepEqual(got, []string{"nfl"}) {
		t.Fatalf("Active() = %v, want [nfl]", got)
	}
	if got := r.Leagues(); !reflect.DeepEqual(got, []string{"nfl", "cfl", "ncaa-fbs", "ncaa-fcs"}) {
		t.Fatalf("Leagues() = %v", got)
	}
	if r.IsActive("ncaa") {
		t.Fatal("a grouping is never an active league")
	}
	if got := r.Defaults(); !reflect.DeepEqual(got, []string{"nfl"}) {
		t.Fatalf("Defaults() = %v", got)
	}
}

func TestCompetitionRegistry_EnableIndependently(t *testing.T) {
	comps := testCompetitions()
	comps[3].Enabled = true // ncaa-fbs only
	r := mustRegistry(t, comps)
	if got := r.Active(); !reflect.DeepEqual(got, []string{"nfl", "ncaa-fbs"}) {
		t.Fatalf("Active() = %v, want [nfl ncaa-fbs]", got)
	}
	// Disabling the parent grouping disables its leagues.
	comps[2].Enabled = false
	r = mustRegistry(t, comps)
	if r.IsActive("ncaa-fbs") {
		t.Fatal("a league under a disabled grouping must be inactive")
	}
	// CFL alone, NFL off.
	comps = testCompetitions()
	comps[0].Enabled = false
	comps[1].Enabled = true
	r, err := NewCompetitionRegistry([]string{"cfl"}, comps...)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Active(); !reflect.DeepEqual(got, []string{"cfl"}) {
		t.Fatalf("Active() = %v, want [cfl]", got)
	}
}

func TestCompetitionRegistry_Expand(t *testing.T) {
	r := mustRegistry(t, testCompetitions())
	got, err := r.Expand([]string{"ncaa", "nfl", "ncaa-fbs"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"nfl", "ncaa-fbs", "ncaa-fcs"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Expand = %v, want %v", got, want)
	}
	if _, err := r.Expand([]string{"xfl"}); err == nil || !strings.Contains(err.Error(), `unknown competition "xfl"`) {
		t.Fatalf("Expand(unknown) err = %v", err)
	}
}

func TestCompetitionRegistry_Rejects(t *testing.T) {
	mod := func(f func([]Competition) []Competition) []Competition { return f(testCompetitions()) }
	cases := []struct {
		name     string
		defaults []string
		comps    []Competition
		want     string
	}{
		{"empty", []string{"nfl"}, nil, "no competitions"},
		{"bad id", []string{"nfl"}, mod(func(c []Competition) []Competition { c[1].ID = "CFL"; return c }), "lowercase"},
		{"bad id underscore", []string{"nfl"}, mod(func(c []Competition) []Competition { c[1].ID = "ncaa_fbs"; return c }), "lowercase"},
		{"duplicate", []string{"nfl"}, append(testCompetitions(), Competition{ID: "cfl", Name: "x", Kind: CompetitionLeague}), "defined twice"},
		{"no name", []string{"nfl"}, mod(func(c []Competition) []Competition { c[1].Name = " "; return c }), "name must not be empty"},
		{"bad kind", []string{"nfl"}, mod(func(c []Competition) []Competition { c[1].Kind = "cup"; return c }), "kind must be"},
		{"unknown parent", []string{"nfl"}, mod(func(c []Competition) []Competition { c[3].Parent = "ncaa-d1"; return c }), "unknown parent"},
		{"self parent", []string{"nfl"}, mod(func(c []Competition) []Competition { c[2].Parent = "ncaa"; return c }), "own parent"},
		{"league parent", []string{"nfl"}, mod(func(c []Competition) []Competition { c[1].Parent = "nfl"; return c }), "only a grouping can be a parent"},
		{"cycle", []string{"nfl"}, append(testCompetitions(),
			Competition{ID: "a", Name: "A", Kind: CompetitionGrouping, Parent: "b", Enabled: true},
			Competition{ID: "b", Name: "B", Kind: CompetitionGrouping, Parent: "a", Enabled: true},
			Competition{ID: "c", Name: "C", Kind: CompetitionLeague, Parent: "a"}), "cycle"},
		{"empty grouping", []string{"nfl"}, append(testCompetitions(), Competition{ID: "usfl", Name: "x", Kind: CompetitionGrouping}), "at least one league"},
		{"grouping conferences", []string{"nfl"}, mod(func(c []Competition) []Competition {
			c[2].Conferences = []Conference{{ID: "sec", Name: "SEC"}}
			return c
		}), "grouping cannot have conferences"},
		{"duplicate division", []string{"nfl"}, mod(func(c []Competition) []Competition {
			c[0].Conferences = append(c[0].Conferences, Conference{ID: "nfc", Name: "NFC", Divisions: []Division{{ID: "afc-east", Name: "dup"}}})
			return c
		}), "already used"},
		{"bad season", []string{"nfl"}, mod(func(c []Competition) []Competition { c[0].Seasons = []string{"26"}; return c }), "season"},
		{"duplicate season", []string{"nfl"}, mod(func(c []Competition) []Competition { c[0].Seasons = []string{"2026", "2026"}; return c }), "listed twice"},
		{"none active", []string{"nfl"}, mod(func(c []Competition) []Competition { c[0].Enabled = false; return c }), "no competition is enabled"},
		{"unknown default", []string{"xfl"}, testCompetitions(), "default competitions"},
		{"no default", nil, testCompetitions(), "default competitions must not be empty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewCompetitionRegistry(tc.defaults, tc.comps...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestCompetitionRegistry_DepthLimit(t *testing.T) {
	comps := []Competition{{ID: "l", Name: "L", Kind: CompetitionLeague, Enabled: true, Parent: "g1"}}
	for i := 1; i <= MaxCompetitionDepth; i++ {
		c := Competition{ID: "g" + string(rune('0'+i)), Name: "G", Kind: CompetitionGrouping, Enabled: true}
		if i < MaxCompetitionDepth {
			c.Parent = "g" + string(rune('0'+i+1))
		}
		comps = append(comps, c)
	}
	if _, err := NewCompetitionRegistry([]string{"l"}, comps...); err == nil || !strings.Contains(err.Error(), "deeper") {
		t.Fatalf("err = %v, want depth error", err)
	}
}

func TestCompetitionRegistry_NilSafe(t *testing.T) {
	var r *CompetitionRegistry
	if r.All() != nil || r.Leagues() != nil || r.Active() != nil || r.Defaults() != nil || r.IsActive("nfl") || r.AnyActive([]string{"nfl"}) {
		t.Fatal("nil registry must be empty")
	}
	if _, ok := r.Get("nfl"); ok {
		t.Fatal("nil registry Get must miss")
	}
	if _, err := r.Expand([]string{"nfl"}); err == nil {
		t.Fatal("nil registry Expand must fail")
	}
	if _, err := ResolveMembership(r, []string{"nfl"}, nil); err == nil {
		t.Fatal("nil registry ResolveMembership must fail")
	}
}

func TestCompetitionRegistry_CopiesInput(t *testing.T) {
	comps := testCompetitions()
	r := mustRegistry(t, comps)
	comps[0].Seasons[0] = "1999"
	comps[0].Conferences[0].Divisions[0].ID = "x"
	got, _ := r.Get("nfl")
	if got.Seasons[0] != "2026" || got.Conferences[0].Divisions[0].ID != "afc-east" {
		t.Fatal("registry must not alias caller slices")
	}
	if len(r.All()) != 5 {
		t.Fatal("All() must return every node")
	}
}

func TestResolveMembership(t *testing.T) {
	comps := testCompetitions()
	comps[1].Enabled = true
	r := mustRegistry(t, comps)
	cases := []struct {
		name              string
		hints, classified []string
		want              CompetitionMembership
	}{
		{"dedicated source without classification", []string{"nfl"}, nil,
			CompetitionMembership{Hints: []string{"nfl"}, Primary: "nfl"}},
		{"classification matches hint", []string{"nfl"}, []string{"nfl"},
			CompetitionMembership{Hints: []string{"nfl"}, Classified: []string{"nfl"}, Primary: "nfl"}},
		{"hinted competition wins over stronger unhinted", []string{"cfl"}, []string{"nfl", "cfl"},
			CompetitionMembership{Hints: []string{"cfl"}, Classified: []string{"nfl", "cfl"}, Primary: "cfl", Related: []string{"nfl"}}},
		{"strongest classified without hint match", []string{"ncaa-fbs"}, []string{"cfl", "nfl", "cfl"},
			CompetitionMembership{Hints: []string{"ncaa-fbs"}, Classified: []string{"cfl", "nfl"}, Primary: "cfl", Related: []string{"nfl"}}},
		{"multi-league source without classification", []string{"nfl", "cfl"}, nil,
			CompetitionMembership{Hints: []string{"nfl", "cfl"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveMembership(r, tc.hints, tc.classified)
			if err != nil {
				t.Fatal(err)
			}
			if !got.Equal(tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
	if _, err := ResolveMembership(r, []string{"ncaa"}, nil); err == nil || !strings.Contains(err.Error(), "grouping") {
		t.Fatalf("grouping hint err = %v", err)
	}
	if _, err := ResolveMembership(r, nil, []string{"xfl"}); err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Fatalf("unknown classified err = %v", err)
	}
}

// One story concerning several competitions keeps one copy of each
// canonical article (issue #306 AC-3).
func TestMergeMemberships_MultiCompetitionStory(t *testing.T) {
	comps := testCompetitions()
	comps[1].Enabled = true
	r := mustRegistry(t, comps)
	a1, _ := ResolveMembership(r, []string{"nfl"}, []string{"nfl", "cfl"})
	a2, _ := ResolveMembership(r, []string{"cfl"}, []string{"cfl"})
	a3, _ := ResolveMembership(r, []string{"nfl"}, []string{"nfl"})
	story := MergeMemberships([]CompetitionMembership{a1, a2, a3})
	want := CompetitionMembership{
		Hints: []string{"nfl", "cfl"}, Classified: []string{"nfl", "cfl"},
		Primary: "nfl", Related: []string{"cfl"},
	}
	if !story.Equal(want) {
		t.Fatalf("story = %+v, want %+v", story, want)
	}
	if !story.Concerns("cfl") || !story.Concerns("nfl") || story.Concerns("ncaa-fbs") {
		t.Fatal("story must concern exactly nfl and cfl")
	}
	if got := story.Competitions(); !reflect.DeepEqual(got, []string{"nfl", "cfl"}) {
		t.Fatalf("Competitions() = %v", got)
	}

	// Tie: the competition named first wins.
	tie := MergeMemberships([]CompetitionMembership{a2, a3})
	if tie.Primary != "cfl" || !reflect.DeepEqual(tie.Related, []string{"nfl"}) {
		t.Fatalf("tie = %+v", tie)
	}
	if !MergeMemberships(nil).IsZero() {
		t.Fatal("no articles, no membership")
	}
	if (CompetitionMembership{Related: []string{"cfl"}}).Competitions()[0] != "cfl" {
		t.Fatal("Competitions without primary lists related")
	}

	// The story itself stays a single record with unique article IDs.
	s := Story{ID: "s1", ArticleIDs: []string{"a1", "a2", "a3"}, Competitions: &story}
	seen := map[string]bool{}
	for _, id := range s.ArticleIDs {
		if seen[id] {
			t.Fatalf("duplicate canonical article %s", id)
		}
		seen[id] = true
	}
}

func TestStoryCompetitions_JSONRoundTripAndChange(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	m := CompetitionMembership{Hints: []string{"nfl"}, Classified: []string{"nfl", "cfl"}, Primary: "nfl", Related: []string{"cfl"}}
	s := Story{ID: "x", Title: "t", PublishedAt: now, FirstSeenAt: now, UpdatedAt: now, Competitions: &m}
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"competitions":{"hints":["nfl"],"classified":["nfl","cfl"],"primary":"nfl","related":["cfl"]}`) {
		t.Fatalf("json = %s", data)
	}
	var back Story
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if back.Competitions == nil || !back.Competitions.Equal(m) {
		t.Fatalf("round trip = %+v", back.Competitions)
	}

	// Legacy rows (no key) and an empty object stay nil and unchanged.
	legacy := Story{ID: "x", Title: "t", PublishedAt: now, FirstSeenAt: now, UpdatedAt: now}
	data, _ = json.Marshal(legacy)
	if strings.Contains(string(data), "competitions") {
		t.Fatalf("legacy story must omit competitions: %s", data)
	}
	withEmpty := strings.Replace(string(data), `"id":"x"`, `"id":"x","competitions":{}`, 1)
	if err := json.Unmarshal([]byte(withEmpty), &back); err != nil || back.Competitions != nil {
		t.Fatalf("empty competitions = %+v, err %v", back.Competitions, err)
	}

	if legacy.MeaningfulFieldsChanged(Story{ID: "x", Title: "t", PublishedAt: now, Competitions: &CompetitionMembership{}}) {
		t.Fatal("nil and zero membership are equal")
	}
	if !legacy.MeaningfulFieldsChanged(s) {
		t.Fatal("a membership change is meaningful")
	}
}

func TestFeedSourceValidate_Leagues(t *testing.T) {
	fs := FeedSource{ID: "a", URL: "https://a.example", Leagues: []string{"nfl", "cfl"}}
	if err := fs.Validate(); err != nil {
		t.Fatal(err)
	}
	fs.Leagues = []string{"nfl", "nfl"}
	if err := fs.Validate(); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("duplicate league err = %v", err)
	}
	fs.Leagues = []string{"NFL"}
	if err := fs.Validate(); err == nil || !strings.Contains(err.Error(), "invalid competition id") {
		t.Fatalf("invalid league err = %v", err)
	}
}
