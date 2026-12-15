package domain

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Issue #309 (ML-04): competition classifier tests. They run offline against
// the committed conf/nfl_relevance.yaml, conf/competition_rules.yaml,
// conf/leagues.yaml and conf/teams.yaml.

const competitionGoldenFile = "testdata/competition/golden.yaml"

// competitionGoldenVersion is the corpus version the test expects; bump it
// with the corpus_version of the file on every case change.
const competitionGoldenVersion = 7

// competitionScenarios must each be covered by at least one golden case.
var competitionScenarios = []string{
	"nfl", "cfl", "fbs", "fcs", "college_only", "mixed_league", "ambiguous_alias",
	"ncaa_basketball", "ncaa_baseball", "soccer", "hockey", "u_sports", "unrelated", "malformed",
	// CFL onboarding (issue #314, ML-09): representative CFL news.
	"cfl_trade", "cfl_grey_cup", "cfl_draft", "cfl_offseason", "cfl_french",
	// FBS onboarding (issue #315, ML-10): conference feeds, "<school>
	// football", realignment, independents, postseason, coaching, transfer
	// portal, recruiting and NFL draft prospects.
	"fbs_conference", "fbs_school", "fbs_realignment", "fbs_independent", "fbs_postseason",
	"fbs_coaching", "fbs_transfer_portal", "fbs_recruiting", "fbs_nfl_prospect",
	// FCS onboarding (issue #316, ML-11): playoffs and championship,
	// conference feeds, "<school> football", transfers, FBS/FCS crossover
	// games, ambiguous school names and HBCU coverage (Division II included).
	"fcs_playoffs", "fcs_championship", "fcs_conference", "fcs_school", "fcs_transfer_portal",
	"fcs_crossover", "fcs_ambiguous_school", "fcs_hbcu",
	// UFL registration (issue #391, ML-13): draft, expansion, transactions
	// and games; NFL stories with incidental UFL words or former UFL
	// players; real moves between leagues; XFL/USFL history; ambiguous
	// nicknames and cities; other sports' Kings, Storm and UFL.
	"ufl_draft", "ufl_expansion", "ufl_transaction", "ufl_game", "ufl_incidental",
	"ufl_cross_league", "ufl_history", "ufl_ambiguous_alias", "ufl_other_sport",
}

// competitionNeverAccepted are scenarios no reviewed label may accept.
var competitionNeverAccepted = map[string]bool{
	"college_only": true, "ambiguous_alias": true, "ncaa_basketball": true, "ncaa_baseball": true,
	"soccer": true, "hockey": true, "u_sports": true, "unrelated": true, "malformed": true,
	"ufl_history": true, "ufl_ambiguous_alias": true, "ufl_other_sport": true,
}

func readConfYAML(t *testing.T, name string, v any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "conf", name)) //nolint:gosec // committed config
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	if err := yaml.Unmarshal(data, v); err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
}

// loadRelevanceTestRules reads the committed conf/nfl_relevance.yaml.
func loadRelevanceTestRules(t *testing.T) RelevanceRules {
	t.Helper()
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
	readConfYAML(t, "nfl_relevance.yaml", &rf)
	return RelevanceRules{
		Version: rf.Version, SummaryMaxRunes: rf.SummaryMaxRunes,
		NFLPathSegments: rf.NFLPathSegments, NonNFLPathSegments: rf.NonNFLPathSegments,
		NFLTerms: rf.NFLTerms, NonNFLTerms: rf.NonNFLTerms, FootballTerms: rf.FootballTerms,
		OtherSportTeams: rf.OtherSportTeams, CollegeTerms: rf.CollegeTerms, IncidentalPrefixes: rf.IncidentalPrefixes,
	}
}

// loadCompetitionTestRules reads the committed conf/competition_rules.yaml.
func loadCompetitionTestRules(t *testing.T) CompetitionRules {
	t.Helper()
	var raw struct {
		Version            string   `yaml:"version"`
		RelevanceLeague    string   `yaml:"relevance_league"`
		IncidentalPrefixes []string `yaml:"incidental_prefixes"`
		Unsupported        struct {
			Terms        []string `yaml:"terms"`
			PathSegments []string `yaml:"path_segments"`
		} `yaml:"unsupported"`
		Competitions []struct {
			ID            string   `yaml:"id"`
			Terms         []string `yaml:"terms"`
			PathSegments  []string `yaml:"path_segments"`
			WeakTerms     []string `yaml:"weak_terms"`
			WeakTeamNames bool     `yaml:"weak_team_names"`
			Qualifiers    []string `yaml:"team_sport_qualifiers"`
		} `yaml:"competitions"`
	}
	readConfYAML(t, "competition_rules.yaml", &raw)
	rules := CompetitionRules{
		Version: raw.Version, RelevanceLeague: raw.RelevanceLeague, IncidentalPrefixes: raw.IncidentalPrefixes,
		UnsupportedTerms: raw.Unsupported.Terms, UnsupportedPathSegments: raw.Unsupported.PathSegments,
	}
	for _, c := range raw.Competitions {
		rules.Competitions = append(rules.Competitions, CompetitionTermSet{
			ID: c.ID, Terms: c.Terms, PathSegments: c.PathSegments, WeakTerms: c.WeakTerms, WeakTeamNames: c.WeakTeamNames,
			TeamSportQualifiers: c.Qualifiers,
		})
	}
	return rules
}

