package application

import (
	"context"
	"errors"
	"fmt"
	"time"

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

// WithCompetitionClassifier sets the competition classifier (issue #309).
// When set, it is the admission gate: the relevance league keeps the NFL
// relevance decision under the source's admission policy, and every other
// active competition is classified from its own vocabulary. Admitted entries
// carry their competition membership.
func WithCompetitionClassifier(c *domain.CompetitionClassifier) Option {
	return func(a *Application) {
		a.competitions = c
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
	if a.competitions != nil {
		return a.admitCompetitionEntries(sourceID, policy, counts, entries), counts, nil
	}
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

// admitCompetitionEntries is admitEntries under the competition classifier
// (issue #309). Only accepted entries are admitted, each with its admission
// record and competition membership; ambiguous and unsupported entries are
// withheld and counted (ambiguous as ambiguous, unsupported as rejected).
func (a *Application) admitCompetitionEntries(sourceID string, policy domain.AdmissionPolicy, counts *domain.RelevanceCounts, entries []domain.FeedEntry) []domain.FeedEntry {
	counts.RulesetVersion = a.competitions.RelevanceVersion()
	hints := a.sourceLeagues(sourceID)
	admitted := make([]domain.FeedEntry, 0, len(entries))
	for _, e := range entries {
		res := a.competitions.Classify(domain.CompetitionInput{
			RelevanceInput: domain.RelevanceInput{
				Title:   e.Title,
				Summary: e.Summary,
				URL:     e.URL,
				Tags:    e.Categories,
			},
			Hints:  hints,
			Policy: policy,
		})
		counts.Add(res.RelevanceDecision())
		if !res.Admitted() {
			continue
		}
		e.Admission = domain.NewCompetitionAdmissionRecord(policy, res, e.Categories)
		e.Competitions = res.CompetitionMembership(hints)
		admitted = append(admitted, e)
	}
	return admitted
}

// sourceLeagues returns the source's configured leagues (feed scope hints).
func (a *Application) sourceLeagues(sourceID string) []string {
	if a.registry == nil {
		return nil
	}
	src, ok := a.registry.Get(sourceID)
	if !ok {
		return nil
	}
	return append([]string(nil), src.Leagues...)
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

// publishableStories lists the stored stories that may be grouped, ranked and
// exported (issue #339): quarantined rows are already excluded by the
// repository, and stories without a valid admission decision that the current
// gate does not admit are withheld here, before clustering and scoring, so no
// score can promote them. Every publication path reads the catalogue through
// it.
//
// Since issue #427 the list is bounded to the routine content window ending at
// asOf, read through the scoped lister so the range query uses the
// (published_at DESC, story_id ASC) index. There is deliberately no unbounded
// fallback: a repository that cannot list by scope fails the routine path
// instead of silently reading the full history again.
func (a *Application) publishableStories(ctx context.Context, asOf time.Time) ([]domain.Story, domain.EligibilityReport, error) {
	// Preferred path (issue #451 / SNAP-02): one coherent bounded working
	// set per generation, read in a single transaction. A repository that
	// cannot provide one falls back to the scoped lister.
	if loader, ok := a.repo.(domain.WorkingSetLoader); ok {
		a.storyReads.Add(1)
		start := time.Now()
		ws, err := loader.LoadWorkingSet(ctx, a.contentWindow(asOf).Scope(nil), asOf)
		if err != nil {
			return nil, domain.EligibilityReport{}, fmt.Errorf("load working set: %w", err)
		}
		// Parent issue #431: instrument the statement (rows returned,
		// wall time) for the application-side consumption telemetry.
		a.recordStatement(workingSetRows(ws), 0, time.Since(start))
		a.recordWorkingSet(ws)
		eligible, rep := a.eligibilityGate().Filter(ws.Stories)
		return a.withLegacyLeague(eligible), rep, nil
	}
	lister, ok := a.repo.(domain.ScopedStoryLister)
	if !ok {
		return nil, domain.EligibilityReport{}, fmt.Errorf(
			"repository %T cannot list stories by scope; routine publication requires a time-bounded read (issue #427)", a.repo)
	}
	a.storyReads.Add(1)
	start := time.Now()
	stories, err := lister.ListScoped(ctx, a.contentWindow(asOf).Scope(nil))
	if err != nil {
		return nil, domain.EligibilityReport{}, err
	}
	// Parent issue #431: instrument the scoped list read.
	a.recordStatement(int64(len(stories)), 0, time.Since(start))
	eligible, rep := a.eligibilityGate().Filter(stories)
	return a.withLegacyLeague(eligible), rep, nil
}

// withLegacyLeague gives every eligible story without a league membership the
// registry's single default league. Eligibility means the NFL admission gate
// admitted the story (recorded, or re-evaluated at export for legacy rows
// without a gate record), which is the provenance the membership backfill
// trusts for the legacy league (issue #307, admitted_by_gate). Without it a
// legacy story the backfill left in `review` reaches the snapshot with no
// competition, which the v1 JSON snapshot cannot represent (competitionId is
// required) and which fails the whole export. Nothing is written back: the
// stored membership stays `review` until a reviewed reclassification decides.
// Without a registry, or with several default leagues, stories are unchanged.
func (a *Application) withLegacyLeague(stories []domain.Story) []domain.Story {
	defaults := a.competitionRegistry.Defaults()
	if len(defaults) != 1 {
		return stories
	}
	for i := range stories {
		if stories[i].Competitions == nil || stories[i].Competitions.IsZero() {
			stories[i].Competitions = domain.LegacyMembership(defaults[0])
		}
	}
	return stories
}

// StoryWindowReport explains the stored stories against the routine content
// window ending at asOf (issue #427). It is a read-only diagnostic: an empty
// export uses it to distinguish legitimate expiry from a data-loss incident,
// and operators use it to measure the candidate reduction of the range query.
func (a *Application) StoryWindowReport(ctx context.Context, asOf time.Time) (domain.StoryWindowReport, error) {
	reporter, ok := a.repo.(domain.StoryWindowReporter)
	if !ok {
		return domain.StoryWindowReport{}, fmt.Errorf("repository %T cannot report the story window", a.repo)
	}
	return reporter.ReportStoryWindow(ctx, a.contentWindow(asOf).Scope(nil))
}
