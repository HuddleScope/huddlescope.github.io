package application

import (
	"errors"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// ErrRelevanceGateUnavailable is reported for a gated source when no NFL
// relevance ruleset is loaded: its entries are withheld (fail closed).
var ErrRelevanceGateUnavailable = errors.New("nfl relevance gate unavailable: no ruleset loaded, entries withheld")

// WithRelevanceClassifier sets the NFL relevance classifier (issue #177) used
// to gate mixed-sport sources before storage.
func WithRelevanceClassifier(c *domain.RelevanceClassifier) Option {
	return func(a *Application) {
		a.relevance = c
	}
}

// admitEntries is the single NFL relevance gate (issue #177). Every ingest
// path calls it before canonicalization, team assignment and persistence, so
// grouping, ranking and export only ever see admitted entries.
//
// Entries of a source that is not gated pass through unchanged and counts is
// nil. For a gated source only accept_nfl entries are returned; rejected and
// ambiguous entries are dropped and counted. Without a classifier a gated
// source admits nothing and ErrRelevanceGateUnavailable is returned.
func (a *Application) admitEntries(sourceID string, entries []domain.FeedEntry) ([]domain.FeedEntry, *domain.RelevanceCounts, error) {
	if !a.sourceGated(sourceID) {
		return entries, nil, nil
	}
	counts := &domain.RelevanceCounts{}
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
		counts.Add(res.Decision)
		if res.Decision == domain.RelevanceAcceptNFL {
			admitted = append(admitted, e)
		}
	}
	return admitted, counts, nil
}

// sourceGated reports whether a configured source must pass the NFL gate.
// Sources unknown to the registry (legacy fetchers) are not gated.
func (a *Application) sourceGated(sourceID string) bool {
	if a.registry == nil {
		return false
	}
	src, ok := a.registry.Get(sourceID)
	return ok && src.NFLGated()
}
