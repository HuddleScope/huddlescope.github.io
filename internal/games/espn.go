package games

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// ESPN site API base URL (the endpoint family from the community reference
// https://gist.github.com/akeaswaran/b48b02f1c94f873c6655e7129910fc3b,
// verified reachable from GitHub-hosted runners and residential browsers on
// 2026-12-22; see docs/games-strip.md).
const defaultBaseURL = "https://site.api.espn.com/apis/site/v2/sports/football"

// DefaultUserAgent identifies HuddleScope on every request unless
// conf/games.yaml overrides it.
const DefaultUserAgent = "HuddleScope/0.1 (+https://huddlescope.github.io)"

const defaultTimeout = 15 * time.Second

// maxBodyBytes bounds one scoreboard response. A month of NFL games is
// ~800 kB; 8 MiB is a generous ceiling that still stops a runaway response.
const maxBodyBytes = 8 << 20

// CalendarEntry is one matchday window ESPN's calendar reports.
type CalendarEntry struct {
	Label     string
	SeasonTyp int // the calendar group's value: 1 preseason, 2 regular, 3 postseason
	Week      int
	Start     time.Time
	End       time.Time
}

// espnScoreboard is the slice of the ESPN site API response the strip uses.
type espnScoreboard struct {
	Calendar []struct {
		Label   string `json:"label"`
		Value   string `json:"value"`
		Entries []struct {
			Label     string `json:"label"`
			Alternate string `json:"alternateLabel"`
			Detail    string `json:"detail"`
			Value     string `json:"value"`
			StartDate string `json:"startDate"`
			EndDate   string `json:"endDate"`
		} `json:"entries"`
	} `json:"calendar"`
	Events []struct {
		ID     string `json:"id"`
		Date   string `json:"date"`
		Season struct {
			Year int `json:"year"`
			Type int `json:"type"`
		} `json:"season"`
		Week struct {
			Number int `json:"number"`
		} `json:"week"`
		Competitions []struct {
			Competitors []struct {
				HomeAway string `json:"homeAway"`
				Winner   bool   `json:"winner"`
				Score    string `json:"score"`
				Team     struct {
					Abbreviation     string `json:"abbreviation"`
					DisplayName      string `json:"displayName"`
					ShortDisplayName string `json:"shortDisplayName"`
					Name             string `json:"name"`
					Location         string `json:"location"`
				} `json:"team"`
			} `json:"competitors"`
			Status struct {
				Type struct {
					State     string `json:"state"`
					Completed bool   `json:"completed"`
					Detail    string `json:"detail"`
				} `json:"type"`
			} `json:"status"`
		} `json:"competitions"`
	} `json:"events"`
}

// Event is one game, normalized across ESPN's response shape.
type Event struct {
	ID         string
	Start      time.Time
	SeasonType int // 1 preseason, 2 regular, 3 postseason
	SeasonYear int
	Week       int
	State      string // "pre", "in" or "post" (ESPN status.type.state)
	Detail     string // ESPN status.type.detail ("Final", "3rd & 10", ...)
	Home       Side
	Away       Side
}

// Side is one competitor of an Event.
type Side struct {
	Name      string // ESPN displayName ("Kansas City Chiefs")
	ShortName string // ESPN shortDisplayName ("Chiefs")
	Abbrev    string // ESPN abbreviation ("KC")
	Score     string
	Won       bool
}

// Fetcher pulls scoreboards from the ESPN site API. One attempt per request,
// no retry, no work-around for error responses: the strip degrades silently.
type Fetcher struct {
	client  *http.Client
	baseURL string
	agent   string
}

// NewFetcher builds a Fetcher from the configuration, applying the defaults.
func NewFetcher(c Config) *Fetcher {
	f := &Fetcher{baseURL: defaultBaseURL, agent: DefaultUserAgent}
	if c.Source.BaseURL != "" {
		f.baseURL = c.Source.BaseURL
	}
	if c.Source.UserAgent != "" {
		f.agent = c.Source.UserAgent
	}
	timeout := defaultTimeout
	if c.Source.TimeoutSeconds > 0 {
		timeout = time.Duration(c.Source.TimeoutSeconds) * time.Second
	}
	f.client = &http.Client{Timeout: timeout}
	return f
}

