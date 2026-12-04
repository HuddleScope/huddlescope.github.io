package config

import (
	"os"
	"path/filepath"
	"testing"
)

// committedCompetitionConfig loads the committed leagues, teams, NFL
// relevance and competition rulesets.
func committedCompetitionConfig(t *testing.T) Config {
	t.Helper()
	conf := filepath.Join("..", "..", "conf")
	c := Config{
		LeaguesFile:          filepath.Join(conf, "leagues.yaml"),
		TeamsFile:            filepath.Join(conf, "teams.yaml"),
		RelevanceFile:        filepath.Join(conf, "nfl_relevance.yaml"),
		CompetitionRulesFile: filepath.Join(conf, "competition_rules.yaml"),
	}
	for _, step := range []func() error{c.parseLeagues, c.parseTeams, c.parseRelevance} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

// TestParseCompetitionRules (#309): the committed ruleset loads against the
// committed registry and teams; a missing file, registry or relevance ruleset
// leaves the NFL relevance gate alone; an invalid ruleset fails loading.
func TestParseCompetitionRules(t *testing.T) {
	c := committedCompetitionConfig(t)
	if err := c.parseCompetitionRules(); err != nil {
		t.Fatalf("committed ruleset must load: %v", err)
	}
	if c.CompetitionRules == nil || c.CompetitionRules.Version == "" || c.CompetitionRules.RelevanceLeague != "nfl" {
		t.Fatalf("CompetitionRules = %+v", c.CompetitionRules)
	}
	cl, err := c.CompetitionClassifier()
	if err != nil || cl == nil || cl.Version() != c.CompetitionRules.Version || cl.CatalogDigest() == "" {
		t.Fatalf("CompetitionClassifier() = %v, %v", cl, err)
	}

	missing := committedCompetitionConfig(t)
	missing.CompetitionRulesFile = filepath.Join(t.TempDir(), "missing.yaml")
	if err := missing.parseCompetitionRules(); err != nil {
		t.Errorf("a missing competition rules file must be allowed: %v", err)
	}
	if cl, err := missing.CompetitionClassifier(); missing.CompetitionRules != nil || cl != nil || err != nil {
		t.Errorf("missing file must leave no classifier: %v %v", cl, err)
	}

	legacy := committedCompetitionConfig(t)
	legacy.Competitions = nil
	if err := legacy.parseCompetitionRules(); err != nil || legacy.CompetitionRules != nil {
		t.Errorf("without a registry the ruleset is not used: %+v, %v", legacy.CompetitionRules, err)
	}

	for name, body := range map[string]string{
		"malformed":        "version: [unclosed",
		"unknown field":    "version: \"1\"\nrelevance_league: nfl\nleague: cfl\n",
		"no version":       "relevance_league: nfl\n",
		"unknown league":   "version: \"1\"\nrelevance_league: nfl\ncompetitions:\n  - id: xfl\n    terms: [xfl]\n",
		"nfl term claimed": "version: \"1\"\nrelevance_league: nfl\ncompetitions:\n  - id: cfl\n    terms: [super bowl]\n",
	} {
		path := filepath.Join(t.TempDir(), "competition_rules.yaml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		bad := committedCompetitionConfig(t)
		bad.CompetitionRulesFile = path
		if err := bad.parseCompetitionRules(); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}
