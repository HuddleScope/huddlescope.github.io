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
//   - the homepage overview lists each top-level section once, with its
//     exported state and story count (issue #394);
//   - no internal link of any rendered page points to a missing page.

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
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

// overviewItemRe extracts each homepage league overview entry: its
// competition ID, state, story count and link.
var overviewItemRe = regexp.MustCompile(`<li class="league-overview-item" data-league="([^"]*)" data-league-state="([^"]*)" data-league-stories="([^"]*)">\s*<a class="league-overview-link" href="([^"]*)"`)

// verifyLeagueOverview checks the homepage league overview (issue #394): it
// lists exactly the top-level sections of the candidate (those without a
// parent section, as in the primary navigation), each once, in index order,
// linking to its section route with the exported state and story count. A
// grouping (NCAA) is one entry; its subdivisions have none. It returns a
// failure reason, or "".
func verifyLeagueOverview(indexHTML string, candidate *domain.Snapshot) string {
	sections := map[string]bool{}
	for _, c := range candidate.Competitions {
		sections[c.ID] = c.Section
	}
	var want []domain.SnapshotCompetition
	for _, c := range candidate.Competitions {
		if c.Section && (c.Parent == "" || !sections[c.Parent]) {
			want = append(want, c)
		}
	}
	items := overviewItemRe.FindAllStringSubmatch(indexHTML, -1)
	got := make([]string, len(items))
	for i, m := range items {
		got[i] = m[1]
	}
	wantIDs := make([]string, len(want))
	for i, c := range want {
		wantIDs[i] = c.ID
	}
	if strings.Join(got, ",") != strings.Join(wantIDs, ",") {
		return fmt.Sprintf("homepage league overview lists [%s], want the top-level sections [%s]", strings.Join(got, ", "), strings.Join(wantIDs, ", "))
	}
	for i, c := range want {
		m := items[i]
		if m[2] != c.State || m[3] != strconv.Itoa(c.Stories) {
			return fmt.Sprintf("homepage league overview entry %q shows state %q with %s stories, want %q with %d", c.ID, m[2], m[3], c.State, c.Stories)
		}
		if !strings.HasSuffix(m[4], c.Path) {
			return fmt.Sprintf("homepage league overview entry %q links to %q, want its section %s", c.ID, m[4], c.Path)
		}
	}
	return ""
}
