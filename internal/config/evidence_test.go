package config

import (
	"os"
	"path/filepath"
	"testing"
)

// TestParseEvidence (#340): the committed evidence ruleset loads against
// the committed teams; a missing file leaves no classifier (every story's
// evidence is unknown) and an invalid ruleset fails configuration loading.
func TestParseEvidence(t *testing.T) {
	c := Config{EvidenceFile: filepath.Join("..", "..", "conf", "evidence.yaml"), TeamsFile: filepath.Join("..", "..", "conf", "teams.yaml")}
	if err := c.parseTeams(); err != nil {
		t.Fatal(err)
	}
	if err := c.parseEvidence(); err != nil {
		t.Fatalf("committed ruleset must load: %v", err)
	}
	if c.Evidence == nil || c.Evidence.Version == "" {
		t.Fatalf("Evidence = %+v", c.Evidence)
	}
	cl, err := c.EvidenceClassifier()
	if err != nil || cl == nil || cl.Version() != c.Evidence.Version {
		t.Fatalf("EvidenceClassifier() = %v, %v", cl, err)
	}

	missing := Config{EvidenceFile: filepath.Join(t.TempDir(), "missing.yaml")}
	if err := missing.parseEvidence(); err != nil {
		t.Errorf("a missing evidence file must be allowed: %v", err)
	}
	if cl, err := missing.EvidenceClassifier(); missing.Evidence != nil || cl != nil || err != nil {
		t.Errorf("missing file must leave no classifier: %v %v", cl, err)
	}
	if err := (&Config{EvidenceFile: t.TempDir()}).parseEvidence(); err == nil {
		t.Error("an unreadable evidence file must fail")
	}

	for name, body := range map[string]string{
		"malformed":     "version: [unclosed",
		"no version":    "speculation_terms: [rumor]\n",
		"unknown field": "version: \"1\"\nspeculation_term: [rumor]\n",
		"overlap":       "version: \"1\"\nspeculation_terms: [rumor]\nhedge_terms: [Rumor]\n",
	} {
		path := filepath.Join(t.TempDir(), "evidence.yaml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := (&Config{EvidenceFile: path}).parseEvidence(); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

// TestEvidenceFileEnvOverride: HSC_EVIDENCE_FILE selects the ruleset.
func TestEvidenceFileEnvOverride(t *testing.T) {
	path := filepath.Join(t.TempDir(), "custom-evidence.yaml")
	t.Setenv("HSC_EVIDENCE_FILE", path)
	cfg, err := LoadWith("", Overrides{})
	if err != nil {
		t.Fatalf("LoadWith() error = %v", err)
	}
	if cfg.EvidenceFile != path || cfg.Evidence != nil {
		t.Fatalf("EvidenceFile = %q, Evidence = %v", cfg.EvidenceFile, cfg.Evidence)
	}
}
