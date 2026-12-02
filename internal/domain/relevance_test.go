package domain

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// loadRelevanceTestClassifier builds the classifier from the committed
// conf/nfl_relevance.yaml and conf/teams.yaml, so the fixtures measure what
// runs in production.
func loadRelevanceTestClassifier(t *testing.T) *RelevanceClassifier {
	t.Helper()
	root := filepath.Join("..", "..", "conf")
	read := func(name string, v any) {
		data, err := os.ReadFile(filepath.Join(root, name)) //nolint:gosec
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if err := yaml.Unmarshal(data, v); err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
	}
	var rf struct {
		Version            string   `yaml:"version"`
		SummaryMaxRunes    int      `yaml:"summary_max_runes"`
		NFLPathSegments    []string `yaml:"nfl_path_segments"`
		NonNFLPathSegments []string `yaml:"non_nfl_path_segments"`
		NFLTerms           []string `yaml:"nfl_terms"`
		NonNFLTerms        []string `yaml:"non_nfl_terms"`
		FootballTerms      []string `yaml:"football_terms"`
	}
	read("nfl_relevance.yaml", &rf)
	var tf struct {
		Teams []struct {
			Name         string   `yaml:"name"`
			ShortName    string   `yaml:"short_name"`
			Abbreviation string   `yaml:"abbreviation"`
			Aliases      []string `yaml:"aliases"`
		} `yaml:"teams"`
	}
	read("teams.yaml", &tf)
	teams := make([]Team, 0, len(tf.Teams))
	for _, tt := range tf.Teams {
		teams = append(teams, Team{Name: tt.Name, ShortName: tt.ShortName, Abbreviation: tt.Abbreviation, Aliases: tt.Aliases})
	}
	c, err := NewRelevanceClassifier(RelevanceRules{
		Version:            rf.Version,
		SummaryMaxRunes:    rf.SummaryMaxRunes,
		NFLPathSegments:    rf.NFLPathSegments,
		NonNFLPathSegments: rf.NonNFLPathSegments,
		NFLTerms:           rf.NFLTerms,
		NonNFLTerms:        rf.NonNFLTerms,
		FootballTerms:      rf.FootballTerms,
	}, teams)
	if err != nil {
		t.Fatalf("build classifier from conf: %v", err)
	}
	return c
}

type relevanceFixture struct {
	RulesetVersion string `yaml:"ruleset_version"`
	Cases          []struct {
		Name     string   `yaml:"name"`
		Title    string   `yaml:"title"`
		Summary  string   `yaml:"summary"`
		URL      string   `yaml:"url"`
		Tags     []string `yaml:"tags"`
		Decision string   `yaml:"decision"`
		Reasons  []string `yaml:"reasons"`
	} `yaml:"cases"`
}

func TestRelevance_VersionedFixtures(t *testing.T) {
	c := loadRelevanceTestClassifier(t)
	path := filepath.Join("testdata", "nfl_relevance", "ruleset-v"+c.Version()+".yaml")
	data, err := os.ReadFile(path) //nolint:gosec
	if err != nil {
		t.Fatalf("no fixtures for ruleset version %q (%s): every ruleset version needs reviewed fixtures: %v", c.Version(), path, err)
	}
	var fx relevanceFixture
	if err := yaml.Unmarshal(data, &fx); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	if fx.RulesetVersion != c.Version() {
		t.Fatalf("fixture ruleset_version %q != conf version %q", fx.RulesetVersion, c.Version())
	}
	if len(fx.Cases) == 0 {
		t.Fatal("fixture has no cases")
	}
	for _, tc := range fx.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			got := c.Classify(RelevanceInput{Title: tc.Title, Summary: tc.Summary, URL: tc.URL, Tags: tc.Tags})
			if string(got.Decision) != tc.Decision {
				t.Errorf("decision = %s, want %s (reasons %v, evidence %v)", got.Decision, tc.Decision, got.Reasons, got.Evidence)
			}
			if !reflect.DeepEqual(got.Reasons, tc.Reasons) {
				t.Errorf("reasons = %v, want %v (evidence %v)", got.Reasons, tc.Reasons, got.Evidence)
			}
			if got.RulesetVersion != c.Version() {
				t.Errorf("ruleset version = %q, want %q", got.RulesetVersion, c.Version())
			}
		})
	}
}

func TestRelevance_DeterministicAcrossRunsAndTagOrder(t *testing.T) {
	c := loadRelevanceTestClassifier(t)
	in := RelevanceInput{
		Title:   "Giants and Jets meet in NFL preseason; NBA scouts attend",
		Summary: "<p>A crowded football Saturday &amp; more</p>",
		URL:     "https://example.com/sports/story",
		Tags:    []string{"NFL", "Basketball", "New York Giants", "nba"},
	}
	first := c.Classify(in)
	reversed := in
	reversed.Tags = []string{"nba", "New York Giants", "Basketball", "NFL"}
	for i := 0; i < 50; i++ {
		if got := c.Classify(in); !reflect.DeepEqual(got, first) {
			t.Fatalf("run %d differs: %+v vs %+v", i, got, first)
		}
		if got := c.Classify(reversed); !reflect.DeepEqual(got, first) {
			t.Fatalf("tag order changed the result: %+v vs %+v", got, first)
		}
	}
	// A rebuilt classifier (fresh maps, same ruleset) must agree too.
	if got := loadRelevanceTestClassifier(t).Classify(in); !reflect.DeepEqual(got, first) {
		t.Fatalf("rebuilt classifier differs: %+v vs %+v", got, first)
	}
}

