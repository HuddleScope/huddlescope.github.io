package domain

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// loadPeopleTestConfig reads the real conf/entities.yaml, conf/teams.yaml and
// the source names of conf/sources/, so the corpus measures what runs in
// production.
func loadPeopleTestConfig(t *testing.T) *PersonExtractor {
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
	var ent struct {
		People struct {
			MinSources   int               `yaml:"min_sources"`
			RolePrefixes []string          `yaml:"role_prefixes"`
			Stopwords    []string          `yaml:"stopwords"`
			BlockedNames []string          `yaml:"blocked_names"`
			Aliases      map[string]string `yaml:"aliases"`
		} `yaml:"people"`
	}
	read("entities.yaml", &ent)
	// Issue #515: the teams registry is a directory, one file per league.
	teamFiles, err := filepath.Glob(filepath.Join(root, "teams", "*.yaml"))
	if err != nil || len(teamFiles) == 0 {
		t.Fatalf("read teams dir: %v (%d files)", err, len(teamFiles))
	}
	var teams []Team
	for _, f := range teamFiles {
		var tf struct {
			Teams []struct {
				Slug      string   `yaml:"slug"`
				Name      string   `yaml:"name"`
				ShortName string   `yaml:"short_name"`
				Aliases   []string `yaml:"aliases"`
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
			teams = append(teams, Team{Slug: tt.Slug, Name: tt.Name, ShortName: tt.ShortName, Aliases: tt.Aliases})
		}
	}
	var sf struct {
		Sources []struct {
			Name        string `yaml:"name"`
			Publication string `yaml:"publication"`
		} `yaml:"sources"`
	}
	// Issue #400: the sources registry is a directory, one file per league.
	sourceFiles, err := filepath.Glob(filepath.Join(root, "sources", "*.yaml"))
	if err != nil || len(sourceFiles) == 0 {
		t.Fatalf("read sources dir: %v (%d files)", err, len(sourceFiles))
	}
	for _, f := range sourceFiles {
		var one struct {
			Sources []struct {
				Name        string `yaml:"name"`
				Publication string `yaml:"publication"`
			} `yaml:"sources"`
		}
		data, err := os.ReadFile(f) //nolint:gosec
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		if err := yaml.Unmarshal(data, &one); err != nil {
			t.Fatalf("parse %s: %v", f, err)
		}
		sf.Sources = append(sf.Sources, one.Sources...)
	}
	var names []string
	for _, s := range sf.Sources {
		names = append(names, s.Name, s.Publication)
	}
	cfg := PeopleConfig{
		MinSources:   ent.People.MinSources,
		RolePrefixes: ent.People.RolePrefixes,
		Stopwords:    ent.People.Stopwords,
		BlockedNames: ent.People.BlockedNames,
		Aliases:      ent.People.Aliases,
	}
	return NewPersonExtractor(cfg, NewTeamRegistry(teams...), names)
}

// TestPeopleCorpusPrecision (#264): on 220 hand-labelled production headlines
// the extractor must reach >= 0.9 precision; recall is reported.
func TestPeopleCorpusPrecision(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "people_corpus.yaml"))
	if err != nil {
		t.Fatalf("read corpus: %v", err)
	}
	var corpus struct {
		Items []struct {
			Source  string   `yaml:"source"`
			Title   string   `yaml:"title"`
			Summary string   `yaml:"summary"`
			People  []string `yaml:"people"`
		} `yaml:"items"`
	}
	if err := yaml.Unmarshal(data, &corpus); err != nil {
		t.Fatalf("parse corpus: %v", err)
	}
	if len(corpus.Items) < 200 {
		t.Fatalf("corpus must have >= 200 items, has %d", len(corpus.Items))
	}

	stories := make([]Story, 0, len(corpus.Items))
	expected := map[string]map[string]bool{}
	labelled := 0
	for i, it := range corpus.Items {
		id := fmt.Sprintf("c%03d", i)
		stories = append(stories, Story{ID: id, Source: it.Source, Title: it.Title, Summary: it.Summary})
		expected[id] = map[string]bool{}
		for _, p := range it.People {
			ref, ok := NewEntityRef(p)
			if !ok {
				t.Fatalf("item %d: unusable label %q", i, p)
			}
			expected[id][ref.Slug] = true
			labelled++
		}
	}

	assigned, _ := loadPeopleTestConfig(t).AssignPeople(stories)
	tp, fp := 0, 0
	var falsePos, falseNeg []string
	for _, s := range stories {
		got := map[string]bool{}
		for _, ref := range assigned[s.ID] {
			got[ref.Slug] = true
			if expected[s.ID][ref.Slug] {
				tp++
			} else {
				fp++
				falsePos = append(falsePos, fmt.Sprintf("%s: %q in %q", s.ID, ref.Name, s.Title))
			}
		}
		for slug := range expected[s.ID] {
			if !got[slug] {
				falseNeg = append(falseNeg, fmt.Sprintf("%s: %s", s.ID, slug))
			}
		}
	}
	precision := 1.0
	if tp+fp > 0 {
		precision = float64(tp) / float64(tp+fp)
	}
	recall := float64(tp) / float64(labelled)
	sort.Strings(falsePos)
	t.Logf("people corpus: items=%d labelled=%d assigned=%d tp=%d fp=%d precision=%.3f recall=%.3f",
		len(stories), labelled, tp+fp, tp, fp, precision, recall)
	if len(falsePos) > 0 {
		t.Logf("false positives:\n  %s", strings.Join(falsePos, "\n  "))
	}
	if testing.Verbose() && len(falseNeg) > 0 {
		sort.Strings(falseNeg)
		t.Logf("missed (recall):\n  %s", strings.Join(falseNeg, "\n  "))
	}
	if precision < 0.9 {
		t.Errorf("precision %.3f below the 0.9 target", precision)
	}
}
