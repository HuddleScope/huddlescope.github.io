package config

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var slugLike = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// TestRepoSourcesHaveReadablePublisherLabels (#148): every source in the
// committed conf/sources.yaml has a reader-facing publisher label. Cards show
// it as-is, so it must not be the feed slug, carry a doubled space left by
// stripped punctuation, or a feed suffix such as " official".
func TestRepoSourcesHaveReadablePublisherLabels(t *testing.T) {
	c := Config{SourcesFile: filepath.Join("..", "..", "conf", "sources.yaml")}
	sources, err := c.loadSourcesFromYAML()
	if err != nil {
		t.Fatalf("conf/sources.yaml: %v", err)
	}
	if len(sources) == 0 {
		t.Fatal("conf/sources.yaml has no sources")
	}
	for _, s := range sources {
		label := s.Publication
		if label == "" {
			label = s.Name
		}
		switch {
		case strings.TrimSpace(label) == "":
			t.Errorf("source %s has no publisher label", s.ID)
		case label == s.ID || slugLike.MatchString(label):
			t.Errorf("source %s label %q looks like a feed slug", s.ID, label)
		case strings.Contains(label, "  "):
			t.Errorf("source %s label %q has a doubled space", s.ID, label)
		case strings.HasSuffix(strings.ToLower(label), " official"):
			t.Errorf("source %s label %q carries a feed suffix", s.ID, label)
		}
	}
}

// TestRepoEntitiesHeadlines (#148): the headlines section of the committed
// conf/entities.yaml loads and re-cases a lowercase headline.
func TestRepoEntitiesHeadlines(t *testing.T) {
	c := Config{EntitiesFile: filepath.Join("..", "..", "conf", "entities.yaml")}
	if err := c.parseEntities(); err != nil {
		t.Fatalf("conf/entities.yaml: %v", err)
	}
	if len(c.Headlines.Acronyms) == 0 || len(c.Headlines.SmallWords) == 0 {
		t.Fatalf("conf/entities.yaml headlines section looks empty: %+v", c.Headlines)
	}
	got := c.HeadlineCaser().Clean("the nfl's mvp race and the afc qb picture")
	if want := "The NFL's MVP Race and the AFC QB Picture"; got != want {
		t.Errorf("Clean = %q; want %q", got, want)
	}
}
