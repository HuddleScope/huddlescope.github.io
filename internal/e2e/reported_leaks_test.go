//go:build e2e

package e2e

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Issue #338 (GATE-05): the six December 2, 2026 leaks through the real
// binary, fetch -> classify -> persist -> cluster -> score -> export -> Hugo,
// with the real source IDs (pfn, pft-nbc) and their production labels
// (national, confirmed_xml) under the corrected strict policy. Primary and
// backup ingest both run, twice, before every export. No leak may reach the
// database, homepage.json, latest, story pages, team views or the rendered
// HTML; the publishers' genuine NFL news must.

// pftIncidentFeed reproduces the two ProFootballTalk leaks (exact reported
// URLs, synthetic titles carrying markers). Both are dressed to rank high
// (breaking wording, an NFL feed category, NFL context in the summary). The
// last two items are positive controls: Falcons coverage (the team the Mora
// story was attributed to) and a transaction.
const pftIncidentFeed = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <title>ProFootballTalk</title>
    <link>https://www.nbcsports.com/profootballtalk</link>
    <description>Synthetic reproduction</description>
    <item>
      <title>Breaking: Long-expected MLB lockout is coming tonight pftleaka</title>
      <link>https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/long-expected-mlb-lockout-is-coming-tonight</link>
      <guid>pftleaka</guid>
      <pubDate>Wed, 31 Jul 2024 10:00:00 +0000</pubDate>
      <description>The NFL has not had a work stoppage since 2011.</description>
      <category>NFL</category>
    </item>
    <item>
      <title>Colorado State fires Jim Mora for cause pftleakb</title>
      <link>https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/colorado-state-fires-jim-mora-for-cause</link>
      <guid>pftleakb</guid>
      <pubDate>Wed, 31 Jul 2024 10:10:00 +0000</pubDate>
      <description>Mora, a former Atlanta Falcons and Seattle Seahawks head coach, was in his second season.</description>
      <category>NFL</category>
    </item>
    <item>
      <title>Falcons fire Raheem Morris after 4-13 NFL season pftkeepa</title>
      <link>https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/falcons-fire-raheem-morris-pftkeepa</link>
      <guid>pftkeepa</guid>
      <pubDate>Wed, 31 Jul 2024 11:00:00 +0000</pubDate>
      <description>Atlanta moves on from its head coach.</description>
    </item>
    <item>
      <title>Chiefs sign OT Fred Johnson to 53-man roster pftkeepb</title>
      <link>https://www.nbcsports.com/nfl/profootballtalk/rumor-mill/news/chiefs-sign-ot-fred-johnson-pftkeepb</link>
      <guid>pftkeepb</guid>
      <pubDate>Wed, 31 Jul 2024 11:30:00 +0000</pubDate>
      <description>Kansas City adds depth on the offensive line.</description>
    </item>
  </channel>
