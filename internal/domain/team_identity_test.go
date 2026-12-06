package domain

import (
	"reflect"
	"strings"
	"testing"
)

// multiLeagueTeams share nicknames across and within competitions (issue
// #308): Lions (NFL, CFL, NCAA), Bears (NFL, NCAA), Tigers and Wildcats
// (several NCAA teams).
func multiLeagueTeams() []Team {
	return []Team{
		{Slug: "detroit-lions", Name: "Detroit Lions", ShortName: "Lions", Abbreviation: "DET", Aliases: []string{"lions"}, League: "nfl",
			OtherSportNames: []string{"BC Lions", "Penn State Nittany Lions"}},
		{Slug: "green-bay-packers", Name: "Green Bay Packers", ShortName: "Packers", Abbreviation: "GB", Aliases: []string{"green bay"}, League: "nfl"},
		{Slug: "chicago-bears", Name: "Chicago Bears", ShortName: "Bears", Abbreviation: "CHI", League: "nfl"},
		{Slug: "bc-lions", Name: "BC Lions", ShortName: "Lions", Abbreviation: "BC", Aliases: []string{"vancouver"}, League: "cfl"},
		{Slug: "toronto-argonauts", Name: "Toronto Argonauts", ShortName: "Argonauts", Abbreviation: "TOR", Aliases: []string{"argos"}, League: "cfl"},
		{Slug: "ncaa-penn-state", Name: "Penn State Nittany Lions", ShortName: "Nittany Lions", Abbreviation: "PSU", Aliases: []string{"lions"}, ID: "ncaa:penn-state", League: "ncaa-fbs"},
		{Slug: "ncaa-baylor", Name: "Baylor Bears", ShortName: "Bears", Abbreviation: "BAY", ID: "ncaa:baylor", League: "ncaa-fbs"},
		{Slug: "ncaa-lsu", Name: "LSU Tigers", ShortName: "Tigers", Abbreviation: "LSU", ID: "ncaa:lsu", League: "ncaa-fbs"},
		{Slug: "ncaa-auburn", Name: "Auburn Tigers", ShortName: "Tigers", Abbreviation: "AUB", ID: "ncaa:auburn", League: "ncaa-fbs"},
		{Slug: "ncaa-kentucky", Name: "Kentucky Wildcats", ShortName: "Wildcats", Abbreviation: "UK", ID: "ncaa:kentucky", League: "ncaa-fbs"},
		{Slug: "ncaa-arizona", Name: "Arizona Wildcats", ShortName: "Wildcats", Abbreviation: "ARIZ", ID: "ncaa:arizona", League: "ncaa-fbs"},
		{Slug: "ncaa-villanova", Name: "Villanova Wildcats", ShortName: "Wildcats", Abbreviation: "NOVA", ID: "ncaa:villanova", League: "ncaa-fcs"},
	}
}

