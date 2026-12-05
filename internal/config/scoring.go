package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// parseScoring loads ScoringFile (default conf/scoring.yaml, issue #28) into
// Scoring. A missing file keeps domain.DefaultScorePolicy; a malformed file,
// an unknown key or an invalid policy is an error. Keys left out of the file
// keep their default, so the file only needs the knobs it changes. The
// content_types section (issue #131) goes to ContentTypes; it has no
// built-in default, so without it every story is ordinary content.
func (c *Config) parseScoring() error {
	c.Scoring = domain.DefaultScorePolicy()
	c.ContentTypes = nil
	c.Trends = domain.DefaultTrendPolicy()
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
		LeagueDiversity     struct {
			RepeatPenalty *float64 `yaml:"repeat_penalty"`
			RepeatCap     *int     `yaml:"repeat_cap"`
			FreshWindow   string   `yaml:"fresh_window"`
		} `yaml:"league_diversity"`
		EvidenceMultipliers struct {
			Confirmed    *float64 `yaml:"confirmed"`
			Corroborated *float64 `yaml:"corroborated"`
			Reported     *float64 `yaml:"reported"`
			Unverified   *float64 `yaml:"unverified"`
			Unknown      *float64 `yaml:"unknown"`
		} `yaml:"evidence_multipliers"`
		ContentTypes map[string]struct {
			Multiplier   *float64 `yaml:"multiplier"`
			TitlePhrases []string `yaml:"title_phrases"`
			URLSegments  []string `yaml:"url_segments"`
		} `yaml:"content_types"`
		Trends struct {
			BucketInterval  string `yaml:"bucket_interval"`
			Lookback        string `yaml:"lookback"`
			MinObservations *int   `yaml:"min_observations"`
			MaxStaleness    string `yaml:"max_staleness"`
			RankThreshold   *int   `yaml:"rank_threshold"`
			TrackedRanks    *int   `yaml:"tracked_ranks"`
			Retention       string `yaml:"retention"`
		} `yaml:"trends"`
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
	setF(&p.LeagueRepeatPenalty, raw.LeagueDiversity.RepeatPenalty)
	setI(&p.LeagueRepeatCap, raw.LeagueDiversity.RepeatCap)
	if err := setD(&p.LeagueFreshWindow, raw.LeagueDiversity.FreshWindow, "league_diversity.fresh_window"); err != nil {
		return err
	}
	setF(&p.EvidenceMultiplierConfirmed, raw.EvidenceMultipliers.Confirmed)
	setF(&p.EvidenceMultiplierCorroborated, raw.EvidenceMultipliers.Corroborated)
	setF(&p.EvidenceMultiplierReported, raw.EvidenceMultipliers.Reported)
	setF(&p.EvidenceMultiplierUnverified, raw.EvidenceMultipliers.Unverified)
	setF(&p.EvidenceMultiplierUnknown, raw.EvidenceMultipliers.Unknown)
	if err := p.Validate(); err != nil {
		return fmt.Errorf("scoring file %q: %w", c.ScoringFile, err)
	}

	tp := domain.DefaultTrendPolicy()
	for _, d := range []struct {
		dst      *time.Duration
		val, key string
	}{
		{&tp.BucketInterval, raw.Trends.BucketInterval, "trends.bucket_interval"},
		{&tp.Lookback, raw.Trends.Lookback, "trends.lookback"},
		{&tp.MaxStaleness, raw.Trends.MaxStaleness, "trends.max_staleness"},
		{&tp.Retention, raw.Trends.Retention, "trends.retention"},
	} {
		if err := setD(d.dst, d.val, d.key); err != nil {
			return err
		}
	}
	setI(&tp.MinObservations, raw.Trends.MinObservations)
	setI(&tp.RankThreshold, raw.Trends.RankThreshold)
	setI(&tp.TrackedRanks, raw.Trends.TrackedRanks)
	if err := tp.Validate(); err != nil {
		return fmt.Errorf("scoring file %q: %w", c.ScoringFile, err)
	}

	var rules []domain.ContentTypeRule
	for name, ct := range raw.ContentTypes {
		if ct.Multiplier == nil {
			return fmt.Errorf("scoring file %q: content type %q needs a multiplier", c.ScoringFile, name)
		}
		rules = append(rules, domain.ContentTypeRule{
			Name:         name,
			Multiplier:   *ct.Multiplier,
			TitlePhrases: ct.TitlePhrases,
			URLSegments:  ct.URLSegments,
		})
	}
	sort.Slice(rules, func(i, j int) bool { return rules[i].Name < rules[j].Name })
	if _, err := domain.NewContentClassifier(rules); err != nil {
		return fmt.Errorf("scoring file %q: %w", c.ScoringFile, err)
	}
	c.Scoring = p
	c.ContentTypes = rules
	c.Trends = tp
	return nil
}

// WithScoringFile returns a copy of c with the ranking knobs, content types
// and trend policy loaded from path instead of ScoringFile (issue #30: a
// candidate weight adjustment compared against the configured one). Unlike
// the configured file, a candidate file must exist. c is not mutated.
func (c Config) WithScoringFile(path string) (Config, error) {
	if _, err := os.Stat(path); err != nil {
		return Config{}, fmt.Errorf("scoring file %q: %w", path, err)
	}
	cp := c
	cp.ScoringFile = path
	if err := cp.parseScoring(); err != nil {
		return Config{}, err
	}
	return cp, nil
}

// ContentClassifier builds the editorial content type classifier from the
// content_types section of ScoringFile (issue #131). It is nil when the
// section is absent: every story is then ordinary content.
func (c Config) ContentClassifier() (*domain.ContentClassifier, error) {
	return domain.NewContentClassifier(c.ContentTypes)
}
