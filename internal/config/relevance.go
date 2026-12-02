package config

import (
	"bytes"
	"fmt"
	"os"

	"gopkg.in/yaml.v3"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// parseRelevance loads RelevanceFile (default conf/nfl_relevance.yaml, issue
// #177). A missing file leaves Relevance nil: ingest then withholds every
// entry of a gated source (fail closed). A malformed file or an invalid
// ruleset is an error, so a broken rule change never reaches ingest.
func (c *Config) parseRelevance() error {
	if c.RelevanceFile == "" {
		c.RelevanceFile = defaultRelevanceFile
	}
	data, err := os.ReadFile(c.RelevanceFile) // #nosec G304: operator-provided config path
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to read relevance file %q: %w", c.RelevanceFile, err)
	}
	var raw struct {
		Version            string   `yaml:"version"`
		SummaryMaxRunes    int      `yaml:"summary_max_runes"`
		NFLPathSegments    []string `yaml:"nfl_path_segments"`
		NonNFLPathSegments []string `yaml:"non_nfl_path_segments"`
		NFLTerms           []string `yaml:"nfl_terms"`
		NonNFLTerms        []string `yaml:"non_nfl_terms"`
		FootballTerms      []string `yaml:"football_terms"`
		OtherSportTeams    []string `yaml:"other_sport_teams"`
		CollegeTerms       []string `yaml:"college_terms"`
		IncidentalPrefixes []string `yaml:"incidental_prefixes"`
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&raw); err != nil {
		return fmt.Errorf("failed to parse relevance file %q: %w", c.RelevanceFile, err)
	}
	rules := domain.RelevanceRules{
		Version:            raw.Version,
		SummaryMaxRunes:    raw.SummaryMaxRunes,
		NFLPathSegments:    raw.NFLPathSegments,
		NonNFLPathSegments: raw.NonNFLPathSegments,
		NFLTerms:           raw.NFLTerms,
		NonNFLTerms:        raw.NonNFLTerms,
		FootballTerms:      raw.FootballTerms,
		OtherSportTeams:    raw.OtherSportTeams,
		CollegeTerms:       raw.CollegeTerms,
		IncidentalPrefixes: raw.IncidentalPrefixes,
	}
	// Validate against the configured teams now, so ingest never starts
	// with a ruleset it cannot build.
	if _, err := domain.NewRelevanceClassifier(rules, c.ToDomainTeams()); err != nil {
		return fmt.Errorf("relevance file %q: %w", c.RelevanceFile, err)
	}
	c.Relevance = &rules
	return nil
}

// RelevanceClassifier builds the NFL relevance classifier from the ruleset
// and the configured teams. It returns nil when no ruleset was loaded.
func (c Config) RelevanceClassifier() (*domain.RelevanceClassifier, error) {
	if c.Relevance == nil {
		return nil, nil
	}
	return domain.NewRelevanceClassifier(*c.Relevance, c.ToDomainTeams())
}
