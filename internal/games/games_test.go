package games

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// pt parses a fixed RFC3339 instant for tests; the inputs are constants, so a
// bad value is a test bug and fails fast.
func pt(s string) time.Time {
	ts, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic("bad test time " + s)
	}
	return ts
}

func ev(id string, start time.Time, seasonType, week int, home, away string) Event {
	return Event{
		ID: id, Start: start, SeasonType: seasonType, SeasonYear: 2026, Week: week,
		State: "post", Detail: "Final",
		Home: Side{Name: home, Score: "20", Won: true},
		Away: Side{Name: away, Score: "17"},
	}
}

var (
	week16Start = pt("2026-12-17T17:00:00Z")
)

func TestResolveCurrentMatchdayHoldsUntilGraceEnds(t *testing.T) {
	// Week 16 games: Thursday and Monday night. The last game ends
	// 2026-12-22T01:15Z + 4h = 05:15Z; the 24 h grace runs to 12-23T05:15Z.
	events := []Event{
		ev("1", week16Start, 2, 16, "Kansas City Chiefs", "Las Vegas Raiders"),
		ev("2", pt("2026-12-22T01:15:00Z"), 2, 16, "Buffalo Bills", "Miami Dolphins"),
		ev("3", pt("2026-12-24T01:00:00Z"), 2, 17, "Green Bay Packers", "Chicago Bears"),
	}
	grace := 24 * time.Hour
	window := 4 * time.Hour

	// Mid-matchday: the current week.
	m := ResolveMatchday(events, nil, week16Start.Add(2*time.Hour), grace, window)
	if m == nil || m.Week != 16 {
		t.Fatalf("mid-matchday: want week 16, got %+v", m)
	}

	// 12 h after the last game ended: still the current week (grace).
	m = ResolveMatchday(events, nil, pt("2026-12-22T17:00:00Z"), grace, window)
	if m == nil || m.Week != 16 {
		t.Fatalf("within grace: want week 16, got %+v", m)
	}

	// After the grace period: rolled to week 17's schedule.
	m = ResolveMatchday(events, nil, pt("2026-12-23T12:00:00Z"), grace, window)
	if m == nil || m.Week != 17 {
		t.Fatalf("after grace: want week 17, got %+v", m)
	}

	// After the last scheduled matchday: nothing (the strip hides).
	m = ResolveMatchday(events, nil, pt("2026-12-26T12:00:00Z"), grace, window)
	if m != nil {
		t.Fatalf("season over: want nil, got %+v", m)
	}
}

func TestResolveScheduledGamesHoldTheirMatchday(t *testing.T) {
	// A postponed game keeps its scheduled slot: the matchday does not roll
	// until 24 h after the scheduled end, not after the last PLAYED game.
	events := []Event{ev("1", week16Start, 2, 16, "Kansas City Chiefs", "Las Vegas Raiders")}
	events[0].State = "pre"
	m := ResolveMatchday(events, nil, week16Start.Add(5*time.Hour), 24*time.Hour, 4*time.Hour)
	if m == nil || len(m.Games) != 1 {
		t.Fatalf("grace after scheduled end: got %+v", m)
	}
}

func TestResolveCalendarWindowWins(t *testing.T) {
	events := []Event{ev("1", pt("2026-12-20T18:00:00Z"), 2, 16, "Kansas City Chiefs", "Denver Broncos")}
	calendar := []CalendarEntry{{
		Label: "Week 16", SeasonTyp: 2, Week: 16,
		Start: pt("2026-12-17T07:00:00Z"), End: pt("2026-12-22T06:59:00Z"),
	}}
	m := ResolveMatchday(events, calendar, pt("2026-12-21T12:00:00Z"), 24*time.Hour, 4*time.Hour)
	if m == nil || m.Label != "Week 16" || m.Week != 16 {
		t.Fatalf("calendar matchday: got %+v", m)
	}
}

