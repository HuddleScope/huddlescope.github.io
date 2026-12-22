package games

import (
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// DefaultGrace is the global week-completion grace period: a matchday keeps
// showing until this long after its last scheduled game has ended. The
// ticket fixes this globally (24 h); conf/games.yaml may override it but not
// remove it.
const DefaultGrace = 24 * time.Hour

// DefaultGameWindow is the assumed duration of one game, used to estimate
// when a scheduled (not yet played) game ends. Four hours covers every
// registered league's typical broadcast window with margin.
const DefaultGameWindow = 4 * time.Hour

// DefaultMonthsAhead is how many months ahead of the current month the
// fetcher queries, so the strip can roll to a next matchday that starts in
// the following month.
const DefaultMonthsAhead = 1

// Config is the parsed conf/games.yaml.
type Config struct {
	Enabled bool `yaml:"enabled"`

	Source struct {
		Name           string `yaml:"name"`
		BaseURL        string `yaml:"base_url"`
		UserAgent      string `yaml:"user_agent"`
		TimeoutSeconds int    `yaml:"timeout_seconds"`
	} `yaml:"source"`

	// GraceHours is the global 24 h week-completion grace period.
	GraceHours int `yaml:"grace_hours"`
	// GameWindowHours is the assumed game duration for scheduled games.
	GameWindowHours int `yaml:"game_window_hours"`
	// MonthsAhead bounds the fetch window around the current month.
	MonthsAhead int `yaml:"months_ahead"`

	Leagues []LeagueConfig `yaml:"leagues"`
}

// LeagueConfig maps one HuddleScope league to its ESPN scoreboard slug.
type LeagueConfig struct {
	// League is the league ID of conf/leagues.yaml (nfl, cfl, ncaa-fbs,
	// ncaa-fcs, ufl).
	League string `yaml:"league"`
	// Slug is the ESPN sport slug (nfl, cfl, college-football, ufl).
	Slug string `yaml:"espn_slug"`
	// Division, when set ("fbs" or "fcs"), splits the shared
	// college-football scoreboard: an event only belongs to the subdivision
	// when at least one of its teams matches a conf/teams identity whose
	// current league is that subdivision. Cross-division games then appear
	// on both pages, which is correct: an FBS program hosting an FCS
	// opponent is news to both.
	Division string `yaml:"division"`
}

// Grace returns the configured grace period as a duration.
func (c Config) Grace() time.Duration {
	if c.GraceHours <= 0 {
		return DefaultGrace
	}
	return time.Duration(c.GraceHours) * time.Hour
}

// GameWindow returns the configured assumed game duration.
func (c Config) GameWindow() time.Duration {
	if c.GameWindowHours <= 0 {
		return DefaultGameWindow
	}
	return time.Duration(c.GameWindowHours) * time.Hour
}

// MonthsAhead returns the configured fetch window half-width.
func (c Config) MonthsAheadCount() int {
	if c.MonthsAhead <= 0 {
		return DefaultMonthsAhead
	}
	return c.MonthsAhead
}

// LoadGamesConfig reads and validates conf/games.yaml. An absent file is a
// valid "no strip" configuration (the strip is an optional display section).
func LoadGamesConfig(path string) (Config, error) {
	var c Config
	data, err := os.ReadFile(path) // #nosec G304: operator-provided config path
	if err != nil {
		if os.IsNotExist(err) {
			return c, nil
		}
		return c, fmt.Errorf("games: reading %s: %w", path, err)
	}
	if err := yaml.Unmarshal(data, &c); err != nil {
		return c, fmt.Errorf("games: parsing %s: %w", path, err)
	}
	seen := map[string]bool{}
	for i := range c.Leagues {
		l := &c.Leagues[i]
		l.League = strings.TrimSpace(l.League)
		l.Slug = strings.TrimSpace(l.Slug)
		l.Division = strings.TrimSpace(l.Division)
		if l.League == "" || l.Slug == "" {
			return c, fmt.Errorf("games: leagues[%d]: league and espn_slug are required", i)
		}
		if seen[l.League] {
			return c, fmt.Errorf("games: league %q is listed twice", l.League)
		}
		seen[l.League] = true
		switch l.Division {
		case "", "fbs", "fcs":
		default:
			return c, fmt.Errorf("games: league %q: division must be empty, fbs or fcs", l.League)
		}
	}
	return c, nil
}
