package application

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #313 (ML-08): the rendered-site check proves every league section
// page exists, lists only its own stories, and that no internal link breaks.

const leagueGeneratedAt = "2026-09-12T11:00:00Z"

// writeLeaguePage writes a rendered page at rel (a directory route) with a
// story card per ID and the given anchors.
func writeLeaguePage(t *testing.T, publicDir, rel string, ids []string, hrefs ...string) {
	t.Helper()
	var b strings.Builder
	for _, id := range ids {
		b.WriteString(`<article class="story-card" data-evidence="unknown" data-story="` + id + `"><h3>` + id + `</h3></article>`)
	}
	for _, h := range hrefs {
		b.WriteString(`<a href="` + h + `">link</a>`)
	}
	dir := filepath.Join(publicDir, filepath.FromSlash(strings.Trim(rel, "/")))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// renderedLeagueSite writes a passing rendered site for a candidate with an
// NFL section (2 stories) and a CFL section (1 story) and returns the dir
// and the candidate.
func renderedLeagueSite(t *testing.T) (string, *domain.Snapshot) {
	t.Helper()
	cand := leagueCandidate(t, leagueGeneratedAt, map[string]int{"nfl": 2, "cfl": 1}, nil)
	publicDir := t.TempDir()
	writeRenderedIndex(t, publicDir, leagueGeneratedAt, 3)
	sections := map[string][]string{}
	for _, l := range cand.Leagues {
		sections[l.ID] = l.Stories
	}
	writeLeaguePage(t, publicDir, "/nfl/", sections["nfl"], "/", "/cfl/", "/nfl/#top", "/index.xml")
	writeLeaguePage(t, publicDir, "/cfl/", sections["cfl"], "/nfl/", "https://example.org/x", "relative/", "#anchor")
	writeLeaguePage(t, publicDir, "/ncaa/fbs/", nil, "/nfl/")
	if err := os.WriteFile(filepath.Join(publicDir, "index.xml"), []byte("<rss/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	return publicDir, cand
}

func TestValidateRenderedSite_LeagueSectionsPass(t *testing.T) {
	publicDir, cand := renderedLeagueSite(t)
	res, err := ValidateRenderedSite(publicDir, cand, nil)
	if err != nil {
		t.Fatalf("ValidateRenderedSite: %v", err)
	}
	if !res.Pass {
		t.Fatalf("expected pass, got %q", res.Reason)
	}
	for _, want := range []string{"league sections rendered without out-of-league cards", "internal links resolve"} {
		found := false
		for _, c := range res.Checks {
			found = found || c == want
		}
		if !found {
			t.Errorf("checks %v miss %q", res.Checks, want)
		}
	}
}

func TestValidateRenderedSite_LeagueSectionFailures(t *testing.T) {
	cases := map[string]struct {
		mutate func(t *testing.T, publicDir string, cand *domain.Snapshot)
		reason string
	}{
		"out-of-league card": {func(t *testing.T, dir string, cand *domain.Snapshot) {
			var nfl []string
			for _, l := range cand.Leagues {
				if l.ID == "nfl" {
					nfl = l.Stories
				}
			}
			writeLeaguePage(t, dir, "/cfl/", nfl[:1])
		}, "out-of-league card"},
		"missing section page": {func(t *testing.T, dir string, _ *domain.Snapshot) {
			if err := os.RemoveAll(filepath.Join(dir, "cfl")); err != nil {
				t.Fatal(err)
			}
		}, `league section "cfl" page /cfl/ is missing`},
		"section without cards": {func(t *testing.T, dir string, _ *domain.Snapshot) {
			writeLeaguePage(t, dir, "/nfl/", nil)
		}, "renders no story card"},
		"broken internal link": {func(t *testing.T, dir string, _ *domain.Snapshot) {
			writeLeaguePage(t, dir, "/ncaa/fbs/", nil, "/teams/chiefs/", "/nfl/teams/missing/")
		}, "2 broken internal links: /nfl/teams/missing/, /teams/chiefs/"},
		"link escaping the site": {func(t *testing.T, dir string, _ *domain.Snapshot) {
			writeLeaguePage(t, dir, "/ncaa/fbs/", nil, "/../etc/passwd")
		}, "broken internal links"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			publicDir, cand := renderedLeagueSite(t)
			tc.mutate(t, publicDir, cand)
			res, err := ValidateRenderedSite(publicDir, cand, nil)
			if err != nil {
				t.Fatalf("ValidateRenderedSite: %v", err)
			}
			if res.Pass || !strings.Contains(res.Reason, tc.reason) {
				t.Fatalf("pass=%v reason %q, want a failure containing %q", res.Pass, res.Reason, tc.reason)
			}
		})
	}
}

func TestBrokenInternalLinks_BasePath(t *testing.T) {
	publicDir := t.TempDir()
	writeLeaguePage(t, publicDir, "/nfl/", nil, "/site/nfl/", "/site", "/site/", "/other/nfl/", "/site/cfl/")
	writeLeaguePage(t, publicDir, "/", nil)
	broken, err := brokenInternalLinks(publicDir, "/site/")
	if err != nil {
		t.Fatalf("brokenInternalLinks: %v", err)
	}
	if strings.Join(broken, ",") != "/other/nfl/,/site/cfl/" {
		t.Errorf("broken = %v, want the link outside the base path and the missing page", broken)
	}
	if _, err := brokenInternalLinks(filepath.Join(publicDir, "missing"), "/"); err == nil {
		t.Error("an unreadable public dir must be an error")
	}
}
