package config

import (
	"fmt"
	"os"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// parseEvidence loads EvidenceFile (default conf/evidence.yaml, issue #340).
// A missing file leaves Evidence nil: every story's evidence is then
// unknown, so nothing is labelled a rumor without rules. A malformed file
// or an invalid ruleset is an error, so a broken rule change never runs.
func (c *Config) parseEvidence() error {
	if c.EvidenceFile == "" {
		c.EvidenceFile = defaultEvidenceFile
	}
	data, err := os.ReadFile(c.EvidenceFile) // #nosec G304: operator-provided config path
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to read evidence file %q: %w", c.EvidenceFile, err)
	}
	rules, err := domain.ParseEvidenceRules(data)
	if err != nil {
		return fmt.Errorf("failed to parse evidence file %q: %w", c.EvidenceFile, err)
	}
	if _, err := domain.NewEvidenceClassifier(rules, c.ToDomainTeams()); err != nil {
		return fmt.Errorf("evidence file %q: %w", c.EvidenceFile, err)
	}
	c.Evidence = &rules
	return nil
}

// EvidenceClassifier builds the article evidence classifier from the
// ruleset and the configured teams. It returns nil when no ruleset was
// loaded (every story's evidence is then unknown).
func (c Config) EvidenceClassifier() (*domain.EvidenceClassifier, error) {
	if c.Evidence == nil {
		return nil, nil
	}
	return domain.NewEvidenceClassifier(*c.Evidence, c.ToDomainTeams())
}