// loadTestCompetitionRegistry reads the committed conf/leagues.yaml; with
// enableAll every competition is enabled.
func loadTestCompetitionRegistry(t *testing.T, enableAll bool) *CompetitionRegistry {
	return loadTestCompetitionRegistryWith(t, func(id string, enabled bool) bool { return enabled || enableAll })
}

// loadNFLOnlyCompetitionRegistry is the committed registry with only the NFL
// enabled: NFL-only mode, whatever the committed file enables (issue #314).
func loadNFLOnlyCompetitionRegistry(t *testing.T) *CompetitionRegistry {
	return loadTestCompetitionRegistryWith(t, func(id string, _ bool) bool { return id == "nfl" || id == "ncaa" })
}

func loadTestCompetitionRegistryWith(t *testing.T, enabled func(id string, enabled bool) bool) *CompetitionRegistry {
	t.Helper()
	var raw struct {
		Default      []string `yaml:"default"`
		Competitions []struct {
			ID      string `yaml:"id"`
			Name    string `yaml:"name"`
			Kind    string `yaml:"kind"`
			Parent  string `yaml:"parent"`
			Enabled bool   `yaml:"enabled"`
		} `yaml:"competitions"`
	}
	readConfYAML(t, "leagues.yaml", &raw)
	var comps []Competition
	for _, c := range raw.Competitions {
		comps = append(comps, Competition{ID: c.ID, Name: c.Name, Kind: CompetitionKind(c.Kind), Parent: c.Parent, Enabled: enabled(c.ID, c.Enabled)})
	}
	r, err := NewCompetitionRegistry(raw.Default, comps...)
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	return r
}

// loadCompetitionTestTeams reads the committed teams registry (issue #515:
// conf/teams/, one file per league) and returns every team.
func loadCompetitionTestTeams(t *testing.T) []Team {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "..", "conf", "teams", "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("read teams dir: %v (%d files)", err, len(files))
	}
	var teams []Team
	for _, f := range files {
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
		data, err := os.ReadFile(f) //nolint:gosec // committed config
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		if err := yaml.Unmarshal(data, &tf); err != nil {
			t.Fatalf("parse %s: %v", f, err)
		}
		for _, tt := range tf.Teams {
			league := tt.League
			if league == "" {
				league = tf.League
			}
			teams = append(teams, Team{Name: tt.Name, ShortName: tt.ShortName, Abbreviation: tt.Abbreviation, Aliases: tt.Aliases, League: league})
		}
	}
	return teams
}

type competitionGoldenCase struct {
	ID        string   `yaml:"id"`
	Scenario  string   `yaml:"scenario"`
	Title     string   `yaml:"title"`
	Summary   string   `yaml:"summary"`
	URL       string   `yaml:"url"`
	Tags      []string `yaml:"tags"`
	Hints     []string `yaml:"hints"`
	Policy    string   `yaml:"policy"`
	Outcome   string   `yaml:"outcome"`
	Leagues   []string `yaml:"leagues"`
	Primary   string   `yaml:"primary"`
	Groupings []string `yaml:"groupings"`
	Reasons   []string `yaml:"reasons"`
	Note      string   `yaml:"note"`
	// Truth (issue #317) is the reviewed competition of a withheld case.
	Truth []string `yaml:"truth"`
}

func (gc competitionGoldenCase) input() CompetitionInput {
	policy := AdmissionPolicy(gc.Policy)
	if policy == "" {
		policy = AdmissionStrict
	}
	return CompetitionInput{
		RelevanceInput: RelevanceInput{Title: gc.Title, Summary: gc.Summary, URL: gc.URL, Tags: gc.Tags},
		Hints:          gc.Hints,
		Policy:         policy,
	}
}

