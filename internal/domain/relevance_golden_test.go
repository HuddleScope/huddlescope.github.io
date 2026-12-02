package domain

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"gopkg.in/yaml.v3"
)

// Issue #178 (FEEDS-11): the golden NFL/non-NFL corpus. One reviewed file per
// mixed-sport publisher in testdata/nfl_relevance/golden (see its README.md).
// It runs offline in regular CI against the committed conf/nfl_relevance.yaml
// and conf/teams.yaml.

const goldenCorpusDir = "testdata/nfl_relevance/golden"

// goldenCorpusVersion is the corpus format/content version the test expects.
// Bump it (and corpus_version in every file) when cases are added, removed or
// relabelled, so a corpus change is always a reviewed, visible change.
const goldenCorpusVersion = 2

// goldenPublishers are the mixed-sport publishers that must have a reviewed
// golden file before they are enabled (issue #175, FEEDS-08).
var goldenPublishers = []string{"awfulannouncing", "bleacherreport", "frontofficesports", "sportsillustrated"}

// goldenScenarios are the scenarios every publisher file must cover.
var goldenScenarios = []string{
	"clear_nfl",
	"clear_non_nfl",
	"nfl_vs_nba_draft",
	"ncaa_vs_nfl",
	"soccer",
	"cross_sport_business",
	"media_rights",
	"ambiguous_team_name",
	"malformed",
}

// neverAccepted are scenarios whose metadata is deliberately ambiguous or
// broken: no reviewed label may ever accept them.
var neverAccepted = map[string]bool{"ambiguous_team_name": true, "malformed": true}

type goldenCase struct {
	ID       string   `yaml:"id"`
	Scenario string   `yaml:"scenario"`
	Title    string   `yaml:"title"`
	Summary  string   `yaml:"summary"`
	URL      string   `yaml:"url"`
	Tags     []string `yaml:"tags"`
	Decision string   `yaml:"decision"`
	Reasons  []string `yaml:"reasons"`
	Note     string   `yaml:"note"`
}

func (gc goldenCase) input() RelevanceInput {
	return RelevanceInput{Title: gc.Title, Summary: gc.Summary, URL: gc.URL, Tags: gc.Tags}
}

type goldenFile struct {
	path           string
	CorpusVersion  int          `yaml:"corpus_version"`
	RulesetVersion string       `yaml:"ruleset_version"`
	Publisher      string       `yaml:"publisher"`
	SourceID       string       `yaml:"source_id"`
	FeedURL        string       `yaml:"feed_url"`
	Cases          []goldenCase `yaml:"cases"`
}

func loadGoldenCorpus(t *testing.T) []goldenFile {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(goldenCorpusDir, "*.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(paths)
	if len(paths) == 0 {
		t.Fatalf("no golden corpus files in %s", goldenCorpusDir)
	}
	files := make([]goldenFile, 0, len(paths))
	for _, p := range paths {
		data, err := os.ReadFile(p) //nolint:gosec // committed test data
		if err != nil {
			t.Fatal(err)
		}
		var gf goldenFile
		dec := yaml.NewDecoder(strings.NewReader(string(data)))
		dec.KnownFields(true)
		if err := dec.Decode(&gf); err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}
		gf.path = p
		files = append(files, gf)
	}
	return files
}

// allGoldenCases returns every case of the corpus, in file then case order.
func allGoldenCases(files []goldenFile) []goldenCase {
	var out []goldenCase
	for _, f := range files {
		out = append(out, f.Cases...)
	}
	return out
}

