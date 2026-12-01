package config

import (
	"os"
	"path/filepath"
	"testing"
)

func writeRelevance(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "nfl_relevance.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestParseRelevance (#177): the committed ruleset loads against the
// committed teams; a missing file leaves the gate closed (nil ruleset) and an
// invalid ruleset fails configuration loading.
func TestParseRelevance(t *testing.T) {
	c := Config{RelevanceFile: filepath.Join("..", "..", "conf", "nfl_relevance.yaml"), TeamsFile: filepath.Join("..", "..", "conf", "teams.yaml")}
	if err := c.parseTeams(); err != nil {
		t.Fatal(err)
	}
	if err := c.parseRelevance(); err != nil {
		t.Fatalf("committed ruleset must load: %v", err)
	}
	if c.Relevance == nil || c.Relevance.Version == "" {
		t.Fatalf("Relevance = %+v", c.Relevance)
	}
	cl, err := c.RelevanceClassifier()
	if err != nil || cl == nil || cl.Version() != c.Relevance.Version {
		t.Fatalf("RelevanceClassifier() = %v, %v", cl, err)
	}

	missing := Config{RelevanceFile: filepath.Join(t.TempDir(), "missing.yaml")}
	if err := missing.parseRelevance(); err != nil {
		t.Errorf("a missing relevance file must be allowed: %v", err)
	}
	if cl, err := missing.RelevanceClassifier(); missing.Relevance != nil || cl != nil || err != nil {
		t.Errorf("missing file must leave no classifier: %v %v", cl, err)
	}

	for name, body := range map[string]string{
		"malformed":     "version: [unclosed",
		"no version":    "nfl_terms: [nfl]\n",
		"no nfl terms":  "version: \"1\"\n",
		"unknown field": "version: \"1\"\nnfl_terms: [nfl]\nnfl_term: [oops]\n",
		"overlap":       "version: \"1\"\nnfl_terms: [nfl]\nnon_nfl_terms: [NFL]\n",
	} {
		if err := (&Config{RelevanceFile: writeRelevance(t, body)}).parseRelevance(); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

// TestSourcesVerificationRequiresNFLFilter (#177): the sources.yaml
// verification value requires_nfl_filter reaches the domain source.
func TestSourcesVerificationRequiresNFLFilter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sources.yaml")
	body := `sources:
  - id: mixed
    name: Mixed
    url: https://mixed.example/rss
    category: national
    verification: requires_nfl_filter
  - id: plain
    name: Plain
    url: https://plain.example/rss
    category: national
    verification: confirmed_xml
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	c := Config{SourcesFile: path}
	sources, err := c.loadSourcesFromYAML()
	if err != nil {
		t.Fatal(err)
	}
	c.Sources = sources
	got := map[string]bool{}
	for _, s := range c.ToDomain() {
		got[s.ID] = s.NFLGated()
	}
	if !got["mixed"] || got["plain"] {
		t.Errorf("NFLGated = %v; want mixed gated, plain not", got)
	}
}

// TestCommittedAllSportsSourcesAreGated (#177): every committed mixed-sport
// source is behind the gate.
func TestCommittedAllSportsSourcesAreGated(t *testing.T) {
	c := Config{SourcesFile: filepath.Join("..", "..", "conf", "sources.yaml")}
	sources, err := c.loadSourcesFromYAML()
	if err != nil {
		t.Fatal(err)
	}
	c.Sources = sources
	n := 0
	for _, s := range c.ToDomain() {
		if s.Category == "all-sports" {
			n++
			if !s.NFLGated() {
				t.Errorf("all-sports source %s is not behind the NFL gate", s.ID)
			}
		}
	}
	if n == 0 {
		t.Skip("no all-sports sources configured")
	}
}
