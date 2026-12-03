package snapshot

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// ReadStoryPages reads the generated story pages of a Hugo content
// directory (issue #343): for each page, its article URLs, teams (the team
// listing taxonomy) and evidence state, so `export audit` can check that
// homepage cards, story pages and team listings agree. Hand-written pages
// (without the generator marker) are skipped. Malformed front matter is an
// error: a page the audit cannot read is not a page it can vouch for.
func ReadStoryPages(dir string) ([]domain.StoryPageView, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read story pages: %w", err)
	}
	pages := []domain.StoryPageView{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		data, err := os.ReadFile(path) // #nosec G304 -- files of the operator-chosen content directory
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		if !hasGeneratorMarker(data) {
			continue
		}
		page, err := parseStoryPage(e.Name(), data)
		if err != nil {
			return nil, err
		}
		pages = append(pages, page)
	}
	sort.Slice(pages, func(i, j int) bool { return pages[i].Path < pages[j].Path })
	return pages, nil
}

func parseStoryPage(name string, data []byte) (domain.StoryPageView, error) {
	text := strings.TrimPrefix(string(data), "---\n")
	end := strings.Index(text, "\n---")
	if end < 0 {
		return domain.StoryPageView{}, fmt.Errorf("%s: unterminated front matter", name)
	}
	var fm struct {
		Teams    []string `yaml:"teams"`
		Evidence string   `yaml:"evidence"`
		Articles []struct {
			SourceURL string `yaml:"sourceURL"`
		} `yaml:"articles"`
	}
	if err := yaml.Unmarshal([]byte(text[:end]), &fm); err != nil {
		return domain.StoryPageView{}, fmt.Errorf("%s: front matter: %w", name, err)
	}
	page := domain.StoryPageView{Path: name, Teams: fm.Teams, Evidence: fm.Evidence, URLs: []string{}}
	for _, a := range fm.Articles {
		if u := strings.TrimSpace(a.SourceURL); u != "" {
			page.URLs = append(page.URLs, u)
		}
	}
	return page, nil
}
