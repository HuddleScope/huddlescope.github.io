package config

import (
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// CFL onboarding (issue #314, ML-09): the committed configuration resolves
// the nine CFL clubs, keeps shared nicknames apart, never treats a CFL club as
// NFL evidence and only enables CFL sources with documented permission.

// loadCommittedConfig loads every committed conf/*.yaml file, as production
// does.
func loadCommittedConfig(t *testing.T) Config {
	t.Helper()
	conf, err := filepath.Abs(filepath.Join("..", "..", "conf"))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"HSC_SOURCES_FILE":           "sources", // conf/sources/ directory (issue #400),
		"HSC_TEAMS_FILE":             "teams",   // conf/teams/ directory (issue #515),
		"HSC_LEAGUES_FILE":           "leagues.yaml",
		"HSC_ENTITIES_FILE":          "entities.yaml",
		"HSC_CLUSTERING_FILE":        "clustering.yaml",
		"HSC_RELEVANCE_FILE":         "nfl_relevance.yaml",
		"HSC_COMPETITION_RULES_FILE": "competition_rules.yaml",
		"HSC_EVIDENCE_FILE":          "evidence.yaml",
		"HSC_SCORING_FILE":           "scoring.yaml",
		"HSC_MEDIA_FILE":             "media.yaml",
	} {
		t.Setenv(k, filepath.Join(conf, v))
	}
	t.Setenv("HSC_SOURCES", "")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestCFL_NineClubsResolve(t *testing.T) {
	cfg := loadCommittedConfig(t)
	reg, err := cfg.TeamRegistry()
	if err != nil {
		t.Fatal(err)
	}
	placement := map[string][]string{}
	for _, team := range reg.All() {
		if team.League != "cfl" {
			continue
		}
		conf, _ := cfg.Competitions.TeamPlacement(team)
		placement[conf] = append(placement[conf], team.Slug)
	}
	for _, slugs := range placement {
		sort.Strings(slugs)
	}
	want := map[string][]string{
		"east": {"hamilton-tiger-cats", "montreal-alouettes", "ottawa-redblacks", "toronto-argonauts"},
		"west": {"bc-lions", "calgary-stampeders", "edmonton-elks", "saskatchewan-roughriders", "winnipeg-blue-bombers"},
	}
	if !reflect.DeepEqual(placement, want) {
		t.Fatalf("CFL divisions = %v, want %v", placement, want)
	}

	// Each club resolves from its English and French names in a CFL story.
	for _, tc := range []struct{ slug, title string }{
		{"bc-lions", "BC Lions sign veteran kicker"},
		{"bc-lions", "Les Lions de la C.-B. embauchent un coordonnateur"},
		{"calgary-stampeders", "Calgary Stampeders hire defensive co-ordinator"},
		{"calgary-stampeders", "Les Stampeders de Calgary prolongent leur quart"},
		{"edmonton-elks", "Edmonton Elks extend Joe Robustelli"},
		{"edmonton-elks", "Les Elks d’Edmonton remportent la Coupe Grey"},
		{"saskatchewan-roughriders", "Saskatchewan Roughriders extend Trevor Harris"},
		{"saskatchewan-roughriders", "Les Roughriders de la Saskatchewan font leur bilan"},
		{"winnipeg-blue-bombers", "Winnipeg Blue Bombers hire Anthony Calvillo"},
		{"winnipeg-blue-bombers", "Les Blue Bombers de Winnipeg embauchent Calvillo"},
		{"hamilton-tiger-cats", "Hamilton Tiger-Cats re-sign receiver"},
		{"hamilton-tiger-cats", "Les Tiger-Cats de Hamilton mettent sous contrat un receveur"},
		{"toronto-argonauts", "Toronto Argonauts extend Jonathan Kongbo"},
		{"toronto-argonauts", "Les Argonauts de Toronto prolongent Jonathan Kongbo"},
		{"ottawa-redblacks", "Ottawa Redblacks hire Mike O'Shea"},
		{"ottawa-redblacks", "Le Rouge et Noir d’Ottawa se tourne vers Mike O’Shea"},
		{"montreal-alouettes", "Montreal Alouettes promote Michael Lionello"},
		{"montreal-alouettes", "Les Alouettes de Montréal congédient Noel Thorpe"},
	} {
		got := reg.Attribute(domain.TeamAttributionInput{Title: tc.title, NFLContext: true, Leagues: []string{"cfl"}})
		if !reflect.DeepEqual(got.Teams, []string{tc.slug}) {
			t.Errorf("%q: teams %v, want [%s]", tc.title, got.Teams, tc.slug)
		}
	}
}

// A nickname shared with the NFL resolves through the story's leagues, and
// another sport's "Bombers" never attributes Winnipeg.
func TestCFL_SharedNicknamesNeverCrossLeagues(t *testing.T) {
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
		{"Lions release Sean Whyte, most accurate kicker in CFL history", []string{"cfl"}, []string{"bc-lions"}},
		{"Lions sign a veteran kicker before the playoff push", []string{"nfl"}, []string{"detroit-lions"}},
		{"Lions sign a veteran kicker", nil, []string{}},
		{"Lions and Elks swap draft picks", nil, []string{"bc-lions", "edmonton-elks"}},
		{"Lions and Packers meet on Thanksgiving", nil, []string{"detroit-lions", "green-bay-packers"}},
		{"Bronx Bombers sign an ace pitcher", []string{"cfl"}, []string{}},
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

// A CFL club is never NFL evidence: not for the ingest gate (competition
// classifier) and not for the NFL relevance classifier the export, trace and
// reclassify commands build from the configuration.
func TestCFL_ClubsAreNotNFLEvidence(t *testing.T) {
	cfg := loadCommittedConfig(t)
	rel, err := cfg.RelevanceClassifier()
	if err != nil || rel == nil {
		t.Fatalf("relevance classifier: %v", err)
	}
	comp, err := cfg.CompetitionClassifier()
	if err != nil || comp == nil {
		t.Fatalf("competition classifier: %v", err)
	}
	in := domain.RelevanceInput{
		Title: "Toronto Argonauts extend Jonathan Kongbo",
		URL:   "https://3downnation.com/2026/12/04/toronto-argonauts-extend-jonathan-kongbo/",
		Tags:  []string{"Toronto Argonauts", "News"},
	}
	if got := rel.Classify(in); got.Decision == domain.RelevanceAcceptNFL {
		t.Fatalf("NFL gate accepted a CFL club story: %v", got.Reasons)
	}
	res := comp.Classify(domain.CompetitionInput{RelevanceInput: in, Hints: []string{"cfl"}, Policy: domain.AdmissionStrict})
	if res.Outcome != domain.CompetitionAccepted || !reflect.DeepEqual(res.Leagues, []string{"cfl"}) {
		t.Fatalf("competition = %s %v (%v), want accepted [cfl]", res.Outcome, res.Leagues, res.Reasons)
	}
	// An NFL workout of a CFL player concerns both leagues.
	res = comp.Classify(domain.CompetitionInput{RelevanceInput: domain.RelevanceInput{
		Title: "Denver Broncos host seven CFL players for NFL workout",
		Tags:  []string{"NFL", "Calgary Stampeders", "Edmonton Elks"},
	}, Hints: []string{"cfl"}, Policy: domain.AdmissionStrict})
	if res.Outcome != domain.CompetitionAccepted || !reflect.DeepEqual(res.Leagues, []string{"nfl", "cfl"}) {
		t.Fatalf("workout = %s %v (%v), want accepted [nfl cfl]", res.Outcome, res.Leagues, res.Reasons)
	}
	// U Sports news from the same mixed publisher is never CFL news.
	res = comp.Classify(domain.CompetitionInput{RelevanceInput: domain.RelevanceInput{
		Title: "Laval Rouge et Or moving on from Hec Crighton Trophy winner",
		Tags:  []string{"U Sports", "News"},
	}, Hints: []string{"cfl"}, Policy: domain.AdmissionStrict})
	if res.Outcome == domain.CompetitionAccepted {
		t.Fatalf("U Sports story accepted as %v", res.Leagues)
	}
}

// Enabled CFL sources carry dated, documented permission; publishers whose
// terms forbid aggregation stay disabled; the CFL is polled through at least
// one enabled source, and no official CFL endpoint is registered while none
// exists (docs/cfl-coverage.md).
func TestCFL_SourceRegistration(t *testing.T) {
	cfg := loadCommittedConfig(t)
	enabled := 0
	for _, s := range cfg.Sources {
		if !reflect.DeepEqual(s.Leagues, []string{"cfl"}) && !contains(strings.Join(s.Leagues, ","), "cfl") {
			continue
		}
		for _, host := range []string{"cfl.ca", "lcf.ca"} {
			if strings.Contains(s.URL, host) {
				t.Errorf("%s: %s serves no feed; it must not be registered", s.ID, s.URL)
			}
		}
		if s.AcceptableUse == "restricted" && s.Enabled {
			t.Errorf("%s: restricted publisher is enabled", s.ID)
		}
		if !s.Enabled {
			continue
		}
		enabled++
		if s.AcceptableUse != "allowed" || s.Verification != "confirmed_xml" || s.License == "" {
			t.Errorf("%s: enabled with acceptable_use %q, verification %q, license %q", s.ID, s.AcceptableUse, s.Verification, s.License)
		}
		if s.Admission != domain.AdmissionStrict || s.PollInterval == 0 {
			t.Errorf("%s: admission %q poll_interval %v, want strict and a poll interval", s.ID, s.Admission, s.PollInterval)
		}
		if !cfg.SourceActive(s) {
			t.Errorf("%s: enabled but not polled", s.ID)
		}
	}
	if enabled == 0 {
		t.Fatal("the CFL is active but no CFL source is enabled")
	}
}

// The CFL's off-season is not an outage: its season window comes from the
// registry and never changes the NFL's.
func TestCFL_SeasonWindow(t *testing.T) {
	reg := loadCommittedConfig(t).Competitions
	jan := time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)
	jul := time.Date(2027, 7, 15, 12, 0, 0, 0, time.UTC)
	if reg.InSeason("cfl", jan) || !reg.InSeason("cfl", jul) {
		t.Fatalf("cfl in season: jan=%v jul=%v, want false/true", reg.InSeason("cfl", jan), reg.InSeason("cfl", jul))
	}
	if !reg.InSeason("nfl", jan) || !reg.InSeason("nfl", jul) {
		t.Fatal("the NFL has no season window: always in season")
	}
}