type competitionGolden struct {
	CorpusVersion  int    `yaml:"corpus_version"`
	RulesetVersion string `yaml:"ruleset_version"`
	CatalogDigest  string `yaml:"catalog_digest"`
	Teams          []struct {
		Name      string   `yaml:"name"`
		ShortName string   `yaml:"short_name"`
		Aliases   []string `yaml:"aliases"`
		League    string   `yaml:"league"`
	} `yaml:"teams"`
	Cases          []competitionGoldenCase `yaml:"cases"`
	QualityBudgets competitionBudgets      `yaml:"quality_budgets"`
}

func loadCompetitionGolden(t *testing.T) competitionGolden {
	t.Helper()
	data, err := os.ReadFile(competitionGoldenFile)
	if err != nil {
		t.Fatal(err)
	}
	var g competitionGolden
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&g); err != nil {
		t.Fatalf("parse %s: %v", competitionGoldenFile, err)
	}
	return g
}

// multiLeagueClassifier is the classifier of the golden corpus: committed
// rulesets and teams, every competition enabled, plus the corpus's teams.
func multiLeagueClassifier(t *testing.T, g competitionGolden) *CompetitionClassifier {
	t.Helper()
	teams := loadCompetitionTestTeams(t)
	for _, tm := range g.Teams {
		teams = append(teams, Team{Name: tm.Name, ShortName: tm.ShortName, Aliases: tm.Aliases, League: tm.League})
	}
	c, err := NewCompetitionClassifier(loadCompetitionTestRules(t), loadRelevanceTestRules(t), loadTestCompetitionRegistry(t, true), teams)
	if err != nil {
		t.Fatalf("NewCompetitionClassifier: %v", err)
	}
	return c
}

// nflOnlyClassifier is the classifier of NFL-only mode: the committed
// rulesets and teams with only the NFL enabled (the committed configuration
// before the CFL was enabled by issue #314).
func nflOnlyClassifier(t *testing.T) *CompetitionClassifier {
	t.Helper()
	c, err := NewCompetitionClassifier(loadCompetitionTestRules(t), loadRelevanceTestRules(t), loadNFLOnlyCompetitionRegistry(t), loadCompetitionTestTeams(t))
	if err != nil {
		t.Fatalf("NewCompetitionClassifier: %v", err)
	}
	return c
}

// TestCompetitionGolden_Labels prints the labels of every case as JSON lines
// (HSC_DUMP_COMPETITION_LABELS=1), the format used to write reviewed labels.
func TestCompetitionGolden_Labels(t *testing.T) {
	if os.Getenv("HSC_DUMP_COMPETITION_LABELS") == "" {
		t.Skip("set HSC_DUMP_COMPETITION_LABELS=1 to print the labels")
	}
	g := loadCompetitionGolden(t)
	c := multiLeagueClassifier(t, g)
	for _, gc := range g.Cases {
		res := c.Classify(gc.input())
		b, _ := json.Marshal(map[string]any{"id": gc.ID, "outcome": res.Outcome, "leagues": res.Leagues, "primary": res.Primary, "groupings": res.Groupings, "reasons": res.Reasons})
		fmt.Println(string(b))
	}
}

// TestCompetitionGolden checks the corpus itself and every reviewed label.
func TestCompetitionGolden(t *testing.T) {
	g := loadCompetitionGolden(t)
	c := multiLeagueClassifier(t, g)
	if g.CorpusVersion != competitionGoldenVersion {
		t.Errorf("corpus_version = %d, want %d", g.CorpusVersion, competitionGoldenVersion)
	}
	if g.RulesetVersion != c.Version() {
		t.Errorf("ruleset_version %q != conf/competition_rules.yaml version %q: review every case and update the corpus", g.RulesetVersion, c.Version())
	}
	if g.CatalogDigest != c.CatalogDigest() {
		t.Errorf("catalog_digest %q != %q: the rulesets or teams changed; review every case and update the corpus", g.CatalogDigest, c.CatalogDigest())
	}
	ids := map[string]bool{}
	covered := map[string]bool{}
	known := map[string]bool{}
	for _, s := range competitionScenarios {
		known[s] = true
	}
	for _, gc := range g.Cases {
		if ids[gc.ID] {
			t.Errorf("duplicate case id %q", gc.ID)
		}
		ids[gc.ID] = true
		covered[gc.Scenario] = true
		if !known[gc.Scenario] {
			t.Errorf("%s: unknown scenario %q", gc.ID, gc.Scenario)
		}
		if len(gc.Reasons) == 0 || !sort.StringsAreSorted(gc.Reasons) {
			t.Errorf("%s: reasons must be non-empty and sorted: %v", gc.ID, gc.Reasons)
		}
		if competitionNeverAccepted[gc.Scenario] && gc.Outcome == string(CompetitionAccepted) {
			t.Errorf("%s: scenario %s must never be labelled accepted", gc.ID, gc.Scenario)
		}
		res := c.Classify(gc.input())
		if string(res.Outcome) != gc.Outcome || !reflect.DeepEqual(res.Leagues, nilIfEmpty(gc.Leagues)) ||
			res.Primary != gc.Primary || !reflect.DeepEqual(res.Groupings, nilIfEmpty(gc.Groupings)) ||
			!reflect.DeepEqual(res.Reasons, gc.Reasons) {
			t.Errorf("%s (%s): got outcome=%s leagues=%v primary=%q groupings=%v reasons=%v evidence=%v; want outcome=%s leagues=%v primary=%q groupings=%v reasons=%v",
				gc.ID, gc.Title, res.Outcome, res.Leagues, res.Primary, res.Groupings, res.Reasons, res.Evidence,
				gc.Outcome, gc.Leagues, gc.Primary, gc.Groupings, gc.Reasons)
		}
	}
	for _, s := range competitionScenarios {
		if !covered[s] {
			t.Errorf("no case for scenario %q", s)
		}
	}
}

