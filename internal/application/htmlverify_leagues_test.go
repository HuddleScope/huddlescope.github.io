package application

import (
	"os"
	"path/filepath"
	"strconv"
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

// overviewItem renders one homepage league overview entry like
// layouts/_default/home.html.
func overviewItem(id, state string, stories int, href string) string {
	return `<li class="league-overview-item" data-league="` + id + `" data-league-state="` + state + `" data-league-stories="` + strconv.Itoa(stories) + `">
            <a class="league-overview-link" href="` + href + `">` + id + `</a></li>`
}

// writeOverview appends a league overview with the given entries to the
// rendered homepage.
func writeOverview(t *testing.T, publicDir string, items ...string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(publicDir, "index.html"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString(`<ul class="league-overview-list">` + strings.Join(items, "") + `</ul>`); err != nil {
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
	var items []string
	for _, c := range cand.Competitions {
		items = append(items, overviewItem(c.ID, c.State, c.Stories, c.Path))
	}
	writeOverview(t, publicDir, items...)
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

// Issue #394 (ML-16): the homepage overview shows one entry per top-level
// section (NCAA once, never FBS or FCS) with the exported state and count.
func TestVerifyLeagueOverview(t *testing.T) {
	cand := &domain.Snapshot{Competitions: []domain.SnapshotCompetition{
		{ID: "nfl", Path: "/nfl/", Section: true, State: domain.CompetitionStateActive, Stories: 4},
		{ID: "ncaa", Path: "/ncaa/", Section: true, State: domain.CompetitionStateActive, Stories: 3},
		{ID: "ncaa-fbs", Parent: "ncaa", Path: "/ncaa/fbs/", Section: true, State: domain.CompetitionStateActive, Stories: 2},
		{ID: "ncaa-fcs", Parent: "ncaa", Path: "/ncaa/fcs/", Section: true, State: domain.CompetitionStateActive, Stories: 2},
		{ID: "ufl", Path: "/ufl/", Section: true, State: domain.CompetitionStateQuiet},
		{ID: "xfl", Path: "/xfl/", Section: false, State: domain.CompetitionStateDisabled},
	}}
	nfl := overviewItem("nfl", "active", 4, "/nfl/")
	ncaa := overviewItem("ncaa", "active", 3, "/ncaa/")
	ufl := overviewItem("ufl", "quiet", 0, "/ufl/")
	cases := map[string]struct {
		html   string
		reason string
	}{
		"top-level sections":    {nfl + ncaa + ufl, ""},
		"under a base path":     {nfl + overviewItem("ncaa", "active", 3, "/site/ncaa/") + ufl, ""},
		"subdivision entries":   {nfl + overviewItem("ncaa-fbs", "active", 2, "/ncaa/fbs/") + overviewItem("ncaa-fcs", "active", 2, "/ncaa/fcs/") + ufl, "want the top-level sections [nfl, ncaa, ufl]"},
		"duplicate entry":       {nfl + ncaa + ncaa + ufl, "want the top-level sections"},
		"new league missing":    {nfl + ncaa, "want the top-level sections"},
		"no overview":           {"", "lists []"},
		"summed children count": {nfl + overviewItem("ncaa", "active", 4, "/ncaa/") + ufl, `entry "ncaa" shows state "active" with 4 stories, want "active" with 3`},
		"wrong state":           {nfl + ncaa + overviewItem("ufl", "off-season", 0, "/ufl/"), `entry "ufl" shows state "off-season"`},
		"wrong link":            {nfl + overviewItem("ncaa", "active", 3, "/ncaa/fbs/") + ufl, `entry "ncaa" links to "/ncaa/fbs/"`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := verifyLeagueOverview(tc.html, cand)
			if (tc.reason == "") != (got == "") || !strings.Contains(got, tc.reason) {
				t.Fatalf("reason %q, want %q", got, tc.reason)
			}
		})
	}
}
