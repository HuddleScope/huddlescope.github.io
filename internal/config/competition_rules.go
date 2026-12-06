package config

import (
	"bytes"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// parseCompetitionRules loads CompetitionRulesFile (default
// conf/competition_rules.yaml, issue #309). The competition classifier needs
// the competition registry (conf/leagues.yaml) and the NFL relevance ruleset;
// without either, or without the file, CompetitionRules stays nil and the NFL
// relevance gate decides alone, exactly as before #309. A malformed file, an
// unknown key or an invalid ruleset is an error, so `config check` rejects it
// before ingest starts.
func (c *Config) parseCompetitionRules() error {
	if c.CompetitionRulesFile == "" {
		c.CompetitionRulesFile = defaultCompetitionRulesFile
	}
	data, err := os.ReadFile(c.CompetitionRulesFile) // #nosec G304: operator-provided config path
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to read competition rules file %q: %w", c.CompetitionRulesFile, err)
	}
	var raw struct {
		Version            string   `yaml:"version"`
		RelevanceLeague    string   `yaml:"relevance_league"`
		IncidentalPrefixes []string `yaml:"incidental_prefixes"`
		Unsupported        struct {
			Terms        []string `yaml:"terms"`
			PathSegments []string `yaml:"path_segments"`
		} `yaml:"unsupported"`
		Competitions []struct {
			ID            string   `yaml:"id"`
			Terms         []string `yaml:"terms"`
			PathSegments  []string `yaml:"path_segments"`
			WeakTerms     []string `yaml:"weak_terms"`
			WeakTeamNames bool     `yaml:"weak_team_names"`
			// TeamSportQualifiers (issue #315): see domain.CompetitionTermSet.
			TeamSportQualifiers []string `yaml:"team_sport_qualifiers"`
		} `yaml:"competitions"`
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&raw); err != nil {
		return fmt.Errorf("failed to parse competition rules file %q: %w", c.CompetitionRulesFile, err)
	}
	if c.Competitions == nil || c.Relevance == nil {
		// Legacy single-league mode or no relevance ruleset: nothing to
		// classify competitions against.
		return nil
	}
	rules := domain.CompetitionRules{
		Version:                 raw.Version,
		RelevanceLeague:         strings.TrimSpace(raw.RelevanceLeague),
		IncidentalPrefixes:      raw.IncidentalPrefixes,
		UnsupportedTerms:        raw.Unsupported.Terms,
		UnsupportedPathSegments: raw.Unsupported.PathSegments,
	}
	for _, rc := range raw.Competitions {
		rules.Competitions = append(rules.Competitions, domain.CompetitionTermSet{
			ID:            strings.TrimSpace(rc.ID),
			Terms:         rc.Terms,
			PathSegments:  rc.PathSegments,
			WeakTerms:     rc.WeakTerms,
			WeakTeamNames: rc.WeakTeamNames,
			// Issue #315: "Nebraska football" is explicit evidence.
			TeamSportQualifiers: rc.TeamSportQualifiers,
		})
	}
	if _, err := domain.NewCompetitionClassifier(rules, *c.Relevance, c.Competitions, c.ToDomainTeams()); err != nil {
		return fmt.Errorf("competition rules file %q: %w", c.CompetitionRulesFile, err)
	}
	c.CompetitionRules = &rules
	return nil
}

// CompetitionClassifier builds the competition classifier (issue #309). It
// returns nil when no competition ruleset was loaded: the NFL relevance gate
// then decides alone.
func (c Config) CompetitionClassifier() (*domain.CompetitionClassifier, error) {
	if c.CompetitionRules == nil || c.Relevance == nil || c.Competitions == nil {
		return nil, nil
	}
	return domain.NewCompetitionClassifier(*c.CompetitionRules, *c.Relevance, c.Competitions, c.ToDomainTeams())
}
