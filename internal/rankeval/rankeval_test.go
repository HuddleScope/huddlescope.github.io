package rankeval

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

const committedFixtures = "testdata/fixtures.yaml"

// loadRepo loads the committed fixtures and the repository configuration
// (conf/*.yaml), as `huddlescope rank eval` does from the repository root.
func loadRepo(t *testing.T) (Fixtures, config.Config, *domain.TeamRegistry) {
	t.Helper()
	f, err := LoadFixtures(committedFixtures)
	if err != nil {
		t.Fatal(err)
	}
	conf, err := filepath.Abs(filepath.Join("..", "..", "conf"))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"HSC_SOURCES_FILE":  filepath.Join(conf, "sources.yaml"),
		"HSC_LEAGUES_FILE":  filepath.Join(conf, "leagues.yaml"),
		"HSC_TEAMS_FILE":    filepath.Join(conf, "teams.yaml"),
		"HSC_ENTITIES_FILE": filepath.Join(conf, "entities.yaml"),
		"HSC_SCORING_FILE":  filepath.Join(conf, "scoring.yaml"),
		"HSC_EVIDENCE_FILE": filepath.Join(conf, "evidence.yaml"),
	} {
		t.Setenv(k, v)
	}
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	teams, err := cfg.TeamRegistry()
	if err != nil {
		t.Fatal(err)
	}
	return f, cfg, teams
}

func evaluateRepo(t *testing.T, cfg config.Config, teams *domain.TeamRegistry, f Fixtures) Report {
	t.Helper()
	scorer, err := NewScorer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r, err := Evaluate(scorer, teams, f)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestCommittedFixtures_Pass is the #30 acceptance gate: the configured
// ranking (conf/scoring.yaml, conf/evidence.yaml) honours every editorial
// expectation of the committed fixtures.
func TestCommittedFixtures_Pass(t *testing.T) {
	f, cfg, teams := loadRepo(t)
	r := evaluateRepo(t, cfg, teams, f)
	if r.Failed > 0 {
		var out strings.Builder
		_ = r.WriteText(&out, false)
		t.Fatalf("%d of %d ranking checks failed:\n%s", r.Failed, r.Checks, out.String())
	}
	if r.Checks == 0 {
		t.Fatal("no checks evaluated")
	}
}

// TestCommittedFixtures_Verbose logs the full ranking for review.
func TestCommittedFixtures_Verbose(t *testing.T) {
	f, cfg, teams := loadRepo(t)
	r := evaluateRepo(t, cfg, teams, f)
	var out strings.Builder
	_ = r.WriteText(&out, true)
	t.Log("\n" + out.String())
}

// TestCommittedFixtures_CoverEveryCategory: the committed fixtures cover
// major confirmed news, rumors, wire repetition, small-team news, cross-team
// diversity and sensational framing.
func TestCommittedFixtures_CoverEveryCategory(t *testing.T) {
	f, err := LoadFixtures(committedFixtures)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, c := range f.Cases {
		for _, cat := range c.Categories {
			seen[cat] = true
		}
	}
	for _, cat := range Categories {
		if !seen[cat] {
			t.Errorf("no case covers category %q", cat)
		}
	}
}

// TestCommittedFixtures_Deterministic: evaluating twice gives the same
// report (idempotent, independent of time.Now).
func TestCommittedFixtures_Deterministic(t *testing.T) {
	f, cfg, teams := loadRepo(t)
	a := evaluateRepo(t, cfg, teams, f)
	b := evaluateRepo(t, cfg, teams, f)
	if !reflect.DeepEqual(a, b) {
		t.Error("evaluation is not deterministic")
	}
}

// TestCommittedFixtures_CatchSensationalWeights: the fixtures are not
// trivially satisfied. A policy that drops the rumor discount and the topic
// diversity penalty (and lets one outlet flood momentum) must break the
// anti-sensationalism and cross-team diversity expectations, and the
// comparison must name the checks it breaks.
func TestCommittedFixtures_CatchSensationalWeights(t *testing.T) {
	f, cfg, teams := loadRepo(t)
	before := evaluateRepo(t, cfg, teams, f)

	bad := cfg
	bad.Scoring.EvidenceMultiplierUnverified = 1.0
	bad.Scoring.TopicRepeatPenalty = 0
	bad.Scoring.MaxReportsPerOrigin = 0
	after := evaluateRepo(t, bad, teams, f)
	if after.Failed == 0 {
		t.Fatal("a policy without rumor discount or topic diversity passed every check")
	}

	cmp := Compare(before, after)
	broken := map[string]bool{}
	for _, ch := range cmp.Changed {
		if ch.Now != "fail" {
			t.Errorf("unexpected fixed check %+v", ch)
		}
		broken[ch.Case] = true
	}
	for _, name := range []string{"sensational-framing-earns-nothing", "one-team-cannot-flood-the-top"} {
		if !broken[name] {
			t.Errorf("case %s not broken by the bad policy; changed=%+v", name, cmp.Changed)
		}
	}
	moved := false
	for _, d := range cmp.Stories {
		if d.ID == "steelers-bombshell" && d.ScoreDelta() > 0 {
			moved = true
		}
	}
	if !moved {
		t.Error("rumor score did not rise without the rumor discount")
	}

	var out strings.Builder
	if err := cmp.WriteText(&out, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"configured: 0 failed", "BREAKS sensational-framing-earns-nothing", "steelers-bombshell"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("comparison missing %q:\n%s", want, out.String())
		}
	}
}

