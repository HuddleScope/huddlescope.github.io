package application

import (
	"errors"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// ErrRelevanceGateUnavailable is reported when no NFL relevance ruleset is
// loaded: every entry is withheld (fail closed).
var ErrRelevanceGateUnavailable = errors.New("nfl relevance gate unavailable: no ruleset loaded, entries withheld")

// WithRelevanceClassifier sets the NFL relevance classifier (issue #177) that
// every ingested entry passes before storage.
func WithRelevanceClassifier(c *domain.RelevanceClassifier) Option {
	return func(a *Application) {
		a.relevance = c
	}
}

// admitEntries is the single NFL admission gate (issues #177, #334). Every
// ingest path calls it before canonicalization, team assignment and
// persistence, so grouping, ranking and export only ever see admitted
// entries.
//
// There is no ungated source: every entry is classified and then admitted
// under its source's admission policy (see sourceAdmission). Withheld
// entries are dropped and counted. Without a classifier nothing is admitted
// and ErrRelevanceGateUnavailable is returned.
func (a *Application) admitEntries(sourceID string, entries []domain.FeedEntry) ([]domain.FeedEntry, *domain.RelevanceCounts, error) {
	policy := a.sourceAdmission(sourceID)
	counts := &domain.RelevanceCounts{Policy: string(policy)}
	if a.relevance == nil {
		for range entries {
			counts.Add(domain.RelevanceAmbiguous)
		}
		return nil, counts, ErrRelevanceGateUnavailable
	}
	counts.RulesetVersion = a.relevance.Version()
	admitted := make([]domain.FeedEntry, 0, len(entries))
	for _, e := range entries {
		res := a.relevance.Classify(domain.RelevanceInput{
			Title:   e.Title,
			Summary: e.Summary,
			URL:     e.URL,
			Tags:    e.Categories,
		})
		d := policy.Admit(res)
		counts.Add(d)
		if d == domain.RelevanceAcceptNFL {
			// Issue #337: the decision and its bounded evidence are stored
			// with the story for future reclassification.
			e.Admission = domain.NewAdmissionRecord(policy, res, d, e.Categories)
			admitted = append(admitted, e)
		}
	}
	return admitted, counts, nil
}

// sourceAdmission returns the admission policy applied to a source's
// entries. A source unknown to the registry, or any entry ingested without a
// registry (legacy fetchers), is classified strictly: a missing declaration
// never turns into pass-through.
func (a *Application) sourceAdmission(sourceID string) domain.AdmissionPolicy {
	if a.registry == nil {
		return domain.AdmissionStrict
	}
	src, ok := a.registry.Get(sourceID)
	if !ok {
		return domain.AdmissionStrict
	}
	return src.EffectiveAdmission()
}

// eligibilityGate is the export eligibility invariant (issue #339) under the
// application's classifier and source registry.
func (a *Application) eligibilityGate() domain.EligibilityGate {
	return domain.EligibilityGate{
		Classifier: a.relevance,
		PolicyFor: func(sourceID string) (domain.AdmissionPolicy, bool) {
			if a.registry == nil {
				return domain.AdmissionStrict, false
			}
			src, ok := a.registry.Get(sourceID)
			if !ok {
				return domain.AdmissionStrict, false
			}
			return src.EffectiveAdmission(), true
		},
	}
}

// publishableStories lists the stored stories that may be grouped, ranked
// and exported (issue #339): quarantined rows are already excluded by the
// repository, and stories without a valid admission decision that the
// current gate does not admit are withheld here, before clustering and
// scoring, so no score can promote them. Every publication path reads the
// catalogue through it.
func (a *Application) publishableStories() ([]domain.Story, domain.EligibilityReport, error) {
	stories, err := a.repo.List()
	if err != nil {
		return nil, domain.EligibilityReport{}, err
	}
	eligible, rep := a.eligibilityGate().Filter(stories)
	return eligible, rep, nil
}
