//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// Issue #317 (ML-12): deterministic multi-league integration fixtures. The
// real binary ingests one feed per competition (NFL, CFL, NCAA FBS and FCS,
// and the UFL since issue #393) plus a mixed-sport feed, with the committed registry, rulesets and teams,
// and exports the snapshot. The tests prove, offline:
//   - every enabled league publishes its own stories and nothing else;
//   - withheld (ambiguous, unsupported) entries reach no exported file;
//   - consecutive refreshes lose no news and keep the snapshot stable;
//   - a provider outage, an empty feed or a missing/stale competition catalog
//     degrades only what it must and never drops already published news;
//   - `ingest status` reports per-league freshness, admission counters and
//     the catalog;
//   - the snapshot, runtime and database stay within the budgets of
//     docs/multi-league-release.md.
// Every item carries a marker token that no ruleset matches.

// multiLeagueNow sits in season for every league (CFL May-Nov, NCAA Aug-Jan).
const multiLeagueNow = "2026-10-15T14:00:00Z"

func mlItem(guid, title, link, summary, category string, hour int) string {
	b := &strings.Builder{}
	fmt.Fprintf(b, "    <item>\n      <title>%s</title>\n      <link>%s</link>\n      <guid>%s</guid>\n", title, link, guid)
	fmt.Fprintf(b, "      <pubDate>Thu, 15 Oct 2026 %02d:00:00 +0000</pubDate>\n", hour)
	if summary != "" {
		fmt.Fprintf(b, "      <description>%s</description>\n", summary)
	}
	if category != "" {
		fmt.Fprintf(b, "      <category>%s</category>\n", category)
	}
	b.WriteString("    </item>\n")
	return b.String()
}

