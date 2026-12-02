package application

import "github.com/HuddleScope/huddlescope.github.io/internal/domain"

// withRecordedRepo is WithRepository for fixtures that model stories admitted
// at ingest (issue #339): List stamps every story that has no admission
// record with a valid accept under its source's current effective policy,
// as the ingest gate records it. Tests of the export eligibility invariant
// itself use WithRepository and set (or omit) records explicitly.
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
	return out, nil
}
