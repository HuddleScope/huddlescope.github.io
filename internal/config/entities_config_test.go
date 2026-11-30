package config

import (
	"os"
	"path/filepath"
	"testing"
)

// TestParseEntities (#264): conf/entities.yaml tunes people extraction; a
// missing file is allowed, a malformed one is an error.
func TestParseEntities(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "entities.yaml")
	if err := os.WriteFile(path, []byte("people:\n  min_sources: 3\n  role_prefixes: [QB]\n  stopwords: [Week]\n  blocked_names: [Sky Sports]\n  aliases:\n    Pat Mahomes: Patrick Mahomes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := Config{EntitiesFile: path}
	if err := c.parseEntities(); err != nil {
		t.Fatalf("parseEntities: %v", err)
	}
	if c.People.MinSources != 3 || len(c.People.RolePrefixes) != 1 || c.People.Aliases["Pat Mahomes"] != "Patrick Mahomes" {
		t.Errorf("People = %+v", c.People)
	}

	missing := Config{EntitiesFile: filepath.Join(dir, "missing.yaml")}
	if err := missing.parseEntities(); err != nil {
		t.Errorf("a missing entities file must be allowed: %v", err)
	}

	bad := filepath.Join(dir, "bad.yaml")
	_ = os.WriteFile(bad, []byte("people: [unclosed"), 0o600)
	if err := (&Config{EntitiesFile: bad}).parseEntities(); err == nil {
		t.Error("a malformed entities file must be an error")
	}
	neg := filepath.Join(dir, "neg.yaml")
	_ = os.WriteFile(neg, []byte("people:\n  min_sources: -1\n"), 0o600)
	if err := (&Config{EntitiesFile: neg}).parseEntities(); err == nil {
		t.Error("negative min_sources must be an error")
	}
}

// TestRepoEntitiesFileParses (#264): the committed conf/entities.yaml is valid.
func TestRepoEntitiesFileParses(t *testing.T) {
	c := Config{EntitiesFile: filepath.Join("..", "..", "conf", "entities.yaml")}
	if err := c.parseEntities(); err != nil {
		t.Fatalf("conf/entities.yaml: %v", err)
	}
	if c.People.MinSources < 1 || len(c.People.Stopwords) == 0 || len(c.People.RolePrefixes) == 0 {
		t.Errorf("conf/entities.yaml looks empty: %+v", c.People)
	}
}