func identityCompetitions(t *testing.T) *CompetitionRegistry {
	t.Helper()
	r, err := NewCompetitionRegistry([]string{"nfl"},
		Competition{ID: "nfl", Name: "NFL", Kind: CompetitionLeague, Enabled: true,
			Conferences: []Conference{{ID: "nfc", Name: "NFC", Divisions: []Division{{ID: "nfc-north", Name: "NFC North"}}}}},
		Competition{ID: "cfl", Name: "CFL", Kind: CompetitionLeague, Enabled: true},
		Competition{ID: "ncaa", Name: "NCAA", Kind: CompetitionGrouping, Enabled: true},
		Competition{ID: "ncaa-fbs", Name: "FBS", Kind: CompetitionLeague, Parent: "ncaa", Enabled: true,
			Conferences: []Conference{{ID: "sun-belt", Name: "Sun Belt"}, {ID: "sec", Name: "SEC"}}},
		Competition{ID: "ncaa-fcs", Name: "FCS", Kind: CompetitionLeague, Parent: "ncaa", Enabled: true,
			Conferences: []Conference{{ID: "caa", Name: "CAA"}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestTeamRegistry_SharedNamesNeverOverwrite(t *testing.T) {
	reg := NewTeamRegistry(multiLeagueTeams()...)
	for alias, want := range map[string][]string{
		"lions":    {"bc-lions", "detroit-lions", "ncaa-penn-state"},
		"Bears":    {"chicago-bears", "ncaa-baylor"},
		"tigers":   {"ncaa-auburn", "ncaa-lsu"},
		"wildcats": {"ncaa-arizona", "ncaa-kentucky", "ncaa-villanova"},
	} {
		if got := reg.Candidates(alias); !reflect.DeepEqual(got, want) {
			t.Errorf("Candidates(%q) = %v, want %v", alias, got, want)
		}
		if slug, ok := reg.Lookup(alias); ok {
			t.Errorf("Lookup(%q) = %q, want no single team for a shared alias", alias, slug)
		}
	}
	for full, want := range map[string]string{
		"Detroit Lions": "detroit-lions", "BC Lions": "bc-lions", "Baylor Bears": "ncaa-baylor",
		"LSU Tigers": "ncaa-lsu", "Villanova Wildcats": "ncaa-villanova",
	} {
		if slug, ok := reg.Lookup(full); !ok || slug != want {
			t.Errorf("Lookup(%q) = %q,%v, want %q", full, slug, ok, want)
		}
	}
	if reg.Count() != len(multiLeagueTeams()) {
		t.Errorf("Count = %d, want %d", reg.Count(), len(multiLeagueTeams()))
	}
}

func TestTeamAttribution_ResolvesSharedAliases(t *testing.T) {
	reg := NewTeamRegistry(multiLeagueTeams()...)
	cases := []struct {
		name, title, summary string
		leagues              []string
		teams                []string
		resolution           string // of the first shared-alias mention
	}{
		{"league hint picks the NFL team", "Lions sign veteran linebacker", "", []string{"nfl"}, []string{"detroit-lions"}, "league"},
		{"league hint picks the CFL team", "Lions sign veteran linebacker", "", []string{"cfl"}, []string{"bc-lions"}, "league"},
		{"the NCAA identity namespace covers its leagues", "Bears rally late", "", []string{"ncaa-fbs"}, []string{"ncaa-baylor"}, "league"},
		{"full name elsewhere in the story", "Lions sign veteran linebacker", "The Detroit Lions added depth.", nil, []string{"detroit-lions"}, "named_team"},
		{"city in the story", "Lions sign veteran linebacker", "Practice resumed in Detroit on Monday.", nil, []string{"detroit-lions"}, "geography"},
		{"a declared alias names the team", "Lions sign veteran linebacker", "The move was announced in Vancouver.", nil, []string{"bc-lions"}, "named_team"},
		{"league of a co-mentioned team", "Lions beat Packers", "", nil, []string{"detroit-lions", "green-bay-packers"}, "co_mentioned_league"},
		{"same-league candidates need more than the league", "Wildcats beat Tigers", "Kentucky Wildcats win at LSU Tigers' stadium.", []string{"ncaa-fbs"},
			[]string{"ncaa-kentucky", "ncaa-lsu"}, "named_team"},
		{"leagues outside the story are dropped first", "Wildcats roll", "", []string{"ncaa-fcs"}, []string{"ncaa-villanova"}, "league"},
		{"no context stays unresolved", "Lions sign veteran linebacker", "", nil, []string{}, ""},
		{"same-league tie stays unresolved", "Tigers rally late", "", []string{"ncaa-fbs"}, []string{}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := TeamAttributionInput{Title: tc.title, Summary: tc.summary, NFLContext: true, Leagues: tc.leagues}
			got := reg.Attribute(in)
			if !reflect.DeepEqual(got.Teams, tc.teams) {
				t.Fatalf("Teams = %v, want %v (mentions %+v)", got.Teams, tc.teams, got.Mentions)
			}
			var shared *TeamMention
			for i := range got.Mentions {
				if len(got.Mentions[i].Candidates) > 1 {
					shared = &got.Mentions[i]
					break
				}
			}
			if shared == nil {
				t.Fatalf("no shared-alias mention traced: %+v", got.Mentions)
			}
			if shared.Resolution != tc.resolution {
				t.Errorf("Resolution = %q, want %q (%+v)", shared.Resolution, tc.resolution, *shared)
			}
			if tc.resolution == "" && (shared.Slug != "" || shared.Attributed || shared.Reason != TeamReasonAmbiguous) {
				t.Errorf("unresolved mention = %+v, want no slug, not attributed, reason %s", *shared, TeamReasonAmbiguous)
			}
			// Deterministic: the same input always gives the same answer.
			for i := 0; i < 20; i++ {
				if again := reg.Attribute(in); !reflect.DeepEqual(again, got) {
					t.Fatalf("run %d differs: %+v vs %+v", i, again, got)
				}
			}
		})
	}
}

// An unshared nickname or abbreviation of a team outside the story's
// leagues is not that team (issue #391): "storm" in an NFL story is the
// weather. Its full name still names it, and without story leagues nothing
// changes.
func TestTeamAttribution_OutOfLeagueAliasIsNotAttributed(t *testing.T) {
	reg := NewTeamRegistry(append(multiLeagueTeams(),
		Team{Slug: "orlando-storm", Name: "Orlando Storm", ShortName: "Storm", Abbreviation: "ORLS", League: "ufl"})...)
	for _, tc := range []struct {
		name, title string
		leagues     []string
		teams       []string
	}{
		{"nickname outside the story's leagues", "Packers weather the storm", []string{"nfl"}, []string{"green-bay-packers"}},
		{"abbreviation outside the story's leagues", "Packers top ORLS in scrimmage", []string{"nfl"}, []string{"green-bay-packers"}},
		{"nickname inside the story's leagues", "Storm sign a receiver", []string{"ufl"}, []string{"orlando-storm"}},
		{"full name outside the story's leagues", "Packers sign Orlando Storm receiver", []string{"nfl"}, []string{"green-bay-packers", "orlando-storm"}},
		{"no story leagues", "Storm sign a receiver", nil, []string{"orlando-storm"}},
		{"another league's unshared nickname", "Argos sign a receiver", []string{"nfl"}, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := reg.Attribute(TeamAttributionInput{Title: tc.title, NFLContext: true, Leagues: tc.leagues})
			if !reflect.DeepEqual(got.Teams, tc.teams) {
				t.Fatalf("Teams = %v, want %v (mentions %+v)", got.Teams, tc.teams, got.Mentions)
			}
			for _, m := range got.Mentions {
				if m.Reason == TeamReasonOutOfLeague && (m.Slug != "" || m.Attributed) {
					t.Errorf("out-of-league mention = %+v, want no slug and not attributed", m)
				}
			}
		})
	}
	got := reg.Attribute(TeamAttributionInput{Title: "Packers weather the storm", NFLContext: true, Leagues: []string{"nfl"}})
	found := false
	for _, m := range got.Mentions {
		found = found || (m.Matched == "storm" && m.Reason == TeamReasonOutOfLeague)
	}
	if !found {
		t.Errorf("the storm mention is not traced as %s: %+v", TeamReasonOutOfLeague, got.Mentions)
	}
}

func TestTeamAttribution_IndependentOfTeamOrder(t *testing.T) {
	teams := multiLeagueTeams()
	reversed := make([]Team, len(teams))
	for i := range teams {
		reversed[len(teams)-1-i] = teams[i]
	}
	a, b := NewTeamRegistry(teams...), NewTeamRegistry(reversed...)
	for _, title := range []string{"Lions beat Packers", "Wildcats beat Tigers", "Bears rally", "BC Lions edge Argos"} {
		in := TeamAttributionInput{Title: title, NFLContext: true}
		if x, y := a.Attribute(in), b.Attribute(in); !reflect.DeepEqual(x, y) {
			t.Errorf("%q depends on team order: %+v vs %+v", title, x, y)
		}
	}
}

func TestTeamAttribution_ConfiguredTeamIsNotMaskedAsOtherSport(t *testing.T) {
	reg := NewTeamRegistry(multiLeagueTeams()...)
	got := reg.Attribute(TeamAttributionInput{Title: "BC Lions edge Argos", NFLContext: true})
	if want := []string{"bc-lions", "toronto-argonauts"}; !reflect.DeepEqual(got.Teams, want) {
		t.Errorf("Teams = %v, want %v", got.Teams, want)
	}
	// Without the BC Lions configured, the NFL team still masks them.
	nflOnly := NewTeamRegistry(multiLeagueTeams()[:3]...)
	if got := nflOnly.Attribute(TeamAttributionInput{Title: "BC Lions edge Argos", NFLContext: true}); len(got.Teams) != 0 {
		t.Errorf("NFL-only registry attributed %v to a CFL headline", got.Teams)
	}
}

func TestTeamAttribution_SharedAbbreviation(t *testing.T) {
	reg := NewTeamRegistry(
		Team{Slug: "tennessee-titans", Name: "Tennessee Titans", ShortName: "Titans", Abbreviation: "TEN", League: "nfl"},
		Team{Slug: "ncaa-tennessee", Name: "Tennessee Volunteers", ShortName: "Volunteers", Abbreviation: "TEN", ID: "ncaa:tennessee", League: "ncaa-fbs"},
	)
	if got := reg.Attribute(TeamAttributionInput{Title: "TEN QB questionable", NFLContext: true}); len(got.Teams) != 0 {
		t.Errorf("shared abbreviation without context attributed %v", got.Teams)
	}
	got := reg.Attribute(TeamAttributionInput{Title: "TEN QB questionable", NFLContext: true, Leagues: []string{"nfl"}})
	if !reflect.DeepEqual(got.Teams, []string{"tennessee-titans"}) {
		t.Errorf("Teams = %v, want the NFL team", got.Teams)
	}
}

func TestResolveArticleTeamsIn_UsesLeagues(t *testing.T) {
	reg := NewTeamRegistry(multiLeagueTeams()...)
	got := reg.ResolveArticleTeamsIn([]string{"cfl"}, []string{"bc-lions"}, "Lions sign veteran linebacker", "")
	if !reflect.DeepEqual(got.Teams, []string{"bc-lions"}) {
		t.Errorf("Teams = %v, want [bc-lions]", got.Teams)
	}
	// An unresolved mention never drops a stored team.
	got = reg.ResolveArticleTeams([]string{"detroit-lions"}, "Lions sign veteran linebacker", "")
	if !reflect.DeepEqual(got.Teams, []string{"detroit-lions"}) {
		t.Errorf("Teams = %v, want the stored team kept", got.Teams)
	}
}

func TestTeam_IdentitySurvivesLeagueChange(t *testing.T) {
	jmu := Team{Slug: "ncaa-james-madison", Name: "James Madison Dukes", ShortName: "Dukes", Abbreviation: "JMU",
		ID: "ncaa:james-madison", League: "ncaa-fbs", Affiliations: []TeamAffiliation{
			{Season: "2021", League: "ncaa-fcs", Conference: "caa"},
			{Season: "2026", League: "ncaa-fbs", Conference: "sun-belt"},
		}}
	if err := ValidateTeamCompetitions(identityCompetitions(t), []Team{jmu}); err != nil {
		t.Fatalf("valid FCS -> FBS history rejected: %v", err)
	}
	if jmu.Identity() != "ncaa:james-madison" {
		t.Errorf("Identity = %q", jmu.Identity())
	}
	if a, ok := jmu.AffiliationFor("2021"); !ok || a.League != "ncaa-fcs" || a.Conference != "caa" {
		t.Errorf("AffiliationFor(2021) = %+v,%v", a, ok)
	}
	if _, ok := jmu.AffiliationFor("1999"); ok {
		t.Error("AffiliationFor(1999) found an affiliation that was never recorded")
	}
	reg := NewTeamRegistry(jmu)
	if got, ok := reg.GetByID("ncaa:james-madison"); !ok || got.Slug != jmu.Slug {
		t.Errorf("GetByID = %+v,%v", got, ok)
	}
}

func TestTeam_IdentityDerivation(t *testing.T) {
	cases := []struct {
		team Team
		want string
	}{
		{Team{Slug: "detroit-lions", League: "nfl"}, "nfl:detroit-lions"},
		{Team{Slug: "detroit-lions"}, "detroit-lions"},
		{Team{Slug: "ncaa-lsu", ID: "ncaa:lsu", League: "ncaa-fbs"}, "ncaa:lsu"},
	}
	for _, tc := range cases {
		if got := tc.team.Identity(); got != tc.want {
			t.Errorf("Identity(%+v) = %q, want %q", tc.team, got, tc.want)
		}
	}
}

func TestNewTeamRegistry_RejectsDuplicateIdentity(t *testing.T) {
	cases := []struct {
		name  string
		teams []Team
		want  string
	}{
		{"duplicate slug", []Team{{Slug: "a", Name: "A"}, {Slug: "a", Name: "B"}}, "duplicate team slug"},
		{"duplicate id", []Team{{Slug: "a", ID: "nfl:x", League: "nfl"}, {Slug: "b", ID: "nfl:x", League: "nfl"}}, "already used"},
		{"malformed id", []Team{{Slug: "a", ID: "NFL/x", League: "nfl"}}, "must be <competition>:<key>"},
		{"empty slug", []Team{{Name: "A"}}, "empty slug"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewTeamRegistryWithRules(TeamAttributionRules{}, tc.teams...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestValidateTeamCompetitions(t *testing.T) {
	comps := identityCompetitions(t)
	if err := ValidateTeamCompetitions(comps, multiLeagueTeams()); err != nil {
		t.Fatalf("valid teams rejected: %v", err)
	}
	if err := ValidateTeamCompetitions(nil, []Team{{Slug: "x", League: "nope"}}); err != nil {
		t.Errorf("nil registry must skip validation: %v", err)
	}
	cases := []struct {
		name string
		team Team
		want string
	}{
		{"unknown league", Team{Slug: "x", League: "xfl"}, "not a league"},
		{"grouping as league", Team{Slug: "x", League: "ncaa"}, "not a league"},
		{"id without league", Team{Slug: "x", ID: "nfl:x"}, "needs a league"},
		{"namespace outside the league", Team{Slug: "x", ID: "cfl:x", League: "nfl"}, "namespaced by its league"},
		{"sibling league namespace", Team{Slug: "x", ID: "ncaa-fcs:x", League: "ncaa-fbs"}, "namespaced by its league"},
		{"bad season", Team{Slug: "x", League: "nfl", Affiliations: []TeamAffiliation{{Season: "26", League: "nfl"}}}, "season"},
		{"duplicate season", Team{Slug: "x", League: "nfl", Affiliations: []TeamAffiliation{{Season: "2026", League: "nfl"}, {Season: "2026", League: "nfl"}}}, "two affiliations"},
		{"affiliation outside namespace", Team{Slug: "x", League: "nfl", Affiliations: []TeamAffiliation{{Season: "2026", League: "cfl"}}}, "outside its identity namespace"},
		{"unknown conference", Team{Slug: "x", League: "nfl", Affiliations: []TeamAffiliation{{Season: "2026", League: "nfl", Conference: "afc"}}}, "conference"},
		{"unknown division", Team{Slug: "x", League: "nfl", Affiliations: []TeamAffiliation{{Season: "2026", League: "nfl", Conference: "nfc", Division: "nfc-east"}}}, "division"},
		{"division without conference", Team{Slug: "x", League: "nfl", Affiliations: []TeamAffiliation{{Season: "2026", League: "nfl", Division: "nfc-north"}}}, "needs a conference"},
		{"unknown affiliation league", Team{Slug: "x", League: "nfl", Affiliations: []TeamAffiliation{{Season: "2026", League: "xfl"}}}, "not a league"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateTeamCompetitions(comps, []Team{tc.team})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
	ok := Team{Slug: "x", League: "nfl", Affiliations: []TeamAffiliation{{Season: "2026", League: "nfl", Conference: "nfc", Division: "nfc-north"}}}
	if err := ValidateTeamCompetitions(comps, []Team{ok}); err != nil {
		t.Errorf("valid division affiliation rejected: %v", err)
	}
}