func TestRelevance_MalformedInputNeverPanics(t *testing.T) {
	c := loadRelevanceTestClassifier(t)
	inputs := []RelevanceInput{
		{},
		{Title: "\x00\xff\xfe broken utf-8"},
		{URL: "%%%://not a url"},
		{URL: "https://example.com/" + strings.Repeat("nfl/", 1000)},
		{Summary: strings.Repeat("<div>", 5000)},
		{Tags: []string{"", "   ", "<b>"}},
		{Title: strings.Repeat("NFL ", 10000)},
	}
	for i, in := range inputs {
		res := c.Classify(in)
		switch res.Decision {
		case RelevanceAcceptNFL, RelevanceRejectNonNFL, RelevanceAmbiguous:
		default:
			t.Errorf("input %d: unknown decision %q", i, res.Decision)
		}
		if len(res.Reasons) == 0 {
			t.Errorf("input %d: no reasons", i)
		}
	}
}

func TestRelevance_SummaryIsBounded(t *testing.T) {
	c, err := NewRelevanceClassifier(RelevanceRules{Version: "t", SummaryMaxRunes: 20, NFLTerms: []string{"nfl"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	res := c.Classify(RelevanceInput{Title: "Weekend notes", Summary: strings.Repeat("x ", 50) + "NFL"})
	if res.Decision != RelevanceRejectNonNFL {
		t.Fatalf("text past summary_max_runes was read: %+v", res)
	}
}

func TestNormalizeRelevanceText(t *testing.T) {
	cases := map[string]string{
		"":                               "",
		"  Bills’ QB, Josh   Allen!  ":   "bills qb josh allen",
		"Pokémon CAFÉ":                   "pokemon cafe",
		"<p>A &amp; B</p>":               "a b",
		"Patriots&#8217; AFC-East clash": "patriots afc east clash",
		"Ｎｆｌ":                            "nfl",
	}
	for in, want := range cases {
		if got := NormalizeRelevanceText(in); got != want {
			t.Errorf("NormalizeRelevanceText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNewRelevanceClassifier_RejectsInvalidRulesets(t *testing.T) {
	cases := map[string]RelevanceRules{
		"missing version":      {NFLTerms: []string{"nfl"}},
		"no nfl terms":         {Version: "1"},
		"negative summary":     {Version: "1", NFLTerms: []string{"nfl"}, SummaryMaxRunes: -1},
		"empty term":           {Version: "1", NFLTerms: []string{"nfl", " ! "}},
		"term on both sides":   {Version: "1", NFLTerms: []string{"NFL"}, NonNFLTerms: []string{"nfl"}},
		"path on both sides":   {Version: "1", NFLTerms: []string{"nfl"}, NFLPathSegments: []string{"nfl"}, NonNFLPathSegments: []string{"NFL"}},
		"empty path":           {Version: "1", NFLTerms: []string{"nfl"}, NFLPathSegments: []string{" "}},
		"football term is nfl": {Version: "1", NFLTerms: []string{"nfl"}, FootballTerms: []string{"nfl"}},
	}
	for name, rules := range cases {
		if _, err := NewRelevanceClassifier(rules, nil); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestFeedSource_EffectiveAdmission(t *testing.T) {
	cases := []struct {
		src  FeedSource
		want AdmissionPolicy
	}{
		{FeedSource{Category: CategoryAllSports, Admission: AdmissionNFLDedicated}, AdmissionStrict},
		{FeedSource{Category: "national", RequiresNFLFilter: true, Admission: AdmissionTeamDedicated}, AdmissionStrict},
		// Category and verification no longer decide content scope.
		{FeedSource{Category: "national"}, AdmissionStrict},
		{FeedSource{Category: "national", Admission: "trusted"}, AdmissionStrict},
		{FeedSource{Category: "national", Admission: AdmissionNFLDedicated}, AdmissionNFLDedicated},
		{FeedSource{Category: "team-official", Admission: AdmissionTeamDedicated}, AdmissionTeamDedicated},
	}
	for _, tc := range cases {
		if got := tc.src.EffectiveAdmission(); got != tc.want {
			t.Errorf("%+v: EffectiveAdmission() = %q, want %q", tc.src, got, tc.want)
		}
	}
}

func TestRelevanceCounts_Add(t *testing.T) {
	var c RelevanceCounts
	for _, d := range []RelevanceDecision{RelevanceAcceptNFL, RelevanceRejectNonNFL, RelevanceAmbiguous, RelevanceAmbiguous} {
		c.Add(d)
	}
	if c.Classified != 4 || c.Accepted != 1 || c.Rejected != 1 || c.Ambiguous != 2 {
		t.Fatalf("counts = %+v", c)
	}
}
