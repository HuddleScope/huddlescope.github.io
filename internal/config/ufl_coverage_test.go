package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// UFL registration (issue #391, ML-13) and launch (issue #393, ML-15): the
// committed configuration enables the UFL with its eight 2027 teams under
// stable ufl: identities and season affiliations. Rolled back (a copy of
// the registry with enabled: false), the UFL's vocabulary is unsupported
// evidence exactly as before #391; enabled, UFL news is classified UFL, NFL
// stories that mention the UFL incidentally stay NFL stories, and the
// UFL's ordinary-word nicknames never land on an NFL story's teams
// (docs/ufl-coverage.md).

// uflTeams are the 2027 teams (theufl.com, 2026-12-06) with the seasons
// they played under that identity.
var uflTeams = map[string][]string{
	"ufl:colorado-stampede":     {"2027"},
	"ufl:columbus-aviators":     {"2026", "2027"},
	"ufl:dallas-renegades":      {"2026", "2027"},
	"ufl:dc-defenders":          {"2026", "2027"},
	"ufl:louisville-kings":      {"2026", "2027"},
	"ufl:orlando-storm":         {"2026", "2027"},
	"ufl:rhode-island-breakers": {"2027"},
	"ufl:st-louis-battlehawks":  {"2026", "2027"},
}

// loadUFLEnabledConfig loads the committed configuration, where the UFL is
// enabled (issue #393, ML-15).
func loadUFLEnabledConfig(t *testing.T) Config {
	t.Helper()
	cfg := loadCommittedConfig(t)
	if !cfg.Competitions.IsActive("ufl") {
		t.Fatal("conf/leagues.yaml: ufl is not active")
	}
	return cfg
}

// loadUFLDisabledConfig loads the committed configuration with the UFL
// switched off in a copy of conf/leagues.yaml: the rollback state.
func loadUFLDisabledConfig(t *testing.T) Config {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "conf", "leagues.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	const on = "  - id: ufl\n    name: United Football League\n    short_name: UFL\n    kind: league\n    enabled: true\n"
	if !strings.Contains(string(data), on) {
		t.Fatal("conf/leagues.yaml: the enabled ufl entry was not found")
	}
	off := strings.Replace(string(data), on, strings.Replace(on, "enabled: true", "enabled: false", 1), 1)
	loadCommittedConfig(t) // sets every other committed file
	t.Setenv("HSC_LEAGUES_FILE", writeFile(t, "leagues.yaml", off))
	disabled, err := Load("")
	if err != nil {
		t.Fatalf("config with the UFL disabled: %v", err)
	}
	if disabled.Competitions.IsActive("ufl") {
		t.Fatal("ufl is active in the disabled copy")
	}
	return disabled
}

func TestUFL_RegisteredEnabledWithSeasonAwareTeams(t *testing.T) {
	cfg := loadCommittedConfig(t)
	c, ok := cfg.Competitions.Get("ufl")
	if !ok || c.Kind != domain.CompetitionLeague || !c.Enabled || !cfg.Competitions.IsActive("ufl") {
		t.Fatalf("ufl = %+v, want a registered, enabled league", c)
	}
	if !reflect.DeepEqual(c.Seasons, []string{"2026", "2027"}) || len(c.Conferences) != 0 {
		t.Fatalf("ufl seasons %v conferences %v, want [2026 2027] and none", c.Seasons, c.Conferences)
	}
	reg, err := cfg.TeamRegistry()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, team := range reg.All() {
		if team.League != "ufl" {
			continue
		}
		var seasons []string
		for _, a := range team.Affiliations {
			if a.League != "ufl" || a.Conference != "" {
				t.Errorf("%s: affiliation %+v, want the ufl league without a conference", team.Slug, a)
			}
			seasons = append(seasons, a.Season)
		}
		got[team.Identity()] = seasons
	}
	if !reflect.DeepEqual(got, uflTeams) {
		t.Fatalf("UFL teams = %v, want %v", got, uflTeams)
	}
	// Teams that did not continue into 2027 and the unnamed 2028
	// expansion teams are not registered: a team without an affiliation
	// for a season counts as playing in its league now.
	for _, name := range []string{"Birmingham Stallions", "Houston Gamblers", "Arlington Renegades", "Oklahoma", "Utah"} {
		for _, s := range reg.Candidates(strings.ToLower(name)) {
			if team, _ := reg.Get(s); team != nil && team.League == "ufl" {
				t.Errorf("%q names UFL team %s", name, s)
			}
		}
	}
	// Rolled back (enabled: false), no UFL source is polled.
	off := loadUFLDisabledConfig(t)
	for _, s := range off.Sources {
		if slicesContain(s.Leagues, "ufl") && off.SourceActive(s) {
			t.Errorf("%s: polled for a disabled league", s.ID)
		}
	}
}