func nilIfEmpty(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return s
}

// TestCompetitionGolden_NoLeak checks that no withheld entry carries a
// league and that every accepted league is active and justified by its own
// evidence (or, for the relevance league, by its own admission).
func TestCompetitionGolden_NoLeak(t *testing.T) {
	g := loadCompetitionGolden(t)
	c := multiLeagueClassifier(t, g)
	reg := loadTestCompetitionRegistry(t, true)
	for _, gc := range g.Cases {
		res := c.Classify(gc.input())
		if res.Outcome != CompetitionAccepted {
			if len(res.Leagues) != 0 || res.Primary != "" || res.CompetitionMembership(gc.Hints) != nil {
				t.Errorf("%s: %s entry carries leagues %v / primary %q", gc.ID, res.Outcome, res.Leagues, res.Primary)
			}
			continue
		}
		if len(res.Leagues) == 0 || res.Leagues[0] == "" {
			t.Fatalf("%s: accepted without leagues", gc.ID)
		}
		primaryOK := false
		for _, l := range res.Leagues {
			if !reg.IsActive(l) {
				t.Errorf("%s: league %q is not active", gc.ID, l)
			}
			if l == res.Primary {
				primaryOK = true
			}
			if l == "nfl" {
				if res.RelevanceAdmission != RelevanceAcceptNFL {
					t.Errorf("%s: nfl without an NFL admission (%s)", gc.ID, res.RelevanceAdmission)
				}
				continue
			}
			justified := false
			for _, e := range res.Evidence {
				if strings.HasPrefix(e, l+"/") {
					justified = true
				}
			}
			if !justified {
				t.Errorf("%s: league %q has no evidence of its own: %v", gc.ID, l, res.Evidence)
			}
		}
		if !primaryOK {
			t.Errorf("%s: primary %q not among leagues %v", gc.ID, res.Primary, res.Leagues)
		}
		m := res.CompetitionMembership(gc.Hints)
		if m == nil || m.Primary != res.Primary || !reflect.DeepEqual(m.Competitions()[0], res.Primary) {
			t.Errorf("%s: membership %+v does not match result", gc.ID, m)
		}
	}
}

// TestCompetition_NFLOnlyMatchesRelevanceGate pins NFL-only mode (the
// committed conf/leagues.yaml): under every admission policy, every case of
// the NFL golden corpus and of the competition corpus gets exactly the
// NFL-only gate's admission decision, and an admitted entry is NFL only.
func TestCompetition_NFLOnlyMatchesRelevanceGate(t *testing.T) {
	legacy := loadRelevanceTestClassifier(t)
	c := nflOnlyClassifier(t)
	var inputs []RelevanceInput
	for _, gc := range allGoldenCases(loadGoldenCorpus(t)) {
		inputs = append(inputs, gc.input())
	}
	for _, gc := range loadCompetitionGolden(t).Cases {
		inputs = append(inputs, gc.input().RelevanceInput)
	}
	if len(inputs) < 100 {
		t.Fatalf("only %d inputs: corpus not loaded?", len(inputs))
	}
	for _, policy := range AdmissionPolicies {
		for i, in := range inputs {
			want := policy.Admit(legacy.Classify(in))
			res := c.Classify(CompetitionInput{RelevanceInput: in, Hints: []string{"nfl"}, Policy: policy})
			if got := res.RelevanceDecision(); got != want {
				t.Errorf("%s #%d %q: competition gate %s (%v), NFL-only gate %s", policy, i, in.Title, got, res.Reasons, want)
			}
			if !reflect.DeepEqual(res.Relevance, legacy.Classify(in)) {
				t.Errorf("%s #%d %q: relevance result differs from the NFL-only classifier", policy, i, in.Title)
			}
			if res.Outcome == CompetitionAccepted && (!reflect.DeepEqual(res.Leagues, []string{"nfl"}) || res.Primary != "nfl") {
				t.Errorf("%s #%d %q: accepted as %v / %q, want nfl only", policy, i, in.Title, res.Leagues, res.Primary)
			}
		}
	}
}

