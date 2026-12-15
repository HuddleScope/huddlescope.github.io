package config

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// NCAA FCS onboarding (issue #316, ML-11): the committed configuration holds
// every 2026 FCS program with season provenance under the same ncaa:
// identity namespace as FBS, keeps FCS and FBS stories apart (crossover games
// carry both), resolves shared and person-like school names per story and
// only polls sources with documented permission (docs/ncaa-fcs-coverage.md).

// fcsConferenceSizes are the 2026 conferences as listed by the NCAA.com FCS
// standings on 2026-12-06 (127 programs).
var fcsConferenceSizes = map[string]int{
	"big-sky": 13, "caa": 13, "independent": 2, "ivy-league": 8, "meac": 6, "mvfc": 9, "nec": 8,
	"ovc": 8, "patriot": 10, "pioneer": 11, "socon": 10, "southland": 10, "swac": 12, "uac": 7,
}

func TestFCS_RegistryHasEveryProgramWithSeasonProvenance(t *testing.T) {
	cfg := loadCommittedConfig(t)
	reg, err := cfg.TeamRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := cfg.Competitions.Get("ncaa-fcs"); !ok || !reflect.DeepEqual(c.Seasons, []string{"2026"}) || !cfg.Competitions.IsActive("ncaa-fcs") {
		t.Fatalf("ncaa-fcs registry entry = %+v, want an active league with season 2026", c)
	}
	sizes := map[string]int{}
	for _, team := range reg.All() {
		if team.League != "ncaa-fcs" {
			continue
		}
		if !strings.HasPrefix(team.Identity(), "ncaa:") {
			t.Errorf("%s: identity %q is not ncaa:<key>", team.Slug, team.Identity())
		}
		a, ok := team.AffiliationFor("2026")
		if !ok || a.League != "ncaa-fcs" {
			t.Errorf("%s: no 2026 FCS affiliation", team.Slug)
			continue
		}
		conf, _ := cfg.Competitions.TeamPlacement(team)
		if conf != a.Conference {
			t.Errorf("%s: placed in %q, affiliation says %q", team.Slug, conf, a.Conference)
		}
		sizes[conf]++
	}
	if !reflect.DeepEqual(sizes, fcsConferenceSizes) {
		t.Fatalf("FCS conference sizes = %v, want %v", sizes, fcsConferenceSizes)
	}
}

// FBS and FCS share the ncaa: namespace, so a subdivision move adds a
// season affiliation and never changes the identity: North Dakota State
// (FCS in the Missouri Valley until 2025, FBS in the Mountain West in 2026)
// stays ncaa:north-dakota-st.
func TestFCS_IdentityIsStableAcrossSubdivisions(t *testing.T) {
	cfg := loadCommittedConfig(t)
	reg, err := cfg.TeamRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{
		"ncaa:montana-st":      "big-sky",
		"ncaa:villanova":       "patriot",
		"ncaa:south-dakota-st": "mvfc",
		"ncaa:jackson-st":      "swac",
		"ncaa:tarleton-st":     "uac",
		"ncaa:merrimack":       "independent",
		"ncaa:chicago-st":      "independent",
		"ncaa:utah-tech":       "big-sky",
	} {
		team, ok := reg.GetByID(id)
		if !ok {
			t.Errorf("%s missing", id)
			continue
		}
		if conf, _ := cfg.Competitions.TeamPlacement(*team); team.League != "ncaa-fcs" || conf != want {
			t.Errorf("%s: %s/%s, want ncaa-fcs/%s", id, team.League, conf, want)
		}
	}
	ndsu, ok := reg.GetByID("ncaa:north-dakota-st")
	if !ok || ndsu.League != "ncaa-fbs" {
		t.Fatalf("ncaa:north-dakota-st = %+v, want the FBS program", ndsu)
	}
	moved := *ndsu
	moved.Affiliations = append([]domain.TeamAffiliation{{Season: "2025", League: "ncaa-fcs", Conference: "mvfc"}}, ndsu.Affiliations...)
	if moved.Identity() != "ncaa:north-dakota-st" {
		t.Errorf("identity changed to %q", moved.Identity())
	}
	if a, _ := moved.AffiliationFor("2025"); a.League != "ncaa-fcs" {
		t.Errorf("2025 affiliation = %+v", a)
	}
	if conf, _ := cfg.Competitions.TeamPlacement(moved); conf != "mountain-west" {
		t.Errorf("2026 placement = %q, want mountain-west", conf)
	}
	// A school key names one program: never one in each subdivision.
	keys := map[string]string{}
	for _, team := range reg.All() {
		if !strings.HasPrefix(team.Identity(), "ncaa:") {
			continue
		}
		if other, dup := keys[team.Identity()]; dup {
			t.Errorf("%s used by %s and %s", team.Identity(), other, team.Slug)
		}
		keys[team.Identity()] = team.Slug
	}
}

