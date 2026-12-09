//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// Issue #344 (EVID-05): the Tyler Shough incident through the real binary,
// offline: fixture feeds -> ingest (admission, persistence) -> export
// (grouping, evidence and team resolution, scoring, snapshot, story pages)
// -> package -> restore validation -> audit against the pre-EVID published
// state -> restore -> Hugo. The feeds come from the golden corpus
// (internal/domain/testdata/evidence_golden/shough.yaml), shifted to the
// e2e clock; the sources keep their production policies from
// conf/sources.yaml.

type incidentArticle struct {
	ID          string    `yaml:"id"`
	Source      string    `yaml:"source"`
	PublishedAt time.Time `yaml:"published_at"`
	URL         string    `yaml:"url"`
	Title       string    `yaml:"title"`
	Summary     string    `yaml:"summary"`
	Author      string    `yaml:"author"`
}

type incidentCorpus struct {
	Now     time.Time `yaml:"now"`
	Sources []struct {
		ID          string `yaml:"id"`
		Name        string `yaml:"name"`
		Publication string `yaml:"publication"`
	} `yaml:"sources"`
	Cases []struct {
		Name     string            `yaml:"name"`
		Articles []incidentArticle `yaml:"articles"`
	} `yaml:"cases"`
}

func loadIncident(t *testing.T) (incidentCorpus, []incidentArticle) {
	t.Helper()
	path, err := findRepoFile("internal/domain/testdata/evidence_golden/shough.yaml")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path) //nolint:gosec // committed test data
	if err != nil {
		t.Fatal(err)
	}
	var c incidentCorpus
	if err := yaml.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	for _, cs := range c.Cases {
		if cs.Name == "shough-incident" {
			return c, cs.Articles
		}
	}
	t.Fatal("shough-incident case missing")
	return c, nil
}

// incidentFeeds renders one RSS document per source, with the publication
// times shifted so the corpus clock lands on the e2e clock.
func incidentFeeds(t *testing.T, corpusNow time.Time, arts []incidentArticle) map[string][]byte {
	t.Helper()
	fake, err := time.Parse(time.RFC3339, e2eFakeNow)
	if err != nil {
		t.Fatal(err)
	}
	shift := fake.Sub(corpusNow)
	type item struct {
		Title       string `xml:"title"`
		Link        string `xml:"link"`
		GUID        string `xml:"guid"`
		PubDate     string `xml:"pubDate"`
		Description string `xml:"description"`
		Creator     string `xml:"http://purl.org/dc/elements/1.1/ creator,omitempty"`
	}
	bySource := map[string][]item{}
	for _, a := range arts {
		bySource[a.Source] = append(bySource[a.Source], item{Title: a.Title, Link: a.URL, GUID: "evid05-" + a.ID,
			PubDate: a.PublishedAt.Add(shift).UTC().Format(time.RFC1123Z), Description: a.Summary, Creator: a.Author})
	}
	out := map[string][]byte{}
	for src, items := range bySource {
		doc := struct {
			XMLName xml.Name `xml:"rss"`
			Version string   `xml:"version,attr"`
			Channel struct {
				Title string `xml:"title"`
				Link  string `xml:"link"`
				Items []item `xml:"item"`
			} `xml:"channel"`
		}{Version: "2.0"}
		doc.Channel.Title, doc.Channel.Link, doc.Channel.Items = src, "https://fixture.invalid/"+src, items
		b, err := xml.MarshalIndent(doc, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		out[src] = append([]byte(xml.Header), b...)
	}
	return out
}

// writeIncidentSources declares every incident source with its production
// entry from conf/sources/ (category, publication, admission policy),
// pointed at the fixture server and enabled; publishers that are not
// configured feeds use the corpus declaration under the strict policy.
func writeIncidentSources(t *testing.T, path, base string, corpus incidentCorpus, feeds map[string][]byte) {
	t.Helper()
	// Issue #400: the sources registry is a directory, one file per league.
	confDir, err := findRepoFile("conf/sources")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(confDir) //nolint:gosec // committed config
	if err != nil {
		t.Fatal(err)
	}
	var conf struct {
		Sources []map[string]any `yaml:"sources"`
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(confDir, e.Name())) //nolint:gosec // committed config
		if err != nil {
			t.Fatal(err)
		}
		var one struct {
			Sources []map[string]any `yaml:"sources"`
		}
		if err := yaml.Unmarshal(b, &one); err != nil {
			t.Fatal(err)
		}
		conf.Sources = append(conf.Sources, one.Sources...)
	}
	byID := map[string]map[string]any{}
	for _, s := range conf.Sources {
		byID[fmt.Sprint(s["id"])] = s
	}
	for _, s := range corpus.Sources {
		if _, ok := byID[s.ID]; !ok {
			byID[s.ID] = map[string]any{"id": s.ID, "name": s.Name, "publication": s.Publication,
				"category": "national", "admission": "strict"}
		}
	}
	ids := make([]string, 0, len(feeds))
	for id := range feeds {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var out struct {
		Sources []map[string]any `yaml:"sources"`
	}
	for _, id := range ids {
		s, ok := byID[id]
		if !ok {
			t.Fatalf("source %s is neither configured nor declared", id)
		}
		s["url"] = base + "/" + id + ".xml"
		s["enabled"] = true
		delete(s, "poll_interval")
		delete(s, "max_entries")
		out.Sources = append(out.Sources, s)
	}
	doc, err := yaml.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, doc, 0o600); err != nil {
		t.Fatal(err)
	}
}

