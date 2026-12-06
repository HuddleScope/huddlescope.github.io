package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #310 (ML-05): league-aware feed registration.

const registrationSources = `
sources:
  - id: nfl-section
    name: NFL Section
    url: https://news.example/nfl/rss
    enabled: true
    admission: nfl_dedicated
    admission_reason: the publisher's NFL section feed
    priority: 1
  - id: cfl-site
    name: CFL Site
    url: https://cfl.example/feed
    enabled: true
    admission: strict
    scope: dedicated
    leagues: [cfl]
    language: en-CA
    priority: 2
  - id: football-wire
    name: Football Wire
    url: https://wire.example/football
    enabled: true
    admission: strict
    scope: mixed
    leagues: [nfl, cfl, ncaa]
    priority: 9
    league_priority: { cfl: 0, ncaa: 4 }
  - id: retired-cfl
    name: Retired CFL
    url: https://old.example/cfl
    enabled: false
    admission: strict
    leagues: [cfl]
`

func TestRegistration_DedicatedAndMixedFeedsFromConfiguration(t *testing.T) {
	cfg, err := loadLeagueConfig(t, leaguesYAML(true, true), registrationSources)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	byID := map[string]Source{}
	for _, s := range cfg.Sources {
		byID[s.ID] = s
	}
	if got := byID["nfl-section"].Scope; got != domain.ScopeDedicated {
		t.Errorf("nfl-section scope = %q, want dedicated (derived from admission)", got)
	}
	if got := byID["cfl-site"].Scope; got != domain.ScopeDedicated {
		t.Errorf("cfl-site scope = %q, want dedicated", got)
	}
	wire := byID["football-wire"]
	if wire.Scope != domain.ScopeMixed {
		t.Errorf("football-wire scope = %q, want mixed", wire.Scope)
	}
	if want := []string{"nfl", "cfl", "ncaa-fbs", "ncaa-fcs"}; !reflect.DeepEqual(wire.Leagues, want) {
		t.Errorf("football-wire leagues = %v, want %v", wire.Leagues, want)
	}
	if want := map[string]int{"cfl": 0, "ncaa-fbs": 4, "ncaa-fcs": 4}; !reflect.DeepEqual(wire.LeaguePriority, want) {
		t.Errorf("football-wire league_priority = %v, want %v", wire.LeaguePriority, want)
	}
}

