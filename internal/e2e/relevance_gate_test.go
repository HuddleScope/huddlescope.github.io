//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Issue #178 (FEEDS-11): end-to-end proof, through the real binary, that the
// NFL relevance gate holds on the whole path
// fetch -> normalize -> classify -> persist -> export:
//   - rejected and ambiguous entries of a mixed-sport feed never reach the
//     database, homepage.json, story pages or any other exported file;
//   - a team-dedicated feed (issue #334: gated too, with its trusted scope)
//     exports exactly what it exports without the mixed-sport feed;
//   - disabling the mixed-sport source (rollback) keeps its already
//     published stories and their public URLs.

// Every item carries a unique marker so its presence can be checked in raw
// bytes of every written file. Markers are tokens the ruleset never matches.
const mixedSportFeed = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <title>Mixed Sports Daily</title>
    <link>https://mixed.example/</link>
    <description>All sports</description>
    <item>
      <title>Kansas City Chiefs extend star tackle accepta</title>
      <link>https://mixed.example/articles/accepta-chiefs-extend-tackle</link>
      <guid>accepta</guid>
      <pubDate>Wed, 31 Jul 2024 10:00:00 +0000</pubDate>
      <description>The deal makes him the highest-paid tackle in the league.</description>
      <category>NFL</category>
    </item>
    <item>
      <title>Week one depth chart surprises acceptb</title>
      <link>https://mixed.example/nfl/bills/acceptb-depth-chart-surprises</link>
      <guid>acceptb</guid>
      <pubDate>Wed, 31 Jul 2024 10:30:00 +0000</pubDate>
      <description>Three rookies climb the board.</description>
    </item>
    <item>
      <title>Lakers land a veteran guard withheldrej</title>
      <link>https://mixed.example/articles/withheldrej-lakers-guard</link>
      <guid>withheldrej</guid>
      <pubDate>Wed, 31 Jul 2024 11:00:00 +0000</pubDate>
      <description>The NBA trade sends two picks east.</description>
      <category>NBA</category>
    </item>
    <item>
      <title>Giants rally late withheldweak</title>
      <link>https://mixed.example/articles/withheldweak-giants-rally</link>
      <guid>withheldweak</guid>
      <pubDate>Wed, 31 Jul 2024 11:30:00 +0000</pubDate>
      <description>A walk-off in the ninth.</description>
    </item>
    <item>
      <title>Former NFL coach takes a college football job withheldconf</title>
      <link>https://mixed.example/articles/withheldconf-coach-college</link>
      <guid>withheldconf</guid>
      <pubDate>Wed, 31 Jul 2024 12:00:00 +0000</pubDate>
      <description>He signs a five-year deal.</description>
      <category>College Football</category>
    </item>
    <item>
      <title>Premier League opener preview withheldsoccer</title>
      <link>https://mixed.example/soccer/withheldsoccer-opener-preview</link>
      <guid>withheldsoccer</guid>
      <pubDate>Wed, 31 Jul 2024 12:30:00 +0000</pubDate>
      <description>Football is back.</description>
      <category>Football</category>
    </item>
  </channel>
</rss>`

// The team feed contains a title the strict policy would withhold ("Giants
// rally late"): under its team_dedicated policy it is still published.
const nflOnlyFeed = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <title>Team Site</title>
    <link>https://team.example/</link>
    <description>Official team news</description>
    <item>
      <title>Giants rally late teamkeepa</title>
      <link>https://team.example/news/teamkeepa-giants-rally</link>
      <guid>teamkeepa</guid>
      <pubDate>Wed, 31 Jul 2024 09:00:00 +0000</pubDate>
      <description>Training camp scrimmage ends with a late drive.</description>
    </item>
    <item>
      <title>Injury report before the preseason opener teamkeepb</title>
      <link>https://team.example/news/teamkeepb-injury-report</link>
      <guid>teamkeepb</guid>
      <pubDate>Wed, 31 Jul 2024 09:30:00 +0000</pubDate>
      <description>Two starters are limited.</description>
    </item>
  </channel>
</rss>`

var (
	withheldMarkers = []string{"withheldrej", "withheldweak", "withheldconf", "withheldsoccer"}
	acceptedMarkers = []string{"accepta", "acceptb"}
	teamMarkers     = []string{"teamkeepa", "teamkeepb"}
)

type gateWorkspace struct {
	env         map[string]string
	work        string
	dataDir     string
	contentDir  string
	sourcesPath string
}

