// Package application: rendered-site verification (issue #250 / PUB-04).
//
// ValidateRenderedSite checks the rendered Hugo output (web/public/index.html)
// against the candidate snapshot BEFORE any Pages upload. The publish gate
// compares JSON exports; this function compares the rendered HTML, so a build
// that renders a skeleton/zero-story homepage from a valid JSON export (the
// #229 failure mode) is caught by the rendered artifact itself.
//
// Verification anchors are bound to the candidate/manifest, not to pixel-
// stable markup:
//
//   - story cards: each homepage story renders as <article class="story-card...">
//   - freshness:   the home "Data as of" note carries
//     <time datetime="{{ .generatedAt }}">, so the rendered freshness label
//     must equal the candidate generatedAt
//   - demo leakage: snapshot.DemoMarkers must not appear in any rendered HTML
package application

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshot"
)

// HomepageStoryCards is the default number of story cards the homepage
// renders at most (featured + ranked in [params.homepage] of web/hugo.toml).
// The homepage is a top-N view, so the verifier expects
// min(stories, capacity) cards (issue #272). Since issue #267 the limits are
// configuration: the homepage declares its capacity as data-home-cards="N"
// and the verifier uses that; this default applies only when the attribute
// is missing. A contract test keeps it in sync with hugo.toml.
const HomepageStoryCards = 21

// homeCardsRe extracts the card capacity the homepage declares (issue #267).
var homeCardsRe = regexp.MustCompile(`data-home-cards="(\d+)"`)

// homepageCapacity returns the story-card capacity declared by the rendered
// homepage, or HomepageStoryCards when it is absent or not positive.
func homepageCapacity(indexHTML string) int {
	if m := homeCardsRe.FindStringSubmatch(indexHTML); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			return n
		}
	}
	return HomepageStoryCards
}

// VerifyResult carries the rendered-site verification outcome for the CLI and
// the diagnostic report. Pass=true means the rendered output may be uploaded
// to Pages.
type VerifyResult struct {
	Pass       bool     `json:"pass"`
	Reason     string   `json:"reason"`
	StoryCards int      `json:"story_cards"`
	Checks     []string `json:"checks"`
}

// datetimeRe extracts RFC3339-ish datetime attribute values from HTML.
var datetimeRe = regexp.MustCompile(`datetime="([^"]+)"`)

