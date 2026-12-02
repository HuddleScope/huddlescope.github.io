package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeSources(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sources.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestSourcesPollIntervalAndMaxEntries (#175): poll_interval and max_entries
// reach the domain source; omitted, they keep the poll-every-run, keep-every-
// item behavior.
func TestSourcesPollIntervalAndMaxEntries(t *testing.T) {
	c := Config{SourcesFile: writeSources(t, `sources:
  - id: broad
    name: Broad
    url: https://broad.example/rss
    admission: strict
    category: all-sports
    poll_interval: 90m
    max_entries: 150
  - id: plain
    name: Plain
    url: https://plain.example/rss
    admission: strict
`)}
	sources, err := c.loadSourcesFromYAML()
	if err != nil {
		t.Fatal(err)
	}
	c.Sources = sources
	got := map[string][2]any{}
	for _, s := range c.ToDomain() {
		got[s.ID] = [2]any{s.PollInterval, s.MaxEntries}
	}
	if got["broad"] != [2]any{90 * time.Minute, 150} {
		t.Errorf("broad = %v; want 90m, 150", got["broad"])
	}
	if got["plain"] != [2]any{time.Duration(0), 0} {
		t.Errorf("plain = %v; want 0, 0", got["plain"])
	}
}

func TestSourcesPollIntervalAndMaxEntries_Invalid(t *testing.T) {
	if _, err := (&Config{SourcesFile: writeSources(t, `sources:
  - id: bad
    name: Bad
    url: https://bad.example/rss
    admission: strict
    poll_interval: hourly
`)}).loadSourcesFromYAML(); err == nil || !strings.Contains(err.Error(), "poll_interval") {
		t.Errorf("an unparseable poll_interval must fail loading: %v", err)
	}

	for name, src := range map[string]Source{
		"negative interval": {PollInterval: -time.Minute},
		"interval too long": {PollInterval: MaxPollInterval + time.Minute},
		"negative entries":  {MaxEntries: -1},
	} {
		src.ID, src.Name, src.URL = "s", "S", "https://s.example/rss"
		err := Config{Sources: []Source{src}}.Validate()
		if err == nil || (!strings.Contains(err.Error(), "poll_interval") && !strings.Contains(err.Error(), "max_entries")) {
			t.Errorf("%s: Validate() = %v; want a poll_interval/max_entries error", name, err)
		}
	}
}

// TestRepoMixedSportSourcesAreBounded (#175, FEEDS-08): every mixed-sport
// source registered with verification: requires_nfl_filter in the committed
// conf/sources.yaml is an all-sports source, is not
// described as an NFL-only feed, is polled at a measured interval and keeps a
// bounded number of items per fetch.
func TestRepoMixedSportSourcesAreBounded(t *testing.T) {
	c := Config{SourcesFile: filepath.Join("..", "..", "conf", "sources.yaml")}
	sources, err := c.loadSourcesFromYAML()
	if err != nil {
		t.Fatalf("conf/sources.yaml: %v", err)
	}
	c.Sources = sources
	mixed := 0
	for _, s := range c.ToDomain() {
		if !s.RequiresNFLFilter {
			continue
		}
		mixed++
		if s.Category != "all-sports" {
			t.Errorf("%s: gated source has category %q; want all-sports", s.ID, s.Category)
		}
		if strings.Contains(strings.ToUpper(s.Name), "NFL") || !strings.Contains(strings.ToLower(s.Name), "all sports") {
			t.Errorf("%s: name %q must describe a mixed-sport feed, not an NFL-only one", s.ID, s.Name)
		}
		if s.PollInterval <= 0 || s.PollInterval > MaxPollInterval || s.MaxEntries <= 0 {
			t.Errorf("%s: poll_interval=%s max_entries=%d; a mixed-sport feed needs both", s.ID, s.PollInterval, s.MaxEntries)
		}
		if strings.TrimSpace(s.Publication) == "" || strings.TrimSpace(s.License) == "" {
			t.Errorf("%s: needs a publication label and license notes", s.ID)
		}
	}
	if mixed < 4 {
		t.Fatalf("found %d mixed-sport sources in conf/sources.yaml; want at least the 4 FEEDS-08 publishers", mixed)
	}
}
