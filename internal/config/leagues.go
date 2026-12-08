package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// yamlLeagues is the conf/leagues.yaml schema (issue #306). Unknown keys
// are rejected so a typo never silently disables a competition.
type yamlLeagues struct {
	Default      []string          `yaml:"default"`
	Competitions []yamlCompetition `yaml:"competitions"`
}

type yamlCompetition struct {
	ID        string   `yaml:"id"`
	Name      string   `yaml:"name"`
	ShortName string   `yaml:"short_name"`
	Kind      string   `yaml:"kind"`
	Parent    string   `yaml:"parent"`
	Enabled   *bool    `yaml:"enabled"`
	Seasons   []string `yaml:"seasons"`
	// SeasonMonths are the months (1-12) the league is in season (#310).
	SeasonMonths []int            `yaml:"season_months"`
	Conferences  []yamlConference `yaml:"conferences"`
}

type yamlConference struct {
	ID        string         `yaml:"id"`
	Name      string         `yaml:"name"`
	ShortName string         `yaml:"short_name"`
	Divisions []yamlDivision `yaml:"divisions"`
}

type yamlDivision struct {
	ID   string `yaml:"id"`
	Name string `yaml:"name"`
}

// parseLeagues loads LeaguesFile (default conf/leagues.yaml, issue #306)
// into Competitions. A missing file keeps the legacy single-league mode:
// no registry, sources carry no league hints and behave exactly as before.
// A malformed file, an unknown key or an invalid registry (unknown or
// duplicate IDs, invalid hierarchy) is an error, so `config check` rejects
// it.
func (c *Config) parseLeagues() error {
	if c.LeaguesFile == "" {
		c.LeaguesFile = defaultLeaguesFile
	}
	data, err := os.ReadFile(c.LeaguesFile) // #nosec G304: operator-provided config path
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to read leagues file %q: %w", c.LeaguesFile, err)
	}
	reg, err := parseCompetitionRegistry(data)
	if err != nil {
		return fmt.Errorf("leagues file %q: %w", c.LeaguesFile, err)
	}
	c.Competitions = reg
	return nil
}

// parseCompetitionRegistry decodes and validates a leagues document.
func parseCompetitionRegistry(data []byte) (*domain.CompetitionRegistry, error) {
	var raw yamlLeagues
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&raw); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("parse: %w", err)
	}
	comps := make([]domain.Competition, 0, len(raw.Competitions))
	for i, yc := range raw.Competitions {
		if yc.Enabled == nil {
			return nil, fmt.Errorf("competition %d (%s): enabled must be set explicitly (true or false)", i+1, yc.ID)
		}
		comp := domain.Competition{
			ID:        strings.TrimSpace(yc.ID),
			Name:      strings.TrimSpace(yc.Name),
			ShortName: strings.TrimSpace(yc.ShortName),
			Kind:      domain.CompetitionKind(strings.TrimSpace(yc.Kind)),
			Parent:    strings.TrimSpace(yc.Parent),
			Enabled:   *yc.Enabled,
			Seasons:   yc.Seasons,

			SeasonMonths: yc.SeasonMonths,
		}
		for _, conf := range yc.Conferences {
			dc := domain.Conference{ID: strings.TrimSpace(conf.ID), Name: strings.TrimSpace(conf.Name), ShortName: strings.TrimSpace(conf.ShortName)}
			for _, div := range conf.Divisions {
				dc.Divisions = append(dc.Divisions, domain.Division{ID: strings.TrimSpace(div.ID), Name: strings.TrimSpace(div.Name)})
			}
			comp.Conferences = append(comp.Conferences, dc)
		}
		comps = append(comps, comp)
	}
	return domain.NewCompetitionRegistry(raw.Default, comps...)
}

// resolveSourceLeagues resolves every source's `leagues:` against the
// competition registry (issue #306): groupings expand to their leagues and
// a source that lists none covers the registry's default competitions.
// Without a registry, listing leagues is an error (there is nothing to
// validate them against) and sources keep no hints.
func (c *Config) resolveSourceLeagues() error {
	for i := range c.Sources {
		s := &c.Sources[i]
		if c.Competitions == nil {
			if len(s.Leagues) > 0 {
				return fmt.Errorf("source %s lists leagues %v but no leagues file is loaded (%s)", s.ID, s.Leagues, c.LeaguesFile)
			}
			if len(s.declaredPriority) > 0 {
				return fmt.Errorf("source %s sets league_priority but no leagues file is loaded (%s)", s.ID, c.LeaguesFile)
			}
			continue
		}
		declared := s.Leagues
		if len(declared) == 0 {
			declared = c.Competitions.Defaults()
		}
		// Issue #310: a dedicated endpoint is scoped by its publisher to one
		// competition (a league, or a grouping such as ncaa).
		if s.Scope == domain.ScopeDedicated && len(declared) != 1 {
			return fmt.Errorf("source %s: scope dedicated covers exactly one competition, but its leagues are %v (use scope: mixed)", s.ID, declared)
		}
		resolved, err := c.Competitions.Expand(declared)
		if err != nil {
			return fmt.Errorf("source %s leagues: %w", s.ID, err)
		}
		s.Leagues = resolved
		prio, err := c.resolveLeaguePriority(*s)
		if err != nil {
			return fmt.Errorf("source %s league_priority: %w", s.ID, err)
		}
		s.LeaguePriority = prio
	}
	return nil
}

