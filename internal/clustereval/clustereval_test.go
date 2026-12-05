package clustereval

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

func tinyCorpus() Corpus {
	return Corpus{Cases: []Case{{
		Name: "rodgers",
		Articles: []Article{
			{ID: "a1", Source: "s1", Title: "Steelers release Aaron Rodgers", URL: "https://s1.example/1", PublishedAt: "2026-11-25T10:00:00Z", Story: "release"},
			{ID: "a2", Source: "s2", Title: "Steelers release Aaron Rodgers", URL: "https://s2.example/1", PublishedAt: "2026-11-25T10:05:00Z", Story: "release"},
			{ID: "a3", Source: "s3", Title: "Aaron Rodgers is out in Pittsburgh", URL: "https://s3.example/1", PublishedAt: "2026-11-25T11:00:00Z", Story: "release"},
			{ID: "a4", Source: "s1", Title: "Steelers release injury report", URL: "https://s1.example/2", PublishedAt: "2026-11-25T12:00:00Z", Story: "injuries"},
		},
	}}}
}

// TestEvaluate_PairwiseMetrics checks the pair accounting on a hand-built
// corpus: a1/a2 merge (TP), a3 is a missed merge with both (2 FN), a4 is
// correctly separate (3 TN).
func TestEvaluate_PairwiseMetrics(t *testing.T) {
	corpus := tinyCorpus()
	if err := corpus.Validate(); err != nil {
		t.Fatal(err)
	}
	r := Evaluate(domain.NewClusterer(), corpus, Enricher{}.Articles(corpus))
	if r.Pairs != 6 || r.TP != 1 || r.FN != 2 || r.FP != 0 || r.TN != 3 {
		t.Fatalf("report = %+v", r)
	}
	if r.Precision != 1 || r.Recall != 1.0/3 || r.F1 != 0.5 {
		t.Errorf("precision=%v recall=%v f1=%v", r.Precision, r.Recall, r.F1)
	}
	if len(r.Errors) != 2 {
		t.Fatalf("errors = %d; want 2", len(r.Errors))
	}
	e := r.Errors[0]
	if e.Kind != "missed-merge" || e.Newer.ID != "a3" || e.Explain.Joined || e.Explain.Blocked == "" || e.Join != nil {
		t.Errorf("error = %+v", e)
	}

	var out strings.Builder
	if err := r.WriteText(&out, 1); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"precision=1.0000", "Errors (1 of 2)", "[missed-merge] rodgers", "blocked: "} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("text report missing %q:\n%s", want, out.String())
		}
	}
}

// TestEvaluate_FalseMergeCarriesJoinDecision: a wrong merge reports the
// JoinDecision that placed the newer article.
func TestEvaluate_FalseMergeCarriesJoinDecision(t *testing.T) {
	corpus := tinyCorpus()
	corpus.Cases[0].Articles[1].Story = "other"
	r := Evaluate(domain.NewClusterer(), corpus, Enricher{}.Articles(corpus))
	var fm *PairError
	for i := range r.Errors {
		if r.Errors[i].Kind == "false-merge" {
			fm = &r.Errors[i]
		}
	}
	if fm == nil || fm.Join == nil || fm.Join.Reason == "" || fm.Join.At != "" || !fm.Explain.Joined {
		t.Fatalf("false merge = %+v", fm)
	}
}

func TestCorpusValidate(t *testing.T) {
	ok := tinyCorpus().Cases[0].Articles[0]
	for name, c := range map[string]Corpus{
		"no cases":      {},
		"empty case":    {Cases: []Case{{Name: "x"}}},
		"no id":         {Cases: []Case{{Articles: []Article{func() Article { a := ok; a.ID = ""; return a }()}}}},
		"duplicate id":  {Cases: []Case{{Articles: []Article{ok}}, {Articles: []Article{ok}}}},
		"no title":      {Cases: []Case{{Articles: []Article{func() Article { a := ok; a.Title = ""; return a }()}}}},
		"no story":      {Cases: []Case{{Articles: []Article{func() Article { a := ok; a.Story = ""; return a }()}}}},
		"bad timestamp": {Cases: []Case{{Articles: []Article{func() Article { a := ok; a.PublishedAt = "yesterday"; return a }()}}}},
	} {
		if err := c.Validate(); err == nil {
			t.Errorf("%s: expected a validation error", name)
		}
	}
	if _, err := LoadCorpus(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Error("missing corpus file must be an error")
	}
	bad := filepath.Join(t.TempDir(), "bad.json")
	_ = os.WriteFile(bad, []byte("{"), 0o600)
	if _, err := LoadCorpus(bad); err == nil {
		t.Error("malformed corpus must be an error")
	}
}