// ValidateRenderedSite verifies the rendered Hugo output against the candidate
// snapshot and the last deployed manifest. Every check fails closed: any
// failure returns a non-passing VerifyResult (not an error), and a hard input
// error (unreadable publicDir, invalid candidate) returns an error.
//
// Exit-code contract (enforced by the CLI): 0 pass, 1 invalid input,
// 3 deny-equivalent (content regression / validation failure).
func ValidateRenderedSite(publicDir string, candidate *domain.Snapshot, m *DeployedManifest) (VerifyResult, error) {
	if candidate == nil {
		return VerifyResult{}, fmt.Errorf("candidate is nil")
	}
	if err := candidate.Validate(); err != nil {
		return VerifyResult{}, fmt.Errorf("candidate invalid: %w", err)
	}
	if publicDir == "" {
		return VerifyResult{}, fmt.Errorf("publicDir is empty")
	}

	var checks []string
	fail := func(format string, args ...any) (VerifyResult, error) {
		return VerifyResult{Pass: false, Reason: fmt.Sprintf(format, args...), Checks: checks}, nil
	}

	// 1. index.html must exist (Hugo exited 0 and produced output).
	indexPath := filepath.Join(publicDir, "index.html")
	indexData, err := os.ReadFile(indexPath) // #nosec G304: indexPath derives from publicDir (operator-provided)
	if err != nil {
		if os.IsNotExist(err) {
			return fail("rendered index.html missing (Hugo build produced no homepage)")
		}
		return VerifyResult{}, fmt.Errorf("read index.html: %w", err)
	}
	checks = append(checks, "index.html present")
	indexHTML := string(indexData)

	// 2. Story cards: each homepage story renders as <article class="story-card...">.
	// A skeleton render (0 cards) with a non-empty candidate is a regression.
	storyCards := strings.Count(indexHTML, `<article class="story-card`)
	candStories := len(candidate.Stories)
	capacity := homepageCapacity(indexHTML)
	checks = append(checks, fmt.Sprintf("story cards=%d candidate stories=%d capacity=%d", storyCards, candStories, capacity))

	// Minimum cards: the candidate is the source of truth for what should be
	// rendered. The manifest sets a floor for the last validated deployment —
	// a render below the manifest minimum is a content regression (AC1).
	// The homepage only renders its top `capacity` stories, so both are
	// capped at that capacity (issue #272).
	minCards := min(candStories, capacity)
	manifestStories := 0
	if m != nil {
		manifestStories = m.Stories
		minCards = max(minCards, min(m.Stories, capacity))
	}
	if minCards > 0 && storyCards < minCards {
		return fail("rendered story cards %d below minimum %d (candidate %d, manifest %d)",
			storyCards, minCards, candStories, manifestStories)
	}
	// Candidate has no stories but the render shows some: the render is out of
	// sync with the candidate (stale build or fixture leakage). Deny (AC2).
	if candStories == 0 && storyCards > 0 {
		return fail("candidate has 0 stories but rendered index shows %d story cards (out of sync)", storyCards)
	}

	// 3. Freshness label: the home "Data as of" note carries
	// <time datetime="{{ .generatedAt }}">; the rendered freshness must equal
	// the candidate generatedAt (AC6).
	if ts := firstDatetime(indexHTML, "Data as of"); ts != "" {
		if ts != candidate.GeneratedAt {
			return fail("rendered freshness label %q does not match candidate generatedAt %q", ts, candidate.GeneratedAt)
		}
		checks = append(checks, "freshness matches candidate generatedAt")
	} else {
		// No "Data as of" note rendered: the homepage did not pick up the
		// snapshot data (skeleton render). Deny (AC6/AC7).
		return fail("rendered index has no 'Data as of' freshness label (snapshot data not rendered)")
	}

	// 4. Story links (issue #345): every homepage link to a story page
	// resolves to a rendered page, under the site's base path.
	if broken := brokenStoryLinks(publicDir, indexHTML); len(broken) > 0 {
		return fail("rendered index.html links to %d missing story pages: %s", len(broken), strings.Join(broken, ", "))
	}
	checks = append(checks, "homepage story links resolve")

	// 4b. League sections (issue #313): every section page exists at its
	// route and lists only its own section's stories.
	if reason := verifyLeagueSections(publicDir, candidate); reason != "" {
		return fail("%s", reason)
	}
	if len(candidate.Competitions) > 0 {
		checks = append(checks, "league sections rendered without out-of-league cards")
		if reason := verifyLeagueOverview(indexHTML, candidate); reason != "" {
			return fail("%s", reason)
		}
		checks = append(checks, "homepage league overview lists the top-level sections")
	}

	// 4c. Internal links (issue #313): no rendered page links to a page of
	// the site that was not rendered.
	broken, err := brokenInternalLinks(publicDir, sitePath(indexHTML))
	if err != nil {
		return VerifyResult{}, err
	}
	if len(broken) > 0 {
		shown := broken[:min(len(broken), maxReportedLinks)]
		return fail("rendered site has %d broken internal links: %s", len(broken), strings.Join(shown, ", "))
	}
	checks = append(checks, "internal links resolve")

	// 5. Demo/fixture leakage: no rendered HTML may carry a demo marker.
	if hit := scanDemoMarkers(indexHTML); hit != "" {
		return fail("rendered index.html contains demo marker %q", hit)
	}
	if hit := walkDemoMarkers(publicDir, indexPath); hit != "" {
		return fail("rendered HTML contains demo marker %q", hit)
	}
	checks = append(checks, "no demo markers")

	return VerifyResult{Pass: true, Reason: "rendered site validated", StoryCards: storyCards, Checks: checks}, nil
}

