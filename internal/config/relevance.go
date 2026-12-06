package config

import (
	"bytes"
	"fmt"
	"os"
	"strings"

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
	if _, err := domain.NewRelevanceClassifier(rules, c.relevanceTeams()); err != nil {
		return fmt.Errorf("relevance file %q: %w", c.RelevanceFile, err)
	}
	c.Relevance = &rules
	return nil
}

// RelevanceClassifier builds the NFL relevance classifier from the ruleset
// and the teams of the relevance league. It returns nil when no ruleset was
// loaded.
func (c Config) RelevanceClassifier() (*domain.RelevanceClassifier, error) {
	if c.Relevance == nil {
		return nil, nil
	}
	return domain.NewRelevanceClassifier(*c.Relevance, c.relevanceTeams())
}

// relevanceTeams returns the teams whose names are evidence for the NFL
// relevance ruleset: the teams of the relevance league (issue #314, ML-09).
// A team of another competition ("Toronto Argonauts") is never NFL evidence,
// exactly as in the competition classifier, so the export, `relevance trace`
// and `relevance reclassify` decide like the ingest gate. The relevance
// league is the competition ruleset's relevance_league, else the registry's
// single default league, else (legacy single-league mode, no registry) the
// teams file's top-level league: a teams file that also lists the clubs of
// other competitions (CFL, FBS) keeps legacy mode NFL-only (issue #315).
// Without any of them every team counts, as before.
func (c Config) relevanceTeams() []domain.Team {
	teams := c.ToDomainTeams()
	league := ""
	if c.CompetitionRules != nil {
		league = strings.TrimSpace(c.CompetitionRules.RelevanceLeague)
	}
	if league == "" && c.Competitions != nil {
		if d := c.Competitions.Defaults(); len(d) == 1 {
			league = d[0]
		}
	}
	if league == "" && c.Competitions == nil {
		league = c.teamsFileLeague
	}
	if league == "" {
		return teams
	}
	out := teams[:0]
	for _, tm := range teams {
		if tm.League == "" || tm.League == league {
			out = append(out, tm)
		}
	}
	return out
}