// TestRelevanceGolden_CorpusIsComplete checks the corpus itself: versioned,
// one file per publisher, every scenario covered, unique IDs, valid labels.
func TestRelevanceGolden_CorpusIsComplete(t *testing.T) {
	c := loadRelevanceTestClassifier(t)
	files := loadGoldenCorpus(t)

	ids := map[string]string{}
	var publishers []string
	for _, f := range files {
		if f.CorpusVersion != goldenCorpusVersion {
			t.Errorf("%s: corpus_version = %d, want %d", f.path, f.CorpusVersion, goldenCorpusVersion)
		}
		if f.RulesetVersion != c.Version() {
			t.Errorf("%s: ruleset_version %q != conf/nfl_relevance.yaml version %q: review every case against the new ruleset and update the file",
				f.path, f.RulesetVersion, c.Version())
		}
		if f.Publisher == "" || f.SourceID == "" || !strings.HasPrefix(f.FeedURL, "https://") {
			t.Errorf("%s: publisher, source_id and an https feed_url are required", f.path)
		}
		publishers = append(publishers, f.SourceID)

		covered := map[string]bool{}
		for _, gc := range f.Cases {
			if gc.ID == "" {
				t.Errorf("%s: case without id", f.path)
			}
			if prev, dup := ids[gc.ID]; dup {
				t.Errorf("case id %q in %s already used in %s", gc.ID, f.path, prev)
			}
			ids[gc.ID] = f.path
			covered[gc.Scenario] = true
			switch RelevanceDecision(gc.Decision) {
			case RelevanceAcceptNFL, RelevanceRejectNonNFL, RelevanceAmbiguous:
			default:
				t.Errorf("%s: unknown decision %q", gc.ID, gc.Decision)
			}
			if len(gc.Reasons) == 0 || !sort.StringsAreSorted(gc.Reasons) {
				t.Errorf("%s: reasons must be non-empty and sorted: %v", gc.ID, gc.Reasons)
			}
			if neverAccepted[gc.Scenario] && gc.Decision == string(RelevanceAcceptNFL) {
				t.Errorf("%s: scenario %s must never be labelled accept_nfl", gc.ID, gc.Scenario)
			}
		}
		known := map[string]bool{}
		for _, s := range goldenScenarios {
			known[s] = true
			if !covered[s] {
				t.Errorf("%s: no case for scenario %q", f.path, s)
			}
		}
		for s := range covered {
			if !known[s] {
				t.Errorf("%s: unknown scenario %q", f.path, s)
			}
		}
	}
	sort.Strings(publishers)
	if !reflect.DeepEqual(publishers, goldenPublishers) {
		t.Errorf("golden publishers = %v, want %v", publishers, goldenPublishers)
	}
}

// TestRelevanceGolden_ExactDecisions asserts every reviewed label: decision
// and the complete, sorted reason-code list.
func TestRelevanceGolden_ExactDecisions(t *testing.T) {
	c := loadRelevanceTestClassifier(t)
	for _, f := range loadGoldenCorpus(t) {
		for _, gc := range f.Cases {
			t.Run(gc.ID, func(t *testing.T) {
				got := c.Classify(gc.input())
				if string(got.Decision) != gc.Decision {
					t.Errorf("%s (%s): decision = %s, want %s (reasons %v, evidence %v)",
						gc.ID, gc.Scenario, got.Decision, gc.Decision, got.Reasons, got.Evidence)
				}
				if !reflect.DeepEqual(got.Reasons, gc.Reasons) {
					t.Errorf("%s (%s): reasons = %v, want %v (evidence %v)", gc.ID, gc.Scenario, got.Reasons, gc.Reasons, got.Evidence)
				}
			})
		}
	}
}

// TestRelevanceGolden_AmbiguityIsNeverAccepted is a structural invariant
// over the whole corpus, independent of the labels: an accepted entry always
// rests on explicit NFL evidence or a URL hint corroborated by a team name,
// never on weak, conflicting or empty metadata, nor on a URL alone (ruleset
// 3, issue #335: an /nfl/ path is a routing hint, not proof).
func TestRelevanceGolden_AmbiguityIsNeverAccepted(t *testing.T) {
	c := loadRelevanceTestClassifier(t)
	for _, gc := range allGoldenCases(loadGoldenCorpus(t)) {
		got := c.Classify(gc.input())
		if got.Decision != RelevanceAcceptNFL {
			continue
		}
		switch got.OutcomeReason() {
		case ReasonExplicitNFL, ReasonCorroboratedNFL:
		default:
			t.Errorf("%s accepted with outcome %q (reasons %v)", gc.ID, got.OutcomeReason(), got.Reasons)
		}
		if neverAccepted[gc.Scenario] {
			t.Errorf("%s: %s metadata was accepted", gc.ID, gc.Scenario)
		}
	}
}