// resolveLeaguePriority expands a source's `league_priority:` keys (leagues
// or groupings) to league IDs (issue #310). Every key must be a competition
// the source covers; a league named twice (directly and through its
// grouping) keeps the lowest value.
func (c *Config) resolveLeaguePriority(s Source) (map[string]int, error) {
	if len(s.declaredPriority) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(s.declaredPriority))
	for k := range s.declaredPriority {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := map[string]int{}
	for _, k := range keys {
		p := s.declaredPriority[k]
		if p < 0 {
			return nil, fmt.Errorf("%s: priority must be >= 0, got %d", k, p)
		}
		leagues, err := c.Competitions.Expand([]string{k})
		if err != nil {
			return nil, err
		}
		for _, l := range leagues {
			if !containsLeague(s.Leagues, l) {
				return nil, fmt.Errorf("%s: league %q is not covered by the source (leagues %v)", k, l, s.Leagues)
			}
			if prev, ok := out[l]; !ok || p < prev {
				out[l] = p
			}
		}
	}
	return out, nil
}

func containsLeague(list []string, id string) bool {
	for _, l := range list {
		if l == id {
			return true
		}
	}
	return false
}

// SelectLeagues resolves a `--league` selection (issue #310) to league IDs:
// groupings expand to their leagues and unknown IDs are errors. An empty
// selection is every active league (nil in legacy single-league mode, where
// naming a league is an error).
func (c Config) SelectLeagues(ids []string) ([]string, error) {
	var clean []string
	for _, id := range ids {
		for _, part := range strings.Split(id, ",") {
			if part = strings.TrimSpace(part); part != "" {
				clean = append(clean, part)
			}
		}
	}
	if c.Competitions == nil {
		if len(clean) > 0 {
			return nil, fmt.Errorf("--league %s: no competition registry is loaded (%s)", strings.Join(clean, ","), c.LeaguesFile)
		}
		return nil, nil
	}
	if len(clean) == 0 {
		return c.Competitions.Active(), nil
	}
	leagues, err := c.Competitions.Expand(clean)
	if err != nil {
		return nil, fmt.Errorf("--league: %w", err)
	}
	return leagues, nil
}

// SelectActiveLeagues is SelectLeagues for commands that poll: every
// selected league must be active, since a disabled league's sources are
// never polled.
func (c Config) SelectActiveLeagues(ids []string) ([]string, error) {
	leagues, err := c.SelectLeagues(ids)
	if err != nil {
		return nil, err
	}
	for _, l := range leagues {
		if !c.Competitions.IsActive(l) {
			return nil, fmt.Errorf("--league: %s is disabled in %s; enable it there to poll its sources", l, c.LeaguesFile)
		}
	}
	return leagues, nil
}

// IsFullSelection reports whether the selected leagues are every active
// league, i.e. a run over them refreshes everything (issue #310). Legacy
// single-league mode (no registry) is always a full selection.
func (c Config) IsFullSelection(selection []string) bool {
	if c.Competitions == nil {
		return true
	}
	for _, l := range c.Competitions.Active() {
		if !containsLeague(selection, l) {
			return false
		}
	}
	return true
}

// SourceRegistryFor is SourceRegistry for a league selection (issue #310):
// every source is polled at its league priority for the selection, and a
// partial selection keeps only the sources covering a selected league. A
// full selection keeps every source, so sources of disabled competitions
// stay visible (as not polled).
func (c Config) SourceRegistryFor(selection []string) *domain.FeedRegistry {
	sources := c.ToDomain()
	if c.IsFullSelection(selection) {
		for i := range sources {
			sources[i].Priority = sources[i].PriorityFor(selection)
		}
	} else {
		sources = domain.SelectSources(sources, selection)
	}
	registry, err := domain.NewFeedRegistry(sources...)
	if err != nil {
		panic(fmt.Sprintf("failed to build feed registry from configured sources: %v", err))
	}
	return registry
}

// SourceActive reports whether a source is polled: it is enabled and, when
// a competition registry is configured, covers at least one active league.
// Disabling a competition thus stops its dedicated sources without editing
// them.
func (c Config) SourceActive(s Source) bool {
	if !s.Enabled {
		return false
	}
	if c.Competitions == nil {
		return true
	}
	return c.Competitions.AnyActive(s.Leagues)
}

// LeagueCoverage is how one league is registered (issue #310): the sources
// polled for it and the sources that cover it but are not polled (disabled,
// or the league itself is disabled).
type LeagueCoverage struct {
	League    string   `json:"league"`
	Active    bool     `json:"active"`
	Polled    []string `json:"polled"`
	NotPolled []string `json:"not_polled"`
}

// LeagueCoverage reports, for every selected league (every registry league
// for an empty selection), which sources cover it. Nil in legacy
// single-league mode.
func (c Config) LeagueCoverage(selection []string) []LeagueCoverage {
	if c.Competitions == nil {
		return nil
	}
	ids := selection
	if len(ids) == 0 {
		ids = c.Competitions.Leagues()
	}
	out := make([]LeagueCoverage, 0, len(ids))
	for _, l := range ids {
		cov := LeagueCoverage{League: l, Active: c.Competitions.IsActive(l), Polled: []string{}, NotPolled: []string{}}
		for _, s := range c.Sources {
			if !containsLeague(s.Leagues, l) {
				continue
			}
			if cov.Active && c.SourceActive(s) {
				cov.Polled = append(cov.Polled, s.ID)
			} else {
				cov.NotPolled = append(cov.NotPolled, s.ID)
			}
		}
		out = append(out, cov)
	}
	return out
}
