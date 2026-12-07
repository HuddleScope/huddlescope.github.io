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
// Issue #338 (GATE-05) adds the two publishers of the December 2, 2026
// production leaks (pfn, pft-nbc) with every reported URL pinned.
// It runs offline in regular CI against the committed conf/nfl_relevance.yaml
// and conf/teams.yaml.

const goldenCorpusDir = "testdata/nfl_relevance/golden"

// goldenCorpusVersion is the corpus format/content version the test expects.
// Bump it (and corpus_version in every file) when cases are added, removed or
// relabelled, so a corpus change is always a reviewed, visible change.
const goldenCorpusVersion = 3

// goldenPublishers are the mixed-sport publishers that must have a reviewed
// golden file before they are enabled (issue #175, FEEDS-08), plus the NFL
// publishers that leaked other-sport stories (issue #338, GATE-05).
var goldenPublishers = []string{"awfulannouncing", "bleacherreport", "frontofficesports", "pfn", "pft-nbc", "sportsillustrated"}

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

// optionalScenarios may appear in any file but are not required in every
// one (issue #338, GATE-05).
var optionalScenarios = []string{
	"reported_leak",           // a reported production leak, at its exact URL
	"misleading_url",          // the URL suggests the wrong sport
	"conflicting_tags",        // feed categories contradict the subject
	"nickname_on_nfl_section", // a shared nickname corroborated by an /nfl/ section
}

// neverAccepted are scenarios whose metadata is deliberately ambiguous or
// broken, or that reproduce a production leak: no reviewed label may ever
// accept them.
var neverAccepted = map[string]bool{"ambiguous_team_name": true, "malformed": true, "reported_leak": true}

