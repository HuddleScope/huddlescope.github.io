package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

const testLeaguesYAML = `
default: [nfl]
competitions:
  - { id: nfl, name: National Football League, kind: league, enabled: true }
  - { id: cfl, name: Canadian Football League, kind: league, enabled: CFL_ENABLED }
  - { id: ncaa, name: NCAA, kind: grouping, enabled: true }
  - { id: ncaa-fbs, name: FBS, kind: league, parent: ncaa, enabled: FBS_ENABLED }
  - { id: ncaa-fcs, name: FCS, kind: league, parent: ncaa, enabled: false }
`

func leaguesYAML(cfl, fbs bool) string {
	b := func(v bool) string {
		if v {
			return "true"
		}
		return "false"
	}
	return strings.NewReplacer("CFL_ENABLED", b(cfl), "FBS_ENABLED", b(fbs)).Replace(testLeaguesYAML)
}

func writeFile(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const testLeagueSources = `
sources:
  - id: nfl-wire
    name: NFL Wire
    url: https://nfl.example/rss
    enabled: true
    admission: strict
  - id: cfl-wire
    name: CFL Wire
    url: https://cfl.example/rss
    enabled: true
    admission: strict
    leagues: [cfl]
  - id: college-wire
    name: College Wire
    url: https://college.example/rss
    enabled: true
    admission: strict
    leagues: [ncaa]
  - id: mixed-wire
    name: Mixed Wire
    url: https://mixed.example/rss
    enabled: true
    admission: strict
    leagues: [nfl, cfl]
`

// loadLeagueConfig loads a full configuration with the given leagues and
// sources documents (issue #306).
func loadLeagueConfig(t *testing.T, leagues, sources string) (Config, error) {
	t.Helper()
	t.Setenv("HSC_SOURCES", "")
	t.Setenv("HSC_SOURCES_FILE", writeFile(t, "sources.yaml", sources))
	if leagues == "" {
		t.Setenv("HSC_LEAGUES_FILE", filepath.Join(t.TempDir(), "absent-leagues.yaml"))
	} else {
		t.Setenv("HSC_LEAGUES_FILE", writeFile(t, "leagues.yaml", leagues))
	}
	return Load("")
}

func activeIDs(c Config) []string {
	var ids []string
	for _, s := range c.SourceRegistry().Enabled() {
		ids = append(ids, s.ID)
	}
	return ids
}

// AC-1: NFL-only configuration behaves as before, and new competitions are
// enabled independently.
func TestLeagues_EnableIndependently(t *testing.T) {
	cfg, err := loadLeagueConfig(t, leaguesYAML(false, false), testLeagueSources)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Competitions.Active(); !reflect.DeepEqual(got, []string{"nfl"}) {
		t.Fatalf("active = %v", got)
	}
	want := map[string][]string{
		"nfl-wire":     {"nfl"},
		"cfl-wire":     {"cfl"},
		"college-wire": {"ncaa-fbs", "ncaa-fcs"},
		"mixed-wire":   {"nfl", "cfl"},
	}
	for _, s := range cfg.Sources {
		if !reflect.DeepEqual(s.Leagues, want[s.ID]) {
			t.Errorf("source %s leagues = %v, want %v", s.ID, s.Leagues, want[s.ID])
		}
	}
	if got := activeIDs(cfg); !reflect.DeepEqual(got, []string{"mixed-wire", "nfl-wire"}) {
		t.Fatalf("NFL only: polled sources = %v", got)
	}

	cfg, err = loadLeagueConfig(t, leaguesYAML(true, false), testLeagueSources)
	if err != nil {
		t.Fatal(err)
	}
	if got := activeIDs(cfg); !reflect.DeepEqual(got, []string{"cfl-wire", "mixed-wire", "nfl-wire"}) {
		t.Fatalf("NFL+CFL: polled sources = %v", got)
	}

	cfg, err = loadLeagueConfig(t, leaguesYAML(false, true), testLeagueSources)
	if err != nil {
		t.Fatal(err)
	}
	if got := activeIDs(cfg); !reflect.DeepEqual(got, []string{"college-wire", "mixed-wire", "nfl-wire"}) {
		t.Fatalf("NFL+FBS: polled sources = %v", got)
	}
	for _, fs := range cfg.ToDomain() {
		if fs.ID == "college-wire" && !reflect.DeepEqual(fs.Leagues, []string{"ncaa-fbs", "ncaa-fcs"}) {
			t.Fatalf("domain source leagues = %v", fs.Leagues)
		}
	}
}

// Without a leagues file the engine runs exactly as before #306: no
// registry, no hints, every enabled source polled.
func TestLeagues_MissingFileIsLegacyMode(t *testing.T) {
	cfg, err := loadLeagueConfig(t, "", strings.ReplaceAll(testLeagueSources, "    leagues: [cfl]\n", ""))
	if err == nil {
		t.Fatal("sources listing leagues without a registry must be rejected")
	}
	plain := `
sources:
  - { id: nfl-wire, name: NFL Wire, url: "https://nfl.example/rss", enabled: true, admission: strict }
`
	cfg, err = loadLeagueConfig(t, "", plain)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Competitions != nil || len(cfg.Sources[0].Leagues) != 0 {
		t.Fatalf("legacy mode must carry no competitions: %+v", cfg.Sources[0].Leagues)
	}
	if got := activeIDs(cfg); !reflect.DeepEqual(got, []string{"nfl-wire"}) {
		t.Fatalf("polled = %v", got)
	}
	data, err := cfg.MarshalJSON()
	if err != nil || strings.Contains(string(data), "ActiveLeagues") {
		t.Fatalf("legacy config JSON = %s, err %v", data, err)
	}
}

// AC-2: invalid or unknown IDs, duplicate definitions and an invalid
// hierarchy are rejected by configuration loading (and so `config check`).
func TestLeagues_Rejects(t *testing.T) {
	cases := []struct {
		name, leagues, sources, want string
	}{
		{"unknown source league", leaguesYAML(false, false),
			strings.Replace(testLeagueSources, "leagues: [cfl]", "leagues: [xfl]", 1), `unknown competition "xfl"`},
		{"duplicate competition", leaguesYAML(false, false) + "  - { id: cfl, name: Again, kind: league, enabled: false }\n",
			testLeagueSources, "defined twice"},
		{"invalid id", strings.Replace(leaguesYAML(false, false), "id: ncaa-fcs", "id: NCAA FCS", 1),
			testLeagueSources, "lowercase"},
		{"unknown parent", strings.Replace(leaguesYAML(false, false), "parent: ncaa, enabled: false", "parent: ncaa-d1, enabled: false", 1),
			testLeagueSources, "unknown parent"},
		{"league as parent", strings.Replace(leaguesYAML(false, false), "parent: ncaa, enabled: false", "parent: nfl, enabled: false", 1),
			testLeagueSources, "only a grouping can be a parent"},
		{"unknown key", leaguesYAML(false, false) + "extra: 1\n", testLeagueSources, "field extra not found"},
		{"enabled omitted", strings.Replace(leaguesYAML(false, false), ", enabled: false }\n  - { id: ncaa,", " }\n  - { id: ncaa,", 1),
			testLeagueSources, "enabled must be set"},
		{"malformed", "competitions: [", testLeagueSources, "parse"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadLeagueConfig(t, tc.leagues, tc.sources)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestLeagues_ValidateRejectsUnresolvedSourceLeagues(t *testing.T) {
	reg, err := parseCompetitionRegistry([]byte(leaguesYAML(false, false)))
	if err != nil {
		t.Fatal(err)
	}
	base := Config{Competitions: reg, Sources: []Source{{ID: "a", Leagues: []string{"ncaa"}}}}
	if err := base.Validate(); err == nil || !strings.Contains(err.Error(), `"ncaa" is not a league`) {
		t.Fatalf("grouping in resolved leagues err = %v", err)
	}
	base.Competitions = nil
	if err := base.Validate(); err == nil || !strings.Contains(err.Error(), "no competition registry") {
		t.Fatalf("no registry err = %v", err)
	}
	if (Config{}).SourceActive(Source{Enabled: false}) {
		t.Fatal("a disabled source is never active")
	}
}

// The committed conf/leagues.yaml is valid; the NFL, the CFL (issue #314,
// ML-09), NCAA FBS (issue #315, ML-10), NCAA FCS (issue #316, ML-11) and
// the UFL (issue #393, ML-15) are active.
func TestLeagues_RepositoryFile(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "conf", "leagues.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	reg, err := parseCompetitionRegistry(data)
	if err != nil {
		t.Fatal(err)
	}
	if got := reg.Active(); !reflect.DeepEqual(got, []string{"nfl", "cfl", "ncaa-fbs", "ncaa-fcs", "ufl"}) {
		t.Fatalf("active = %v, want [nfl cfl ncaa-fbs ncaa-fcs ufl]", got)
	}
	for _, id := range []string{"nfl", "cfl", "ncaa-fbs", "ncaa-fcs", "ufl"} {
		if c, ok := reg.Get(id); !ok || c.Kind != domain.CompetitionLeague {
			t.Errorf("league %q missing", id)
		}
	}
	if c, ok := reg.Get("ncaa"); !ok || c.Kind != domain.CompetitionGrouping {
		t.Error("ncaa must be a grouping")
	}
	if got := reg.Defaults(); !reflect.DeepEqual(got, []string{"nfl"}) {
		t.Fatalf("defaults = %v", got)
	}
	// Issue #403: conferences may carry a short label for their cards.
	nfl, _ := reg.Get("nfl")
	if len(nfl.Conferences) != 2 || nfl.Conferences[0].ShortName != "AFC" || nfl.Conferences[1].ShortName != "NFC" {
		t.Errorf("nfl conference short names = %+v, want AFC and NFC", nfl.Conferences)
	}
	if fbs, _ := reg.Get("ncaa-fbs"); len(fbs.Conferences) == 0 || fbs.Conferences[0].ShortName != "" {
		t.Errorf("a conference without short_name must keep it empty: %+v", fbs.Conferences)
	}
}
