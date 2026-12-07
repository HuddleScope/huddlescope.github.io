package config

import (
	"os"
	"path/filepath"
	"testing"
)

// Tests for the sources-directory loader (issue #400): every *.yaml file in
// the configured directory is loaded and the sources merged; at most one
// file may define the global health block; duplicate ids and duplicate
// endpoints are detected across files.

func writeSourcesDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return dir
}

func TestLoadSourcesFromYAML_DirectoryMergesFiles(t *testing.T) {
	dir := writeSourcesDir(t, map[string]string{
		"a-nfl.yaml":  "sources:\n  - id: first\n    url: https://a.example/rss\n    admission: strict\n",
		"b-cfl.yaml":  "sources:\n  - id: second\n    url: https://b.example/rss\n    admission: strict\n",
		"health.yaml": "health:\n  window: 5\n",
		"notes.md":    "not a yaml file, must be ignored\n",
		"sub.yaml":    "sources:\n  - id: third\n    url: https://c.example/rss\n    admission: strict\n",
	})
	c := Config{SourcesFile: dir}
	sources, err := c.loadSourcesFromYAML()
	if err != nil {
		t.Fatalf("loadSourcesFromYAML() = %v, want nil", err)
	}
	if len(sources) != 3 {
		t.Fatalf("len(sources) = %d, want 3 (merged across files)", len(sources))
	}
	ids := map[string]bool{}
	for _, s := range sources {
		ids[s.ID] = true
	}
	for _, want := range []string{"first", "second", "third"} {
		if !ids[want] {
			t.Errorf("source %q missing from merged registry %v", want, ids)
		}
	}
	if c.HealthPolicy == nil || c.HealthPolicy.Window != 5 {
		t.Errorf("HealthPolicy = %+v, want window 5 from health.yaml", c.HealthPolicy)
	}
}

func TestLoadSourcesFromYAML_DuplicateIDAcrossFiles(t *testing.T) {
	dir := writeSourcesDir(t, map[string]string{
		"a.yaml": "sources:\n  - id: same\n    url: https://a.example/rss\n    admission: strict\n",
		"b.yaml": "sources:\n  - id: same\n    url: https://b.example/rss\n    admission: strict\n",
	})
	c := Config{SourcesFile: dir}
	if _, err := c.loadSourcesFromYAML(); err == nil {
		t.Fatal("loadSourcesFromYAML() = nil, want duplicate source ID error across files")
	} else if !contains(err.Error(), "duplicate source ID") {
		t.Errorf("error = %q, want mention of duplicate source ID", err.Error())
	}
}

func TestLoadSourcesFromYAML_DuplicateEndpointAcrossFiles(t *testing.T) {
	dir := writeSourcesDir(t, map[string]string{
		"a.yaml": "sources:\n  - id: first\n    url: https://a.example/rss\n    admission: strict\n",
		"b.yaml": "sources:\n  - id: second\n    url: https://a.example/rss/\n    admission: strict\n",
	})
	c := Config{SourcesFile: dir}
	if _, err := c.loadSourcesFromYAML(); err == nil {
		t.Fatal("loadSourcesFromYAML() = nil, want duplicate endpoint error across files")
	}
}

func TestLoadSourcesFromYAML_HealthInMultipleFiles(t *testing.T) {
	dir := writeSourcesDir(t, map[string]string{
		"a.yaml": "health:\n  window: 5\n",
		"b.yaml": "health:\n  window: 7\n",
	})
	c := Config{SourcesFile: dir}
	if _, err := c.loadSourcesFromYAML(); err == nil {
		t.Fatal("loadSourcesFromYAML() = nil, want error: health block defined in multiple files")
	}
}

func TestLoadSourcesFromYAML_DirectoryErrorNamesFile(t *testing.T) {
	dir := writeSourcesDir(t, map[string]string{
		"a.yaml": "sources:\n  - id: bad\n    url: ftp://a.example/rss\n    admission: strict\n",
	})
	c := Config{SourcesFile: dir}
	_, err := c.loadSourcesFromYAML()
	if err == nil {
		t.Fatal("loadSourcesFromYAML() = nil, want URL scheme error")
	}
	if !contains(err.Error(), "a.yaml") {
		t.Errorf("error = %q, want it to name the failing file a.yaml", err.Error())
	}
}

func TestLoadSourcesFromYAML_SingleFileStillWorks(t *testing.T) {
	// Legacy layout: a single YAML file keeps working unchanged.
	path := filepath.Join(t.TempDir(), "sources.yaml")
	content := "health:\n  window: 9\nsources:\n  - id: only\n    url: https://x.example/rss\n    admission: strict\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	c := Config{SourcesFile: path}
	sources, err := c.loadSourcesFromYAML()
	if err != nil {
		t.Fatalf("loadSourcesFromYAML() = %v, want nil", err)
	}
	if len(sources) != 1 || sources[0].ID != "only" {
		t.Fatalf("sources = %+v, want the single file's source", sources)
	}
	if c.HealthPolicy == nil || c.HealthPolicy.Window != 9 {
		t.Errorf("HealthPolicy = %+v, want window 9", c.HealthPolicy)
	}
}

func TestLoadSourcesFromYAML_MissingDirectoryYieldsNoSources(t *testing.T) {
	c := Config{SourcesFile: filepath.Join(t.TempDir(), "does-not-exist")}
	sources, err := c.loadSourcesFromYAML()
	if err != nil {
		t.Fatalf("loadSourcesFromYAML() = %v, want nil for a missing path", err)
	}
	if sources != nil {
		t.Fatalf("sources = %v, want nil", sources)
	}
}
