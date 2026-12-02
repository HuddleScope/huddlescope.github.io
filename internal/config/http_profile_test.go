package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestSourcesHTTPProfile (#328): a source's `http:` block reaches the domain
// source; sources without one keep inheriting the global defaults.
func TestSourcesHTTPProfile(t *testing.T) {
	c := Config{UserAgent: "HuddleScope-global/1.0", FeedAccept: "application/atom+xml", SourcesFile: writeSources(t, `sources:
  - id: custom
    name: Custom
    url: https://custom.example/rss
    admission: strict
    http:
      user_agent: "HuddleScope/0.1 (+https://huddlescope.github.io; approved-crawler)"
      accept: application/rss+xml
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
	got := map[string]domain.HTTPProfile{}
	for _, s := range c.ToDomain() {
		got[s.ID] = s.HTTP
	}
	want := domain.HTTPProfile{UserAgent: "HuddleScope/0.1 (+https://huddlescope.github.io; approved-crawler)", Accept: "application/rss+xml"}
	if got["custom"] != want {
		t.Errorf("custom = %+v; want %+v", got["custom"], want)
	}
	if !got["plain"].IsZero() {
		t.Errorf("plain = %+v; want no override", got["plain"])
	}
	if d := c.HTTPDefaults(); d != (domain.HTTPProfile{UserAgent: "HuddleScope-global/1.0", Accept: "application/atom+xml"}) {
		t.Errorf("HTTPDefaults() = %+v", d)
	}
}

func TestSourcesHTTPProfile_Invalid(t *testing.T) {
	cases := map[string]string{
		"unsupported header": `
    http:
      cookie: session=1`,
		"authorization": `
    http:
      authorization: Bearer x`,
		"header injection": `
    http:
      user_agent: "HuddleScope\r\nX-Evil: 1"`,
		"browser impersonation": `
    http:
      user_agent: "Mozilla/5.0 (X11; Linux x86_64) Firefox/120.0"`,
		"bad accept": `
    http:
      accept: rss`,
		"not a mapping": `
    http: HuddleScope`,
	}
	for name, block := range cases {
		_, err := (&Config{SourcesFile: writeSources(t, `sources:
  - id: bad
    name: Bad
    url: https://bad.example/rss
    admission: strict`+block+"\n")}).loadSourcesFromYAML()
		if err == nil || !strings.Contains(err.Error(), "http") {
			t.Errorf("%s: loading must fail with an http error; got %v", name, err)
		}
	}

	src := Source{ID: "s", Name: "S", URL: "https://s.example/rss", HTTP: domain.HTTPProfile{Accept: "nope"}}
	if err := (Config{Sources: []Source{src}}).Validate(); err == nil || !strings.Contains(err.Error(), "http") {
		t.Errorf("Validate() must reject an invalid source http profile: %v", err)
	}
}

func TestGlobalHTTPDefaults_Validation(t *testing.T) {
	base := func() Config {
		cfg, err := Load("")
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	cfg := base()
	if cfg.UserAgent != domain.DefaultFeedUserAgent || cfg.FeedAccept != "" {
		t.Fatalf("defaults = %q / %q", cfg.UserAgent, cfg.FeedAccept)
	}
	if got := domain.ResolveHTTPProfile(cfg.HTTPDefaults()); got.Accept != domain.DefaultFeedAccept {
		t.Errorf("empty FeedAccept must resolve to the built-in Accept, got %q", got.Accept)
	}

	for name, mutate := range map[string]func(*Config){
		"browser user agent": func(c *Config) { c.UserAgent = "Mozilla/5.0 Chrome" },
		"user agent CRLF":    func(c *Config) { c.UserAgent = "a\r\nb" },
		"bad accept":         func(c *Config) { c.FeedAccept = "anything" },
	} {
		c := base()
		mutate(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: Validate() must fail", name)
		}
	}
}

func TestFeedAcceptFromEnv(t *testing.T) {
	t.Setenv("HSC_FEED_ACCEPT", "application/rss+xml")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.FeedAccept != "application/rss+xml" {
		t.Errorf("FeedAccept = %q", cfg.FeedAccept)
	}

	t.Setenv("HSC_FEED_ACCEPT", "")
	envFile := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(envFile, []byte("HSC_FEED_ACCEPT=application/atom+xml\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(envFile)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.FeedAccept != "application/atom+xml" {
		t.Errorf("FeedAccept from config file = %q", cfg.FeedAccept)
	}
}