// goldenSnapshot classifies cases in the given order and returns the results
// keyed by case ID, serialized, so runs compare byte for byte.
func goldenSnapshot(t *testing.T, c *RelevanceClassifier, cases []goldenCase) string {
	t.Helper()
	res := make(map[string]RelevanceResult, len(cases))
	for _, gc := range cases {
		res[gc.ID] = c.Classify(gc.input())
	}
	b, err := json.Marshal(res) // map keys are sorted by encoding/json
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestRelevanceGolden_Deterministic: repeated runs, reversed and interleaved
// corpus order, reversed tag order, a rebuilt classifier and concurrent
// classification all produce byte-identical results.
func TestRelevanceGolden_Deterministic(t *testing.T) {
	c := loadRelevanceTestClassifier(t)
	cases := allGoldenCases(loadGoldenCorpus(t))
	want := goldenSnapshot(t, c, cases)

	for i := 0; i < 10; i++ {
		if got := goldenSnapshot(t, c, cases); got != want {
			t.Fatalf("run %d differs", i)
		}
	}

	reversed := make([]goldenCase, len(cases))
	for i, gc := range cases {
		reversed[len(cases)-1-i] = gc
	}
	if got := goldenSnapshot(t, c, reversed); got != want {
		t.Fatal("reversed corpus order changed the results")
	}

	// Interleave: every 7th case first, then the rest (deterministic shuffle).
	var interleaved []goldenCase
	for start := 0; start < 7; start++ {
		for i := start; i < len(cases); i += 7 {
			interleaved = append(interleaved, cases[i])
		}
	}
	if got := goldenSnapshot(t, c, interleaved); got != want {
		t.Fatal("interleaved corpus order changed the results")
	}

	tagsReversed := make([]goldenCase, len(cases))
	for i, gc := range cases {
		cp := gc
		cp.Tags = make([]string, len(gc.Tags))
		for j, tag := range gc.Tags {
			cp.Tags[len(gc.Tags)-1-j] = tag
		}
		tagsReversed[i] = cp
	}
	if got := goldenSnapshot(t, c, tagsReversed); got != want {
		t.Fatal("tag order changed the results")
	}

	if got := goldenSnapshot(t, loadRelevanceTestClassifier(t), cases); got != want {
		t.Fatal("a rebuilt classifier changed the results")
	}

	var wg sync.WaitGroup
	results := make([]string, 8)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res := make(map[string]RelevanceResult, len(cases))
			for _, gc := range cases {
				res[gc.ID] = c.Classify(gc.input())
			}
			b, _ := json.Marshal(res)
			results[i] = string(b)
		}(i)
	}
	wg.Wait()
	for i, got := range results {
		if got != want {
			t.Fatalf("concurrent run %d differs", i)
		}
	}
}

// TestRelevanceGolden_PublishersAreGated: every golden publisher is
// registered in conf/sources.yaml exactly once, under its golden source_id and
// feed URL, and behind the gate there (issue #175, FEEDS-08).
func TestRelevanceGolden_PublishersAreGated(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "conf", "sources.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Sources []struct {
			ID           string `yaml:"id"`
			URL          string `yaml:"url"`
			Category     string `yaml:"category"`
			Verification string `yaml:"verification"`
			Admission    string `yaml:"admission"`
		} `yaml:"sources"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	golden := map[string]goldenFile{}
	for _, f := range loadGoldenCorpus(t) {
		golden[f.SourceID] = f
	}
	seen := map[string]int{}
	for _, s := range doc.Sources {
		f, ok := golden[s.ID]
		if !ok {
			continue
		}
		seen[s.ID]++
		if s.URL != f.FeedURL {
			t.Errorf("source %q url = %q; want the golden feed %q", s.ID, s.URL, f.FeedURL)
		}
		fs := FeedSource{Category: s.Category, RequiresNFLFilter: s.Verification == VerificationRequiresNFLFilter, Admission: AdmissionPolicy(s.Admission)}
		if s.Admission != string(AdmissionStrict) || fs.EffectiveAdmission() != AdmissionStrict {
			t.Errorf("source %q has a golden corpus but is not under the strict admission policy in conf/sources.yaml", s.ID)
		}
	}
	for id := range golden {
		if seen[id] != 1 {
			t.Errorf("golden publisher %q is registered %d times in conf/sources.yaml; want exactly once", id, seen[id])
		}
	}
}