// canonicalRe extracts the canonical URL of a rendered page; anchorHrefRe
// the href of each anchor.
var (
	canonicalRe  = regexp.MustCompile(`<link rel="canonical" href="([^"]+)"`)
	anchorHrefRe = regexp.MustCompile(`<a\s[^>]*?href="([^"]*)"`)
)

// sitePath returns the base path of the rendered site ("/" or "/sub/"),
// read from the homepage's canonical URL.
func sitePath(indexHTML string) string {
	m := canonicalRe.FindStringSubmatch(indexHTML)
	if m == nil {
		return "/"
	}
	p := m[1]
	if i := strings.Index(p, "://"); i >= 0 {
		p = p[i+3:]
		if j := strings.IndexByte(p, '/'); j >= 0 {
			p = p[j:]
		} else {
			p = "/"
		}
	}
	if !strings.HasSuffix(p, "/") {
		p += "/"
	}
	return p
}

// brokenStoryLinks returns the homepage's site-relative links to story
// pages ("<base>stories/<slug>/") that have no rendered index.html.
func brokenStoryLinks(publicDir, indexHTML string) []string {
	prefix := sitePath(indexHTML) + "stories/"
	seen := map[string]bool{}
	var broken []string
	for _, m := range anchorHrefRe.FindAllStringSubmatch(indexHTML, -1) {
		href := m[1]
		if i := strings.IndexAny(href, "?#"); i >= 0 {
			href = href[:i]
		}
		slug, ok := strings.CutPrefix(href, prefix)
		if !ok || seen[href] {
			continue
		}
		seen[href] = true
		slug = strings.TrimSuffix(slug, "/")
		if slug == "" || strings.HasPrefix(slug, "page/") {
			continue // the story archive and its pagination
		}
		if !domain.ValidStoryPath("/stories/" + slug + "/") {
			broken = append(broken, href) // never a page the publisher writes
			continue
		}
		// #nosec G703 -- slug is validated above ([a-z0-9-] only, no separators), publicDir is operator-provided
		if _, err := os.Stat(filepath.Join(publicDir, "stories", slug, "index.html")); err != nil {
			broken = append(broken, href)
		}
	}
	return broken
}

// firstDatetime returns the value of the first datetime="..." attribute that
// appears after the markerText in html (the "Data as of" freshness note).
func firstDatetime(html, markerText string) string {
	idx := strings.Index(html, markerText)
	if idx < 0 {
		return ""
	}
	rest := html[idx:]
	m := datetimeRe.FindStringSubmatch(rest)
	if m == nil {
		return ""
	}
	return m[1]
}

// scanDemoMarkers returns the first demo marker present in html, or "".
func scanDemoMarkers(html string) string {
	for _, name := range snapshot.DemoMarkers {
		if strings.Contains(html, name) {
			return name
		}
	}
	return ""
}

// walkDemoMarkers scans every rendered HTML file under root (except skipPath)
// for demo markers and returns "marker (path)" for the first hit, or "".
func walkDemoMarkers(root, skipPath string) string {
	var hit string
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error { //nolint:gosec // root is operator-provided
		if hit != "" {
			return filepath.SkipDir // already found a marker; stop scanning
		}
		if err != nil || d == nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".html") || path == skipPath {
			return nil
		}
		data, rerr := os.ReadFile(path) // #nosec G304 G122: path from WalkDir of a local rendered-site dir
		if rerr != nil {
			return nil
		}
		if name := scanDemoMarkers(string(data)); name != "" {
			hit = fmt.Sprintf("%q (%s)", name, path)
		}
		return nil
	})
	return hit
}