func TestResolvePlayoffsGroupByDay(t *testing.T) {
	// ESPN reports the whole CFB bowl season as week 1; postseason games
	// must still resolve as per-day matchdays.
	events := []Event{
		ev("1", pt("2026-12-20T18:00:00Z"), 3, 1, "Boise State", "Memphis"),
		ev("2", pt("2026-12-21T17:00:00Z"), 3, 1, "Texas Tech", "Utah State"),
	}
	m := ResolveMatchday(events, nil, pt("2026-12-21T12:00:00Z"), 24*time.Hour, 4*time.Hour)
	if m == nil || m.Phase() != "playoff" || m.Label != "Sunday · Dec 20" {
		t.Fatalf("bowl day: got %+v", m)
	}
	// The next bowl day rolls in after the grace period.
	m = ResolveMatchday(events, nil, pt("2026-12-22T06:00:00Z"), 24*time.Hour, 4*time.Hour)
	if m == nil || m.Label != "Monday · Dec 21" {
		t.Fatalf("next bowl day: got %+v", m)
	}
}

func TestResolveEmptyAndUnplaced(t *testing.T) {
	if m := ResolveMatchday(nil, nil, time.Now(), 24*time.Hour, 4*time.Hour); m != nil {
		t.Fatalf("no events: want nil, got %+v", m)
	}
	// Events ESPN did not place (no season type/week) never guess a matchday.
	events := []Event{{ID: "1", Start: time.Now(), Home: Side{Name: "A"}, Away: Side{Name: "B"}}}
	if m := ResolveMatchday(events, nil, time.Now(), 24*time.Hour, 4*time.Hour); m != nil {
		t.Fatalf("unplaced events: want nil, got %+v", m)
	}
}

func TestResolveOffSeasonShowsNothing(t *testing.T) {
	// Only a stale matchday long past its grace, nothing scheduled after:
	// the strip is hidden rather than showing an old matchday.
	events := []Event{ev("1", pt("2026-01-04T00:00:00Z"), 2, 1, "A", "B")}
	m := ResolveMatchday(events, nil, pt("2026-02-15T12:00:00Z"), 24*time.Hour, 4*time.Hour)
	if m != nil {
		t.Fatalf("off-season: want nil, got %+v", m)
	}
}

func TestDedupeEvents(t *testing.T) {
	e := ev("1", week16Start, 2, 16, "A", "B")
	got := dedupeEvents([]Event{e, e, ev("2", week16Start, 2, 16, "C", "D")})
	if len(got) != 2 {
		t.Fatalf("dedupe: want 2 events, got %d", len(got))
	}
}

func TestNormalizeAndMatchTeams(t *testing.T) {
	idx := buildTeamIndex([]TeamIdentity{
		{Name: "Kansas City Chiefs", Slug: "kansas-city-chiefs", League: "nfl"},
		{Name: "Chattanooga Mocs", Slug: "chattanooga-mocs", League: "ncaa-fcs"},
		{Name: "Springfield Signatures", Slug: "dup-a", League: "nfl"},
		{Name: "Springfield Signatures", Slug: "dup-b", League: "nfl"},
	})
	if got := idx.match(Side{Name: "kansas city chiefs!"}); got.Slug != "kansas-city-chiefs" {
		t.Fatalf("name match: got %+v", got)
	}
	if got := idx.match(Side{Name: "Massillon Tigers"}); got.Slug != "" {
		t.Fatalf("unknown team must not link: got %+v", got)
	}
	if got := idx.match(Side{Name: "Springfield Signatures"}); got.Slug != "" {
		t.Fatalf("duplicate name must link nowhere: got %+v", got)
	}
	// Partial names never match: ESPN's data is only trusted on full names.
	if got := idx.match(Side{ShortName: "Chatt"}); got.Slug != "" {
		t.Fatalf("partial short name must not match: got %+v", got)
	}
}

func TestDivisionFilter(t *testing.T) {
	idx := buildTeamIndex([]TeamIdentity{
		{Name: "Georgia Bulldogs", Slug: "georgia-bulldogs", League: "ncaa-fbs"},
		{Name: "Chattanooga Mocs", Slug: "chattanooga-mocs", League: "ncaa-fcs"},
	})
	crossDivision := ev("1", week16Start, 2, 16, "Georgia Bulldogs", "Chattanooga Mocs")
	fbsOnly := ev("2", week16Start, 2, 16, "Georgia Bulldogs", "Massillon Tigers")
	unknown := ev("3", week16Start, 2, 16, "Massillon Tigers", "Nowhere Wildcats")
	events := []Event{crossDivision, fbsOnly, unknown}
	if got := filterDivision(events, idx, "fbs"); len(got) != 2 {
		t.Fatalf("fbs: want 2 events (cross-division + fbs-only), got %d", len(got))
	}
	if got := filterDivision(events, idx, "fcs"); len(got) != 1 || got[0].ID != "1" {
		t.Fatalf("fcs: want only the cross-division game, got %+v", got)
	}
}