// Config validation passes in both states; the enabled copy releases "ufl"
// from the NFL ruleset's other-sport terms.
func TestUFL_ClassificationDisabledAndEnabled(t *testing.T) {
	type want struct {
		outcome domain.CompetitionOutcome
		leagues []string
	}
	cases := []struct {
		title    string
		tags     []string
		hints    []string
		disabled want
		enabled  want
	}{
		{"Louisville Kings win the United Bowl", nil, []string{"ufl"},
			want{domain.CompetitionUnsupported, nil}, want{domain.CompetitionAccepted, []string{"ufl"}}},
		{"UFL Draft: Battlehawks take a Big 12 quarterback first overall", nil, []string{"ufl"},
			want{domain.CompetitionUnsupported, nil}, want{domain.CompetitionAccepted, []string{"ufl"}}},
		{"Rick Neuheisel named first head coach of the Colorado Stampede", nil, []string{"ufl"},
			want{domain.CompetitionUnsupported, nil}, want{domain.CompetitionAccepted, []string{"ufl"}}},
		// A former UFL player now in the NFL is NFL news either way.
		{"Former UFL quarterback leads New York Jets to comeback win", nil, []string{"nfl"},
			want{domain.CompetitionAccepted, []string{"nfl"}}, want{domain.CompetitionAccepted, []string{"nfl"}}},
		// A real move between the leagues: withheld while the UFL is off,
		// as before #391 ("ufl" is other-sport evidence for the NFL), and
		// news of both once it is on.
		{"Kansas City Chiefs sign UFL MVP to a futures contract", nil, []string{"nfl"},
			want{domain.CompetitionAmbiguous, nil}, want{domain.CompetitionAccepted, []string{"nfl", "ufl"}}},
		{"Winter storm forces Buffalo Bills practice indoors", nil, []string{"nfl"},
			want{domain.CompetitionAccepted, []string{"nfl"}}, want{domain.CompetitionAccepted, []string{"nfl"}}},
		// Nicknames, history and other sports never become UFL news.
		{"Storm sign former practice squad receiver", nil, []string{"ufl"},
			want{domain.CompetitionUnsupported, nil}, want{domain.CompetitionAmbiguous, nil}},
		{"Remembering the 1985 USFL championship game", nil, []string{"nfl"},
			want{domain.CompetitionUnsupported, nil}, want{domain.CompetitionAmbiguous, nil}},
		{"Sacramento Kings rally past the Lakers", []string{"NBA"}, []string{"nfl"},
			want{domain.CompetitionUnsupported, nil}, want{domain.CompetitionUnsupported, nil}},
	}
	for _, state := range []struct {
		name string
		cfg  Config
	}{{"disabled", loadUFLDisabledConfig(t)}, {"enabled", loadUFLEnabledConfig(t)}} {
		comp, err := state.cfg.CompetitionClassifier()
		if err != nil || comp == nil {
			t.Fatalf("%s: competition classifier: %v", state.name, err)
		}
		for _, tc := range cases {
			w := tc.disabled
			if state.name == "enabled" {
				w = tc.enabled
			}
			res := comp.Classify(domain.CompetitionInput{RelevanceInput: domain.RelevanceInput{Title: tc.title, Tags: tc.tags}, Hints: tc.hints, Policy: domain.AdmissionStrict})
			if res.Outcome != w.outcome || !reflect.DeepEqual(res.Leagues, w.leagues) {
				t.Errorf("%s: %q = %s %v (%v), want %s %v", state.name, tc.title, res.Outcome, res.Leagues, res.Reasons, w.outcome, w.leagues)
			}
		}
		// The NFL relevance classifier of export, trace and reclassify never
		// takes a UFL team for NFL evidence.
		rel, err := state.cfg.RelevanceClassifier()
		if err != nil || rel == nil {
			t.Fatalf("%s: relevance classifier: %v", state.name, err)
		}
		if got := rel.Classify(domain.RelevanceInput{Title: "St. Louis Battlehawks re-sign quarterback", Tags: []string{"St. Louis Battlehawks"}}); got.Decision == domain.RelevanceAcceptNFL {
			t.Errorf("%s: NFL gate accepted a UFL team story: %v", state.name, got.Reasons)
		}
	}
}

