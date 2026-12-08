package application

import (
	"context"
	"fmt"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// withRecordedRepo is WithRepository for fixtures that model stories admitted
// at ingest (issue #339): List and ListScoped stamp every story that has no
// admission record with a valid accept under its source's current effective
// policy, as the ingest gate records it. Tests of the export eligibility
// invariant itself use WithRepository and set (or omit) records explicitly.
func withRecordedRepo(repo domain.Repository) Option {
	return func(a *Application) {
		if repo == nil {
			a.repo = nil
			return
		}
		a.repo = &recordedRepo{Repository: repo, app: a}
	}
}

type recordedRepo struct {
	domain.Repository
	app *Application
}

func (r *recordedRepo) List() ([]domain.Story, error) {
	stories, err := r.Repository.List()
	if err != nil {
		return nil, err
	}
	return r.stamp(stories), nil
}

// ListScoped keeps the routine bounded read (issue #427) while stamping the
// same fixture admission records.
func (r *recordedRepo) ListScoped(ctx context.Context, scope domain.StoryScope) ([]domain.Story, error) {
	lister, ok := r.Repository.(domain.ScopedStoryLister)
	if !ok {
		return nil, fmt.Errorf("repository %T cannot list stories by scope", r.Repository)
	}
	stories, err := lister.ListScoped(ctx, scope)
	if err != nil {
		return nil, err
	}
	return r.stamp(stories), nil
}

// ReportStoryWindow forwards the window diagnostic to the wrapped repository.
func (r *recordedRepo) ReportStoryWindow(ctx context.Context, scope domain.StoryScope) (domain.StoryWindowReport, error) {
	reporter, ok := r.Repository.(domain.StoryWindowReporter)
	if !ok {
		return domain.StoryWindowReport{}, fmt.Errorf("repository %T cannot report the story window", r.Repository)
	}
	return reporter.ReportStoryWindow(ctx, scope)
}

func (r *recordedRepo) stamp(stories []domain.Story) []domain.Story {
	policyFor := r.app.eligibilityGate().PolicyFor
	out := make([]domain.Story, len(stories))
	for i, s := range stories {
		if s.Admission == nil {
			policy, _ := policyFor(s.Source)
			s.Admission = &domain.AdmissionRecord{
				RulesetVersion: "fixture",
				Policy:         policy,
				Decision:       domain.RelevanceAcceptNFL,
				Reasons:        []string{domain.ReasonExplicitNFL},
			}
		}
		out[i] = s
	}
	return out
}
