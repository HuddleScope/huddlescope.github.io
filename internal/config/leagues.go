package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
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
	ID          string           `yaml:"id"`
	Name        string           `yaml:"name"`
	ShortName   string           `yaml:"short_name"`
	Kind        string           `yaml:"kind"`
	Parent      string           `yaml:"parent"`
	Enabled     *bool            `yaml:"enabled"`
	Seasons     []string         `yaml:"seasons"`
	Conferences []yamlConference `yaml:"conferences"`
}

type yamlConference struct {
	ID        string         `yaml:"id"`
	Name      string         `yaml:"name"`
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
		}
		for _, conf := range yc.Conferences {
			dc := domain.Conference{ID: strings.TrimSpace(conf.ID), Name: strings.TrimSpace(conf.Name)}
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
			continue
		}
		if len(s.Leagues) == 0 {
			s.Leagues = c.Competitions.Defaults()
			continue
		}
		resolved, err := c.Competitions.Expand(s.Leagues)
		if err != nil {
			return fmt.Errorf("source %s leagues: %w", s.ID, err)
		}
		s.Leagues = resolved
	}
	return nil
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
