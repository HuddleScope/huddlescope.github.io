package config

import (
	"path/filepath"
	"strings"
	"testing"
)

// legacySources names no league, so they load without a leagues file.
const legacySources = `
sources:
  - id: nfl-wire
    name: NFL Wire
    url: https://nfl.example/rss
    enabled: true
    admission: strict
`

// identityLeagues has an NCAA grouping with conferences for affiliations.
const identityLeagues = `
default: [nfl]
competitions:
  - { id: nfl, name: NFL, kind: league, enabled: true }
  - { id: cfl, name: CFL, kind: league, enabled: true }
  - { id: ncaa, name: NCAA, kind: grouping, enabled: true }
  - id: ncaa-fbs
    name: FBS
    kind: league
    parent: ncaa
    enabled: true
    conferences: [{ id: sun-belt, name: Sun Belt }]
  - id: ncaa-fcs
    name: FCS
    kind: league
    parent: ncaa
    enabled: true
    conferences: [{ id: caa, name: CAA }]
`

const identityTeams = `
league: nfl
teams:
  - { slug: detroit-lions, name: Detroit Lions, short_name: Lions, abbreviation: DET }
  - { slug: bc-lions, name: BC Lions, short_name: Lions, abbreviation: BC, league: cfl }
  - slug: ncaa-james-madison
    name: James Madison Dukes
    short_name: Dukes
    abbreviation: JMU
    id: ncaa:james-madison
    league: ncaa-fbs
    affiliations:
      - { season: "2021", league: ncaa-fcs, conference: caa }
      - { season: "2026", league: ncaa-fbs, conference: sun-belt }
`

func loadIdentityConfig(t *testing.T, leagues, teams string) (Config, error) {
	t.Helper()
	t.Setenv("HSC_TEAMS_FILE", writeFile(t, "teams.yaml", teams))
	return loadLeagueConfig(t, leagues, testLeagueSources)
}

// Issue #308: teams load with league-namespaced identities, a file-level
// default league and seasonal affiliations.
func TestTeams_LeagueAwareIdentity(t *testing.T) {
	cfg, err := loadIdentityConfig(t, identityLeagues, identityTeams)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := cfg.TeamRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for id, slug := range map[string]string{
		"nfl:detroit-lions":  "detroit-lions",
		"cfl:bc-lions":       "bc-lions",
		"ncaa:james-madison": "ncaa-james-madison",
	} {
		if got, ok := reg.GetByID(id); !ok || got.Slug != slug {
			t.Errorf("GetByID(%q) = %+v,%v, want %s", id, got, ok, slug)
		}
	}
	jmu, _ := reg.Get("ncaa-james-madison")
	if a, ok := jmu.AffiliationFor("2021"); !ok || a.League != "ncaa-fcs" || a.Conference != "caa" {
		t.Errorf("2021 affiliation = %+v,%v", a, ok)
	}
	if got := reg.Candidates("lions"); len(got) != 2 {
		t.Errorf("Candidates(lions) = %v, want both Lions", got)
	}
}

// Without a file-level league, a team takes the registry's single default
// league; without a leagues file it stays in legacy mode (ID = slug).
func TestTeams_DefaultLeague(t *testing.T) {
	teams := "teams:\n  - { slug: detroit-lions, name: Detroit Lions, short_name: Lions, abbreviation: DET }\n"
	cfg, err := loadIdentityConfig(t, identityLeagues, teams)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Teams[0].League; got != "nfl" {
		t.Errorf("league = %q, want the registry default nfl", got)
	}
	t.Setenv("HSC_TEAMS_FILE", writeFile(t, "teams.yaml", teams))
	cfg, err = loadLeagueConfig(t, "", legacySources)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := cfg.TeamRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := reg.GetByID("detroit-lions"); !ok || got.League != "" {
		t.Errorf("legacy mode team = %+v,%v, want ID = slug and no league", got, ok)
	}
}

func TestTeams_IdentityValidation(t *testing.T) {
	cases := []struct{ name, teams, want string }{
		{"unknown league", "teams:\n  - { slug: x, name: X Y, short_name: Y, abbreviation: X, league: xfl }\n", "not a league"},
		{"namespace outside league", "teams:\n  - { slug: x, name: X Y, short_name: Y, abbreviation: X, league: nfl, id: \"cfl:x\" }\n", "namespaced by its league"},
		{"duplicate id", "league: nfl\nteams:\n  - { slug: x, name: X Y, short_name: Y, abbreviation: X, id: \"nfl:x\" }\n  - { slug: z, name: Z Y, short_name: Y, abbreviation: Z, id: \"nfl:x\" }\n", "duplicate team id"},
		{"unknown conference", "league: nfl\nteams:\n  - slug: x\n    name: X Y\n    short_name: Y\n    abbreviation: X\n    affiliations: [{ season: \"2026\", league: nfl, conference: afc }]\n", "conference"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadIdentityConfig(t, identityLeagues, tc.teams)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// The committed teams registry keeps every NFL slug and gives each team an
// nfl: identity (migration of the pre-#308 table), registers the nine CFL
// clubs under cfl: identities (issue #314), and the 138 FBS (issue #315) and
// 127 FCS (issue #316) programs under ncaa: identities with a 2026
// affiliation, and the eight 2027 UFL teams (issue #391) under ufl:
// identities with a 2027 affiliation.
func TestTeams_CommittedFileHasNFLIdentities(t *testing.T) {
	teamsFile, _ := filepath.Abs("../../conf/teams")
	leaguesFile, _ := filepath.Abs("../../conf/leagues.yaml")
	t.Setenv("HSC_TEAMS_FILE", teamsFile)
	t.Setenv("HSC_LEAGUES_FILE", leaguesFile)
	t.Setenv("HSC_SOURCES", "")
	t.Setenv("HSC_SOURCES_FILE", writeFile(t, "sources.yaml", testLeagueSources))
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	reg, err := cfg.TeamRegistry()
	if err != nil {
		t.Fatal(err)
	}
	byLeague := map[string]int{}
	for _, team := range reg.All() {
		byLeague[team.League]++
		want := team.League + ":" + team.Slug
		if team.League == "ncaa-fbs" || team.League == "ncaa-fcs" {
			// NCAA identities are namespaced by the grouping, keyed by the
			// NCAA.com school key, and carry the season separately.
			want = team.Identity()
			if !strings.HasPrefix(want, "ncaa:") {
				t.Errorf("team %s: identity %q, want ncaa:<key>", team.Slug, want)
			}
			if a, ok := team.AffiliationFor("2026"); !ok || a.League != team.League || a.Conference == "" {
				t.Errorf("team %s: 2026 affiliation %+v", team.Slug, a)
			}
		}
		if team.League == "ufl" {
			if a, ok := team.AffiliationFor("2027"); !ok || a.League != "ufl" {
				t.Errorf("team %s: 2027 affiliation %+v", team.Slug, a)
			}
		}
		if got, ok := reg.GetByID(want); !ok || got.Slug != team.Slug {
			t.Errorf("team %s: identity %q league %q", team.Slug, team.Identity(), team.League)
		}
	}
	if byLeague["nfl"] != 32 || byLeague["cfl"] != 9 || byLeague["ncaa-fbs"] != 138 || byLeague["ncaa-fcs"] != 127 || byLeague["ufl"] != 8 || len(byLeague) != 5 {
		t.Fatalf("teams by league = %v, want 32 nfl, 9 cfl, 138 ncaa-fbs, 127 ncaa-fcs and 8 ufl", byLeague)
	}
}
