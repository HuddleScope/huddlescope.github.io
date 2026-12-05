package application

// Rendered-site checks of the league sections (issue #313 / ML-08).
//
// The publish gate compares JSON; these checks prove the rendered site
// agrees with it before any Pages upload:
//
//   - every competition the candidate gives a section has its page at the
//     exported route;
//   - a section page lists only the stories of that section: every story
//     card carries data-story="<id>", and an ID outside the section's
//     story list is an out-of-league card;
//   - a section with stories renders at least one card;
//   - no internal link of any rendered page points to a missing page.

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// storyCardIDRe extracts the story ID of each homepage-style story card.
var storyCardIDRe = regexp.MustCompile(`<article class="story-card[^"]*"[^>]*\sdata-story="([^"]*)"`)

// maxReportedLinks bounds the broken links named in a failure reason.
const maxReportedLinks = 10

// verifyLeagueSections checks the section page of every competition the
// candidate gives one. It returns a failure reason, or "".
func verifyLeagueSections(publicDir string, candidate *domain.Snapshot) string {
	sections := make(map[string]map[string]bool, len(candidate.Leagues))
	for _, l := range candidate.Leagues {
		ids := make(map[string]bool, len(l.Stories))
		for _, id := range l.Stories {
			ids[id] = true
		}
		sections[l.ID] = ids
	}
	for _, c := range candidate.Competitions {
		if !c.Section {
			continue
		}
		rel := strings.Trim(c.Path, "/")
		if rel == "" || strings.Contains(rel, "..") {
			return fmt.Sprintf("competition %q has an unusable path %q", c.ID, c.Path)
		}
		page := filepath.Join(publicDir, filepath.FromSlash(rel), "index.html")
		data, err := os.ReadFile(page) // #nosec G304: page is publicDir + a validated competition route
		if err != nil {
			return fmt.Sprintf("league section %q page %s is missing", c.ID, c.Path)
		}
		cards := storyCardIDRe.FindAllStringSubmatch(string(data), -1)
		for _, m := range cards {
			if !sections[c.ID][m[1]] {
				return fmt.Sprintf("league section %q page lists story %q, which is not in the section (out-of-league card)", c.ID, m[1])
			}
		}
		if c.Stories > 0 && len(cards) == 0 {
			return fmt.Sprintf("league section %q has %d stories but its page renders no story card", c.ID, c.Stories)
		}
	}
	return ""
}

// brokenInternalLinks scans every rendered HTML page under publicDir for
// anchors to the site itself (under base, the site's base path) and returns
// the sorted distinct links whose target was not rendered: a directory
// route needs its index.html, a file route the file.
func brokenInternalLinks(publicDir, base string) ([]string, error) {
	broken := map[string]bool{}
	err := filepath.WalkDir(publicDir, func(p string, d os.DirEntry, err error) error { //nolint:gosec // publicDir is operator-provided
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".html") {
			return nil
		}
		data, rerr := os.ReadFile(p) // #nosec G304 G122: p comes from WalkDir of the rendered-site dir
		if rerr != nil {
			return rerr
		}
		for _, m := range anchorHrefRe.FindAllStringSubmatch(string(data), -1) {
			href := m[1]
			if i := strings.IndexAny(href, "?#"); i >= 0 {
				href = href[:i]
			}
			if !strings.HasPrefix(href, "/") || strings.HasPrefix(href, "//") || broken[href] {
				continue
			}
			rel, ok := strings.CutPrefix(href, base)
			if !ok {
				if href+"/" == base {
					continue // the site root without its trailing slash
				}
				broken[href] = true // outside the site's base path
				continue
			}
			if !renderedTarget(publicDir, rel) {
				broken[href] = true
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan rendered links: %w", err)
	}
	out := make([]string, 0, len(broken))
	for href := range broken {
		out = append(out, href)
	}
	sort.Strings(out)
	return out, nil
}

// renderedTarget reports whether the site-relative route rel was rendered
// under publicDir.
func renderedTarget(publicDir, rel string) bool {
	clean := path.Clean("/" + rel)
	if strings.Contains(clean, "..") {
		return false
	}
	target := filepath.Join(publicDir, filepath.FromSlash(clean))
	if rel == "" || strings.HasSuffix(rel, "/") {
		target = filepath.Join(target, "index.html")
	}
	info, err := os.Stat(target) // #nosec G304 G703: target is publicDir + a cleaned site-relative route
	if err != nil {
		return false
	}
	if info.IsDir() {
		_, err = os.Stat(filepath.Join(target, "index.html")) // #nosec G304 G703: target is publicDir + a cleaned site-relative route
		return err == nil
	}
	return true
}