// TestEnricher_AttachesEntities: teams come from the registry (title +
// summary) and people from the person extractor over the whole corpus.
func TestEnricher_AttachesEntities(t *testing.T) {
	teams := domain.NewTeamRegistry(domain.Team{Slug: "pittsburgh-steelers", Name: "Pittsburgh Steelers", ShortName: "Steelers"})
	people := domain.NewPersonExtractor(domain.PeopleConfig{MinSources: 2}, teams, nil)
	corpus := tinyCorpus()
	for i := 0; i < 2; i++ {
		corpus.Cases[0].Articles[i].Summary = "The team moved on from quarterback Aaron Rodgers on Tuesday."
	}
	arts := Enricher{Teams: teams, People: people}.Articles(corpus)
	if got := arts[0][0].Teams; !reflect.DeepEqual(got, []string{"pittsburgh-steelers"}) {
		t.Errorf("teams = %v", got)
	}
	if len(arts[0][2].People) != 1 || arts[0][2].People[0].Slug != "aaron-rodgers" {
		t.Errorf("people = %+v", arts[0][2].People)
	}
}

// loadRepo loads the committed corpus and the repository configuration
// (conf/*.yaml), as `huddlescope cluster eval` does from the repository root.
func loadRepo(t *testing.T) (Corpus, [][]domain.Article, config.Config) {
	t.Helper()
	corpus, err := LoadCorpus("testdata/corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	conf, err := filepath.Abs(filepath.Join("..", "..", "conf"))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"HSC_SOURCES_FILE":    filepath.Join(conf, "sources.yaml"),
		"HSC_LEAGUES_FILE":    filepath.Join(conf, "leagues.yaml"),
		"HSC_TEAMS_FILE":      filepath.Join(conf, "teams.yaml"),
		"HSC_ENTITIES_FILE":   filepath.Join(conf, "entities.yaml"),
		"HSC_CLUSTERING_FILE": filepath.Join(conf, "clustering.yaml"),
	} {
		t.Setenv(k, v)
	}
	t.Setenv("HSC_SIMILARITY_THRESHOLD", "")
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	teams, err := cfg.TeamRegistry()
	if err != nil {
		t.Fatal(err)
	}
	return corpus, Enricher{Teams: teams, People: cfg.PersonExtractor(teams)}.Articles(corpus), cfg
}

// TestCommittedCorpus_TunedBeatsBaseline is the #268 acceptance gate: the
// committed tuning (conf/clustering.yaml) must improve F1 over the pre-#268
// clusterer without lowering precision on the labelled corpus.
func TestCommittedCorpus_TunedBeatsBaseline(t *testing.T) {
	corpus, articles, cfg := loadRepo(t)
	tuned := cfg.ClustererSettings()
	baseline := domain.NewClusterer()

	cur := Evaluate(tuned, corpus, articles)
	base := Evaluate(baseline, corpus, articles)
	t.Logf("baseline: P=%.4f R=%.4f F1=%.4f", base.Precision, base.Recall, base.F1)
	t.Logf("tuned:    P=%.4f R=%.4f F1=%.4f", cur.Precision, cur.Recall, cur.F1)

	if cur.F1 <= base.F1 {
		t.Errorf("tuned F1 %.4f does not improve on the baseline %.4f", cur.F1, base.F1)
	}
	if cur.Precision < base.Precision {
		t.Errorf("tuned precision %.4f regressed below the baseline %.4f", cur.Precision, base.Precision)
	}
}

// TestCommittedCorpus_Deterministic: evaluating twice yields the same report
// (same partitions, same error pairs).
func TestCommittedCorpus_Deterministic(t *testing.T) {
	corpus, articles, cfg := loadRepo(t)
	a := Evaluate(cfg.ClustererSettings(), corpus, articles)
	b := Evaluate(cfg.ClustererSettings(), corpus, articles)
	if !reflect.DeepEqual(a, b) {
		t.Error("evaluation is not deterministic")
	}
}