func TestRegistration_Rejects(t *testing.T) {
	base := func(extra string) string {
		return "sources:\n" + extra
	}
	cases := map[string]struct {
		sources string
		want    string
	}{
		"unknown competition": {base(`
  - { id: a, name: A, url: https://a.example/rss, enabled: true, admission: strict, leagues: [xfl] }
`), `unknown competition "xfl"`},
		"unknown league priority": {base(`
  - { id: a, name: A, url: https://a.example/rss, enabled: true, admission: strict, leagues: [nfl], league_priority: { xfl: 1 } }
`), `unknown competition "xfl"`},
		"league priority outside the source's leagues": {base(`
  - { id: a, name: A, url: https://a.example/rss, enabled: true, admission: strict, leagues: [nfl], league_priority: { cfl: 1 } }
`), `league "cfl" is not covered`},
		"duplicate endpoint": {base(`
  - { id: a, name: A, url: https://Feeds.example/nfl/, enabled: true, admission: strict, leagues: [nfl] }
  - { id: b, name: B, url: https://feeds.example:443/nfl, enabled: false, admission: strict, leagues: [cfl] }
`), "registered by sources a, b"},
		"dedicated covering two competitions": {base(`
  - { id: a, name: A, url: https://a.example/rss, enabled: true, admission: strict, scope: dedicated, leagues: [nfl, cfl] }
`), "scope dedicated covers exactly one competition"},
		"mixed with a dedicated admission": {base(`
  - { id: a, name: A, url: https://a.example/rss, enabled: true, admission: nfl_dedicated, admission_reason: x, scope: mixed }
`), "scope mixed contradicts admission"},
		"dedicated all-sports feed": {base(`
  - { id: a, name: A, url: https://a.example/rss, enabled: true, admission: strict, category: all-sports, scope: dedicated }
`), "scope dedicated is not allowed for a mixed-sport source"},
		"unknown scope": {base(`
  - { id: a, name: A, url: https://a.example/rss, enabled: true, admission: strict, scope: partial }
`), "scope must be"},
		"malformed language": {base(`
  - { id: a, name: A, url: https://a.example/rss, enabled: true, admission: strict, language: English }
`), "not a BCP-47 language tag"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := loadLeagueConfig(t, leaguesYAML(true, true), tc.sources)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("load error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestRegistration_TeamMustBelongToTheSourceLeagues(t *testing.T) {
	teams, err := filepath.Abs("../../conf/teams.yaml")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HSC_TEAMS_FILE", teams)
	// The committed teams carry season affiliations to the committed
	// registry's conferences (FBS, issue #315): load them against it.
	registry, err := os.ReadFile("../../conf/leagues.yaml")
	if err != nil {
		t.Fatal(err)
	}
	leagues := string(registry)
	ok := `
sources:
  - { id: a, name: A, url: https://a.example/rss, enabled: true, admission: team_dedicated, admission_reason: x, team: MIA }
  - { id: b, name: B, url: https://b.example/rss, enabled: true, admission: team_dedicated, admission_reason: x, team: miami-dolphins }
`
	if _, err := loadLeagueConfig(t, leagues, ok); err != nil {
		t.Fatalf("valid team references rejected: %v", err)
	}
	bad := `
sources:
  - { id: a, name: A, url: https://a.example/rss, enabled: true, admission: team_dedicated, admission_reason: x, team: WAS }
`
	if _, err := loadLeagueConfig(t, leagues, bad); err == nil || !strings.Contains(err.Error(), `team "WAS" is not a team of its leagues`) {
		t.Fatalf("unknown team accepted: %v", err)
	}
	otherLeague := `
sources:
  - { id: a, name: A, url: https://a.example/rss, enabled: true, admission: strict, leagues: [cfl], team: MIA }
`
	if _, err := loadLeagueConfig(t, leagues, otherLeague); err == nil || !strings.Contains(err.Error(), "is not a team of its leagues [cfl]") {
		t.Fatalf("team of another league accepted: %v", err)
	}
}

func TestRegistration_SelectLeagues(t *testing.T) {
	cfg, err := loadLeagueConfig(t, leaguesYAML(true, false), registrationSources)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	all, err := cfg.SelectLeagues(nil)
	if err != nil || !reflect.DeepEqual(all, []string{"nfl", "cfl"}) {
		t.Fatalf("default selection = %v, %v; want the active leagues [nfl cfl]", all, err)
	}
	if !cfg.IsFullSelection(all) {
		t.Error("the default selection must be a full selection")
	}
	cfl, err := cfg.SelectActiveLeagues([]string{"cfl"})
	if err != nil || cfg.IsFullSelection(cfl) {
		t.Fatalf("--league cfl = %v, %v; want a partial selection", cfl, err)
	}
	if _, err := cfg.SelectActiveLeagues([]string{"ncaa"}); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Errorf("selecting a disabled league must fail for polling, got %v", err)
	}
	if got, err := cfg.SelectLeagues([]string{"ncaa"}); err != nil || !reflect.DeepEqual(got, []string{"ncaa-fbs", "ncaa-fcs"}) {
		t.Errorf("SelectLeagues(ncaa) = %v, %v; want the grouping's leagues (listing is allowed)", got, err)
	}
	if _, err := cfg.SelectLeagues([]string{"xfl"}); err == nil {
		t.Error("an unknown league must be rejected")
	}
}

func TestRegistration_SourceRegistryForSelection(t *testing.T) {
	cfg, err := loadLeagueConfig(t, leaguesYAML(true, false), registrationSources)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	ids := func(srcs []domain.FeedSource) []string {
		var out []string
		for _, s := range srcs {
			out = append(out, s.ID)
		}
		return out
	}

	// CFL only: the wire is polled first (league_priority cfl: 0), the NFL
	// section is not registered, the disabled CFL source is listed but
	// never polled.
	cfl := cfg.SourceRegistryFor([]string{"cfl"})
	if got := ids(cfl.Enabled()); !reflect.DeepEqual(got, []string{"football-wire", "cfl-site"}) {
		t.Errorf("CFL polling order = %v", got)
	}
	if got := ids(cfl.All()); !reflect.DeepEqual(got, []string{"football-wire", "retired-cfl", "cfl-site"}) {
		t.Errorf("CFL registry = %v", got)
	}

	// Full run: every source stays registered; the wire is polled once at
	// its best active league priority.
	full := cfg.SourceRegistryFor(cfg.Competitions.Active())
	if cfg.SourceRegistryFor(nil).Count() != 4 || full.Count() != 4 {
		t.Errorf("full registry must keep every source")
	}
	if got := ids(full.Enabled()); !reflect.DeepEqual(got, []string{"football-wire", "nfl-section", "cfl-site"}) {
		t.Errorf("full polling order = %v", got)
	}
	if src, _ := full.Get("retired-cfl"); src.Enabled {
		t.Error("a disabled source must stay registered but not polled")
	}
}

func TestRegistration_LeagueCoverage(t *testing.T) {
	cfg, err := loadLeagueConfig(t, leaguesYAML(true, false), registrationSources)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	cov := cfg.LeagueCoverage(nil)
	byLeague := map[string]LeagueCoverage{}
	for _, c := range cov {
		byLeague[c.League] = c
	}
	if c := byLeague["cfl"]; !c.Active || !reflect.DeepEqual(c.Polled, []string{"cfl-site", "football-wire"}) || !reflect.DeepEqual(c.NotPolled, []string{"retired-cfl"}) {
		t.Errorf("cfl coverage = %+v", c)
	}
	if c := byLeague["ncaa-fbs"]; c.Active || len(c.Polled) != 0 || !reflect.DeepEqual(c.NotPolled, []string{"football-wire"}) {
		t.Errorf("disabled ncaa-fbs coverage = %+v", c)
	}
}

func TestRegistration_ValidateCatchesProgrammaticViolations(t *testing.T) {
	cfg, err := loadLeagueConfig(t, leaguesYAML(true, false), registrationSources)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	cfg.Sources = append(cfg.Sources, Source{ID: "copy", URL: "https://cfl.example/feed/", Leagues: []string{"cfl"}, Language: "Canadian"})
	err = cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "registered by sources cfl-site, copy") || !strings.Contains(err.Error(), "BCP-47") {
		t.Fatalf("Validate = %v; want duplicate endpoint and language errors", err)
	}
}
