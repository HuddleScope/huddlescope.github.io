package domain

import (
	"context"
	"time"
)

// Issue #317 (ML-12): per-league freshness. A full ingest run can succeed while
// one league's sources all fail, and a selective run (`ingest run --league`)
// refreshes only some leagues, so run-level freshness says nothing about a
// single league. The per-league outcomes every run records (issue #307) are
// read back to tell, for each league, when it last refreshed and how its
// sources did.

// IngestRunHistory lists recent ingest runs. It is an optional capability of
// an IngestRunRepository (sqlite, turso and memory implement it); callers
// type-assert it so existing implementations keep compiling.
type IngestRunHistory interface {
	// RecentRuns returns at most limit runs, newest first by
	// COALESCE(finished_at, started_at), whatever their status or scope.
	RecentRuns(ctx context.Context, limit int) ([]IngestRun, error)
}

// LeagueFreshnessHistory bounds the runs read for the per-league report. With
// the half-hourly schedule it covers about four days, more than any season
// gap a fresh/stale verdict needs.
const LeagueFreshnessHistory = 200

// LeagueFreshnessState is the per-league verdict of the freshness report
// (`ingest status`). Feed-level diagnoses per league are LeagueHealth
// (`ingest sources`, issue #310).
type LeagueFreshnessState string

const (
	// LeagueFresh: the league's sources last refreshed within the threshold
	// and its latest attempt did not fail.
	LeagueFresh LeagueFreshnessState = "fresh"
	// LeagueStale: the last refresh is older than the threshold.
	LeagueStale LeagueFreshnessState = "stale"
	// LeagueFailing: every source of the league failed in its latest attempt.
	LeagueFailing LeagueFreshnessState = "failing"
	// LeagueNever: no recorded run ever refreshed the league.
	LeagueNever LeagueFreshnessState = "never"
	// LeagueUncovered: the league is active but no enabled source covers it.
	LeagueUncovered LeagueFreshnessState = "uncovered"
	// LeagueInactive: the league is disabled in conf/leagues.yaml; nothing is
	// expected of it.
	LeagueInactive LeagueFreshnessState = "inactive"
)

// Healthy reports whether the state needs no operator attention.
func (s LeagueFreshnessState) Healthy() bool {
	return s == LeagueFresh || s == LeagueInactive
}

// LeagueFreshnessInput is one league of the registry as the report needs it.
type LeagueFreshnessInput struct {
	League string
	Active bool
	// SourcesConfigured is the number of enabled sources covering the league.
	SourcesConfigured int
}

// LeagueFreshness is one league's line of the freshness report.
type LeagueFreshness struct {
	League            string               `json:"league"`
	Active            bool                 `json:"active"`
	State             LeagueFreshnessState `json:"state"`
	SourcesConfigured int                  `json:"sources_configured"`
	// LastSuccessAt is the finish time of the newest run in which at least
	// one of the league's sources succeeded; Age is its age at report time.
	LastSuccessAt *time.Time `json:"last_success_at"`
	Age           string     `json:"age,omitempty"`
	// LastAttemptAt and LastAttempt are the newest finished run that checked
	// the league's sources, and the league's outcome in it.
	LastAttemptAt *time.Time        `json:"last_attempt_at"`
	LastAttempt   *LeagueRunOutcome `json:"last_attempt"`
}

// LeagueFreshnessReport derives each league's freshness from recent runs (newest
// first, as RecentRuns returns them). Runs still running are ignored: their
// outcomes are not recorded yet. Full and selective runs both count, since a
// selective run does refresh the leagues it polled.
func LeagueFreshnessReport(runs []IngestRun, leagues []LeagueFreshnessInput, now time.Time, staleAfter time.Duration) []LeagueFreshness {
	out := make([]LeagueFreshness, 0, len(leagues))
	for _, in := range leagues {
		h := LeagueFreshness{League: in.League, Active: in.Active, SourcesConfigured: in.SourcesConfigured}
		for _, run := range runs {
			if run.FinishedAt == nil || run.Status == IngestRunRunning {
				continue
			}
			o, ok := leagueOutcome(run, in.League)
			if !ok {
				continue
			}
			if h.LastAttempt == nil {
				fin, oc := *run.FinishedAt, o
				h.LastAttemptAt, h.LastAttempt = &fin, &oc
			}
			if o.Status.IsSuccess() {
				fin := *run.FinishedAt
				h.LastSuccessAt = &fin
				break
			}
		}
		if h.LastSuccessAt != nil {
			age := now.Sub(*h.LastSuccessAt)
			if age < 0 {
				age = 0
			}
			h.Age = age.Truncate(time.Second).String()
		}
		h.State = leagueState(h, now, staleAfter)
		out = append(out, h)
	}
	return out
}

func leagueOutcome(run IngestRun, league string) (LeagueRunOutcome, bool) {
	for _, o := range run.Leagues {
		if o.League == league {
			return o, true
		}
	}
	return LeagueRunOutcome{}, false
}

func leagueState(h LeagueFreshness, now time.Time, staleAfter time.Duration) LeagueFreshnessState {
	switch {
	case !h.Active:
		return LeagueInactive
	case h.SourcesConfigured == 0:
		return LeagueUncovered
	case h.LastAttempt != nil && h.LastAttempt.Status == IngestRunFailed:
		return LeagueFailing
	case h.LastSuccessAt == nil:
		return LeagueNever
	case staleAfter > 0 && now.Sub(*h.LastSuccessAt) > staleAfter:
		return LeagueStale
	default:
		return LeagueFresh
	}
}
