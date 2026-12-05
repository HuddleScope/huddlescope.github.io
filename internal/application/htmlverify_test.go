// Package application: rendered-site verification unit tests (issue #250 /
// PUB-04 AC6, R3).
package application

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// writeRenderedIndex writes a minimal rendered index.html that mimics the
// Hugo home layout: an optional "Data as of" freshness note with a datetime
// attribute, and N story-card <article> elements.
func writeRenderedIndex(t *testing.T, publicDir string, generatedAt string, storyCards int) {
	t.Helper()
	if err := os.MkdirAll(publicDir, 0o755); err != nil {
		t.Fatalf("mkdir publicDir: %v", err)
	}
	var html string
	if generatedAt != "" {
		html += `<p class="update-note">Data as of <time datetime="` + generatedAt + `">Jan 1, 2026 · 00:00 UTC</time></p>`
	}
	for i := 0; i < storyCards; i++ {
		html += `<article class="story-card"><h3>Story ` + string(rune('a'+i)) + `</h3></article>`
	}
	indexPath := filepath.Join(publicDir, "index.html")
	if err := os.WriteFile(indexPath, []byte(html), 0o644); err != nil {
		t.Fatalf("write index.html: %v", err)
	}
}

// TestValidateRenderedSite_Pass: rendered cards match candidate stories,
// freshness label matches generatedAt, no demo markers.
func TestValidateRenderedSite_Pass(t *testing.T) {
	cand := makeSnapshot(t, 3, "2026-01-01T00:00:00Z", "dal")
	publicDir := t.TempDir()
	writeRenderedIndex(t, publicDir, "2026-01-01T00:00:00Z", 3)
	res, err := ValidateRenderedSite(publicDir, cand, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Pass {
		t.Errorf("expected pass, got reason=%q", res.Reason)
	}
	if res.StoryCards != 3 {
		t.Errorf("story_cards = %d, want 3", res.StoryCards)
	}
}

// TestValidateRenderedSite_SkeletonWithNonEmptyCandidate_Deny: the #229
// failure mode — a valid JSON export (3 stories) but a rendered skeleton
// (0 story cards). Must deny.
func TestValidateRenderedSite_SkeletonWithNonEmptyCandidate_Deny(t *testing.T) {
	cand := makeSnapshot(t, 3, "2026-01-01T00:00:00Z", "dal")
	publicDir := t.TempDir()
	// Rendered index has a freshness note but 0 story cards.
	writeRenderedIndex(t, publicDir, "2026-01-01T00:00:00Z", 0)
	res, err := ValidateRenderedSite(publicDir, cand, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Pass {
		t.Error("expected deny for skeleton render with non-empty candidate")
	}
}

// TestValidateRenderedSite_CardsBelowManifestMinimum_Deny: AC1 — rendered
// cards below the last validated manifest minimum is a content regression.
func TestValidateRenderedSite_CardsBelowManifestMinimum_Deny(t *testing.T) {
	cand := makeSnapshot(t, 2, "2026-01-01T00:00:00Z", "dal")
	publicDir := t.TempDir()
	// 2 rendered cards (matches candidate) but the manifest validated 5.
	writeRenderedIndex(t, publicDir, "2026-01-01T00:00:00Z", 2)
	m := &DeployedManifest{
		Version:       ManifestVersion,
		DeployedAt:    "2026-01-01T00:00:00Z",
		GeneratedAt:   "2026-01-01T00:00:00Z",
		Commit:        "abc123",
		ContentSHA256: "hash123",
		Stories:       5,
	}
	res, err := ValidateRenderedSite(publicDir, cand, m)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Pass {
		t.Error("expected deny: rendered cards below manifest minimum")
	}
}

// TestValidateRenderedSite_StaleFreshnessLabel_Deny: the rendered "Data as of"
// label does not match the candidate generatedAt.
func TestValidateRenderedSite_StaleFreshnessLabel_Deny(t *testing.T) {
	cand := makeSnapshot(t, 3, "2026-01-01T00:00:00Z", "dal")
	publicDir := t.TempDir()
	// Rendered freshness is older than the candidate.
	writeRenderedIndex(t, publicDir, "2025-12-01T00:00:00Z", 3)
	res, err := ValidateRenderedSite(publicDir, cand, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Pass {
		t.Error("expected deny: freshness label does not match candidate generatedAt")
	}
}

// TestValidateRenderedSite_DemoMarker_Deny: a demo marker in the rendered
// index is fixture leakage.
func TestValidateRenderedSite_DemoMarker_Deny(t *testing.T) {
	cand := makeSnapshot(t, 3, "2026-01-01T00:00:00Z", "dal")
	publicDir := t.TempDir()
	writeRenderedIndex(t, publicDir, "2026-01-01T00:00:00Z", 3)
	// Overwrite index.html to inject a demo marker.
	indexPath := filepath.Join(publicDir, "index.html")
	if err := os.WriteFile(indexPath, []byte(`<p>Data as of <time datetime="2026-01-01T00:00:00Z"></time></p><article class="story-card">example.com top-free-agents-2024</article>`), 0o644); err != nil {
		t.Fatalf("write index: %v", err)
	}
	res, err := ValidateRenderedSite(publicDir, cand, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Pass {
		t.Error("expected deny: demo marker in rendered index")
	}
}

// TestValidateRenderedSite_ZeroCandidateWithCards_Deny: candidate has 0
// stories but the render shows cards (out of sync / fixture leakage).
func TestValidateRenderedSite_ZeroCandidateWithCards_Deny(t *testing.T) {
	cand := makeSnapshot(t, 0, "2026-01-01T00:00:00Z", "dal")
	publicDir := t.TempDir()
	writeRenderedIndex(t, publicDir, "2026-01-01T00:00:00Z", 3)
	res, err := ValidateRenderedSite(publicDir, cand, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Pass {
		t.Error("expected deny: candidate has 0 stories but render shows cards")
	}
}

// TestValidateRenderedSite_MissingIndex_Error: a missing index.html (Hugo
// produced no homepage) is a hard input error (exit 1 path).
func TestValidateRenderedSite_MissingIndex_Error(t *testing.T) {
	cand := makeSnapshot(t, 3, "2026-01-01T00:00:00Z", "dal")
	publicDir := t.TempDir() // no index.html
	if _, err := ValidateRenderedSite(publicDir, cand, nil); err != nil {
		t.Fatalf("a missing index.html is a deny, not an error: %v", err)
	}
}

// TestValidateRenderedSite_MissingFreshnessLabel_Deny: no "Data as of" note
// rendered (snapshot data not picked up) is a deny.
func TestValidateRenderedSite_MissingFreshnessLabel_Deny(t *testing.T) {
	cand := makeSnapshot(t, 3, "2026-01-01T00:00:00Z", "dal")
	publicDir := t.TempDir()
	// index.html with story cards but no "Data as of" note.
	indexPath := filepath.Join(publicDir, "index.html")
	if err := os.WriteFile(indexPath, []byte(`<article class="story-card">a</article>`), 0o644); err != nil {
		t.Fatalf("write index: %v", err)
	}
	res, err := ValidateRenderedSite(publicDir, cand, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Pass {
		t.Error("expected deny: no 'Data as of' freshness label")
	}
}

// TestValidateRenderedSite_NilCandidate_Error.
func TestValidateRenderedSite_NilCandidate_Error(t *testing.T) {
	if _, err := ValidateRenderedSite(t.TempDir(), nil, nil); err == nil {
		t.Error("expected error for nil candidate")
	}
}

// TestValidateRenderedSite_InvalidCandidate_Error.
func TestValidateRenderedSite_InvalidCandidate_Error(t *testing.T) {
	bad := &domain.Snapshot{Version: "999", Stories: []domain.SnapshotStory{}}
	if _, err := ValidateRenderedSite(t.TempDir(), bad, nil); err == nil {
		t.Error("expected error for invalid candidate")
	}
}

// TestValidateRenderedSite_EmptyPublicDir_Error.
func TestValidateRenderedSite_EmptyPublicDir_Error(t *testing.T) {
	cand := makeSnapshot(t, 3, "2026-01-01T00:00:00Z", "dal")
	if _, err := ValidateRenderedSite("", cand, nil); err == nil {
		t.Error("expected error for empty publicDir")
	}
}

// TestValidateRenderedSite_CandidateLargerThanHomepage_Pass (#272): the
// homepage renders only the top HomepageStoryCards stories, so a candidate
// with many more stories passes when the homepage is full.
func TestValidateRenderedSite_CandidateLargerThanHomepage_Pass(t *testing.T) {
	cand := makeSnapshot(t, HomepageStoryCards*5, "2026-01-01T00:00:00Z", "dal")
	publicDir := t.TempDir()
	writeRenderedIndex(t, publicDir, "2026-01-01T00:00:00Z", HomepageStoryCards)
	m := &DeployedManifest{Version: ManifestVersion, Stories: HomepageStoryCards * 100}

	res, err := ValidateRenderedSite(publicDir, cand, m)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Pass {
		t.Errorf("expected pass for a full homepage, got reason=%q", res.Reason)
	}
}

// TestValidateRenderedSite_HomepageNotFull_Deny (#272): with more candidate
// stories than the homepage capacity, rendering fewer cards than the capacity
// is still a regression.
func TestValidateRenderedSite_HomepageNotFull_Deny(t *testing.T) {
	cand := makeSnapshot(t, HomepageStoryCards*5, "2026-01-01T00:00:00Z", "dal")
	publicDir := t.TempDir()
	writeRenderedIndex(t, publicDir, "2026-01-01T00:00:00Z", HomepageStoryCards-1)

	res, err := ValidateRenderedSite(publicDir, cand, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Pass {
		t.Error("expected deny: homepage rendered fewer cards than its capacity")
	}
}

// TestHomepageStoryCardsMatchesConfig (#272, #267): the default capacity must
// equal featured + ranked in [params.homepage] of web/hugo.toml, and the
// homepage template must declare its capacity (data-home-cards) from that
// config instead of hard-coding limits.
func TestHomepageStoryCardsMatchesConfig(t *testing.T) {
	cfg, err := os.ReadFile(filepath.Join("..", "..", "web", "hugo.toml"))
	if err != nil {
		t.Fatalf("read hugo.toml: %v", err)
	}
	section := regexp.MustCompile(`(?s)\[params\.homepage\](.*?)(?:\n\s*\[|$)`).FindSubmatch(cfg)
	if section == nil {
		t.Fatal("hugo.toml must define [params.homepage]")
	}
	limit := func(key string) int {
		m := regexp.MustCompile(`(?m)^\s*` + key + `\s*=\s*(\d+)`).FindSubmatch(section[1])
		if m == nil {
			t.Fatalf("[params.homepage] must set %s", key)
		}
		n, _ := strconv.Atoi(string(m[1]))
		return n
	}
	if got := limit("featured") + limit("ranked"); got != HomepageStoryCards {
		t.Errorf("hugo.toml featured+ranked = %d; HomepageStoryCards = %d", got, HomepageStoryCards)
	}

	tpl, err := os.ReadFile(filepath.Join("..", "..", "web", "layouts", "_default", "home.html"))
	if err != nil {
		t.Fatalf("read home template: %v", err)
	}
	if !strings.Contains(string(tpl), `data-home-cards="{{ add $featuredN $rankedN }}"`) {
		t.Error("home.html must declare data-home-cards from the configured featured + ranked limits")
	}
	if regexp.MustCompile(`first \d+ `).Match(tpl) {
		t.Error("home.html must not hard-code section limits (use [params.homepage])")
	}
}

// TestValidateRenderedSite_DeclaredCapacity (#267): the verifier follows the
// capacity the homepage declares, so a smaller configured homepage passes
// and a render below the declared capacity is denied.
func TestValidateRenderedSite_DeclaredCapacity(t *testing.T) {
	cand := makeSnapshot(t, 30, "2026-01-01T00:00:00Z", "dal")
	for _, tc := range []struct {
		name     string
		declared string
		cards    int
		pass     bool
	}{
		{"smaller config renders its capacity", "5", 5, true},
		{"below declared capacity", "12", 11, false},
		{"missing attribute uses default", "", HomepageStoryCards, true},
		{"missing attribute below default", "", HomepageStoryCards - 1, false},
		{"zero falls back to default", "0", 5, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			publicDir := filepath.Join(t.TempDir(), "public")
			writeRenderedIndex(t, publicDir, "2026-01-01T00:00:00Z", tc.cards)
			if tc.declared != "" {
				path := filepath.Join(publicDir, "index.html")
				data, _ := os.ReadFile(path)
				data = append([]byte(`<div class="home-news-layout" data-home-cards="`+tc.declared+`">`), data...)
				if err := os.WriteFile(path, data, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			res, err := ValidateRenderedSite(publicDir, cand, nil)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.Pass != tc.pass {
				t.Errorf("pass = %v, want %v (%s)", res.Pass, tc.pass, res.Reason)
			}
		})
	}
}

// Issue #345: every homepage link to a story page must resolve to a
// rendered page, under the site's base path.
func TestValidateRenderedSite_StoryLinks(t *testing.T) {
	cand := makeSnapshot(t, 1, "2026-01-01T00:00:00Z", "dal")
	page := func(base string, hrefs ...string) string {
		html := `<link rel="canonical" href="https://example.org` + base + `">` +
			`<p class="update-note">Data as of <time datetime="2026-01-01T00:00:00Z">x</time></p><article class="story-card">`
		for _, h := range hrefs {
			html += `<a class="x" href="` + h + `">story</a>`
		}
		return html + `</article>`
	}
	cases := []struct {
		name  string
		base  string
		hrefs []string
		pass  bool
	}{
		{"rendered page", "/", []string{"/stories/chiefs-win/", "/stories/", "/stories/page/2/", "https://espn.example/a"}, true},
		{"missing page", "/", []string{"/stories/chiefs-win/", "/stories/no-such-page/"}, false},
		{"base path", "/hs/", []string{"/hs/stories/chiefs-win/#coverage"}, true},
		{"missing page under a base path", "/hs/", []string{"/hs/stories/gone/"}, false},
		{"traversal", "/", []string{"/stories/../../etc/"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(dir, "stories", "chiefs-win"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "stories", "chiefs-win", "index.html"), []byte("ok"), 0o644); err != nil {
				t.Fatal(err)
			}
			// The story archive and its pagination are rendered too (every
			// internal link must resolve, issue #313).
			if err := os.MkdirAll(filepath.Join(dir, "stories", "page", "2"), 0o755); err != nil {
				t.Fatal(err)
			}
			for _, p := range []string{"stories/index.html", "stories/page/2/index.html"} {
				if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(p)), []byte("ok"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(page(c.base, c.hrefs...)), 0o644); err != nil {
				t.Fatal(err)
			}
			res, err := ValidateRenderedSite(dir, cand, nil)
			if err != nil {
				t.Fatal(err)
			}
			if res.Pass != c.pass {
				t.Errorf("pass = %v (reason %q), want %v", res.Pass, res.Reason, c.pass)
			}
			if !c.pass && !strings.Contains(res.Reason, "missing story pages") {
				t.Errorf("reason = %q", res.Reason)
			}
		})
	}
}

func TestSitePath(t *testing.T) {
	for html, want := range map[string]string{
		``: "/",
		`<link rel="canonical" href="https://huddlescope.github.io/">`: "/",
		`<link rel="canonical" href="https://example.org/hs/">`:        "/hs/",
		`<link rel="canonical" href="https://example.org/hs">`:         "/hs/",
		`<link rel="canonical" href="https://example.org">`:            "/",
	} {
		if got := sitePath(html); got != want {
			t.Errorf("sitePath(%q) = %q, want %q", html, got, want)
		}
	}
}