func gateFeedServer(t *testing.T) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		switch r.URL.Path {
		case "/mixed.xml":
			_, _ = w.Write([]byte(mixedSportFeed))
		case "/team.xml":
			_, _ = w.Write([]byte(nflOnlyFeed))
		case "/pfn.xml":
			_, _ = w.Write([]byte(pfnIncidentFeed))
		case "/pft.xml":
			_, _ = w.Write([]byte(pftIncidentFeed))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	return ts
}

// newGateWorkspace writes a sources file (the mixed-sport source only when
// withMixed) and returns a hermetic binary environment. withRuleset points
// HSC_RELEVANCE_FILE at the committed conf/nfl_relevance.yaml.
func newGateWorkspace(t *testing.T, ts *httptest.Server, withMixed, mixedEnabled, withRuleset bool) gateWorkspace {
	t.Helper()
	work := t.TempDir()
	ws := gateWorkspace{
		work:        work,
		dataDir:     filepath.Join(work, "web", "data"),
		contentDir:  filepath.Join(work, "web", "content", "stories"),
		sourcesPath: filepath.Join(work, "sources.yaml"),
	}
	writeGateSources(t, ws.sourcesPath, ts, withMixed, mixedEnabled)
	teamsFile, err := findRepoFile("conf/teams.yaml")
	if err != nil {
		t.Fatal(err)
	}
	ws.env = map[string]string{
		"HSC_ENV":               "dev",
		"HSC_STORAGE_BACKEND":   "sqlite-file",
		"HSC_STORAGE_PATH":      filepath.Join(work, "huddlescope.db"),
		"HSC_SOURCES_FILE":      ws.sourcesPath,
		"HSC_TEAMS_FILE":        teamsFile,
		"HSC_DATA_DIR":          ws.dataDir,
		"HSC_HUGO_CONTENT_DIR":  ws.contentDir,
		"HSC_HEARTBEAT_FILE":    filepath.Join(ws.dataDir, "heartbeat.json"),
		"HSC_FEEDS_FILE":        filepath.Join(ws.dataDir, "feeds.json"),
		"HSC_DATA_FILE":         "homepage.json",
		"HSC_FAKE_NOW":          e2eFakeNow,
		"HSC_RUNNER_ORIGIN":     "e2e",
		"HSC_PUBLISH_SITE_DATA": "true",
		// Without a ruleset the env must point at a file that does not exist
		// (the default path is relative to the working directory).
		"HSC_RELEVANCE_FILE": filepath.Join(work, "no-ruleset.yaml"),
	}
	if withRuleset {
		rules, err := findRepoFile("conf/nfl_relevance.yaml")
		if err != nil {
			t.Fatal(err)
		}
		ws.env["HSC_RELEVANCE_FILE"] = rules
	}
	return ws
}