func mlFeed(title string, items ...string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <title>` + title + `</title>
    <link>https://feeds.example/</link>
    <description>` + title + `</description>
` + strings.Join(items, "") + `  </channel>
</rss>`
}

// mlFeeds are the fixture feeds by path. Titles reuse reviewed cases of the
// competition golden corpus (internal/domain/testdata/competition).
var mlFeeds = map[string]string{
	"/nfl.xml": mlFeed("NFL Wire",
		mlItem("mlnfla", "Buffalo Bills clinch the AFC East with a late field goal mlnfla", "https://nfl.example/nfl/bills/mlnfla-bills-clinch", "", "", 8),
		mlItem("mlnflb", "Week 7 injury report roundup mlnflb", "https://nfl.example/nfl/mlnflb-week-7-injury-report", "", "", 9),
		mlItem("mlxfer", "Kansas City Chiefs sign UFL MVP to a futures contract mlxfer", "https://wire.example/news/mlxfer-chiefs-sign-ufl-mvp", "", "", 13),
	),
	"/cfl.xml": mlFeed("CFL Wire",
		mlItem("mlcfla", "Argonauts edge Alouettes to reach the Grey Cup mlcfla", "https://cfl.example/cfl/mlcfla-argonauts-edge-alouettes", "", "", 8),
		mlItem("mlcflb", "Toronto Argonauts trade receiver to Hamilton for 2027 draft pick mlcflb", "https://cfl.example/cfl/mlcflb-argonauts-trade-receiver", "", "", 10),
	),
	"/ncaa.xml": mlFeed("College Wire",
		mlItem("mlfbsa", "Indiana Downs UCLA, 31-21, to Claim Big Ten Football Championship mlfbsa", "https://college.example/news/mlfbsa-indiana-big-ten-title", "", "", 8),
		mlItem("mlfbsb", "Alabama football lands commitment from five-star quarterback mlfbsb", "https://college.example/news/mlfbsb-alabama-commitment", "", "", 9),
		mlItem("mlfcsa", "Montana State opens the FCS playoffs at home mlfcsa", "https://college.example/fcs/mlfcsa-montana-state-playoffs", "", "", 10),
		mlItem("mlfcsb", "Harvard football beats Yale to clinch a share of the Ivy League title mlfcsb", "https://college.example/news/mlfcsb-harvard-beats-yale", "", "", 11),
		mlItem("mlheldcollege", "College football coaching carousel heats up mlheldcollege", "https://college.example/news/mlheldcollege-carousel", "", "", 11),
		mlItem("mlheldbb", "Kentucky basketball lands five-star point guard mlheldbb", "https://college.example/news/mlheldbb-kentucky-basketball", "", "", 12),
	),
	// The UFL (issue #393, ML-15): its own news, a nickname-only headline
	// that stays withheld, and the NFL/UFL transaction the NFL wire also
	// carries under the same canonical link: one story of both leagues.
	"/ufl.xml": mlFeed("UFL Wire",
		mlItem("mlufla", "Louisville Kings win the United Bowl mlufla", "https://ufl.example/ufl/mlufla-kings-win-united-bowl", "", "", 8),
		mlItem("mluflb", "Rick Neuheisel named first head coach of the Colorado Stampede mluflb", "https://ufl.example/news/mluflb-stampede-hire-neuheisel", "", "", 9),
		mlItem("mlheldstorm", "Storm sign former practice squad receiver mlheldstorm", "https://ufl.example/news/mlheldstorm-storm-sign-receiver", "", "", 10),
		mlItem("mlxfer", "Kansas City Chiefs sign UFL MVP to a futures contract mlxfer", "https://wire.example/news/mlxfer-chiefs-sign-ufl-mvp", "", "", 13),
	),
	"/mixed.xml": mlFeed("Mixed Sports Daily",
		mlItem("mlcross", "Buffalo Bills sign CFL sack leader to a two-year deal mlcross", "https://mixed.example/articles/mlcross-bills-sign-cfl-sack-leader", "", "", 12),
		mlItem("mlheldweak", "Lions rally late to win the division mlheldweak", "https://mixed.example/articles/mlheldweak-lions-rally", "", "", 9),
		mlItem("mlheldsoccer", "Premier League leaders drop points at home mlheldsoccer", "https://mixed.example/soccer/mlheldsoccer-premier-league", "", "", 10),
		mlItem("mlheldhockey", "Maple Leafs win in overtime behind a hat trick mlheldhockey", "https://mixed.example/hockey/mlheldhockey-maple-leafs", "", "", 11),
	),
}

// mlExpected maps each accepted marker to the leagues its story must carry.
var mlExpected = map[string][]string{
	"mlnfla": {"nfl"}, "mlnflb": {"nfl"},
	"mlcfla": {"cfl"}, "mlcflb": {"cfl"},
	"mlfbsa": {"ncaa-fbs"}, "mlfbsb": {"ncaa-fbs"},
	"mlfcsa": {"ncaa-fcs"}, "mlfcsb": {"ncaa-fcs"},
	"mlufla": {"ufl"}, "mluflb": {"ufl"},
	"mlcross": {"nfl", "cfl"},
	"mlxfer":  {"nfl", "ufl"},
}

var mlWithheld = []string{"mlheldcollege", "mlheldbb", "mlheldweak", "mlheldsoccer", "mlheldhockey", "mlheldstorm"}

// mlServer serves the fixture feeds; a path can be switched to an HTTP
// failure or to an empty channel at run time.
type mlServer struct {
	*httptest.Server
	mu     sync.Mutex
	status map[string]int
	empty  map[string]bool
	extra  map[string]string
}

func newMLServer(t *testing.T) *mlServer {
	t.Helper()
	s := &mlServer{status: map[string]int{}, empty: map[string]bool{}, extra: map[string]string{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		status, empty := s.status[r.URL.Path], s.empty[r.URL.Path]
		body, ok := mlFeeds[r.URL.Path]
		if extra, isExtra := s.extra[r.URL.Path]; isExtra {
			body, ok = extra, true
		}
		s.mu.Unlock()
		switch {
		case !ok:
			http.NotFound(w, r)
		case status != 0:
			w.WriteHeader(status)
		default:
			w.Header().Set("Content-Type", "application/rss+xml")
			if empty {
				body = mlFeed("Empty")
			}
			_, _ = w.Write([]byte(body))
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *mlServer) set(path string, status int, empty bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status[path], s.empty[path] = status, empty
}

type mlWorkspace struct {
	env     map[string]string
	work    string
	dataDir string
	dbPath  string
	clock   *mlFakeClock
}

// mlFakeClock hands out a monotonically advancing fake clock shared by every
// refresh of one simulation (issue #584). The run record — finished_at
// included — now lives on the injected clock, and the run history is stored
// with second precision, so two cycles inside one fake second tie on
// finished_at and LastAttempt cannot tell them apart. Real supervisor cycles
// are spaced apart, so the simulated one is too: each refresh advances the
// clock by at least a second (more when the real elapsed time exceeds that).
type mlFakeClock struct {
	mu       sync.Mutex
	start    time.Time
	lastStep time.Duration
}

// step returns the next strictly-larger fake-clock offset from the simulation
// start, in whole seconds.
func (c *mlFakeClock) step() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	off := time.Since(c.start).Truncate(time.Second)
	if off <= c.lastStep {
		off = c.lastStep + time.Second
	}
	c.lastStep = off
	return off
}

// mlSources is the sources file of the fixture feeds: one dedicated source
// per league, one NCAA source covering FBS and FCS, one mixed-sport source.
func mlSources(url string, extra string) string {
	src := func(id, path, leagues, scope, admission string) string {
		s := "  - id: " + id + "\n    name: " + id + "\n    url: " + url + path + "\n    category: national\n    enabled: true\n" +
			"    leagues: " + leagues + "\n    scope: " + scope + "\n    admission: " + admission + "\n"
		if admission != "strict" {
			s += "    admission_reason: Fixture feed scoped to one competition\n"
		}
		return s
	}
	return "sources:\n" +
		src("nfl-wire", "/nfl.xml", "[nfl]", "dedicated", "nfl_dedicated") +
		src("cfl-wire", "/cfl.xml", "[cfl]", "dedicated", "strict") +
		src("ncaa-wire", "/ncaa.xml", "[ncaa]", "mixed", "strict") +
		src("ufl-wire", "/ufl.xml", "[ufl]", "mixed", "strict") +
		src("mixed-wire", "/mixed.xml", "[nfl, cfl, ncaa]", "mixed", "strict") + extra
}

// newMLWorkspace builds a hermetic environment with the committed
// conf/leagues.yaml, conf/competition_rules.yaml, conf/nfl_relevance.yaml and
// conf/teams/ (overridable through confOverride).
func newMLWorkspace(t *testing.T, s *mlServer, confOverride map[string]string, extraSources string) mlWorkspace {
	t.Helper()
	work := t.TempDir()
	ws := mlWorkspace{work: work, dataDir: filepath.Join(work, "web", "data"), dbPath: filepath.Join(work, "huddlescope.db"), clock: &mlFakeClock{start: time.Now()}}
	sourcesPath := filepath.Join(work, "sources.yaml")
	if err := os.WriteFile(sourcesPath, []byte(mlSources(s.URL, extraSources)), 0o600); err != nil {
		t.Fatal(err)
	}
	conf := func(env, rel string) string {
		if v, ok := confOverride[env]; ok {
			return v
		}
		p, err := findRepoFile(rel)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	ws.env = map[string]string{
		"HSC_ENV":                    "dev",
		"HSC_STORAGE_BACKEND":        "sqlite-file",
		"HSC_STORAGE_PATH":           ws.dbPath,
		"HSC_SOURCES_FILE":           sourcesPath,
		"HSC_TEAMS_FILE":             conf("HSC_TEAMS_FILE", "conf/teams"),
		"HSC_LEAGUES_FILE":           conf("HSC_LEAGUES_FILE", "conf/leagues.yaml"),
		"HSC_RELEVANCE_FILE":         conf("HSC_RELEVANCE_FILE", "conf/nfl_relevance.yaml"),
		"HSC_COMPETITION_RULES_FILE": conf("HSC_COMPETITION_RULES_FILE", "conf/competition_rules.yaml"),
		"HSC_DATA_DIR":               ws.dataDir,
		"HSC_HUGO_CONTENT_DIR":       filepath.Join(work, "web", "content", "stories"),
		"HSC_HEARTBEAT_FILE":         filepath.Join(ws.dataDir, "heartbeat.json"),
		"HSC_FEEDS_FILE":             filepath.Join(ws.dataDir, "feeds.json"),
		"HSC_DATA_FILE":              "homepage.json",
		"HSC_FAKE_NOW":               multiLeagueNow,
		"HSC_RUNNER_ORIGIN":          "e2e",
		"HSC_PUBLISH_SITE_DATA":      "true",
	}
	return ws
}

// refresh runs one scheduled refresh (ingest, then export) and returns the
// ingest exit code. Export must always succeed.
func (ws mlWorkspace) refresh(t *testing.T) int {
	t.Helper()
	code, _ := ws.measuredRefresh(t)
	return code
}

// measuredRefresh is refresh that also returns the larger peak RSS of the
// ingest and export processes (0 when the platform does not report it).
func (ws mlWorkspace) measuredRefresh(t *testing.T) (int, int64) {
	t.Helper()
	base, err := time.Parse(time.RFC3339, multiLeagueNow)
	if err != nil {
		t.Fatalf("parse %q: %v", multiLeagueNow, err)
	}
	// One instant per refresh: ingest and export of a cycle share it, the
	// next cycle advances the clock (see mlFakeClock).
	ws.env["HSC_FAKE_NOW"] = base.Add(ws.clock.step()).Format(time.RFC3339)
	var peak int64
	run := func(args ...string) (int, string, string) {
		cmd := exec.Command(e2eBinaryPath, args...)
		cmd.Env = envToSlice(ws.env)
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		code := 0
		if err := cmd.Run(); err != nil {
			exitErr, ok := err.(*exec.ExitError)
			if !ok {
				t.Fatalf("exec %v: %v", args, err)
			}
			code = exitErr.ExitCode()
		}
		if rss := peakRSS(cmd.ProcessState); rss > peak {
			peak = rss
		}
		return code, stdout.String(), stderr.String()
	}
	code, out, errOut := run("ingest", "run", "--mode", "primary", "--force")
	if code != 0 && code != 1 {
		t.Fatalf("ingest run exit = %d (stdout=%q stderr=%q)", code, out, errOut)
	}
	if ec, out, errOut := run("export", "run"); ec != 0 {
		t.Fatalf("export run exit = %d (stdout=%q stderr=%q)", ec, out, errOut)
	}
	return code, peak
}

type mlSnapshot struct {
	Stories []struct {
		ID      string   `json:"id"`
		Title   string   `json:"title"`
		Leagues []string `json:"leagues"`
	} `json:"stories"`
	Competitions []struct {
		ID      string `json:"id"`
		State   string `json:"state"`
		Stories int    `json:"stories"`
		Active  bool   `json:"active"`
	} `json:"competitions"`
}

func (ws mlWorkspace) snapshot(t *testing.T) (mlSnapshot, []byte) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(ws.dataDir, "homepage.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s mlSnapshot
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatalf("homepage.json: %v", err)
	}
	return s, data
}

// storyLeagues maps each marker found in a story title to the story's leagues.
func (s mlSnapshot) storyLeagues() map[string][]string {
	out := map[string][]string{}
	for _, st := range s.Stories {
		title := strings.ToLower(st.Title)
		for marker := range mlExpected {
			if strings.Contains(title, marker) {
				l := append([]string(nil), st.Leagues...)
				sort.Strings(l)
				out[marker] = l
			}
		}
	}
	return out
}

func (s mlSnapshot) section(id string) (state string, stories int) {
	for _, c := range s.Competitions {
		if c.ID == id {
			return c.State, c.Stories
		}
	}
	return "", -1
}

type mlStatus struct {
	Catalog struct {
		Ruleset string `json:"competition_ruleset"`
		Digest  string `json:"catalog_digest"`
	} `json:"catalog"`
	LastAttempt struct {
		Status  string `json:"status"`
		Ruleset string `json:"competition_ruleset"`
		Digest  string `json:"catalog_digest"`
	} `json:"last_attempt"`
	Leagues []struct {
		League      string `json:"league"`
		State       string `json:"state"`
		LastAttempt *struct {
			Status     string `json:"status"`
			Classified int    `json:"classified"`
			Accepted   int    `json:"accepted"`
			Rejected   int    `json:"rejected"`
			Ambiguous  int    `json:"ambiguous"`
		} `json:"last_attempt"`
	} `json:"league_freshness"`
}

func (ws mlWorkspace) status(t *testing.T) mlStatus {
	t.Helper()
	res := runBinary(t, ws.env, "ingest", "status", "--output", "json")
	if res.exitCode != 0 {
		t.Fatalf("ingest status exit = %d (%s)", res.exitCode, res.stderr)
	}
	var st mlStatus
	if err := json.Unmarshal([]byte(res.stdout), &st); err != nil {
		t.Fatalf("status JSON: %v\n%s", err, res.stdout)
	}
	return st
}

func (st mlStatus) states() map[string]string {
	out := map[string]string{}
	for _, l := range st.Leagues {
		out[l.League] = l.State
	}
	return out
}

func assertLeagues(t *testing.T, got map[string][]string, want map[string][]string) {
	t.Helper()
	for marker, leagues := range want {
		w := append([]string(nil), leagues...)
		sort.Strings(w)
		if g, ok := got[marker]; !ok {
			t.Errorf("story %s is missing from the snapshot", marker)
		} else if strings.Join(g, ",") != strings.Join(w, ",") {
			t.Errorf("story %s leagues = %v, want %v", marker, g, w)
		}
	}
}

// assertOneStory fails unless exactly one story carries the marker: an
// article several sources carry under one canonical link is one story.
func assertOneStory(t *testing.T, snap mlSnapshot, marker string) {
	t.Helper()
	n := 0
	for _, st := range snap.Stories {
		if strings.Contains(strings.ToLower(st.Title), marker) {
			n++
		}
	}
	if n != 1 {
		t.Errorf("story %s appears %d times in the snapshot, want once", marker, n)
	}
}

func assertNoWithheld(t *testing.T, ws mlWorkspace) {
	t.Helper()
	files := gateWorkspace{work: ws.work}.allBytes(t)
	for _, m := range mlWithheld {
		if hits := containsMarker(files, m); len(hits) > 0 {
			t.Errorf("withheld entry %s reached %v", m, hits)
		}
	}
}

// TestBinaryMultiLeague_RefreshesAndBudgets: every league publishes its own
// stories, withheld entries stay out, two consecutive refreshes are stable,
// status reports every league fresh, and the run stays within budget.
func TestBinaryMultiLeague_RefreshesAndBudgets(t *testing.T) {
	t.Parallel()
	s := newMLServer(t)
	ws := newMLWorkspace(t, s, nil, "")

	start := time.Now()
	code, peak := ws.measuredRefresh(t)
	if code != 0 {
		t.Fatalf("first refresh ingest exit = %d", code)
	}
	firstRefresh := time.Since(start)
	snap1, raw1 := ws.snapshot(t)
	assertLeagues(t, snap1.storyLeagues(), mlExpected)
	assertNoWithheld(t, ws)
	for _, l := range []string{"nfl", "cfl", "ncaa-fbs", "ncaa-fcs", "ufl"} {
		if state, n := snap1.section(l); state != "active" || n < 2 {
			t.Errorf("section %s = %s with %d stories, want active with >= 2", l, state, n)
		}
	}
	assertOneStory(t, snap1, "mlxfer")

	st := ws.status(t)
	// Every enabled league, the UFL included (issue #393), is fresh.
	for l, state := range st.states() {
		if state != "fresh" {
			t.Errorf("league %s state = %s after a successful refresh, want fresh", l, state)
		}
	}
	if st.Catalog.Ruleset == "" || st.Catalog.Digest == "" || st.LastAttempt.Digest != st.Catalog.Digest {
		t.Errorf("catalog = %+v, last attempt = %+v", st.Catalog, st.LastAttempt)
	}
	counts := map[string][4]int{}
	for _, l := range st.Leagues {
		if l.LastAttempt != nil {
			counts[l.League] = [4]int{l.LastAttempt.Classified, l.LastAttempt.Accepted, l.LastAttempt.Rejected, l.LastAttempt.Ambiguous}
		}
	}
	// The counters describe each league's feeds: nfl = nfl-wire (3 accepted)
	// + mixed-wire (1 accepted, 2 rejected, 1 ambiguous); cfl = cfl-wire (2
	// accepted) + mixed-wire; each NCAA league = ncaa-wire (4 accepted, 1
	// rejected, 1 ambiguous) + mixed-wire, which also covers the ncaa
	// grouping; ufl = ufl-wire (3 accepted, 1 ambiguous).
	want := map[string][4]int{
		"nfl": {7, 4, 2, 1}, "cfl": {6, 3, 2, 1}, "ncaa-fbs": {10, 5, 3, 2}, "ncaa-fcs": {10, 5, 3, 2},
		"ufl": {4, 3, 0, 1},
	}
	for l, w := range want {
		if counts[l] != w {
			t.Errorf("league %s admission [classified accepted rejected ambiguous] = %v, want %v", l, counts[l], w)
		}
	}

	// Second consecutive refresh, same feeds: no news lost, same stories.
	if code := ws.refresh(t); code != 0 {
		t.Fatalf("second refresh ingest exit = %d", code)
	}
	snap2, raw2 := ws.snapshot(t)
	assertLeagues(t, snap2.storyLeagues(), mlExpected)
	ids := func(s mlSnapshot) string {
		var out []string
		for _, st := range s.Stories {
			out = append(out, st.ID)
		}
		sort.Strings(out)
		return strings.Join(out, ",")
	}
	if ids(snap1) != ids(snap2) {
		t.Errorf("story IDs changed between identical refreshes:\n%s\n%s", ids(snap1), ids(snap2))
	}

	// Budgets (docs/multi-league-release.md): the fixture snapshot, the
	// database and one refresh stay far below them; a regression that
	// multiplies them fails here first.
	db, err := os.Stat(ws.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("fixture measurements: snapshot=%d bytes (second %d), db=%d bytes, first refresh=%s, peak RSS=%d bytes",
		len(raw1), len(raw2), db.Size(), firstRefresh.Round(time.Millisecond), peak)
	if peak > 256<<20 {
		t.Errorf("fixture refresh peak RSS %d bytes exceeds the 256 MiB budget", peak)
	}
	if len(raw2) > 512<<10 {
		t.Errorf("fixture snapshot %d bytes exceeds the 512 KiB budget", len(raw2))
	}
	if db.Size() > 8<<20 {
		t.Errorf("fixture database %d bytes exceeds the 8 MiB budget", db.Size())
	}
	if firstRefresh > 60*time.Second {
		t.Errorf("fixture refresh took %s, budget 60s", firstRefresh)
	}
}

// TestBinaryMultiLeague_FailureIsolation: a provider outage, an empty feed
// and a missing or stale competition catalog each degrade only what they
// must; already published news of every league stays in the snapshot.
func TestBinaryMultiLeague_FailureIsolation(t *testing.T) {
	t.Parallel()
	s := newMLServer(t)
	ws := newMLWorkspace(t, s, nil, "")
	if code := ws.refresh(t); code != 0 {
		t.Fatalf("baseline refresh exit = %d", code)
	}

	t.Run("provider outage", func(t *testing.T) {
		s.set("/cfl.xml", http.StatusServiceUnavailable, false)
		defer s.set("/cfl.xml", 0, false)
		ws.refresh(t)
		snap, _ := ws.snapshot(t)
		assertLeagues(t, snap.storyLeagues(), mlExpected)
		states := ws.status(t).states()
		// The mixed feed still serves CFL news, so the CFL is not failing;
		// the dedicated CFL outage shows on its last attempt.
		for _, l := range []string{"nfl", "ncaa-fbs", "ncaa-fcs", "cfl"} {
			if states[l] != "fresh" {
				t.Errorf("%s = %s during a CFL-only outage", l, states[l])
			}
		}
		st := ws.status(t)
		for _, l := range st.Leagues {
			if l.League == "cfl" && (l.LastAttempt == nil || l.LastAttempt.Status != "partial") {
				t.Errorf("cfl last attempt = %+v, want partial", l.LastAttempt)
			}
		}
	})

	t.Run("league-wide outage", func(t *testing.T) {
		s.set("/ncaa.xml", http.StatusBadGateway, false)
		defer s.set("/ncaa.xml", 0, false)
		s.set("/mixed.xml", http.StatusBadGateway, false)
		defer s.set("/mixed.xml", 0, false)
		ws.refresh(t)
		snap, _ := ws.snapshot(t)
		assertLeagues(t, snap.storyLeagues(), mlExpected)
		states := ws.status(t).states()
		if states["ncaa-fbs"] != "failing" || states["ncaa-fcs"] != "failing" {
			t.Errorf("NCAA leagues = %s/%s, want failing", states["ncaa-fbs"], states["ncaa-fcs"])
		}
		if states["nfl"] != "fresh" || states["cfl"] != "fresh" {
			t.Errorf("NFL/CFL = %s/%s, want fresh while only NCAA feeds fail", states["nfl"], states["cfl"])
		}
	})

	t.Run("empty feeds", func(t *testing.T) {
		for p := range mlFeeds {
			s.set(p, 0, true)
		}
		defer func() {
			for p := range mlFeeds {
				s.set(p, 0, false)
			}
		}()
		if code := ws.refresh(t); code != 0 {
			t.Fatalf("an empty but reachable feed is not a failure (exit %d)", code)
		}
		snap, _ := ws.snapshot(t)
		assertLeagues(t, snap.storyLeagues(), mlExpected)
	})

	t.Run("quiet UFL", func(t *testing.T) {
		// A reachable UFL feed with nothing new (the off-season) keeps the
		// published UFL stories and blocks no other league.
		s.set("/ufl.xml", 0, true)
		defer s.set("/ufl.xml", 0, false)
		if code := ws.refresh(t); code != 0 {
			t.Fatalf("a quiet UFL feed is not a failure (exit %d)", code)
		}
		snap, _ := ws.snapshot(t)
		assertLeagues(t, snap.storyLeagues(), mlExpected)
		if state, n := snap.section("ufl"); state != "active" || n < 2 {
			t.Errorf("quiet ufl section = %s with %d stories, want active with >= 2", state, n)
		}
	})

	t.Run("UFL disabled and re-enabled", func(t *testing.T) {
		// Rollback is enabled: false in conf/leagues.yaml: the UFL feed is
		// no longer polled, the other leagues publish as before, and the
		// UFL comes back with its stories once it is enabled again.
		env := map[string]string{}
		for k, v := range ws.env {
			env[k] = v
		}
		env["HSC_LEAGUES_FILE"] = writeLeagueDisabled(t, ws.work, "ufl")
		off := mlWorkspace{env: env, work: ws.work, dataDir: ws.dataDir, dbPath: ws.dbPath, clock: ws.clock}
		if code := off.refresh(t); code != 0 {
			t.Fatalf("refresh with the UFL disabled exit = %d", code)
		}
		snap, _ := off.snapshot(t)
		got := snap.storyLeagues()
		for marker, leagues := range mlExpected {
			if slicesHas(leagues, "ufl") && len(leagues) == 1 {
				continue
			}
			if _, ok := got[marker]; !ok {
				t.Errorf("story %s (%v) dropped by disabling the UFL", marker, leagues)
			}
		}
		for _, l := range []string{"nfl", "cfl", "ncaa-fbs", "ncaa-fcs"} {
			if state, n := snap.section(l); state != "active" || n < 2 {
				t.Errorf("section %s = %s with %d stories with the UFL disabled", l, state, n)
			}
		}
		// Already published UFL news is kept, and the section explains the
		// pause ("disabled") instead of disappearing.
		if state, _ := snap.section("ufl"); state != "disabled" {
			t.Errorf("ufl section with the UFL disabled = %s, want disabled", state)
		}
		if states := off.status(t).states(); states["ufl"] != "inactive" || states["nfl"] != "fresh" {
			t.Errorf("with the UFL disabled: ufl = %s, nfl = %s; want inactive and fresh", states["ufl"], states["nfl"])
		}

		if code := ws.refresh(t); code != 0 {
			t.Fatalf("refresh with the UFL re-enabled exit = %d", code)
		}
		snap, _ = ws.snapshot(t)
		assertLeagues(t, snap.storyLeagues(), mlExpected)
		assertOneStory(t, snap, "mlxfer")
		if state, n := snap.section("ufl"); state != "active" || n < 2 {
			t.Errorf("re-enabled ufl section = %s with %d stories, want active with >= 2", state, n)
		}
	})

	t.Run("missing competition catalog", func(t *testing.T) {
		env := map[string]string{}
		for k, v := range ws.env {
			env[k] = v
		}
		env["HSC_COMPETITION_RULES_FILE"] = filepath.Join(ws.work, "missing-rules.yaml")
		degraded := mlWorkspace{env: env, work: ws.work, dataDir: ws.dataDir, dbPath: ws.dbPath, clock: ws.clock}
		degraded.refresh(t)
		snap, _ := degraded.snapshot(t)
		assertLeagues(t, snap.storyLeagues(), mlExpected)
		assertNoWithheld(t, ws)
		if st := degraded.status(t); st.LastAttempt.Digest != "" || st.Catalog.Digest != "" {
			t.Errorf("without a ruleset no catalog is reported: %+v / %+v", st.Catalog, st.LastAttempt)
		}
	})

	t.Run("stale catalog", func(t *testing.T) {
		// A catalog without the FCS vocabulary and teams (an older release):
		// the run records its own digest, FCS news already published stays.
		stale := writeStaleCatalog(t, ws.work)
		env := map[string]string{}
		for k, v := range ws.env {
			env[k] = v
		}
		env["HSC_LEAGUES_FILE"] = stale
		degraded := mlWorkspace{env: env, work: ws.work, dataDir: ws.dataDir, dbPath: ws.dbPath, clock: ws.clock}
		degraded.refresh(t)
		snap, _ := degraded.snapshot(t)
		got := snap.storyLeagues()
		for marker, leagues := range mlExpected {
			if _, ok := got[marker]; !ok {
				t.Errorf("story %s (%v) dropped by a stale catalog", marker, leagues)
			}
		}
		st := degraded.status(t)
		if st.LastAttempt.Digest == "" || st.LastAttempt.Digest == ws.status(t).Catalog.Digest {
			t.Errorf("a stale catalog must record its own digest: %+v", st.LastAttempt)
		}
		if states := st.states(); states["ncaa-fcs"] != "inactive" {
			t.Errorf("FCS disabled by the stale registry = %s, want inactive", states["ncaa-fcs"])
		}
	})
}

// writeStaleCatalog writes the committed registry with the FCS disabled, the
// state of the catalog before issue #316.
func writeStaleCatalog(t *testing.T, dir string) string {
	t.Helper()
	return writeLeagueDisabled(t, dir, "ncaa-fcs")
}

// writeLeagueDisabled writes the committed registry with one league
// switched off, the rollback of its enabling pull request.
func writeLeagueDisabled(t *testing.T, dir, league string) string {
	t.Helper()
	src, err := findRepoFile("conf/leagues.yaml")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(src) //nolint:gosec // committed config
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	i := strings.Index(text, "  - id: "+league+"\n")
	if i < 0 {
		t.Fatalf("conf/leagues.yaml has no %s entry", league)
	}
	j := i + strings.Index(text[i:], "    enabled: true")
	if j < i {
		t.Fatalf("%s has no enabled: true", league)
	}
	text = text[:j] + "    enabled: false" + text[j+len("    enabled: true"):]
	path := filepath.Join(dir, "leagues-without-"+league+".yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Synthetic competition (issue #317): adding a league is configuration only.
// The Harbor Football League is fictional; it is added to copies of the
// committed registry, ruleset and teams, with one source, and published by
// the same binary, pipeline and schema.
const (
	hflLeague = `
  - id: hfl
    name: Harbor Football League
    short_name: HFL
    kind: league
    enabled: true
    seasons: ["2026"]
    conferences:
      - { id: north, name: North Conference }
`
	hflRules = `
  - id: hfl
    terms:
      - hfl
      - harbor football league
      - harbor bowl
    path_segments:
      - hfl
`
	hflTeams = `
  - slug: harbor-city-anchors
    name: Harbor City Anchors
    short_name: Anchors
    abbreviation: HCA
    league: hfl
    division: north
`
	hflSource = `  - id: hfl-wire
    name: hfl-wire
    url: %s/hfl.xml
    category: national
    enabled: true
    leagues: [hfl]
    scope: dedicated
    admission: strict
`
)

func slicesHas(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func appendConf(t *testing.T, dir, rel, extra string) string {
	t.Helper()
	src, err := findRepoFile(rel)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(src) //nolint:gosec // committed config
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, filepath.Base(rel))
	if err := os.WriteFile(path, append(data, []byte(extra)...), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// teamsDirWithExtra builds a temporary teams registry directory (issue #515)
// from the committed conf/teams/ plus an extra league's teams fragment, and
// returns the directory path. The fragment is a teams-list body (the items
// that would follow a "teams:" key).
func teamsDirWithExtra(t *testing.T, dir, extra string) string {
	t.Helper()
	src, err := findRepoFile("conf/teams")
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "teams")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(src, "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("read teams dir: %v (%d files)", err, len(files))
	}
	for _, f := range files {
		data, err := os.ReadFile(f) //nolint:gosec // committed config
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, filepath.Base(f)), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	body := "teams:\n" + extra
	if err := os.WriteFile(filepath.Join(dst, "zz-extra.yaml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return dst
}

func TestBinaryMultiLeague_SyntheticCompetition(t *testing.T) {
	t.Parallel()
	s := newMLServer(t)
	s.extra["/hfl.xml"] = mlFeed("HFL Wire",
		mlItem("mlhfla", "Harbor Football League title game set for Sunday mlhfla", "https://hfl.example/hfl/mlhfla-title-game", "", "", 9),
		mlItem("mlhflb", "Harbor City Anchors sign veteran quarterback mlhflb", "https://hfl.example/news/mlhflb-anchors-sign-qb", "", "", 10),
		mlItem("mlheldanchors", "Anchors rally late mlheldanchors", "https://hfl.example/news/mlheldanchors-rally", "", "", 11),
	)
	conf := t.TempDir()
	ws := newMLWorkspace(t, s, map[string]string{
		"HSC_LEAGUES_FILE":           appendConf(t, conf, "conf/leagues.yaml", hflLeague),
		"HSC_COMPETITION_RULES_FILE": appendConf(t, conf, "conf/competition_rules.yaml", hflRules),
		"HSC_TEAMS_FILE":             teamsDirWithExtra(t, conf, hflTeams),
	}, fmt.Sprintf(hflSource, s.URL))

	if res := runBinary(t, ws.env, "config", "check"); res.exitCode != 0 {
		t.Fatalf("config check rejects the synthetic league: %s%s", res.stdout, res.stderr)
	}
	if code := ws.refresh(t); code != 0 {
		t.Fatalf("refresh exit = %d", code)
	}
	snap, _ := ws.snapshot(t)
	assertLeagues(t, snap.storyLeagues(), mlExpected)
	leagues := map[string][]string{}
	for _, st := range snap.Stories {
		for _, m := range []string{"mlhfla", "mlhflb", "mlheldanchors"} {
			if strings.Contains(strings.ToLower(st.Title), m) {
				leagues[m] = st.Leagues
			}
		}
	}
	for _, m := range []string{"mlhfla", "mlhflb"} {
		if strings.Join(leagues[m], ",") != "hfl" {
			t.Errorf("synthetic story %s leagues = %v, want [hfl]", m, leagues[m])
		}
	}
	if _, ok := leagues["mlheldanchors"]; ok {
		t.Error("a team nickname alone must not publish in the synthetic league")
	}
	if state, n := snap.section("hfl"); state != "active" || n != 2 {
		t.Errorf("hfl section = %s with %d stories, want active with 2", state, n)
	}
	if st := ws.status(t).states(); st["hfl"] != "fresh" {
		t.Errorf("hfl freshness = %s", st["hfl"])
	}
}