// TestCompetition_Deterministic checks byte-identical results across
// repeated runs, classifier instances, tag order and input order.
func TestCompetition_Deterministic(t *testing.T) {
	g := loadCompetitionGolden(t)
	c1 := multiLeagueClassifier(t, g)
	c2 := multiLeagueClassifier(t, g)
	if c1.CatalogDigest() != c2.CatalogDigest() {
		t.Fatalf("catalog digest differs between instances")
	}
	cases := append([]competitionGoldenCase(nil), g.Cases...)
	cases = append(cases, competitionGoldenCase{ID: "tags", Title: "Grey Cup preview", Tags: []string{"Football", "CFL", "Canada", "Grey Cup"}})
	forward := map[string]string{}
	for _, gc := range cases {
		b, err := json.Marshal(c1.Classify(gc.input()))
		if err != nil {
			t.Fatal(err)
		}
		forward[gc.ID] = string(b)
	}
	for i := len(cases) - 1; i >= 0; i-- {
		gc := cases[i]
		in := gc.input()
		in.Tags = append([]string(nil), in.Tags...)
		sort.Sort(sort.Reverse(sort.StringSlice(in.Tags)))
		for run := 0; run < 3; run++ {
			b, _ := json.Marshal(c2.Classify(in))
			if string(b) != forward[gc.ID] {
				t.Errorf("%s: result differs (run %d, reversed input and tag order):\n%s\n%s", gc.ID, run, b, forward[gc.ID])
			}
		}
	}
}

// TestCompetition_InactiveRelevanceLeague: with the NFL disabled, NFL news
// is an unsupported competition.
func TestCompetition_InactiveRelevanceLeague(t *testing.T) {
	reg, err := NewCompetitionRegistry([]string{"cfl"},
		Competition{ID: "nfl", Name: "NFL", Kind: CompetitionLeague, Enabled: false},
		Competition{ID: "cfl", Name: "CFL", Kind: CompetitionLeague, Enabled: true},
	)
	if err != nil {
		t.Fatal(err)
	}
	rules := CompetitionRules{Version: "t", RelevanceLeague: "nfl", Competitions: []CompetitionTermSet{{ID: "cfl", Terms: []string{"cfl", "grey cup"}}}}
	c, err := NewCompetitionClassifier(rules, loadRelevanceTestRules(t), reg, loadCompetitionTestTeams(t))
	if err != nil {
		t.Fatal(err)
	}
	nfl := c.Classify(CompetitionInput{RelevanceInput: RelevanceInput{Title: "Buffalo Bills clinch the AFC East"}})
	if nfl.Outcome != CompetitionUnsupported || !strings.Contains(strings.Join(nfl.Reasons, ","), ReasonRelevanceUnsupported) {
		t.Errorf("NFL story with the NFL disabled: %s %v, want unsupported with %s", nfl.Outcome, nfl.Reasons, ReasonRelevanceUnsupported)
	}
	cfl := c.Classify(CompetitionInput{RelevanceInput: RelevanceInput{Title: "Grey Cup set after the CFL division finals"}, Hints: []string{"cfl"}})
	if cfl.Outcome != CompetitionAccepted || !reflect.DeepEqual(cfl.Leagues, []string{"cfl"}) {
		t.Errorf("CFL story: %s %v, want accepted [cfl]", cfl.Outcome, cfl.Leagues)
	}
	both := c.Classify(CompetitionInput{RelevanceInput: RelevanceInput{Title: "Buffalo Bills sign CFL sack leader"}})
	if both.Outcome != CompetitionAmbiguous || both.OutcomeReason() != ReasonConflictingPrimary {
		t.Errorf("NFL+CFL story with the NFL disabled: %s %v, want ambiguous conflicting_primary_topic", both.Outcome, both.Reasons)
	}
}