func writeGateSources(t *testing.T, path string, ts *httptest.Server, withMixed, mixedEnabled bool) {
	t.Helper()
	doc := "sources:\n" +
		"  - id: team-site\n    name: Team Site\n    url: " + ts.URL + "/team.xml\n    category: team-official\n    team: NYG\n    enabled: true\n" +
		"    admission: team_dedicated\n    admission_reason: Official team site news feed\n"
	if withMixed {
		enabled := "true"
		if !mixedEnabled {
			enabled = "false"
		}
		doc += "  - id: mixed-sports\n    name: Mixed Sports Daily\n    url: " + ts.URL + "/mixed.xml\n" +
			"    category: all-sports\n    verification: requires_nfl_filter\n    admission: strict\n    enabled: " + enabled + "\n"
	}
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (ws gateWorkspace) ingestAndExport(t *testing.T) {
	t.Helper()
	if res := runBinary(t, ws.env, "ingest", "run", "--mode", "primary", "--force"); res.exitCode != 0 {
		t.Fatalf("ingest run exit = %d (stdout=%q stderr=%q)", res.exitCode, res.stdout, res.stderr)
	}
	if res := runBinary(t, ws.env, "export", "run"); res.exitCode != 0 {
		t.Fatalf("export run exit = %d (stdout=%q stderr=%q)", res.exitCode, res.stdout, res.stderr)
	}
}

// allBytes returns every file written under the workspace (database, WAL,
// site data, story pages), keyed by path.
func (ws gateWorkspace) allBytes(t *testing.T) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.Walk(ws.work, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || path == ws.sourcesPath {
			return err
		}
		b, err := os.ReadFile(path) //nolint:gosec // test temp dir
		if err != nil {
			return err
		}
		out[path] = b
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// homepageURLs returns the distinct fixture article URLs that homepage.json
// exposes (story publishers and the latest-articles list).
func (ws gateWorkspace) homepageURLs(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(ws.dataDir, "homepage.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(data) {
		t.Fatalf("homepage.json is not valid JSON")
	}
	seen := map[string]bool{}
	for _, m := range fixtureURL.FindAllString(string(data), -1) {
		seen[m] = true
	}
	urls := make([]string, 0, len(seen))
	for u := range seen {
		urls = append(urls, u)
	}
	sort.Strings(urls)
	return urls
}

var fixtureURL = regexp.MustCompile(`https://(?:mixed|team)\.example/[A-Za-z0-9/_-]+`)

// storyPages returns the canonical paths of the story page projection in
// the exported homepage.json (issue #456): the pages travel with the
// snapshot itself, so the check reads them from there.
func (ws gateWorkspace) storyPages(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(ws.dataDir, "homepage.json"))
	if err != nil {
		t.Fatalf("read homepage.json: %v", err)
	}
	var snap struct {
		StoryPages []struct {
			Canonical string `json:"canonical"`
		} `json:"storyPages"`
	}
	if err := json.Unmarshal(data, &snap); err != nil {
		t.Fatal(err)
	}
	pages := make([]string, 0, len(snap.StoryPages))
	for _, p := range snap.StoryPages {
		pages = append(pages, p.Canonical)
	}
	sort.Strings(pages)
	return pages
}

func containsMarker(files map[string][]byte, marker string) []string {
	var hits []string
	for path, b := range files {
		if bytes.Contains(bytes.ToLower(b), []byte(marker)) {
			hits = append(hits, path)
		}
	}
	sort.Strings(hits)
	return hits
}

func filterURLs(urls []string, host string) []string {
	var out []string
	for _, u := range urls {
		if strings.Contains(u, host) {
			out = append(out, u)
		}
	}
	return out
}

func TestBinaryRelevanceGate_EndToEnd(t *testing.T) {
	t.Parallel()
	ts := gateFeedServer(t)

	gated := newGateWorkspace(t, ts, true, true, true)
	gated.ingestAndExport(t)
	files := gated.allBytes(t)

	// Withheld entries never reach the database or any exported file.
	for _, m := range withheldMarkers {
		if hits := containsMarker(files, m); len(hits) > 0 {
			t.Errorf("withheld entry %q leaked into %v", m, hits)
		}
	}
	urls := gated.homepageURLs(t)
	for _, m := range append(append([]string{}, acceptedMarkers...), teamMarkers...) {
		found := false
		for _, u := range urls {
			found = found || strings.Contains(u, m)
		}
		if !found {
			t.Errorf("published entry %q missing from homepage.json (%v)", m, urls)
		}
	}

	// feeds.json carries the gate counters of every source, and the mixed
	// source is reachable, not failed.
	var fh struct {
		Feeds []struct {
			SourceID string `json:"source_id"`
			Status   string `json:"status"`
			Error    string `json:"error"`
			NFLGate  *struct {
				RulesetVersion string `json:"ruleset_version"`
				Classified     int    `json:"classified"`
				Accepted       int    `json:"accepted"`
				Rejected       int    `json:"rejected"`
				Ambiguous      int    `json:"ambiguous"`
			} `json:"nfl_gate"`
		} `json:"feeds"`
		Summary struct {
			NFLGate *struct {
				Accepted int `json:"accepted"`
			} `json:"nfl_gate"`
		} `json:"summary"`
	}
	data, err := os.ReadFile(filepath.Join(gated.dataDir, "feeds.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &fh); err != nil {
		t.Fatal(err)
	}
	for _, f := range fh.Feeds {
		switch f.SourceID {
		case "mixed-sports":
			if f.NFLGate == nil || f.NFLGate.Classified != 6 || f.NFLGate.Accepted != 2 || f.NFLGate.Rejected+f.NFLGate.Ambiguous != 4 {
				t.Errorf("mixed-sports nfl_gate = %+v, want 6 classified, 2 accepted, 4 withheld", f.NFLGate)
			}
			if f.Status == "failed" || f.Error != "" {
				t.Errorf("filtered content reported as a feed failure: status %q error %q", f.Status, f.Error)
			}
		case "team-site":
			if f.NFLGate == nil || f.NFLGate.Classified != 2 || f.NFLGate.Accepted != 2 {
				t.Errorf("team-site nfl_gate = %+v, want 2 classified and 2 admitted", f.NFLGate)
			}
		}
	}

	// The team feed exports exactly what it exports alone: the mixed
	// source changes nothing for it.
	baseline := newGateWorkspace(t, ts, false, false, true)
	baseline.ingestAndExport(t)
	if got, want := filterURLs(urls, "team.example"), filterURLs(baseline.homepageURLs(t), "team.example"); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("team feed output changed by the mixed source:\n got %v\nwant %v", got, want)
	}

	// Rollback: disabling the mixed source keeps its published stories and
	// their public URLs and story pages.
	beforeURLs := filterURLs(urls, "mixed.example")
	beforePages := gated.storyPages(t)
	writeGateSources(t, gated.sourcesPath, ts, true, false)
	gated.ingestAndExport(t)
	if got := filterURLs(gated.homepageURLs(t), "mixed.example"); strings.Join(got, "\n") != strings.Join(beforeURLs, "\n") {
		t.Errorf("disabling the source changed its published stories:\n got %v\nwant %v", got, beforeURLs)
	}
	afterPages := gated.storyPages(t)
	for _, p := range beforePages {
		if i := sort.SearchStrings(afterPages, p); i >= len(afterPages) || afterPages[i] != p {
			t.Errorf("story page %s disappeared after disabling the source", p)
		}
	}
	for _, m := range withheldMarkers {
		if hits := containsMarker(gated.allBytes(t), m); len(hits) > 0 {
			t.Errorf("withheld entry %q leaked after rollback into %v", m, hits)
		}
	}
}

// TestBinaryRelevanceShadow_StoresNothing: the shadow run reads the feed and
// reports decisions, but writes no database, site data or story page.
func TestBinaryRelevanceShadow_StoresNothing(t *testing.T) {
	t.Parallel()
	ts := gateFeedServer(t)
	ws := newGateWorkspace(t, ts, true, false, true)

	res := runBinary(t, ws.env, "relevance", "shadow", "--output", "json")
	if res.exitCode != 0 {
		t.Fatalf("relevance shadow exit = %d (stdout=%q stderr=%q)", res.exitCode, res.stdout, res.stderr)
	}
	var doc struct {
		Sources []struct {
			SourceID   string `json:"source_id"`
			Classified int    `json:"classified"`
			Accepted   int    `json:"accepted"`
		} `json:"sources"`
	}
	if err := json.Unmarshal([]byte(res.stdout), &doc); err != nil {
		t.Fatalf("shadow output is not JSON: %v\n%s", err, res.stdout)
	}
	if len(doc.Sources) != 1 || doc.Sources[0].SourceID != "mixed-sports" || doc.Sources[0].Classified != 6 || doc.Sources[0].Accepted != 2 {
		t.Fatalf("shadow report = %+v, want mixed-sports with 6 classified and 2 accepted", doc.Sources)
	}
	if files := ws.allBytes(t); len(files) != 0 {
		var paths []string
		for p := range files {
			paths = append(paths, p)
		}
		t.Fatalf("shadow run wrote files: %v", paths)
	}
}

// pfnIncidentFeed reproduces the December 2, 2026 incident (GATE-01, #334):
// Pro Football Network served NBA/WNBA stories that were published because
// the source was "national" and "confirmed_xml", hence ungated. The four
// article URLs are the reported ones; titles and descriptions are synthetic,
// metadata-only reproductions. The last two items are synthetic positive
// controls (genuine NFL news from the same publisher).
const pfnIncidentFeed = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <title>Pro Football Network</title>
    <link>https://www.profootballnetwork.com/</link>
    <description>Synthetic reproduction</description>
    <item>
      <title>Luka Doncic sparks fan debate with stance on Lakers future pfnleaka</title>
      <link>https://www.profootballnetwork.com/nba/luka-doncic-lakers-future-fans-react/</link>
      <guid>pfnleaka</guid>
      <pubDate>Wed, 31 Jul 2024 10:00:00 +0000</pubDate>
      <description>Fans react.</description>
    </item>
    <item>
      <title>Hoops fans unforgiving as LeBron James revisits 2011 Finals pfnleakb</title>
      <link>https://www.profootballnetwork.com/nba/lebron-james-2011-finals-fans-react/</link>
      <guid>pfnleakb</guid>
      <pubDate>Wed, 31 Jul 2024 10:10:00 +0000</pubDate>
      <description>Fans react.</description>
    </item>
    <item>
      <title>Jason Whitlock claims the Liberty want Caitlin Clark as the bad guy pfnleakc</title>
      <link>https://www.profootballnetwork.com/wnba/whitlock-stephanie-white-kelsey-mitchell-liberty/</link>
      <guid>pfnleakc</guid>
      <pubDate>Wed, 31 Jul 2024 10:20:00 +0000</pubDate>
      <description>Podcast reaction.</description>
    </item>
    <item>
      <title>Knicks superfan starstruck meeting LeBron James pfnleakd</title>
      <link>https://www.profootballnetwork.com/nba/chalamet-starstruck-lebron-james-podcast/</link>
      <guid>pfnleakd</guid>
      <pubDate>Wed, 31 Jul 2024 10:30:00 +0000</pubDate>
      <description>Podcast reaction.</description>
    </item>
    <item>
      <title>NFL trade deadline: Kansas City Chiefs land a pass rusher pfnkeepa</title>
      <link>https://www.profootballnetwork.com/chiefs-trade-deadline-pass-rusher-pfnkeepa/</link>
      <guid>pfnkeepa</guid>
      <pubDate>Wed, 31 Jul 2024 11:00:00 +0000</pubDate>
      <description>The Chiefs add depth on the edge.</description>
    </item>
    <item>
      <title>Atlanta Falcons sign quarterback to the practice squad pfnkeepb</title>
      <link>https://www.profootballnetwork.com/falcons-practice-squad-quarterback-pfnkeepb/</link>
      <guid>pfnkeepb</guid>
      <pubDate>Wed, 31 Jul 2024 11:30:00 +0000</pubDate>
      <description>Roster move ahead of Week 13.</description>
    </item>
  </channel>
</rss>`

func writePFNSources(t *testing.T, path string, ts *httptest.Server, admission string) {
	t.Helper()
	doc := "sources:\n  - id: pfn\n    name: Pro Football Network\n    url: " + ts.URL + "/pfn.xml\n" +
		"    category: national\n    verification: confirmed_xml\n    enabled: true\n" + admission
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestBinaryAdmission_PFNIncident (#334): a source labelled national and
// confirmed_xml no longer bypasses the gate. Under its strict policy the
// reported NBA/WNBA stories never reach the database or any exported file,
// while PFN's NFL news is still published; a sources file without an
// admission policy fails closed instead of ingesting ungated.
func TestBinaryAdmission_PFNIncident(t *testing.T) {
	t.Parallel()
	ts := gateFeedServer(t)
	leaks := []string{"pfnleaka", "pfnleakb", "pfnleakc", "pfnleakd"}

	ws := newGateWorkspace(t, ts, false, false, true)
	writePFNSources(t, ws.sourcesPath, ts, "    admission: strict\n")
	ws.ingestAndExport(t)
	files := ws.allBytes(t)
	for _, m := range leaks {
		if hits := containsMarker(files, m); len(hits) > 0 {
			t.Errorf("reported PFN leak %q reached %v", m, hits)
		}
	}
	homepage, err := os.ReadFile(filepath.Join(ws.dataDir, "homepage.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"pfnkeepa", "pfnkeepb"} {
		if !bytes.Contains(bytes.ToLower(homepage), []byte(m)) {
			t.Errorf("legitimate PFN NFL story %q missing from homepage.json", m)
		}
	}

	// Config omission: no admission policy -> ingest refuses to run.
	missing := newGateWorkspace(t, ts, false, false, true)
	writePFNSources(t, missing.sourcesPath, ts, "")
	res := runBinary(t, missing.env, "ingest", "run", "--mode", "primary", "--force")
	if res.exitCode == 0 || !strings.Contains(res.stdout+res.stderr, "admission policy is required") {
		t.Errorf("ingest without an admission policy: exit %d, output %q; want a configuration failure", res.exitCode, res.stdout+res.stderr)
	}
	for _, m := range append(leaks, "pfnkeepa") {
		if hits := containsMarker(missing.allBytes(t), m); len(hits) > 0 {
			t.Errorf("ingest without a policy stored %q in %v", m, hits)
		}
	}
}