// School names that are also people's names or another program's prefix
// never attribute on their own; nicknames shared with the NFL resolve to the
// NFL team in an NFL story and to the FCS program in an FCS story.
func TestFCS_SharedNamesResolvePerStory(t *testing.T) {
	cfg := loadCommittedConfig(t)
	reg, err := cfg.TeamRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		title   string
		leagues []string
		want    []string
	}{
		{"Texans clinch the AFC South with a win", []string{"nfl"}, []string{"houston-texans"}},
		{"Tarleton State Texans clinch the UAC title", []string{"ncaa-fcs"}, []string{"tarleton-state-texans"}},
		{"Seahawks sign a veteran safety", []string{"nfl"}, []string{"seattle-seahawks"}},
		{"Eagles beat Cowboys in overtime", []string{"nfl"}, []string{"dallas-cowboys", "philadelphia-eagles"}},
		{"Bears sign Northern Iowa product to the practice squad", []string{"nfl"}, []string{"chicago-bears"}},
		{"Indiana State beats Illinois State in overtime", []string{"ncaa-fcs"}, []string{"illinois-state-redbirds", "indiana-state-sycamores"}},
		{"Indiana defeats UCLA to win the Big Ten title", []string{"ncaa-fbs"}, []string{"indiana-hoosiers", "ucla-bruins"}},
		{"North Dakota upsets South Dakota State", []string{"ncaa-fcs"}, []string{"north-dakota-fighting-hawks", "south-dakota-state-jackrabbits"}},
		{"North Dakota State wins the Mountain West title", []string{"ncaa-fbs"}, []string{"north-dakota-state-bison"}},
		{"Montana State beats Montana in the Brawl of the Wild", []string{"ncaa-fcs"}, []string{"montana-state-bobcats"}},
		{"Desmond Howard doubts Jeremiah Smith's Heisman case", []string{"ncaa-fbs", "ncaa-fcs"}, []string{}},
		{"Lamar Jackson throws four touchdown passes", []string{"nfl"}, []string{}},
		{"Bulldogs win in double overtime", []string{"ncaa-fcs"}, []string{}},
		{"Jackson State Tigers win the SWAC title", []string{"ncaa-fcs"}, []string{"jackson-state-tigers"}},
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

// FCS stories are never FBS news just because they are NCAA football; a
// crossover game naming both programs carries both; other sports, Division II
// HBCUs and person names never become FCS; an FCS program is never NFL
// evidence.
func TestFCS_DivisionSeparation(t *testing.T) {
	cfg := loadCommittedConfig(t)
	comp, err := cfg.CompetitionClassifier()
	if err != nil || comp == nil {
		t.Fatalf("competition classifier: %v", err)
	}
	rel, err := cfg.RelevanceClassifier()
	if err != nil || rel == nil {
		t.Fatalf("relevance classifier: %v", err)
	}
	classify := func(title string) domain.CompetitionResult {
		return comp.Classify(domain.CompetitionInput{
			RelevanceInput: domain.RelevanceInput{Title: title},
			Hints:          []string{"ncaa"}, Policy: domain.AdmissionStrict,
		})
	}
	for title, want := range map[string][]string{
		"2026 NCAA Division I football championship field announced":              {"ncaa-fcs"},
		"WILD ending to Austin Peay-Lamar in FCS playoffs second round":           {"ncaa-fcs"},
		"2026 Celebration Bowl: Date, time, location, TV channel, history":        {"ncaa-fcs"},
		"Three HBCU football stars named finalists for Walter Payton Award":       {"ncaa-fcs"},
		"Jackson State football hires a new defensive coordinator":                {"ncaa-fcs"},
		"Harvard football beats Yale to clinch a share of the Ivy League title":   {"ncaa-fcs"},
		"Southern overcomes Trey Holly's absence to win Bayou Classic thriller":   {"ncaa-fcs"},
		"Montana State football stuns Oregon State football in the season opener": {"ncaa-fbs", "ncaa-fcs"},
		"FCS power upsets FBS opponent on the road":                               {"ncaa-fbs", "ncaa-fcs"},
		"North Dakota State football clinches the Mountain West title":            {"ncaa-fbs"},
		"Big Ten football opener set as Ohio State hosts Youngstown State":        {"ncaa-fbs"},
		"Tarleton State Texans football clinches the UAC title":                   {"ncaa-fcs"},
		"College football: Georgia Bulldogs hold off a late rally":                {"ncaa-fbs"},
	} {
		if res := classify(title); res.Outcome != domain.CompetitionAccepted || !reflect.DeepEqual(res.Leagues, want) {
			t.Errorf("%q: %s %v (%v), want accepted %v", title, res.Outcome, res.Leagues, res.Reasons, want)
		}
	}
	for _, title := range []string{
		"Virginia State stays perfect, dominate Chris Paul HBCU Classic",
		"Edward Waters' Tavion Faulk named a finalist for the Harlon Hill Trophy",
		"Howard University takes wins in BET return to HBCU basketball",
		"Desmond Howard continues knocking Jeremiah Smith's Heisman case",
		"College football: Bulldogs rally to win in overtime",
		"Prairie View A&M wins SWAC championship in triple-overtime thriller",
		"Montana State women's basketball beats Gonzaga",
	} {
		if res := classify(title); res.Outcome == domain.CompetitionAccepted {
			t.Errorf("%q accepted as %v (%v)", title, res.Leagues, res.Reasons)
		}
	}
	for _, title := range []string{
		"Tarleton State Texans name a new head coach",
		"Idaho State Bengals rally past Weber State",
		"Colgate Raiders clinch the Patriot League title",
	} {
		if got := rel.Classify(domain.RelevanceInput{Title: title}); got.Decision == domain.RelevanceAcceptNFL {
			t.Errorf("NFL gate accepted an FCS program story %q: %v", title, got.Reasons)
		}
	}
}

// Every enabled source that reaches FCS (it lists ncaa or ncaa-fcs) carries
// a recorded permission note and strict admission. The 2026-12-15 bulk wave
// (docs/feed-recovery.md) enabled FCS feeds whose publishers object on terms;
// the objection stays recorded in each source's license note and is reversible,
// but it no longer forces `enabled: false` on its own. Official
// athletics-site team feeds (the 2026-12-15 registry sweep, matching the
// issue #538 FBS exception) may use the `team_dedicated` admission, but
// only with a `team:` and the `team-official` category, still scoped to
// one team. At least five independent publishers are polled for FCS
// (docs/ncaa-fcs-coverage.md).
func TestFCS_SourceRegistration(t *testing.T) {
	cfg := loadCommittedConfig(t)
	publishers := map[string]bool{}
	registered := map[string]bool{}
	for _, s := range cfg.Sources {
		if !slices.Contains(s.Leagues, "ncaa") && !slices.Contains(s.Leagues, "ncaa-fcs") {
			continue
		}
		registered[s.ID] = true
		if !s.Enabled {
			continue
		}
		officialTeamFeed := s.Admission == domain.AdmissionTeamDedicated && s.Category == "team-official" && strings.TrimSpace(s.Team) != ""
		if s.AcceptableUse != "allowed" || s.License == "" || !cfg.SourceActive(s) {
			t.Errorf("%s: enabled with acceptable_use %q, license %q, active %v", s.ID, s.AcceptableUse, s.License, cfg.SourceActive(s))
		}
		if s.Admission != domain.AdmissionStrict && !officialTeamFeed {
			t.Errorf("%s: admission %q, want strict (team-official team feeds may use team_dedicated)", s.ID, s.Admission)
		}
		publishers[s.Publication] = true
	}
	for _, id := range []string{"ncaa-com-fcs", "hbcugameday", "hbcusports", "footballscoop"} {
		if !registered[id] {
			t.Errorf("audited source %s is not registered", id)
		}
	}
	if len(publishers) < 5 {
		t.Fatalf("FCS is reached by %d publishers %v, want at least 5", len(publishers), publishers)
	}
}

// FCS is in season from August to January (the championship game); its
// off-season is not an outage.
func TestFCS_SeasonWindow(t *testing.T) {
	reg := loadCommittedConfig(t).Competitions
	for month, want := range map[time.Month]bool{time.January: true, time.April: false, time.July: false, time.August: true, time.December: true} {
		if got := reg.InSeason("ncaa-fcs", time.Date(2027, month, 15, 12, 0, 0, 0, time.UTC)); got != want {
			t.Errorf("ncaa-fcs in season in %s = %v, want %v", month, got, want)
		}
	}
}