// TestCompare_FixedCheck: a check failing before and passing after is
// reported as fixed, and unchanged stories are hidden unless verbose.
func TestCompare_FixedCheck(t *testing.T) {
	before := Report{Cases: []CaseResult{{
		Name:    "c",
		Stories: []StoryResult{{ID: "a", Rank: 2, Score: 10}, {ID: "b", Rank: 1, Score: 20}, {ID: "still", Rank: 3, Score: 5}},
		Checks:  []Check{{Detail: "a ranks above b", Passed: false}},
		Failed:  1,
	}}, Checks: 1, Failed: 1}
	after := Report{Cases: []CaseResult{{
		Name:    "c",
		Stories: []StoryResult{{ID: "a", Rank: 1, Score: 30}, {ID: "b", Rank: 2, Score: 20}, {ID: "still", Rank: 3, Score: 5}},
		Checks:  []Check{{Detail: "a ranks above b", Passed: true, Got: "#1"}},
	}}, Checks: 1}
	cmp := Compare(before, after)
	if len(cmp.Changed) != 1 || cmp.Changed[0].Now != "pass" {
		t.Fatalf("changed = %+v", cmp.Changed)
	}
	if d := cmp.Stories[0]; d.RankDelta() != 1 || d.ScoreDelta() != 20 {
		t.Errorf("delta = %+v", d)
	}
	var out strings.Builder
	_ = cmp.WriteText(&out, false)
	var verbose strings.Builder
	_ = cmp.WriteText(&verbose, true)
	if !strings.Contains(verbose.String(), "still") {
		t.Errorf("verbose comparison hides an unchanged story:\n%s", verbose.String())
	}
	if !strings.Contains(out.String(), "FIXES  c: a ranks above b") || !strings.Contains(out.String(), "#2->#1") {
		t.Errorf("text:\n%s", out.String())
	}
	if strings.Contains(out.String(), "still") {
		t.Errorf("unchanged story listed without verbose:\n%s", out.String())
	}
}

func validFixtures() Fixtures {
	return Fixtures{Cases: []Case{{
		Name:       "c",
		Categories: []string{"rumor"},
		Now:        "2026-11-28T18:00:00Z",
		Stories: []Story{
			{ID: "a", Articles: []Article{{Source: "s1", Title: "Bills sign QB", URL: "https://x.example/a", PublishedAt: "2026-11-28T17:00:00Z"}}},
			{ID: "b", Articles: []Article{{Source: "s2", Title: "Jets rumor", URL: "https://x.example/b", PublishedAt: "2026-11-28T16:00:00Z"}}},
		},
		Expect: Expect{Above: [][2]string{{"a", "b"}}},
	}}}
}

