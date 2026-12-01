package config

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// ClusteringTuning is the story clustering tuning loaded from ClusteringFile
// (default conf/clustering.yaml, issue #268). Its zero value is the pre-#268
// clusterer: built-in stopwords, no stemming, no bigrams, no person signal
// and no time decay. The values in the committed file are the ones measured
// with `huddlescope cluster eval` (docs/clustering.md).
type ClusteringTuning struct {
	TitleStopwords    []string
	Stem              bool
	BigramWeight      float64
	PersonBoost       float64
	TimeDecayHalfLife time.Duration
}

// apply sets the tuning on a clusterer and returns it.
func (t ClusteringTuning) apply(c *domain.Clusterer) *domain.Clusterer {
	if len(t.TitleStopwords) > 0 || t.Stem {
		c.Tokenizer = domain.NewTitleTokenizer(t.TitleStopwords, t.Stem)
	}
	c.BigramWeight = t.BigramWeight
	c.PersonBoost = t.PersonBoost
	c.TimeDecayHalfLife = t.TimeDecayHalfLife
	return c
}

// parseClustering loads ClusteringFile. A missing file keeps the pre-#268
// clusterer; a malformed or out-of-range file is an error. The file's
// similarity_threshold replaces the built-in default unless
// HSC_SIMILARITY_THRESHOLD was set explicitly (environment or --config file),
// which keeps the documented precedence: env > file > defaults.
func (c *Config) parseClustering() error {
	if c.ClusteringFile == "" {
		c.ClusteringFile = defaultClusteringFile
	}
	data, err := os.ReadFile(c.ClusteringFile) // #nosec G304: operator-provided config path
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to read clustering file %q: %w", c.ClusteringFile, err)
	}
	var raw struct {
		SimilarityThreshold *float64 `yaml:"similarity_threshold"`
		Stem                bool     `yaml:"stem"`
		BigramWeight        float64  `yaml:"bigram_weight"`
		PersonBoost         float64  `yaml:"person_boost"`
		TimeDecayHalfLife   string   `yaml:"time_decay_half_life"`
		TitleStopwords      []string `yaml:"title_stopwords"`
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("failed to parse clustering file %q: %w", c.ClusteringFile, err)
	}
	if raw.SimilarityThreshold != nil {
		if *raw.SimilarityThreshold <= 0 || *raw.SimilarityThreshold > 1 {
			return fmt.Errorf("clustering file %q: similarity_threshold must be in (0, 1]", c.ClusteringFile)
		}
		if !c.similarityThresholdSet {
			c.SimilarityThreshold = *raw.SimilarityThreshold
		}
	}
	if raw.BigramWeight < 0 || raw.BigramWeight > 1 {
		return fmt.Errorf("clustering file %q: bigram_weight must be in [0, 1]", c.ClusteringFile)
	}
	if raw.PersonBoost < 0 || raw.PersonBoost > 1 {
		return fmt.Errorf("clustering file %q: person_boost must be in [0, 1]", c.ClusteringFile)
	}
	var halfLife time.Duration
	if raw.TimeDecayHalfLife != "" {
		d, err := time.ParseDuration(raw.TimeDecayHalfLife)
		if err != nil || d < 0 {
			return fmt.Errorf("clustering file %q: time_decay_half_life %q must be a non-negative duration", c.ClusteringFile, raw.TimeDecayHalfLife)
		}
		halfLife = d
	}
	c.Clustering = ClusteringTuning{
		TitleStopwords:    raw.TitleStopwords,
		Stem:              raw.Stem,
		BigramWeight:      raw.BigramWeight,
		PersonBoost:       raw.PersonBoost,
		TimeDecayHalfLife: halfLife,
	}
	return nil
}