// FetchMonth returns every event ESPN reports for one league in the month
// identified by any instant within it (dates=YYYYMM), plus the calendar
// windows reported in the same response — one request serves both.
func (f *Fetcher) FetchMonth(ctx context.Context, slug string, month time.Time) ([]Event, []CalendarEntry, error) {
	url := fmt.Sprintf("%s/%s/scoreboard?dates=%s&limit=100", f.baseURL, slug, month.Format("200601"))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", f.agent)
	req.Header.Set("Accept", "application/json")
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("games: %s scoreboard: %w", slug, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		// Unofficial API: anything but 200 (including a bot challenge) is a
		// silent degradation, never a retry with another identity.
		return nil, nil, fmt.Errorf("games: %s scoreboard: HTTP %d", slug, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return nil, nil, fmt.Errorf("games: %s scoreboard: reading body: %w", slug, err)
	}
	var board espnScoreboard
	if err := json.Unmarshal(body, &board); err != nil {
		return nil, nil, fmt.Errorf("games: %s scoreboard: decoding: %w", slug, err)
	}
	events := make([]Event, 0, len(board.Events))
	for _, e := range board.Events {
		if len(e.Competitions) == 0 {
			continue
		}
		comp := e.Competitions[0]
		start, err := parseESPNTime(e.Date)
		if err != nil {
			continue // a game with no usable date cannot place a matchday
		}
		ev := Event{
			ID:         e.ID,
			Start:      start,
			SeasonType: e.Season.Type,
			SeasonYear: e.Season.Year,
			Week:       e.Week.Number,
			State:      comp.Status.Type.State,
			Detail:     comp.Status.Type.Detail,
		}
		for _, c := range comp.Competitors {
			side := Side{
				Name:      c.Team.DisplayName,
				ShortName: c.Team.ShortDisplayName,
				Abbrev:    c.Team.Abbreviation,
				Score:     c.Score,
				Won:       c.Winner,
			}
			if side.Name == "" {
				// displayName is always present for a team competitor; a
				// missing one means the response changed shape — keep the
				// short name so the row still renders.
				side.Name = c.Team.ShortDisplayName
			}
			switch c.HomeAway {
			case "home":
				ev.Home = side
			case "away":
				ev.Away = side
			}
		}
		if ev.Home.Name == "" || ev.Away.Name == "" {
			continue
		}
		events = append(events, ev)
	}
	return events, calendarFrom(board), nil
}

// calendarFrom decodes the calendar windows of one scoreboard response.
// Windows come straight from ESPN ("Week 16": startDate..endDate); leagues
// ESPN leaves calendar-less (UFL today, CFL since 2023) simply get none, and
// the resolver falls back to the events' own dates.
func calendarFrom(board espnScoreboard) []CalendarEntry {
	var out []CalendarEntry
	for _, g := range board.Calendar {
		gType := parseIntOr(g.Value, 0)
		for _, e := range g.Entries {
			start, err1 := parseESPNTime(e.StartDate)
			end, err2 := parseESPNTime(e.EndDate)
			if err1 != nil || err2 != nil {
				continue
			}
			out = append(out, CalendarEntry{
				Label:     e.Label,
				SeasonTyp: gType,
				Week:      parseIntOr(e.Value, 0),
				Start:     start,
				End:       end,
			})
		}
	}
	return out
}

func parseESPNTime(s string) (time.Time, error) {
	// ESPN reports times like "2026-11-22T00:30Z" (no seconds).
	for _, layout := range []string{"2006-01-02T15:04Z", time.RFC3339, "2006-01-02T15:04:05Z"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("games: unparseable ESPN time %q", s)
}

func parseIntOr(s string, def int) int {
	n := 0
	if s == "" {
		return def
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return def
		}
		n = n*10 + int(r-'0')
	}
	return n
}