func TestFixturesValidate(t *testing.T) {
	if err := validFixtures().Validate(); err != nil {
		t.Fatalf("valid fixtures rejected: %v", err)
	}
	for name, mutate := range map[string]func(*Fixtures){
		"no cases":         func(f *Fixtures) { f.Cases = nil },
		"no name":          func(f *Fixtures) { f.Cases[0].Name = "" },
		"duplicate case":   func(f *Fixtures) { f.Cases = append(f.Cases, f.Cases[0]) },
		"no category":      func(f *Fixtures) { f.Cases[0].Categories = nil },
		"unknown category": func(f *Fixtures) { f.Cases[0].Categories = []string{"gossip"} },
		"bad now":          func(f *Fixtures) { f.Cases[0].Now = "yesterday" },
		"no stories":       func(f *Fixtures) { f.Cases[0].Stories = nil },
		"story no id":      func(f *Fixtures) { f.Cases[0].Stories[0].ID = "" },
		"duplicate story":  func(f *Fixtures) { f.Cases[0].Stories[1].ID = "a" },
		"no articles":      func(f *Fixtures) { f.Cases[0].Stories[0].Articles = nil },
		"article no url":   func(f *Fixtures) { f.Cases[0].Stories[0].Articles[0].URL = "" },
		"bad published":    func(f *Fixtures) { f.Cases[0].Stories[0].Articles[0].PublishedAt = "noon" },
		"no expectations":  func(f *Fixtures) { f.Cases[0].Expect = Expect{} },
		"above unknown":    func(f *Fixtures) { f.Cases[0].Expect.Above = [][2]string{{"a", "zz"}} },
		"above self":       func(f *Fixtures) { f.Cases[0].Expect.Above = [][2]string{{"a", "a"}} },
		"evidence unknown story": func(f *Fixtures) {
			f.Cases[0].Expect.Evidence = map[string]string{"zz": "confirmed"}
		},
		"evidence bad state": func(f *Fixtures) {
			f.Cases[0].Expect.Evidence = map[string]string{"a": "gossip"}
		},
		"origins zero":        func(f *Fixtures) { f.Cases[0].Expect.Origins = map[string]int{"a": 0} },
		"origins unknown":     func(f *Fixtures) { f.Cases[0].Expect.Origins = map[string]int{"zz": 1} },
		"top n too large":     func(f *Fixtures) { f.Cases[0].Expect.Top = &TopExpect{N: 3, MinTeams: 1} },
		"top negative":        func(f *Fixtures) { f.Cases[0].Expect.Top = &TopExpect{N: 1, MaxPerTeam: -1} },
		"top include unknown": func(f *Fixtures) { f.Cases[0].Expect.Top = &TopExpect{N: 1, Include: []string{"zz"}} },
	} {
		t.Run(name, func(t *testing.T) {
			f := validFixtures()
			mutate(&f)
			if err := f.Validate(); err == nil {
				t.Error("invalid fixtures accepted")
			}
		})
	}
}

func TestLoadFixtures_Errors(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadFixtures(filepath.Join(dir, "missing.yaml")); err == nil {
		t.Error("missing file accepted")
	}
	for name, body := range map[string]string{
		"malformed":   "cases: [",
		"unknown key": "cases:\n  - name: c\n    categories: [rumor]\n    weight: 3\n",
		"empty":       "",
	} {
		p := filepath.Join(dir, name+".yaml")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadFixtures(p); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestEvaluate_WithoutConfig: with the default policy, no evidence ruleset
// and no team registry, a case still ranks and a failing check is counted
// and explained.
func TestEvaluate_WithoutConfig(t *testing.T) {
	f := validFixtures()
	f.Cases[0].Expect.Above = [][2]string{{"b", "a"}} // b is older: it loses
	f.Cases[0].Expect.Evidence = map[string]string{"a": "unknown"}
	f.Cases[0].Expect.Origins = map[string]int{"a": 1}
	f.Cases[0].Expect.Top = &TopExpect{N: 1, MaxPerTeam: 1, MinTeams: 1, Include: []string{"a"}}
	r, err := Evaluate(domain.NewScorer(), nil, f)
	if err != nil {
		t.Fatal(err)
	}
	c := r.Cases[0]
	if c.Stories[0].ID != "a" || c.Stories[0].Rank != 1 {
		t.Fatalf("ranking = %+v", c.Stories)
	}
	// above fails; evidence, origins, max_per_team and include pass;
	// min_teams fails (no registry, no teams).
	if r.Checks != 6 || r.Failed != 2 || c.Failed != 2 {
		t.Fatalf("checks=%d failed=%d: %+v", r.Checks, r.Failed, c.Checks)
	}
	var out strings.Builder
	if err := r.WriteText(&out, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"6 checks, 2 failed", "c [rumor] 2 FAILED", "FAIL b ranks above a (got #2", "FAIL top 1 covers at least 1 teams (got 0 teams"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("text missing %q:\n%s", want, out.String())
		}
	}
}

// TestEvaluate_UnpublishableStory: a story the snapshot would quarantine is
// a fixture error, not a silent pass.
func TestEvaluate_UnpublishableStory(t *testing.T) {
	f := validFixtures()
	f.Cases[0].Stories[0].Articles[0].Title = "   "
	if _, err := Evaluate(domain.NewScorer(), nil, f); err == nil {
		t.Error("unpublishable story accepted")
	}
}