func TestFetchMonthParsesAndRejects(t *testing.T) {
	body := `{"calendar":[{"label":"Regular Season","value":"2","entries":[
      {"label":"Week 16","value":"16","startDate":"2026-12-17T07:00Z","endDate":"2026-12-22T06:59Z"}]}],
    "events":[{"id":"401","date":"2026-12-20T18:00Z","season":{"year":2026,"type":2},"week":{"number":16},
      "competitions":[{"competitors":[
          {"homeAway":"home","score":"24","winner":true,"team":{"displayName":"Kansas City Chiefs","shortDisplayName":"Chiefs","abbreviation":"KC"}},
          {"homeAway":"away","score":"17","winner":false,"team":{"displayName":"Las Vegas Raiders","shortDisplayName":"Raiders","abbreviation":"LV"}}],
        "status":{"type":{"state":"post","completed":true,"detail":"Final"}}}]}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("dates") != "202612" {
			http.Error(w, "unexpected month", http.StatusBadRequest)
			return
		}
		if r.Header.Get("User-Agent") == "" {
			http.Error(w, "missing UA", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	f := NewFetcher(Config{})
	f.baseURL = srv.URL
	events, calendar, err := f.FetchMonth(context.Background(), "nfl", pt("2026-12-20T12:00:00Z"))
	if err != nil {
		t.Fatalf("FetchMonth: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("want 1 event, got %d", len(events))
	}
	e := events[0]
	if e.Home.Name != "Kansas City Chiefs" || e.Away.Name != "Las Vegas Raiders" || e.Home.Score != "24" || !e.Home.Won {
		t.Fatalf("event: %+v", e)
	}
	if e.State != "post" || e.Detail != "Final" || e.Week != 16 || e.SeasonType != 2 {
		t.Fatalf("event meta: %+v", e)
	}
	if len(calendar) != 1 || calendar[0].Label != "Week 16" || calendar[0].Week != 16 {
		t.Fatalf("calendar: %+v", calendar)
	}

	// A non-200 is an error, never a retry: the caller degrades silently.
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "challenge", http.StatusForbidden)
	}))
	defer bad.Close()
	f.baseURL = bad.URL
	if _, _, err := f.FetchMonth(context.Background(), "nfl", time.Now()); err == nil {
		t.Fatal("want an error on HTTP 403")
	}
}

func TestLoadGamesConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "games.yaml")
	if _, err := LoadGamesConfig(filepath.Join(dir, "absent.yaml")); err != nil {
		t.Fatalf("absent file must be valid (no strip): %v", err)
	}
	if err := os.WriteFile(path, []byte("enabled: true\ngrace_hours: 24\nleagues:\n  - league: nfl\n    espn_slug: nfl\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadGamesConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Enabled || c.Grace() != 24*time.Hour || c.GameWindow() != DefaultGameWindow || len(c.Leagues) != 1 {
		t.Fatalf("config: %+v", c)
	}
	// An unknown division is rejected.
	if err := os.WriteFile(path, []byte("enabled: true\nleagues:\n  - league: x\n    espn_slug: y\n    division: fbs-plus\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadGamesConfig(path); err == nil {
		t.Fatal("want a division validation error")
	}
	// A duplicate league is rejected.
	if err := os.WriteFile(path, []byte("enabled: true\nleagues:\n  - {league: nfl, espn_slug: nfl}\n  - {league: nfl, espn_slug: nfl2}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadGamesConfig(path); err == nil {
		t.Fatal("want a duplicate-league error")
	}
}

func TestWriteGamesJSONAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "games.json")
	p := Projection{FetchedAt: "2026-12-22T14:00:00Z", Source: "ESPN (unofficial API)"}
	if err := WriteGamesJSON(path, p); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 || data[len(data)-1] != '\n' {
		t.Fatalf("games.json: %q", data)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("temp files left behind: %d entries", len(entries))
	}
}