// homepageStory is the part of a homepage.json story the test reads.
type homepageStory struct {
	ID               string   `json:"id"`
	Title            string   `json:"title"`
	Teams            []string `json:"teams"`
	EvidenceLevelCSS string   `json:"evidenceLevelCSS"`
	EvidenceReasons  []string `json:"evidenceReasons"`
	Publishers       []struct {
		URL string `json:"url"`
	} `json:"publishers"`
}

func readHomepage(t *testing.T, path string) (map[string]any, []homepageStory) {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // test temp dir
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	var typed struct {
		Stories []homepageStory `json:"stories"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &typed); err != nil {
		t.Fatal(err)
	}
	return raw, typed.Stories
}

func storyWithURL(stories []homepageStory, url string) *homepageStory {
	for i := range stories {
		for _, p := range stories[i].Publishers {
			if p.URL == url {
				return &stories[i]
			}
		}
	}
	return nil
}

func TestBinaryEvidenceGolden_ShoughIncident(t *testing.T) {
	t.Parallel()
	corpus, arts := loadIncident(t)
	byID := map[string]incidentArticle{}
	for _, a := range arts {
		byID[a.ID] = a
	}
	feeds := incidentFeeds(t, corpus.Now, arts)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := feeds[strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/"), ".xml")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write(body)
	}))
	t.Cleanup(ts.Close)

	ws := newGateWorkspace(t, ts, false, false, true)
	writeIncidentSources(t, ws.sourcesPath, ts.URL, corpus, feeds)
	for env, rel := range map[string]string{
		"HSC_EVIDENCE_FILE":   "conf/evidence.yaml",
		"HSC_CLUSTERING_FILE": "conf/clustering.yaml",
		"HSC_ENTITIES_FILE":   "conf/entities.yaml",
	} {
		p, err := findRepoFile(rel)
		if err != nil {
			t.Fatal(err)
		}
		ws.env[env] = p
	}

	// Ingest with the production 24h lookback: an article older than the
	// lookback at the e2e clock is ingested by an earlier run 30 minutes
	// after its publication, as the scheduled ingest would have. Runs are
	// grouped (each covers every article of the previous 24h) because the
	// fixture feeds share one host and the fetcher spaces requests to a
	// host by a second. Then export at the e2e clock; a replayed ingest and
	// export leave the same homepage.
	fake, err := time.Parse(time.RFC3339, e2eFakeNow)
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range earlyIngests(arts, fake.Sub(corpus.Now), fake, 24*time.Hour) {
		env := map[string]string{}
		for k, v := range ws.env {
			env[k] = v
		}
		env["HSC_FAKE_NOW"] = at.UTC().Format(time.RFC3339)
		if res := runBinary(t, env, "ingest", "run", "--mode", "primary", "--force"); res.exitCode != 0 {
			t.Fatalf("ingest at %s exit = %d (%s %s)", at, res.exitCode, res.stdout, res.stderr)
		}
	}
	var first []byte
	homepagePath := filepath.Join(ws.dataDir, "homepage.json")
	for i := 0; i < 2; i++ {
		ws.ingestAndExport(t)
		b, err := os.ReadFile(homepagePath) //nolint:gosec // test temp dir
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = b
		} else if !bytes.Equal(stripGenerated(b), stripGenerated(first)) {
			t.Error("a replayed ingest changed homepage.json")
		}
	}

	raw, stories := readHomepage(t, homepagePath)
	incident := storyWithURL(stories, byID["nfltr"].URL)
	if incident == nil {
		t.Fatalf("the incident story is not on the homepage: %+v", stories)
	}
	for _, id := range []string{"yahoo", "pft", "cbs", "sportsnet", "nflcom"} {
		if s := storyWithURL(stories, byID[id].URL); s != nil && s.ID != incident.ID {
			t.Errorf("%s is not grouped with the incident (story %q)", id, s.Title)
		}
	}
	if incident.EvidenceLevelCSS != "reported" {
		t.Errorf("incident evidence = %q, want reported (reasons %v)", incident.EvidenceLevelCSS, incident.EvidenceReasons)
	}
	if strings.Join(incident.Teams, ",") != "new-orleans-saints" {
		t.Errorf("incident teams = %v, want the Saints only", incident.Teams)
	}
	reasons := strings.Join(incident.EvidenceReasons, ",")
	for _, want := range []string{"single_origin", "unknown_origin", "copies_collapsed"} {
		if !strings.Contains(reasons, want) {
			t.Errorf("incident reasons %v lack %s", incident.EvidenceReasons, want)
		}
	}
	for _, never := range []string{"speculation", "independent_corroboration"} {
		if strings.Contains(reasons, never) {
			t.Errorf("incident reasons %v contain %s", incident.EvidenceReasons, never)
		}
	}
	recap := storyWithURL(stories, byID["recap"].URL)
	if recap == nil || strings.Join(recap.Teams, ",") != "cincinnati-bengals,new-orleans-saints" {
		t.Errorf("the Saints-Bengals game must keep both teams: %+v", recap)
	}

	// Package and validate the snapshot as the restore path does. The
	// export writes story pages to <HSC_HUGO_CONTENT_DIR>/stories, the
	// directory production packages (web/content/stories).
	pagesDir := filepath.Join(ws.contentDir, "stories")
	pkg := filepath.Join(ws.work, "dist", "site-snapshot")
	if res := runBinary(t, ws.env, "export", "package", "--data-dir", ws.dataDir, "--content-dir", pagesDir, "--out", pkg); res.exitCode != 0 {
		t.Fatalf("export package exit = %d (%s %s)", res.exitCode, res.stdout, res.stderr)
	}
	archive := pkg + ".tar.gz"
	if res := runBinary(t, ws.env, "export", "validate", "--artifact", archive, "--admission"); res.exitCode != 0 {
		t.Fatalf("export validate --admission exit = %d (%s %s)", res.exitCode, res.stdout, res.stderr)
	}

	// Audit against the pre-EVID published state: the incident was labelled
	// Unverified (legacy integer level) and listed on the Bengals and
	// Packers pages.
	legacy := legacyBaseline(t, raw, incident.ID)
	auditRes := runBinary(t, ws.env, "export", "audit", "--baseline", legacy, "--candidate", homepagePath,
		"--candidate-content", pagesDir, "--check-url", byID["nfltr"].URL,
		"--expect-evidence", "reported,corroborated,confirmed", "--expect-teams", "new-orleans-saints", "-o", "json")
	if auditRes.exitCode != 0 {
		t.Fatalf("export audit exit = %d (%s %s)", auditRes.exitCode, auditRes.stdout, auditRes.stderr)
	}
	var audit struct {
		Review map[string]int `json:"review"`
		Pages  int            `json:"pages_checked"`
		Checks []struct {
			Before struct {
				Evidence string `json:"evidence"`
			} `json:"before"`
			After struct {
				Evidence string   `json:"evidence"`
				Claims   []string `json:"claims"`
				Origins  int      `json:"origins"`
			} `json:"after"`
		} `json:"url_checks"`
	}
	if err := json.Unmarshal([]byte(auditRes.stdout), &audit); err != nil {
		t.Fatalf("audit JSON: %v\n%s", err, auditRes.stdout)
	}
	if audit.Review["rumor_labels_removed"] != 1 || audit.Review["team_links_removed"] != 2 || audit.Review["rumor_labels_after"] != 0 {
		t.Errorf("audit review = %v, want one rumor label and two team links removed, none left", audit.Review)
	}
	if audit.Pages != len(stories) {
		t.Errorf("audit checked %d story pages, want %d", audit.Pages, len(stories))
	}
	if len(audit.Checks) != 1 || audit.Checks[0].Before.Evidence != "unverified" || audit.Checks[0].After.Evidence != "reported" ||
		!containsAll(audit.Checks[0].After.Claims, "injury=reported", "absence_weeks=reported") {
		t.Errorf("audit url check = %+v", audit.Checks)
	}

	// Restore the validated package into a fresh workspace and render it.
	restored := filepath.Join(t.TempDir(), "restored")
	rData, rContent := filepath.Join(restored, "data"), filepath.Join(restored, "stories")
	if res := runBinary(t, ws.env, "export", "restore", "--artifact", archive, "--data-dir", rData, "--content-dir", rContent, "--force"); res.exitCode != 0 {
		t.Fatalf("export restore exit = %d (%s %s)", res.exitCode, res.stdout, res.stderr)
	}
	out := buildHugoSite(t, rData, rContent)
	if out == "" {
		return
	}
	page := func(rel string) string {
		b, err := os.ReadFile(filepath.Join(out, rel)) //nolint:gosec // test temp dir
		if err != nil {
			return ""
		}
		return string(b)
	}
	const incidentText = "Out Indefinitely Due To AC Joint Injury"
	if saints := page("teams/new-orleans-saints/index.html"); !strings.Contains(saints, incidentText) {
		t.Error("the Saints team page does not list the incident")
	}
	bengals := page("teams/cincinnati-bengals/index.html")
	if strings.Contains(bengals, "Shough Out Indefinitely") || strings.Contains(bengals, "out indefinitely") {
		t.Error("the Bengals team page lists the Shough injury")
	}
	if !strings.Contains(bengals, "Bengals beat Saints") {
		t.Error("the Bengals team page misses the Saints-Bengals game")
	}
	// A missing team page (this workspace has no league registry: the pages
	// stay at /teams/<slug>/) must fail, not read as a page listing nothing.
	for _, team := range []string{"new-orleans-saints", "cincinnati-bengals", "green-bay-packers"} {
		if page("teams/"+team+"/index.html") == "" {
			t.Errorf("team page teams/%s/ was not rendered", team)
		}
	}
	if packers := page("teams/green-bay-packers/index.html"); strings.Contains(packers, "Shough") {
		t.Error("the Packers team page lists the Shough injury")
	}
	// The incident's story page and every card of it carry the Reported
	// note, never the Unverified badge.
	cards := regexp.MustCompile(`(?s)<article[^>]*data-evidence="([a-z]+)"[^>]*>.*?</article>`)
	seen := 0
	for path, b := range renderedFiles(t, out) {
		for _, m := range cards.FindAllSubmatch(b, -1) {
			if !bytes.Contains(m[0], []byte(incidentText)) {
				continue
			}
			seen++
			if string(m[1]) != "reported" || bytes.Contains(m[0], []byte(">Unverified<")) {
				t.Errorf("%s: incident card evidence %q", path, m[1])
			}
		}
	}
	if seen == 0 {
		t.Error("no rendered card shows the incident")
	}
}

// earlyIngests returns the ingest times, before now, that bring every
// article older than the lookback at now within the lookback of a run:
// greedily, each run as late as the earliest article it must still see
// allows, so it also sees the articles after it.
func earlyIngests(arts []incidentArticle, shift time.Duration, now time.Time, lookback time.Duration) []time.Time {
	var pub []time.Time
	for _, a := range arts {
		if at := a.PublishedAt.Add(shift); at.Before(now.Add(-lookback)) {
			pub = append(pub, at)
		}
	}
	sort.Slice(pub, func(i, j int) bool { return pub[i].Before(pub[j]) })
	var runs []time.Time
	for _, p := range pub {
		if n := len(runs); n > 0 && !p.After(runs[n-1]) {
			continue // already seen by the previous run
		}
		runs = append(runs, p.Add(lookback-time.Hour))
	}
	return runs
}

// legacyBaseline writes the candidate homepage as the pre-EVID export
// published it: the incident labelled Unverified with a legacy integer
// level and the opponent and next opponent as teams.
func legacyBaseline(t *testing.T, raw map[string]any, storyID string) string {
	t.Helper()
	stories, _ := raw["stories"].([]any)
	found := false
	for _, s := range stories {
		st, _ := s.(map[string]any)
		if st["id"] != storyID {
			continue
		}
		found = true
		st["evidenceLevel"] = 1
		for _, k := range []string{"evidenceLevelCSS", "evidenceReasons", "evidenceRuleset", "evidenceAttribution",
			"evidenceClaims", "evidenceReports", "evidenceOrigins"} {
			delete(st, k)
		}
		st["teams"] = []string{"cincinnati-bengals", "green-bay-packers", "new-orleans-saints"}
	}
	if !found {
		t.Fatalf("story %s not in the homepage", storyID)
	}
	b, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "legacy-homepage.json")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func containsAll(have []string, want ...string) bool {
	set := map[string]bool{}
	for _, h := range have {
		set[h] = true
	}
	for _, w := range want {
		if !set[w] {
			return false
		}
	}
	return true
}
