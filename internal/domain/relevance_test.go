package domain

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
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
		OtherSportTeams    []string `yaml:"other_sport_teams"`
		CollegeTerms       []string `yaml:"college_terms"`
		IncidentalPrefixes []string `yaml:"incidental_prefixes"`
	}
	read("nfl_relevance.yaml", &rf)
	// Issue #515: the teams registry is conf/teams/, one file per league.
	// Merge every file; only the NFL's teams are NFL evidence (issue #314): a
	// team of another competition is not, exactly as in production. The NFL
	// file sets a file-level `league: nfl` default; the other league files
	// name each team's league explicitly.
	teamFiles, err := filepath.Glob(filepath.Join(root, "teams", "*.yaml"))
	if err != nil || len(teamFiles) == 0 {
		t.Fatalf("read teams dir: %v (%d files)", err, len(teamFiles))
	}
	var teams []Team
	for _, f := range teamFiles {
		var tf struct {
			League string `yaml:"league"`
			Teams  []struct {
				Name         string   `yaml:"name"`
				ShortName    string   `yaml:"short_name"`
				Abbreviation string   `yaml:"abbreviation"`
				Aliases      []string `yaml:"aliases"`
				League       string   `yaml:"league"`
			} `yaml:"teams"`
		}
		data, rerr := os.ReadFile(f) //nolint:gosec
		if rerr != nil {
			t.Fatalf("read %s: %v", f, rerr)
		}
		if uerr := yaml.Unmarshal(data, &tf); uerr != nil {
			t.Fatalf("parse %s: %v", f, uerr)
		}
		for _, tt := range tf.Teams {
			league := tt.League
			if league == "" {
				league = tf.League
			}
			if league != "nfl" {
				continue
			}
			teams = append(teams, Team{Name: tt.Name, ShortName: tt.ShortName, Abbreviation: tt.Abbreviation, Aliases: tt.Aliases, League: "nfl"})
		}
	}
	c, err := NewRelevanceClassifier(RelevanceRules{
		Version:            rf.Version,
		SummaryMaxRunes:    rf.SummaryMaxRunes,
		NFLPathSegments:    rf.NFLPathSegments,
		NonNFLPathSegments: rf.NonNFLPathSegments,
		NFLTerms:           rf.NFLTerms,
		NonNFLTerms:        rf.NonNFLTerms,
		FootballTerms:      rf.FootballTerms,
		OtherSportTeams:    rf.OtherSportTeams,
		CollegeTerms:       rf.CollegeTerms,
		IncidentalPrefixes: rf.IncidentalPrefixes,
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
		"Colorado State's allegations":   "colorado state allegations",
		"Colorado State’s":               "colorado state",
		"CHIEFS'S":                       "chiefs",
		"Don't stop, it's Mahomes'":      "dont stop it mahomes",
		"'s alone":                       "s alone",
		"State'second":                   "statesecond",
	}
	for in, want := range cases {
		if got := NormalizeRelevanceText(in); got != want {
			t.Errorf("NormalizeRelevanceText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNewRelevanceClassifier_RejectsInvalidRulesets(t *testing.T) {
	cases := map[string]RelevanceRules{
		"missing version":              {NFLTerms: []string{"nfl"}},
		"no nfl terms":                 {Version: "1"},
		"negative summary":             {Version: "1", NFLTerms: []string{"nfl"}, SummaryMaxRunes: -1},
		"empty term":                   {Version: "1", NFLTerms: []string{"nfl", " ! "}},
		"term on both sides":           {Version: "1", NFLTerms: []string{"NFL"}, NonNFLTerms: []string{"nfl"}},
		"path on both sides":           {Version: "1", NFLTerms: []string{"nfl"}, NFLPathSegments: []string{"nfl"}, NonNFLPathSegments: []string{"NFL"}},
		"empty path":                   {Version: "1", NFLTerms: []string{"nfl"}, NFLPathSegments: []string{" "}},
		"football term is nfl":         {Version: "1", NFLTerms: []string{"nfl"}, FootballTerms: []string{"nfl"}},
		"other-sport team is nfl term": {Version: "1", NFLTerms: []string{"nfl"}, OtherSportTeams: []string{"NFL"}},
		"college term is non-nfl term": {Version: "1", NFLTerms: []string{"nfl"}, NonNFLTerms: []string{"ncaa"}, CollegeTerms: []string{"NCAA"}},
		"empty other-sport team":       {Version: "1", NFLTerms: []string{"nfl"}, OtherSportTeams: []string{" "}},
		"empty college term":           {Version: "1", NFLTerms: []string{"nfl"}, CollegeTerms: []string{"-"}},
		"empty incidental prefix":      {Version: "1", NFLTerms: []string{"nfl"}, IncidentalPrefixes: []string{" "}},
		"incidental prefix is a term":  {Version: "1", NFLTerms: []string{"nfl", "former"}, IncidentalPrefixes: []string{"former"}},
	}
	for name, rules := range cases {
		if _, err := NewRelevanceClassifier(rules, nil); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	// An other-sport team may not shadow an NFL team alias ("Giants").
	teams := []Team{{Name: "New York Giants", ShortName: "Giants"}}
	if _, err := NewRelevanceClassifier(RelevanceRules{Version: "1", NFLTerms: []string{"nfl"}, OtherSportTeams: []string{"giants"}}, teams); err == nil {
		t.Error("other-sport team equal to an NFL alias: expected an error")
	}
}

// Issue #335: every ruleset 3 outcome code is registered as an outcome, so
// each result carries exactly one.
func TestRelevance_ExactlyOneOutcome(t *testing.T) {
	c := loadRelevanceTestClassifier(t)
	inputs := []RelevanceInput{
		{},
		{Title: "Long-expected MLB lockout is coming tonight", URL: "https://www.nbcsports.com/nfl/x/mlb-lockout"},
		{Title: "Colorado State fires Jim Mora", Summary: "He coached the Atlanta Falcons."},
		{Title: "Former NFL players open a youth camp"},
		{Title: "Cowboys rally late", URL: "https://www.nbcsports.com/nfl/x/cowboys-rally"},
		{Title: "Lakers star sits out", Tags: []string{"NFL"}},
	}
	for _, in := range inputs {
		res := c.Classify(in)
		n := 0
		for _, r := range res.Reasons {
			if outcomeReasons[r] {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%q: %d outcome codes in %v", in.Title, n, res.Reasons)
		}
	}
}

// Issue #335: the same mention without and with an incidental prefix, and a
// percent-encoded, upper-case URL against its plain form, decide the same
// way on every call and on a rebuilt classifier.
func TestRelevance_V3Deterministic(t *testing.T) {
	c := loadRelevanceTestClassifier(t)
	in := RelevanceInput{
		Title:   "Former Atlanta Falcons coach hired by Colorado State",
		Summary: "Ex-NFL assistant joins the Mountain West program.",
		URL:     "HTTPS://Example.com/NFL/%63olorado-state-hires?x=nba#mlb",
		Tags:    []string{"College Football", "NFL"},
	}
	first := c.Classify(in)
	for i := 0; i < 20; i++ {
		if got := c.Classify(in); !reflect.DeepEqual(got, first) {
			t.Fatalf("run %d differs: %+v vs %+v", i, got, first)
		}
	}
	if got := loadRelevanceTestClassifier(t).Classify(in); !reflect.DeepEqual(got, first) {
		t.Fatalf("rebuilt classifier differs: %+v vs %+v", got, first)
	}
	if !sort.StringsAreSorted(first.Reasons) || !sort.StringsAreSorted(first.Evidence) {
		t.Fatalf("unsorted output: %+v", first)
	}
	if first.Decision == RelevanceAcceptNFL {
		t.Fatalf("college hire with incidental NFL past accepted: %+v", first)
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