// reportedLeaks are the non-NFL stories published on December 2, 2026
// (issue #338), by source. Each must be in the corpus as a reported_leak.
var reportedLeaks = map[string][]string{
	"pfn": {
		"https://www.profootballnetwork.com/nba/luka-doncic-lakers-future-fans-react/",
		"https://www.profootballnetwork.com/nba/lebron-james-2011-finals-fans-react/",
		"https://www.profootballnetwork.com/wnba/whitlock-stephanie-white-kelsey-mitchell-liberty/",
		"https://www.profootballnetwork.com/nba/chalamet-starstruck-lebron-james-podcast/",
	},
	"pft-nbc": {
		"https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/long-expected-mlb-lockout-is-coming-tonight",
		"https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/colorado-state-fires-jim-mora-for-cause",
	},
}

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
	// Provenance is empty for an invented case, "saved" for verbatim saved
	// feed metadata and "reported" for a reported production leak (exact
	// URL, synthetic title and summary).
	Provenance string `yaml:"provenance"`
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
			switch gc.Provenance {
			case "", "saved":
			case "reported":
				if gc.Scenario != "reported_leak" {
					t.Errorf("%s: provenance reported is only for reported_leak cases", gc.ID)
				}
			default:
				t.Errorf("%s: unknown provenance %q", gc.ID, gc.Provenance)
			}
		}
		known := map[string]bool{}
		for _, s := range goldenScenarios {
			known[s] = true
			if !covered[s] {
				t.Errorf("%s: no case for scenario %q", f.path, s)
			}
		}
		for _, s := range optionalScenarios {
			known[s] = true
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
	doc := loadConfSources(t)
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
		fs := s.feedSource()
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

// confSource is the part of a conf/sources.yaml entry the gate reads.
type confSource struct {
	ID           string `yaml:"id"`
	URL          string `yaml:"url"`
	Category     string `yaml:"category"`
	Verification string `yaml:"verification"`
	Admission    string `yaml:"admission"`
}

func (s confSource) feedSource() FeedSource {
	return FeedSource{ID: s.ID, URL: s.URL, Category: s.Category,
		RequiresNFLFilter: s.Verification == VerificationRequiresNFLFilter, Admission: AdmissionPolicy(s.Admission)}
}

func loadConfSources(t *testing.T) (doc struct {
	Sources []confSource `yaml:"sources"`
}) {
	t.Helper()
	// Issue #400: the sources registry is conf/sources/, one file per league;
	// every *.yaml file is loaded and the sources merged.
	files, err := filepath.Glob(filepath.Join("..", "..", "conf", "sources", "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("read conf/sources dir: %v (%d files)", err, len(files))
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var one struct {
			Sources []confSource `yaml:"sources"`
		}
		if err := yaml.Unmarshal(data, &one); err != nil {
			t.Fatal(err)
		}
		doc.Sources = append(doc.Sources, one.Sources...)
	}
	return doc
}

// preFixGated is the admission rule before issue #334 (GATE-01): only
// all-sports or requires_nfl_filter sources were classified, every other
// source was published ungated. Kept here as the reproducer of the
// December 2, 2026 leaks.
func preFixGated(fs FeedSource) bool {
	return fs.Category == CategoryAllSports || fs.RequiresNFLFilter
}

// TestRelevanceGolden_ReportedLeaks (issue #338, GATE-05): every reported
// URL is pinned in its publisher's golden file, and none of them is ever
// admitted: not under the production configuration of its real source, not
// under any admission policy, not with an NFL feed category or
// high-editorial-score wording added to its metadata.
func TestRelevanceGolden_ReportedLeaks(t *testing.T) {
	c := loadRelevanceTestClassifier(t)
	files := map[string]goldenFile{}
	for _, f := range loadGoldenCorpus(t) {
		files[f.SourceID] = f
	}
	conf := map[string]confSource{}
	for _, s := range loadConfSources(t).Sources {
		conf[s.ID] = s
	}

	total := 0
	for source, urls := range reportedLeaks {
		src, ok := conf[source]
		if !ok {
			t.Fatalf("source %q missing from conf/sources.yaml", source)
		}
		fs := src.feedSource()
		for _, url := range urls {
			var pinned []goldenCase
			for _, gc := range files[source].Cases {
				if gc.URL == url && gc.Scenario == "reported_leak" && gc.Provenance == "reported" {
					pinned = append(pinned, gc)
				}
			}
			if len(pinned) == 0 {
				t.Errorf("%s: reported leak %s is not pinned in the golden corpus", source, url)
				continue
			}
			for _, gc := range pinned {
				total++
				variants := map[string]RelevanceInput{
					"as reported":       gc.input(),
					"nfl feed category": {Title: gc.Title, Summary: gc.Summary, URL: gc.URL, Tags: append([]string{"NFL"}, gc.Tags...)},
					"breaking headline": {Title: "Breaking: " + gc.Title + " in blockbuster news", Summary: gc.Summary, URL: gc.URL, Tags: gc.Tags},
					"title only":        {Title: gc.Title, URL: gc.URL},
				}
				for name, in := range variants {
					res := c.Classify(in)
					if res.Decision == RelevanceAcceptNFL {
						t.Errorf("%s %s: classified accept_nfl (%v)", gc.ID, name, res.Reasons)
					}
					if got := fs.EffectiveAdmission().Admit(res); got == RelevanceAcceptNFL {
						t.Errorf("%s %s: admitted by %s under its configured policy", gc.ID, name, source)
					}
					for _, p := range AdmissionPolicies {
						if p.Admit(res) == RelevanceAcceptNFL {
							t.Errorf("%s %s: admitted under %s", gc.ID, name, p)
						}
					}
				}
			}
		}
	}
	if total < 6 {
		t.Errorf("pinned reported leaks = %d, want at least the six reported URLs", total)
	}
}

// TestRelevanceGolden_PreFixReproducer (issue #338): with the real source IDs
// and their production category and verification (national, confirmed_xml),
// the pre-#334 rule published every reported leak ungated; the current
// configuration puts both sources under the strict policy, which withholds
// every one and still admits the publishers' NFL positive controls.
func TestRelevanceGolden_PreFixReproducer(t *testing.T) {
	c := loadRelevanceTestClassifier(t)
	conf := map[string]confSource{}
	for _, s := range loadConfSources(t).Sources {
		conf[s.ID] = s
	}
	for _, f := range loadGoldenCorpus(t) {
		if _, reported := reportedLeaks[f.SourceID]; !reported {
			continue
		}
		src := conf[f.SourceID]
		if src.Category != "national" || src.Verification != "confirmed_xml" {
			t.Fatalf("%s: category/verification = %s/%s; the reproducer expects the production national/confirmed_xml labels",
				f.SourceID, src.Category, src.Verification)
		}
		fs := src.feedSource()
		if preFixGated(fs) {
			t.Fatalf("%s: the pre-fix rule would have gated it; the reproducer no longer reproduces", f.SourceID)
		}
		if fs.EffectiveAdmission() != AdmissionStrict {
			t.Errorf("%s: effective admission = %s, want strict", f.SourceID, fs.EffectiveAdmission())
		}
		var leaked, withheld, controls int
		for _, gc := range f.Cases {
			res := c.Classify(gc.input())
			admitted := fs.EffectiveAdmission().Admit(res) == RelevanceAcceptNFL
			switch {
			case gc.Scenario == "reported_leak":
				leaked++ // ungated before the fix: published as is
				if admitted {
					t.Errorf("%s: reported leak still admitted (%v)", gc.ID, res.Reasons)
				} else {
					withheld++
				}
			case gc.Decision == string(RelevanceAcceptNFL):
				controls++
				if !admitted {
					t.Errorf("%s: positive control withheld (%v)", gc.ID, res.Reasons)
				}
			}
		}
		if leaked == 0 || withheld != leaked || controls == 0 {
			t.Errorf("%s: %d reported leaks (pre-fix published), %d withheld now, %d positive controls", f.SourceID, leaked, withheld, controls)
		}
	}
}
