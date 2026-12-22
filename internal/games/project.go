package games

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Projection is the games.json document the league layout renders.
type Projection struct {
	FetchedAt string             `json:"fetchedAt"`
	Source    string             `json:"source"`
	Leagues   []LeagueProjection `json:"leagues"`
}

// LeagueProjection is one league's resolved matchday.
type LeagueProjection struct {
	ID       string       `json:"id"`
	Matchday MatchdayView `json:"matchday"`
}

// MatchdayView is the projected matchday.
type MatchdayView struct {
	Label      string     `json:"label"`
	Phase      string     `json:"phase"` // regular, preseason or playoff
	SeasonType int        `json:"seasonType"`
	Week       int        `json:"week"`
	Games      []GameView `json:"games"`
}

// GameView is one projected game row.
type GameView struct {
	Date      string   `json:"date"`
	State     string   `json:"state"` // scheduled, in or final
	Detail    string   `json:"detail,omitempty"`
	Away      TeamView `json:"away"`
	Home      TeamView `json:"home"`
	AwayScore string   `json:"awayScore"`
	HomeScore string   `json:"homeScore"`
	Winner    string   `json:"winner,omitempty"` // "home", "away" or "" (draw/unplayed)
}

// TeamView is one competitor. Slug is the conf/teams slug when the team
// matches a registered identity exactly (by full name), so the layout can
// link the row to the team page; unmatched names stay plain text.
type TeamView struct {
	Name string `json:"name"`
	Slug string `json:"slug,omitempty"`
}

// teamIndex maps a normalized full team name to its conf/teams slug and
// current league.
type teamIndex struct {
	byName map[string]struct {
		Slug   string
		League string
	}
}

func buildTeamIndex(names []TeamIdentity) teamIndex {
	idx := teamIndex{byName: map[string]struct {
		Slug   string
		League string
	}{}}
	for _, t := range names {
		key := NormalizeTeamName(t.Name)
		if key == "" {
			continue
		}
		// A name registered twice (it should not be) links nowhere rather
		// than guessing between two identities.
		if _, dup := idx.byName[key]; dup {
			delete(idx.byName, key)
			continue
		}
		idx.byName[key] = struct {
			Slug   string
			League string
		}{Slug: t.Slug, League: t.League}
	}
	return idx
}

// TeamIdentity is the slice of a conf/teams entry the matcher needs.
type TeamIdentity struct {
	Name   string
	Slug   string
	League string
}