</rss>`

var (
	reportedLeakMarkers = []string{"pfnleaka", "pfnleakb", "pfnleakc", "pfnleakd", "pftleaka", "pftleakb"}
	// reportedLeakPaths are slugs of the reported URLs: they must not
	// appear anywhere either, even without the title marker.
	reportedLeakPaths = []string{
		"luka-doncic-lakers-future-fans-react",
		"lebron-james-2011-finals-fans-react",
		"whitlock-stephanie-white-kelsey-mitchell-liberty",
		"chalamet-starstruck-lebron-james-podcast",
		"long-expected-mlb-lockout-is-coming-tonight",
		"colorado-state-fires-jim-mora-for-cause",
	}
	reportedKeepMarkers = []string{"pfnkeepa", "pfnkeepb", "pftkeepa", "pftkeepb"}
)

// writeReportedSources declares pfn and pft-nbc with their production
// labels and the corrected strict policy, pointed at the fixture server.
func writeReportedSources(t *testing.T, path, base string) {
	t.Helper()
	doc := "sources:\n" +
		"  - id: pfn\n    name: Pro Football Network\n    url: " + base + "/pfn.xml\n" +
		"    category: national\n    verification: confirmed_xml\n    admission: strict\n    enabled: true\n" +
		"  - id: pft-nbc\n    name: ProFootballTalk / NBC Sports\n    url: " + base + "/pft.xml\n" +
		"    category: national\n    verification: confirmed_xml\n    admission: strict\n    enabled: true\n"
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertNoReportedLeak(t *testing.T, stage string, files map[string][]byte) {
	t.Helper()
	for _, m := range append(append([]string{}, reportedLeakMarkers...), reportedLeakPaths...) {
		if hits := containsMarker(files, m); len(hits) > 0 {
			t.Errorf("%s: reported leak %q reached %v", stage, m, hits)
		}
	}
}

func TestBinaryReportedLeaks_EndToEnd(t *testing.T) {
	t.Parallel()
	ts := gateFeedServer(t)
	ws := newGateWorkspace(t, ts, false, false, true)
	writeReportedSources(t, ws.sourcesPath, ts.URL)

	// Primary then backup ingest, each followed by an export, twice: every
	// run must leave the same clean state.
	var firstHomepage []byte
	for i, mode := range []string{"primary", "backup", "primary", "backup"} {
		if res := runBinary(t, ws.env, "ingest", "run", "--mode", mode, "--force"); res.exitCode != 0 {
			t.Fatalf("run %d: ingest --mode %s exit = %d (stdout=%q stderr=%q)", i, mode, res.exitCode, res.stdout, res.stderr)
		}
		if res := runBinary(t, ws.env, "export", "run"); res.exitCode != 0 {
			t.Fatalf("run %d: export exit = %d (stdout=%q stderr=%q)", i, res.exitCode, res.stdout, res.stderr)
		}
		assertNoReportedLeak(t, "after "+mode+" ingest", ws.allBytes(t))

		homepage, err := os.ReadFile(filepath.Join(ws.dataDir, "homepage.json"))
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range reportedKeepMarkers {
			if !bytes.Contains(bytes.ToLower(homepage), []byte(m)) {
				t.Errorf("run %d: positive control %q missing from homepage.json", i, m)
			}
		}
		if !bytes.Contains(homepage, []byte(`"atlanta-falcons"`)) {
			t.Errorf("run %d: the Falcons control is not attributed to the Falcons", i)
		}
		if i == 0 {
			firstHomepage = homepage
		} else if !bytes.Equal(stripGenerated(homepage), stripGenerated(firstHomepage)) {
			t.Errorf("run %d (%s): homepage.json differs from the first run", i, mode)
		}
	}

	renderSite(t, ws)
}

// stripGenerated drops the generatedAt line so two exports of the same
// state compare equal.
func stripGenerated(b []byte) []byte {
	var out [][]byte
	for _, line := range bytes.Split(b, []byte("\n")) {
		if bytes.Contains(line, []byte(`"generatedAt"`)) {
			continue
		}
		out = append(out, line)
	}
	return bytes.Join(out, []byte("\n"))
}

// hugoBinary returns the Hugo binary to use: $HUGO, then hugo on PATH.
func hugoBinary() string {
	if h := os.Getenv("HUGO"); h != "" {
		return h
	}
	if h, err := exec.LookPath("hugo"); err == nil {
		return h
	}
	return ""
}

// renderSite builds the exported data with Hugo in a throwaway copy of the
// site source (like scripts/lib/site-workspace.sh) and checks the rendered
// HTML: no leak on any page (homepage, latest, story, team, tag, person),
// both publishers' controls rendered, and the Falcons team page lists the
// Morris firing but not the Colorado State story.
func renderSite(t *testing.T, ws gateWorkspace) {
	t.Helper()
	out := buildHugoSite(t, ws.dataDir, ws.contentDir)
	if out == "" {
		return
	}
	html := renderedFiles(t, out)
	assertNoReportedLeak(t, "rendered site", html)
	for _, m := range reportedKeepMarkers {
		if len(containsMarker(html, m)) == 0 {
			t.Errorf("positive control %q not rendered on any page", m)
		}
	}
	falcons, err := os.ReadFile(filepath.Join(out, "teams", "atlanta-falcons", "index.html"))
	if err != nil {
		t.Fatalf("Falcons team page not rendered: %v", err)
	}
	if !bytes.Contains(bytes.ToLower(falcons), []byte("pftkeepa")) {
		t.Error("Falcons team page misses the Morris firing")
	}
}

// buildHugoSite builds exported data and story pages with Hugo in a
// throwaway copy of the site source (like scripts/lib/site-workspace.sh)
// and returns the output directory, or "" when Hugo is unavailable locally.
// Under CI a missing Hugo fails the test.
func buildHugoSite(t *testing.T, dataDir, contentDir string) string {
	t.Helper()
	hugo := hugoBinary()
	if hugo == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("hugo not available under CI: the rendered-HTML check must run (set $HUGO)")
		}
		t.Log("hugo not available: skipping the rendered-HTML check locally (CI builds the pinned Hugo first)")
		return ""
	}
	webSrc, err := findRepoFile("web")
	if err != nil {
		t.Fatal(err)
	}
	site := filepath.Join(t.TempDir(), "site")
	copyTree(t, webSrc, site, func(rel string, d fs.DirEntry) bool {
		top := strings.SplitN(rel, string(filepath.Separator), 2)[0]
		switch top {
		case "public", "resources", "data", "fixtures", ".site-test-tmp", ".hugo_build.lock", "hugo_stats.json":
			return false
		}
		dir := filepath.Join("content", "stories")
		// Generated story pages are never part of the source tree; Hugo
		// private files (the section index, the content adapter) are.
		generated := strings.HasPrefix(rel, dir+string(filepath.Separator)) && !d.IsDir() && !strings.HasPrefix(d.Name(), "_")
		return !generated
	})
	copyTree(t, dataDir, filepath.Join(site, "data"), nil)
	if contentDir != "" {
		if _, err := os.Stat(contentDir); err == nil {
			copyTree(t, contentDir, filepath.Join(site, "content", "stories"), nil)
		}
	}

	out := filepath.Join(t.TempDir(), "public")
	cmd := exec.Command(hugo, "-s", site, "-d", out, "--quiet") //nolint:gosec // test-controlled binary
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("hugo build failed: %v\n%s", err, b)
	}
	return out
}

// renderedFiles reads every rendered HTML, XML and JSON file under out.
func renderedFiles(t *testing.T, out string) map[string][]byte {
	t.Helper()
	html := map[string][]byte{}
	err := filepath.WalkDir(out, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".html") && !strings.HasSuffix(p, ".xml") && !strings.HasSuffix(p, ".json") {
			return err
		}
		b, err := os.ReadFile(p) //nolint:gosec // test temp dir
		html[p] = b
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(html) == 0 {
		t.Fatal("hugo rendered nothing")
	}
	return html
}

// copyTree copies src into dst; keep (if set) filters by path relative to src.
func copyTree(t *testing.T, src, dst string, keep func(rel string, d fs.DirEntry) bool) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if rel != "." && keep != nil && !keep(rel, d) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o750)
		}
		b, err := os.ReadFile(p) //nolint:gosec // repository and test temp files
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
}