// UFL teams resolve from their names in UFL stories; their nicknames that
// are ordinary words or other teams never attribute a UFL team to an NFL
// story, and a former UFL player's old team is background.
func TestUFL_TeamAttribution(t *testing.T) {
	reg, err := loadCommittedConfig(t).TeamRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		title   string
		leagues []string
		want    []string
	}{
		{"Colorado Stampede hire Rick Neuheisel", []string{"ufl"}, []string{"colorado-stampede"}},
		{"Columbus Aviators re-sign kicker", []string{"ufl"}, []string{"columbus-aviators"}},
		{"Dallas Renegades hire Kevin Sumlin", []string{"ufl"}, []string{"dallas-renegades"}},
		{"D.C. Defenders extend head coach", []string{"ufl"}, []string{"dc-defenders"}},
		{"Louisville Kings win the United Bowl", []string{"ufl"}, []string{"louisville-kings"}},
		{"Orlando Storm clinch the top seed", []string{"ufl"}, []string{"orlando-storm"}},
		{"Rhode Island Breakers name AJ McCarron head coach", []string{"ufl"}, []string{"rhode-island-breakers"}},
		{"St. Louis Battlehawks sign quarterback", []string{"ufl"}, []string{"st-louis-battlehawks"}},
		{"Storm sign former practice squad receiver", []string{"ufl"}, []string{"orlando-storm"}},
		{"Kings and Defenders meet with first place at stake", []string{"ufl"}, []string{"dc-defenders", "louisville-kings"}},
		// NFL stories: the words are not UFL teams.
		{"Bills weather the storm to beat the Jets", []string{"nfl"}, []string{"buffalo-bills", "new-york-jets"}},
		{"Chiefs defenders swarm in win over Raiders", []string{"nfl"}, []string{"kansas-city-chiefs", "las-vegas-raiders"}},
		{"Kings of the AFC: Chiefs roll again", []string{"nfl"}, []string{"kansas-city-chiefs"}},
		{"Dallas holds off Colorado's comeback", []string{"nfl"}, []string{}},
		{"Lions sign former Battlehawks receiver", []string{"nfl"}, []string{"detroit-lions"}},
		// A real move names both teams by their full names.
		{"Kansas City Chiefs sign St. Louis Battlehawks receiver", []string{"nfl", "ufl"}, []string{"kansas-city-chiefs", "st-louis-battlehawks"}},
		// Other sports' Kings and Storm are masked.
		{"Sacramento Kings and Seattle Storm open new arenas", []string{"ufl"}, []string{}},
	} {
		got := reg.Attribute(domain.TeamAttributionInput{Title: tc.title, NFLContext: true, Leagues: tc.leagues})
		if got.Teams == nil {
			got.Teams = []string{}
		}
		if !reflect.DeepEqual(got.Teams, tc.want) {
			t.Errorf("%q (%v): teams %v, want %v", tc.title, tc.leagues, got.Teams, tc.want)
		}
	}
}

// The UFL plays in the spring: its season window never changes another
// league's.
func TestUFL_SeasonWindow(t *testing.T) {
	reg := loadCommittedConfig(t).Competitions
	apr := time.Date(2027, 4, 15, 12, 0, 0, 0, time.UTC)
	sep := time.Date(2027, 9, 15, 12, 0, 0, 0, time.UTC)
	if !reg.InSeason("ufl", apr) || reg.InSeason("ufl", sep) {
		t.Fatalf("ufl in season: apr=%v sep=%v, want true/false", reg.InSeason("ufl", apr), reg.InSeason("ufl", sep))
	}
	if reg.InSeason("cfl", apr) || !reg.InSeason("cfl", sep) {
		t.Fatal("the CFL's season window changed")
	}
}

func slicesContain(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
