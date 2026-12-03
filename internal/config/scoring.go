package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// parseScoring loads ScoringFile (default conf/scoring.yaml, issue #28) into
// Scoring. A missing file keeps domain.DefaultScorePolicy; a malformed file,
// an unknown key or an invalid policy is an error. Keys left out of the file
// keep their default, so the file only needs the knobs it changes.
func (c *Config) parseScoring() error {
	c.Scoring = domain.DefaultScorePolicy()
	if c.ScoringFile == "" {
		c.ScoringFile = defaultScoringFile
	}
	data, err := os.ReadFile(c.ScoringFile) // #nosec G304: operator-provided config path
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to read scoring file %q: %w", c.ScoringFile, err)
	}
	var raw struct {
		Weights struct {
			Freshness       *float64 `yaml:"freshness"`
			SourceDiversity *float64 `yaml:"source_diversity"`
			Importance      *float64 `yaml:"importance"`
			Momentum        *float64 `yaml:"momentum"`
		} `yaml:"weights"`
		FreshnessHalfLife   string   `yaml:"freshness_half_life"`
		MaxSources          *int     `yaml:"max_sources"`
		MomentumCap         *int     `yaml:"momentum_cap"`
		MomentumWindow      string   `yaml:"momentum_window"`
		MaxReportsPerOrigin *int     `yaml:"max_reports_per_origin"`
		TopicRepeatPenalty  *float64 `yaml:"topic_repeat_penalty"`
		OutletRepeatPenalty *float64 `yaml:"outlet_repeat_penalty"`
		EvidenceMultipliers struct {
			Confirmed    *float64 `yaml:"confirmed"`
			Corroborated *float64 `yaml:"corroborated"`
			Reported     *float64 `yaml:"reported"`
			Unverified   *float64 `yaml:"unverified"`
			Unknown      *float64 `yaml:"unknown"`
		} `yaml:"evidence_multipliers"`
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&raw); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("failed to parse scoring file %q: %w", c.ScoringFile, err)
	}

	p := c.Scoring
	setF := func(dst *float64, v *float64) {
		if v != nil {
			*dst = *v
		}
	}
	setI := func(dst *int, v *int) {
		if v != nil {
			*dst = *v
		}
	}
	setD := func(dst *time.Duration, v, key string) error {
		if v == "" {
			return nil
		}
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return fmt.Errorf("scoring file %q: %s %q must be a positive duration", c.ScoringFile, key, v)
		}
		*dst = d
		return nil
	}
	setF(&p.FreshnessWeight, raw.Weights.Freshness)
	setF(&p.SourceDiversityWeight, raw.Weights.SourceDiversity)
	setF(&p.ImportanceWeight, raw.Weights.Importance)
	setF(&p.MomentumWeight, raw.Weights.Momentum)
	if err := setD(&p.FreshnessHalfLife, raw.FreshnessHalfLife, "freshness_half_life"); err != nil {
		return err
	}
	if err := setD(&p.MomentumWindow, raw.MomentumWindow, "momentum_window"); err != nil {
		return err
	}
	setI(&p.MaxSources, raw.MaxSources)
	setI(&p.MomentumCap, raw.MomentumCap)
	setI(&p.MaxReportsPerOrigin, raw.MaxReportsPerOrigin)
	setF(&p.TopicRepeatPenalty, raw.TopicRepeatPenalty)
	setF(&p.OutletRepeatPenalty, raw.OutletRepeatPenalty)
	setF(&p.EvidenceMultiplierConfirmed, raw.EvidenceMultipliers.Confirmed)
	setF(&p.EvidenceMultiplierCorroborated, raw.EvidenceMultipliers.Corroborated)
	setF(&p.EvidenceMultiplierReported, raw.EvidenceMultipliers.Reported)
	setF(&p.EvidenceMultiplierUnverified, raw.EvidenceMultipliers.Unverified)
	setF(&p.EvidenceMultiplierUnknown, raw.EvidenceMultipliers.Unknown)
	if err := p.Validate(); err != nil {
		return fmt.Errorf("scoring file %q: %w", c.ScoringFile, err)
	}
	c.Scoring = p
	return nil
}