func TestCompetitionClassifier_RulesetValidation(t *testing.T) {
	rel := loadRelevanceTestRules(t)
	reg := loadTestCompetitionRegistry(t, true)
	base := func() CompetitionRules {
		return CompetitionRules{Version: "1", RelevanceLeague: "nfl", Competitions: []CompetitionTermSet{
			{ID: "cfl", Terms: []string{"cfl"}, PathSegments: []string{"cfl"}, WeakTerms: []string{"canadian football"}},
			{ID: "ncaa", Terms: []string{"college football"}},
			{ID: "ncaa-fbs", Terms: []string{"fbs"}, WeakTerms: []string{"big ten"}, WeakTeamNames: true},
		}}
	}
	if _, err := NewCompetitionClassifier(base(), rel, reg, nil); err != nil {
		t.Fatalf("base ruleset: %v", err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*CompetitionRules)
		reg    *CompetitionRegistry
		want   string
	}{
		{"no version", func(r *CompetitionRules) { r.Version = " " }, nil, "version is required"},
		{"relevance league unknown", func(r *CompetitionRules) { r.RelevanceLeague = "xfl" }, nil, "relevance_league"},
		{"relevance league grouping", func(r *CompetitionRules) { r.RelevanceLeague = "ncaa" }, nil, "relevance_league"},
		{"unknown competition", func(r *CompetitionRules) { r.Competitions[0].ID = "xfl" }, nil, "unknown competition"},
		{"relevance league vocabulary", func(r *CompetitionRules) { r.Competitions[0].ID = "nfl" }, nil, "relevance league"},
		{"listed twice", func(r *CompetitionRules) { r.Competitions[1].ID = "cfl" }, nil, "listed twice"},
		{"nfl term", func(r *CompetitionRules) { r.Competitions[0].Terms = append(r.Competitions[0].Terms, "Super Bowl") }, nil, "NFL term"},
		{"nfl segment", func(r *CompetitionRules) { r.Competitions[0].PathSegments = []string{"NFL"} }, nil, "NFL path segment"},
		{"term claimed twice", func(r *CompetitionRules) { r.Competitions[2].Terms = append(r.Competitions[2].Terms, "CFL") }, nil, "claimed by both"},
		{"weak is explicit elsewhere", func(r *CompetitionRules) { r.Competitions[2].WeakTerms = []string{"cfl"} }, nil, "explicit term"},
		{"unsupported is a term", func(r *CompetitionRules) { r.UnsupportedTerms = []string{"fbs"} }, nil, "unsupported term"},
		{"unsupported is weak", func(r *CompetitionRules) { r.UnsupportedTerms = []string{"Big Ten"} }, nil, "weak term"},
		{"unsupported segment claimed", func(r *CompetitionRules) { r.UnsupportedPathSegments = []string{"cfl"} }, nil, "unsupported path segment"},
		{"empty term", func(r *CompetitionRules) { r.Competitions[0].Terms = []string{"--"} }, nil, "empty terms"},
		{"weak team names on grouping", func(r *CompetitionRules) { r.Competitions[1].WeakTeamNames = true }, nil, "leagues only"},
		{"sport qualifiers on grouping", func(r *CompetitionRules) { r.Competitions[1].TeamSportQualifiers = []string{"football"} }, nil, "leagues only"},
		{"prefix is a term", func(r *CompetitionRules) { r.IncidentalPrefixes = []string{"fbs"} }, nil, "incidental prefix"},
		{"no registry", func(r *CompetitionRules) {}, (*CompetitionRegistry)(nil), "registry"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := base()
			tc.mutate(&r)
			useReg := reg
			if tc.name == "no registry" {
				useReg = tc.reg
			}
			_, err := NewCompetitionClassifier(r, rel, useReg, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

// TestCompetitionClassifier_ReleasesActiveTerms: an active competition's
// terms stop counting against the NFL; an inactive one's stay unsupported.
func TestCompetitionClassifier_ReleasesActiveTerms(t *testing.T) {
	in := CompetitionInput{RelevanceInput: RelevanceInput{Title: "Buffalo Bills sign CFL sack leader"}, Hints: []string{"nfl"}}
	if res := nflOnlyClassifier(t).Classify(in); res.Outcome != CompetitionAmbiguous {
		t.Errorf("NFL-only: %s %v, want ambiguous (cfl is another competition)", res.Outcome, res.Reasons)
	}
	res := multiLeagueClassifier(t, loadCompetitionGolden(t)).Classify(in)
	if res.Outcome != CompetitionAccepted || !reflect.DeepEqual(res.Leagues, []string{"nfl", "cfl"}) || res.Primary != "nfl" {
		t.Errorf("multi-league: %s %v primary %q, want accepted [nfl cfl] primary nfl", res.Outcome, res.Leagues, res.Primary)
	}
	// The source's hint picks the primary league among accepted ones.
	in.Hints = []string{"cfl"}
	if res := multiLeagueClassifier(t, loadCompetitionGolden(t)).Classify(in); res.Primary != "cfl" {
		t.Errorf("primary with a CFL source = %q, want cfl", res.Primary)
	}
}

func TestCompetitionCounts(t *testing.T) {
	g := loadCompetitionGolden(t)
	c := multiLeagueClassifier(t, g)
	var counts CompetitionCounts
	want := map[CompetitionOutcome]int{}
	for _, gc := range g.Cases {
		res := c.Classify(gc.input())
		counts.Add(res)
		want[res.Outcome]++
		if res.OutcomeReason() == "" {
			t.Errorf("%s: no outcome reason in %v", gc.ID, res.Reasons)
		}
	}
	if counts.Classified != len(g.Cases) || counts.Accepted != want[CompetitionAccepted] ||
		counts.Ambiguous != want[CompetitionAmbiguous] || counts.Unsupported != want[CompetitionUnsupported] {
		t.Errorf("counts = %+v, want %v", counts, want)
	}
	if counts.Leagues["ncaa-fbs"] == 0 || counts.Groupings["ncaa"] == 0 || counts.RulesetVersion != c.Version() || counts.CatalogDigest != c.CatalogDigest() {
		t.Errorf("counts = %+v", counts)
	}
}

func TestShadowCompetitions(t *testing.T) {
	g := loadCompetitionGolden(t)
	c := multiLeagueClassifier(t, g)
	var entries []FeedEntry
	for _, gc := range g.Cases {
		entries = append(entries, FeedEntry{Title: gc.Title, Summary: gc.Summary, URL: gc.URL, Categories: gc.Tags})
	}
	if ShadowCompetitions(nil, AdmissionStrict, nil, entries, 0) != nil {
		t.Error("no classifier must give no counters")
	}
	got := ShadowCompetitions(c, AdmissionStrict, []string{"cfl"}, entries, 5)
	if got.Classified != 5 || got.RulesetVersion != c.Version() || got.CatalogDigest != c.CatalogDigest() {
		t.Errorf("bounded counters = %+v", got)
	}
	all := ShadowCompetitions(c, AdmissionStrict, nil, entries, 0)
	if all.Classified != len(entries) || all.Accepted+all.Ambiguous+all.Unsupported != len(entries) {
		t.Errorf("counters = %+v", all)
	}
}

// TestValidAdmissionRecord_Competition (#309): an entry admitted for another
// league records the relevance league's reject and a competition accept.
func TestValidAdmissionRecord_Competition(t *testing.T) {
	g := loadCompetitionGolden(t)
	c := multiLeagueClassifier(t, g)
	cfl := c.Classify(CompetitionInput{RelevanceInput: RelevanceInput{Title: "Grey Cup set after the CFL division finals"}, Policy: AdmissionStrict})
	rec := NewCompetitionAdmissionRecord(AdmissionStrict, cfl, []string{"CFL"})
	if rec.Decision != RelevanceRejectNonNFL || rec.Competition == nil || !reflect.DeepEqual(rec.Competition.Leagues, []string{"cfl"}) {
		t.Fatalf("record = %+v", rec)
	}
	if !ValidAdmissionRecord(rec) {
		t.Error("a competition accept must be a valid admission")
	}
	withheld := *rec
	withheld.Competition = &CompetitionRecord{RulesetVersion: "1", Outcome: CompetitionAmbiguous}
	if ValidAdmissionRecord(&withheld) {
		t.Error("an ambiguous competition decision must not be a valid admission")
	}
	unversioned := *rec
	unversioned.Competition = &CompetitionRecord{Outcome: CompetitionAccepted, Leagues: []string{"cfl"}}
	if ValidAdmissionRecord(&unversioned) {
		t.Error("a competition record without a ruleset version must not be valid")
	}
}

// TestCompetitionClassifier_TeamSportQualifiers (issue #315): a team's full
// name or alias followed by a sport qualifier is explicit evidence of its
// league, while the name alone stays weak and the short name is never
// qualified ("Eagles football" must not turn an NFL story into FBS news).
func TestCompetitionClassifier_TeamSportQualifiers(t *testing.T) {
	rel := loadRelevanceTestRules(t)
	reg := loadTestCompetitionRegistry(t, true)
	rules := CompetitionRules{Version: "1", RelevanceLeague: "nfl", Competitions: []CompetitionTermSet{
		{ID: "ncaa", Terms: []string{"college football"}},
		{ID: "ncaa-fbs", Terms: []string{"fbs"}, WeakTeamNames: true, TeamSportQualifiers: []string{"Football"}},
	}}
	teams := []Team{
		{Slug: "nebraska-cornhuskers", Name: "Nebraska Cornhuskers", ShortName: "Cornhuskers", Aliases: []string{"nebraska", "huskers"}, League: "ncaa-fbs"},
		{Slug: "boston-college-eagles", Name: "Boston College Eagles", ShortName: "Eagles", Aliases: []string{"boston college"}, League: "ncaa-fbs"},
	}
	c, err := NewCompetitionClassifier(rules, rel, reg, teams)
	if err != nil {
		t.Fatal(err)
	}
	classify := func(title string) CompetitionResult {
		return c.Classify(CompetitionInput{RelevanceInput: RelevanceInput{Title: title}, Hints: []string{"ncaa"}, Policy: AdmissionStrict})
	}
	for _, title := range []string{
		"Nebraska football lands a four-star quarterback",
		"Huskers football opens spring practice",
		"Boston College Eagles football hires a coordinator",
		"Boston College football hires a coordinator",
	} {
		if res := classify(title); res.Outcome != CompetitionAccepted || !reflect.DeepEqual(res.Leagues, []string{"ncaa-fbs"}) {
			t.Errorf("%q: %s %v (%v), want accepted [ncaa-fbs]", title, res.Outcome, res.Leagues, res.Reasons)
		}
	}
	for _, title := range []string{"Nebraska hires a new coach", "Eagles football operations chief steps down"} {
		if res := classify(title); res.Outcome == CompetitionAccepted && slices.Contains(res.Leagues, "ncaa-fbs") {
			t.Errorf("%q accepted as FBS (%v)", title, res.Reasons)
		}
	}
	if got := qualifiedTeamNames(teams[1], []string{"football", " "}); !reflect.DeepEqual(got, []string{"boston college eagles football", "boston college football"}) {
		t.Errorf("qualified names = %v", got)
	}
}

// TestCompetitionClassifier_SharedWeakHintsNeverChooseADivision (issue #316):
// NCAA evidence without a division resolves only on a weak hint that one
// division alone matches. A nickname FBS and FCS share ("Bulldogs") never
// chooses, while a nickname several teams of one division share ("Tigers")
// still points to that division.
func TestCompetitionClassifier_SharedWeakHintsNeverChooseADivision(t *testing.T) {
	rules := CompetitionRules{Version: "1", RelevanceLeague: "nfl", Competitions: []CompetitionTermSet{
		{ID: "ncaa", Terms: []string{"college football"}},
		{ID: "ncaa-fbs", Terms: []string{"fbs"}, WeakTeamNames: true},
		{ID: "ncaa-fcs", Terms: []string{"fcs"}, WeakTeamNames: true},
	}}
	teams := []Team{
		{Slug: "lsu-tigers", Name: "LSU Tigers", ShortName: "Tigers", Aliases: []string{"lsu"}, League: "ncaa-fbs"},
		{Slug: "auburn-tigers", Name: "Auburn Tigers", ShortName: "Tigers", Aliases: []string{"auburn"}, League: "ncaa-fbs"},
		{Slug: "georgia-bulldogs", Name: "Georgia Bulldogs", ShortName: "Bulldogs", Aliases: []string{"georgia"}, League: "ncaa-fbs"},
		{Slug: "yale-bulldogs", Name: "Yale Bulldogs", ShortName: "Bulldogs", Aliases: []string{"yale"}, League: "ncaa-fcs"},
	}
	c, err := NewCompetitionClassifier(rules, loadRelevanceTestRules(t), loadTestCompetitionRegistry(t, true), teams)
	if err != nil {
		t.Fatal(err)
	}
	for title, want := range map[string][]string{
		"College football: Bulldogs rally to win in overtime":         nil,
		"College football: Georgia Bulldogs rally to win in overtime": {"ncaa-fbs"},
		"College football: Yale Bulldogs rally to win in overtime":    {"ncaa-fcs"},
		"College football: Tigers rally to win in overtime":           {"ncaa-fbs"},
	} {
		res := c.Classify(CompetitionInput{RelevanceInput: RelevanceInput{Title: title}, Hints: []string{"ncaa"}, Policy: AdmissionStrict})
		if !reflect.DeepEqual(res.Leagues, want) {
			t.Errorf("%q: %s %v (%v), want %v", title, res.Outcome, res.Leagues, res.Reasons, want)
		}
		if want == nil && !reflect.DeepEqual(res.Groupings, []string{"ncaa"}) {
			t.Errorf("%q: groupings %v, want [ncaa]", title, res.Groupings)
		}
	}
}
