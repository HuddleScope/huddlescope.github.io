package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

func writeSourcesYAML(t *testing.T, body string) Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sources.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return Config{SourcesFile: path}
}

func TestSourcesYAML_HealthPolicy(t *testing.T) {
	cfg := writeSourcesYAML(t, `
health:
  window: 10
  backoff_after: 2
  backoff_base: 30m
  backoff_max: 6h
  repeated_not_modified: 4
  quiet_after: 48h
sources:
  - id: a
    name: A
    url: https://a.example/rss
    admission: strict
    category: national
    enabled: true
    backoff:
      after: 5
      max: 12h
  - id: b
    name: B
    url: https://b.example/rss
    admission: strict
    enabled: true
    backoff:
      after: 0
  - id: c
    name: C
    url: https://c.example/rss
    admission: strict
    enabled: true
`)
	sources, err := cfg.loadSourcesFromYAML()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Sources = sources

	global := cfg.SourceHealthPolicy()
	want := domain.SourceHealthPolicy{Window: 10, BackoffAfter: 2, BackoffBase: 30 * time.Minute, BackoffMax: 6 * time.Hour,
		RepeatedNotModified: 4, QuietAfter: 48 * time.Hour}
	if global != want {
		t.Fatalf("global policy = %+v, want %+v", global, want)
	}
	a := cfg.HealthPolicyFor("a")
	if a.BackoffAfter != 5 || a.BackoffBase != 30*time.Minute || a.BackoffMax != 12*time.Hour || a.Window != 10 {
		t.Fatalf("override for a = %+v", a)
	}
	if cfg.HealthPolicyFor("b").BackoffAfter != 0 {
		t.Fatal("backoff.after: 0 must disable backoff for b")
	}
	if cfg.HealthPolicyFor("c") != global || cfg.HealthPolicyFor("unknown") != global {
		t.Fatal("sources without override use the global policy")
	}
	if cfg.ToDomain()[0].Category != "national" {
		t.Fatalf("category must reach the domain source, got %q", cfg.ToDomain()[0].Category)
	}
}

func TestSourcesYAML_HealthDefaults(t *testing.T) {
	cfg := writeSourcesYAML(t, "sources:\n  - id: a\n    url: https://a.example/rss\n    admission: strict\n    enabled: true\n")
	sources, err := cfg.loadSourcesFromYAML()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Sources = sources
	if cfg.HealthPolicy != nil || cfg.HealthPolicyFor("a") != domain.DefaultSourceHealthPolicy() {
		t.Fatal("no health block means built-in defaults")
	}
	partial := writeSourcesYAML(t, "health:\n  quiet_after: 24h\nsources:\n  - id: a\n    url: https://a.example/rss\n    admission: strict\n")
	if _, err := partial.loadSourcesFromYAML(); err != nil {
		t.Fatal(err)
	}
	p := partial.SourceHealthPolicy()
	if p.QuietAfter != 24*time.Hour || p.BackoffAfter != domain.DefaultSourceHealthPolicy().BackoffAfter {
		t.Fatalf("partial block must keep other defaults: %+v", p)
	}
}

func TestSourcesYAML_HealthErrors(t *testing.T) {
	cases := map[string]string{
		"invalid duration":        "health:\n  backoff_base: soon\nsources:\n  - id: a\n    url: https://a.example/rss\n    admission: strict\n",
		"invalid max":             "health:\n  backoff_max: x\nsources:\n  - id: a\n    url: https://a.example/rss\n    admission: strict\n",
		"invalid quiet":           "health:\n  quiet_after: x\nsources:\n  - id: a\n    url: https://a.example/rss\n    admission: strict\n",
		"invalid policy":          "health:\n  window: 0\nsources:\n  - id: a\n    url: https://a.example/rss\n    admission: strict\n",
		"source backoff duration": "sources:\n  - id: a\n    url: https://a.example/rss\n    admission: strict\n    backoff:\n      base: never\n",
		"source backoff max":      "sources:\n  - id: a\n    url: https://a.example/rss\n    admission: strict\n    backoff:\n      max: never\n",
		"source backoff invalid":  "sources:\n  - id: a\n    url: https://a.example/rss\n    admission: strict\n    backoff:\n      base: 2h\n      max: 1h\n",
	}
	for name, body := range cases {
		cfg := writeSourcesYAML(t, body)
		_, err := cfg.loadSourcesFromYAML()
		if err == nil {
			t.Errorf("%s: expected an error", name)
			continue
		}
		if name == "source backoff invalid" && !strings.Contains(err.Error(), "source a backoff") {
			t.Errorf("%s: error should name the source, got %v", name, err)
		}
	}
}
