package games

import (
	"sort"
	"time"
)

// Matchday is one resolved scoreboard section: a labelled week (or playoff
// round) with all of its games, scheduled or played.
type Matchday struct {
	Label      string // "Week 16" or the calendar's postseason round label
	SeasonType int    // 1 preseason, 2 regular, 3 postseason
	Week       int    // ESPN week number within the season type
	Window     [2]time.Time
	LastEnd    time.Time // latest estimated game end in the matchday
	Games      []Event
}

// Phase names the matchday kind for the projected JSON.
func (m Matchday) Phase() string {
	switch m.SeasonType {
	case 1:
		return "preseason"
	case 3:
		return "playoff"
	default:
		return "regular"
	}
}

type matchdayKey struct {
	seasonType int
	week       int
	day        string // postseason only: the games' UTC date ("2026-12-20")
}

// ResolveMatchday groups the events into matchdays and picks the one the
// strip shows at `now`, applying the ticket's rules (issue #640 / HS-045):
//
//   - the current matchday keeps showing until the grace period has passed
//     since its last scheduled game ended (start + gameWindow; scheduled
//     games count, so a postponed game holds its matchday in place).
//     Containment is therefore [matchday start, last game end + grace]:
//     ESPN's calendar windows tile the season (Week N+1 starts the moment
//     Week N ends), so the calendar end alone would flip the strip at an
//     arbitrary midnight instead of the last game;
//   - after the grace period the strip rolls to the next matchday's
//     schedule (including the gap days between the last game and the next
//     matchday's first game);
//   - with no next matchday in the fetched window (off-season) it shows the
//     last completed matchday's results;
//   - playoffs are ordinary matchdays (season type 3) under the same rules.
//
// Matchday windows come from ESPN's calendar when it reports them; otherwise
// they are the span of the matchday's own game dates. A nil result means
// "no strip": no events at all, or nothing to show at this instant.
func ResolveMatchday(events []Event, calendar []CalendarEntry, now time.Time, grace, gameWindow time.Duration) *Matchday {
	if len(events) == 0 {
		return nil
	}
	groups := map[matchdayKey][]Event{}
	for _, e := range events {
		if e.SeasonType == 0 || e.Week == 0 {
			continue // ESPN did not place the game; never guess
		}
		key := matchdayKey{seasonType: e.SeasonType, week: e.Week}
		if e.SeasonType == 3 {
			// Postseason games are grouped by day, not by week: NFL rounds
			// are one ESPN week each (a readable "matchday weekend"), but
			// CFB reports the whole bowl season as week 1 (the calendar's
			// "Bowls" entry), which would be a 40-game list. Per-day
			// matchdays keep the strip a scoreboard: today's (or the next
			// day's) games, rolling under the same 24 h grace.
			key.day = e.Start.UTC().Format("2006-01-02")
		}
		groups[key] = append(groups[key], e)
	}
	if len(groups) == 0 {
		return nil
	}
	cals := map[matchdayKey]CalendarEntry{}
	for _, c := range calendar {
		if c.Label == "" || c.SeasonTyp == 0 || c.Week == 0 {
			continue
		}
		if c.SeasonTyp != 3 {
			cals[matchdayKey{seasonType: c.SeasonTyp, week: c.Week}] = c
			// Postseason calendar entries span whole stretches ("Bowls":
			// Dec 13-Jan 27), not the per-day matchdays the resolver uses.
			continue
		}
	}

	days := make([]Matchday, 0, len(groups))
	for key, evs := range groups {
		sort.Slice(evs, func(i, j int) bool {
			if !evs[i].Start.Equal(evs[j].Start) {
				return evs[i].Start.Before(evs[j].Start)
			}
			return evs[i].ID < evs[j].ID
		})
		m := Matchday{
			SeasonType: key.seasonType,
			Week:       key.week,
			Label:      labelFor(key, cals[key].Label, evs),
			Games:      evs,
		}
		minStart, maxEnd := evs[0].Start, evs[0].Start.Add(gameWindow)
		for _, e := range evs[1:] {
			if e.Start.Before(minStart) {
				minStart = e.Start
			}
			if end := e.Start.Add(gameWindow); end.After(maxEnd) {
				maxEnd = end
			}
		}
		if c, ok := cals[key]; ok {
			// The calendar window wins; it is ESPN's own definition of the
			// matchday (e.g. Week 16: Thu 07:00Z .. Mon 06:59Z).
			m.Window = [2]time.Time{c.Start, c.End}
		} else {
			m.Window = [2]time.Time{minStart, maxEnd}
		}
		m.LastEnd = maxEnd
		days = append(days, m)
	}
	sort.Slice(days, func(i, j int) bool {
		if !days[i].Window[0].Equal(days[j].Window[0]) {
			return days[i].Window[0].Before(days[j].Window[0])
		}
		if days[i].SeasonType != days[j].SeasonType {
			return days[i].SeasonType < days[j].SeasonType
		}
		return days[i].Week < days[j].Week
	})

	// 1. The matchday still on screen at this instant: from its start until
	// the grace period after its last game ended.
	for i := range days {
		if !now.Before(days[i].Window[0]) && now.Before(days[i].LastEnd.Add(grace)) {
			return &days[i]
		}
	}
	// 2. In a gap (grace passed, no matchday contains now): roll to the next
	// matchday's schedule when one exists.
	recent := -1
	for i := range days {
		if !now.Before(days[i].Window[0]) {
			recent = i
		}
	}
	if recent >= 0 {
		if recent+1 < len(days) && days[recent+1].Window[0].After(days[recent].Window[0]) {
			return &days[recent+1]
		}
		return nil // nothing after it in the fetched window
	}
	// 3. Before the first matchday in the window: its upcoming schedule when
	// it is close enough to be "upcoming", else nothing (off-season).
	first := &days[0]
	if now.After(first.Window[0].Add(-14 * 24 * time.Hour)) {
		return first
	}
	return nil
}

// labelFor picks the matchday label: the calendar's entry label when ESPN
// reports one ("Week 16"), else a generated label. Postseason matchdays
// are per-day, so their label is the day itself.
func labelFor(key matchdayKey, calendarLabel string, evs []Event) string {
	if key.seasonType == 3 {
		if t, err := time.Parse("2006-01-02", key.day); err == nil {
			return t.UTC().Format("Monday · Jan 2")
		}
	}
	if calendarLabel != "" {
		return calendarLabel
	}
	switch key.seasonType {
	case 3:
		return "Postseason"
	case 1:
		return "Preseason Week " + itoa(key.week)
	default:
		return "Week " + itoa(key.week)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "?"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