// NormalizeTeamName is the matching key: case- and separator-insensitive,
// punctuation dropped ("South Carolina Gamecocks" == "south carolina gamecocks").
func NormalizeTeamName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '\'' || r == '.' || r == '&':
			b.WriteRune(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// matchTeam resolves one ESPN competitor against the team registry.
func (idx teamIndex) match(side Side) TeamView {
	for _, candidate := range []string{side.Name, side.ShortName} {
		key := NormalizeTeamName(candidate)
		if key == "" {
			continue
		}
		if hit, ok := idx.byName[key]; ok {
			return TeamView{Name: side.Name, Slug: hit.Slug}
		}
	}
	return TeamView{Name: side.Name}
}

// divisions reports the conf/teams leagues ("ncaa-fbs"/"ncaa-fcs") matched by
// any competitor of the event. Cross-division games match both sides and
// belong to both subdivisions; no match means no evidence, never a guess.
func (idx teamIndex) divisions(e Event) map[string]bool {
	found := map[string]bool{}
	for _, side := range []Side{e.Home, e.Away} {
		for _, candidate := range []string{side.Name, side.ShortName} {
			if hit, ok := idx.byName[NormalizeTeamName(candidate)]; ok {
				found[hit.League] = true
			}
		}
	}
	return found
}

// Build fetches the configured leagues and projects the resolved matchdays.
// A league whose fetch fails is skipped with a warning: the strip degrades
// per league, silently. teams is the conf/teams registry used for the team
// page links and the NCAA subdivision split; it may be empty.
func Build(ctx context.Context, cfg Config, teams []TeamIdentity, now time.Time) (Projection, []error) {
	p := Projection{
		FetchedAt: now.UTC().Format(time.RFC3339),
		Source:    "ESPN (unofficial API)",
	}
	if cfg.Source.Name != "" {
		p.Source = cfg.Source.Name
	}
	idx := buildTeamIndex(teams)
	fetcher := NewFetcher(cfg)
	n := cfg.MonthsAheadCount()
	var errs []error
	for _, l := range cfg.Leagues {
		events, calendar, err := fetchLeagueWindow(ctx, fetcher, l.Slug, now, n)
		if err != nil {
			errs = append(errs, fmt.Errorf("games: league %s: %w", l.League, err))
			continue
		}
		events = dedupeEvents(events)
		if l.Division != "" {
			events = filterDivision(events, idx, l.Division)
			calendar = nil // the shared NCAA calendar cannot split subdivisions
		}
		m := ResolveMatchday(events, calendar, now, cfg.Grace(), cfg.GameWindow())
		if m == nil {
			continue // no resolvable matchday: the strip is hidden for this league
		}
		p.Leagues = append(p.Leagues, LeagueProjection{
			ID:       l.League,
			Matchday: projectMatchday(*m, idx),
		})
	}
	sort.Slice(p.Leagues, func(i, j int) bool { return p.Leagues[i].ID < p.Leagues[j].ID })
	return p, errs
}

// dedupeEvents collapses the same game reported by overlapping month windows
// (ESPN re-lists boundary games in adjacent months) by event ID, keeping the
// first sighting in fetch order.
func dedupeEvents(events []Event) []Event {
	seen := map[string]bool{}
	out := events[:0:0]
	for _, e := range events {
		if e.ID != "" {
			if seen[e.ID] {
				continue
			}
			seen[e.ID] = true
		}
		out = append(out, e)
	}
	return out
}

// fetchLeagueWindow fetches the previous, current and next months for one
// ESPN slug. A failed month degrades to the months that did answer; the
// league fails only when no month answered.
func fetchLeagueWindow(ctx context.Context, f *Fetcher, slug string, now time.Time, monthsAhead int) ([]Event, []CalendarEntry, error) {
	var events []Event
	var calendar []CalendarEntry
	var lastErr error
	ok := 0
	for offset := -monthsAhead; offset <= monthsAhead; offset++ {
		m := now.AddDate(0, offset, 0)
		evs, cal, err := f.FetchMonth(ctx, slug, m)
		if err != nil {
			lastErr = err
			continue
		}
		ok++
		events = append(events, evs...)
		calendar = append(calendar, cal...)
	}
	if ok == 0 {
		return nil, nil, lastErr
	}
	return events, calendar, nil
}

// filterDivision keeps only events whose teams place them in the given NCAA
// subdivision. An event with no registered team matches is dropped: an
// unknown team is not evidence of a subdivision, and the strip never guesses.
func filterDivision(events []Event, idx teamIndex, division string) []Event {
	out := make([]Event, 0, len(events))
	for _, e := range events {
		if idx.divisions(e)["ncaa-"+division] {
			out = append(out, e)
		}
	}
	return out
}

func projectMatchday(m Matchday, idx teamIndex) MatchdayView {
	v := MatchdayView{
		Label:      m.Label,
		Phase:      m.Phase(),
		SeasonType: m.SeasonType,
		Week:       m.Week,
	}
	for _, e := range m.Games {
		winner := ""
		if e.State == "post" {
			switch {
			case e.Home.Won:
				winner = "home"
			case e.Away.Won:
				winner = "away"
			}
		}
		v.Games = append(v.Games, GameView{
			Date:      e.Start.UTC().Format(time.RFC3339),
			State:     espnState(e.State),
			Detail:    e.Detail,
			Away:      idx.match(e.Away),
			Home:      idx.match(e.Home),
			AwayScore: e.Away.Score,
			HomeScore: e.Home.Score,
			Winner:    winner,
		})
	}
	return v
}

// espnState maps ESPN's status state to the site's vocabulary; unknown
// states degrade to "pre" (a date, never a wrong score).
func espnState(state string) string {
	switch state {
	case "in":
		return "in"
	case "post":
		return "final"
	default:
		return "scheduled"
	}
}

// WriteGamesJSON writes games.json atomically (temp file + rename) so a
// failed write never leaves a half document behind.
func WriteGamesJSON(path string, p Projection) error {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return fmt.Errorf("games: encoding: %w", err)
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".games-*.json.tmp")
	if err != nil {
		return fmt.Errorf("games: creating %s: %w", path, err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return fmt.Errorf("games: writing %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("games: writing %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("games: renaming into %s: %w", path, err)
	}
	return nil
}
