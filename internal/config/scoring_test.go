package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

func writeScoring(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "scoring.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestParseScoring (#28): conf/scoring.yaml overrides only the knobs it
// names; a missing or empty file keeps the defaults.
func TestParseScoring(t *testing.T) {
	c := Config{ScoringFile: writeScoring(t, `
weights: {freshness: 0.5, source_diversity: 0.3, importance: 0.1, momentum: 0.1}
freshness_half_life: 6h
max_reports_per_origin: 3
topic_repeat_penalty: 0.2
evidence_multipliers: {unverified: 0.7}
`)}
	if err := c.parseScoring(); err != nil {
		t.Fatalf("parseScoring: %v", err)
	}
	want := domain.DefaultScorePolicy()
	want.FreshnessWeight, want.ImportanceWeight = 0.5, 0.1
	want.FreshnessHalfLife = 6 * time.Hour
	want.MaxReportsPerOrigin = 3
	want.TopicRepeatPenalty = 0.2
	want.EvidenceMultiplierUnverified = 0.7
	if !reflect.DeepEqual(c.Scoring, want) {
		t.Errorf("Scoring = %+v\nwant %+v", c.Scoring, want)
	}

	for name, path := range map[string]string{
		"missing": filepath.Join(t.TempDir(), "missing.yaml"),
		"empty":   writeScoring(t, ""),
	} {
		c := Config{ScoringFile: path}
		if err := c.parseScoring(); err != nil {
			t.Errorf("%s file: %v", name, err)
		}
		if !reflect.DeepEqual(c.Scoring, domain.DefaultScorePolicy()) {
			t.Errorf("%s file: Scoring = %+v; want defaults", name, c.Scoring)
		}
	}
}

// TestParseScoring_Invalid (#28): a typo or an invalid value fails instead of
// ranking with an unintended policy.
func TestParseScoring_Invalid(t *testing.T) {
	for name, body := range map[string]string{
		"unknown key":       "topic_penalty: 0.2\n",
		"weights not 1":     "weights: {freshness: 0.9}\n",
		"bad duration":      "momentum_window: soon\n",
		"zero half-life":    "freshness_half_life: 0s\n",
		"penalty of 1":      "outlet_repeat_penalty: 1\n",
		"evidence bonus":    "evidence_multipliers: {confirmed: 1.5}\n",
		"negative per-orig": "max_reports_per_origin: -1\n",
		"malformed":         "weights: [\n",
	} {
		c := Config{ScoringFile: writeScoring(t, body)}
		err := c.parseScoring()
		if err == nil {
			t.Errorf("%s: expected an error", name)
			continue
		}
		if !strings.Contains(err.Error(), "scoring file") {
			t.Errorf("%s: error %q does not name the scoring file", name, err)
		}
	}
	dir := t.TempDir()
	c := Config{ScoringFile: dir}
	if err := c.parseScoring(); err == nil {
		t.Error("an unreadable scoring path must be an error")
	}
}

// TestRepoScoringFile (#28): the committed conf/scoring.yaml is valid and
// documents exactly the built-in defaults, so the docs table stays true.
func TestRepoScoringFile(t *testing.T) {
	c := Config{ScoringFile: filepath.Join("..", "..", "conf", "scoring.yaml")}
	if err := c.parseScoring(); err != nil {
		t.Fatalf("conf/scoring.yaml: %v", err)
	}
	if !reflect.DeepEqual(c.Scoring, domain.DefaultScorePolicy()) {
		t.Errorf("conf/scoring.yaml = %+v\nwant the defaults %+v", c.Scoring, domain.DefaultScorePolicy())
	}
}

// TestLoadScoringFileEnv (#28): HSC_SCORING_FILE selects the file.
func TestLoadScoringFileEnv(t *testing.T) {
	path := writeScoring(t, "topic_repeat_penalty: 0.3\n")
	t.Setenv("HSC_SCORING_FILE", path)
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ScoringFile != path || cfg.Scoring.TopicRepeatPenalty != 0.3 {
		t.Errorf("ScoringFile = %q, TopicRepeatPenalty = %v", cfg.ScoringFile, cfg.Scoring.TopicRepeatPenalty)
	}
}
