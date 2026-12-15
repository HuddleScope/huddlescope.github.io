package domain

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// IngestRunStatus is the status of a tracked ingest run. The string values
// are the persistence contract (ingest_runs.status) and match the legacy
// status vocabulary minus 'completed' (which maps to OK, plan §1.2).
type IngestRunStatus int

const (
	IngestRunRunning IngestRunStatus = iota
	IngestRunOK
	IngestRunPartial
	IngestRunFailed
	// IngestRunSkippedLocked: the run could not acquire the distributed lease
	// (another host holds it). This is NOT a success and never alters
	// last_successful_ingest_at (issue #160 / AC-1).
	IngestRunSkippedLocked
	// IngestRunSkippedFresh: the run held the lease but the in-lock freshness
	// re-check found the data already fresh, so it omitted the work (AC-3).
	// This is NOT a success either (it did not produce a stored result).
	IngestRunSkippedFresh
	// IngestRunSkippedBudget: the opt-in read-consumption budget
	// degradation (issue #534 / DB-PERF-07d) found the allowance exhausted
	// and deferred the whole cycle before any fetch or lease work, so the
	// pipeline spent no story reads and the last-known-good site is
	// preserved. This is NOT a success: it never updates
	// last_successful_ingest_at, exactly like the other skipped_* values.
	IngestRunSkippedBudget
)

// String returns the stable persistence/JSON string form.
func (s IngestRunStatus) String() string {
	switch s {
	case IngestRunRunning:
		return "running"
	case IngestRunOK:
		return "ok"
	case IngestRunPartial:
		return "partial"
	case IngestRunFailed:
		return "failed"
	case IngestRunSkippedLocked:
		return "skipped_locked"
	case IngestRunSkippedFresh:
		return "skipped_fresh"
	case IngestRunSkippedBudget:
		return "skipped_budget"
	default:
		return fmt.Sprintf("unknown(%d)", s)
	}
}

// ParseIngestRunStatus parses a persisted status string.
func ParseIngestRunStatus(s string) (IngestRunStatus, error) {
	switch s {
	case "running":
		return IngestRunRunning, nil
	case "ok":
		return IngestRunOK, nil
	case "partial":
		return IngestRunPartial, nil
	case "failed":
		return IngestRunFailed, nil
	case "skipped_locked":
		return IngestRunSkippedLocked, nil
	case "skipped_fresh":
		return IngestRunSkippedFresh, nil
	case "skipped_budget":
		return IngestRunSkippedBudget, nil
	default:
		return 0, fmt.Errorf("unknown ingest run status %q", s)
	}
}

// MarshalJSON implements json.Marshaler (string form).
func (s IngestRunStatus) MarshalJSON() ([]byte, error) {
	return json.Marshal(s.String())
}

// UnmarshalJSON implements json.Unmarshaler (string form).
func (s *IngestRunStatus) UnmarshalJSON(data []byte) error {
	var str string
	if err := json.Unmarshal(data, &str); err != nil {
		return err
	}
	parsed, err := ParseIngestRunStatus(str)
	if err != nil {
		return err
	}
	*s = parsed
	return nil
}

// IsSuccess reports whether the run counts as a successful ingest for
// freshness purposes: ok and partial both produced a completed, stored
// result. Running (never finished), failed, and the skipped_* statuses
// (skipped_locked, skipped_fresh, skipped_budget) never do. The skipped_*
// values are non-success by construction, so they are
// invisible to LastSuccess / DecideShouldRun and never update
// last_successful_ingest_at (issue #160 requirement; issue #534 adds
// skipped_budget with the same semantics).
func (s IngestRunStatus) IsSuccess() bool {
	return s == IngestRunOK || s == IngestRunPartial
}

// IngestRun is one run-level ingest record (ingest_runs row). It complements
// (not duplicates) the per-feed domain.FeedHealth / feeds.json data.
type IngestRun struct {
	RunID            string
	Origin           string // raspberry | vps | github-backup | legacy | local
	StartedAt        time.Time
	FinishedAt       *time.Time
	Status           IngestRunStatus
	SourcesChecked   int
	SourcesSucceeded int
	EntriesFetched   int
	StoriesCreated   int
	StoriesUpdated   int
	ErrorSummary     string // sanitized; never raw error text
	// Leagues are the per-league outcomes of the run (issue #307), in
	// league order; empty when not recorded (legacy single-league mode).
	// Status and freshness are run-level and do not depend on them.
	Leagues []LeagueRunOutcome
	// LeagueScope are the leagues a selective run (`ingest run --league`)
	// was limited to (issue #310); empty for a full run over every active
	// league. A selective run never counts as the last successful ingest,
	// so it cannot make the data look fresh for leagues it did not poll.
	LeagueScope []string
	// CompetitionRuleset and CatalogDigest identify the competition
	// classifier the run admitted entries with (issue #317): the
	// conf/competition_rules.yaml version and the digest of the compiled
	// catalog (active competitions, vocabularies, team names). Empty without
	// a competition ruleset and in runs recorded before migration 021.
	CompetitionRuleset string
	CatalogDigest      string
}

// Selective reports whether the run polled only some leagues.
func (r IngestRun) Selective() bool {
	return len(r.LeagueScope) > 0
}

// LeagueRunOutcome is one league's share of an ingest run (issue #307): the
// sources configured for the league that the run checked, and what they
// produced. A source covering several leagues counts towards each, so a
// selective run (only some leagues' sources) reports each league it touched.
type LeagueRunOutcome struct {
	League           string          `json:"league"`
	Status           IngestRunStatus `json:"status"`
	SourcesChecked   int             `json:"sourcesChecked"`
	SourcesSucceeded int             `json:"sourcesSucceeded"`
	EntriesFetched   int             `json:"entriesFetched"`
	StoriesCreated   int             `json:"storiesCreated"`
	StoriesUpdated   int             `json:"storiesUpdated"`
	// Classified, Accepted, Rejected and Ambiguous are the admission gate's
	// decisions on the entries of the league's sources (issue #317). A mixed
	// source counts towards each league it covers, so an entry it withheld
	// is counted for every one of them: the counters describe the league's
	// feeds, not the league an entry was finally assigned to. Zero in runs
	// recorded before issue #317.
	Classified int `json:"classified"`
	Accepted   int `json:"accepted"`
	Rejected   int `json:"rejected"`
	Ambiguous  int `json:"ambiguous"`
}

// LeagueRunOutcomes derives the per-league outcomes of a run from its
// per-source outcomes. leaguesOf returns the leagues a source covers;
// sources it returns none for are not counted. Skipped sources were not
// checked and count nowhere. A league's status follows the run rule: every
// checked source failed -> failed, some failed -> partial, none -> ok.
// Leagues are ordered by first appearance in leagueOrder, then by ID.
func LeagueRunOutcomes(rec RunRecord, leaguesOf func(sourceID string) []string, leagueOrder []string) []LeagueRunOutcome {
	if leaguesOf == nil {
		return nil
	}
	byLeague := map[string]*LeagueRunOutcome{}
	for _, s := range rec.Sources {
		if s.Skipped() {
			continue
		}
		for _, l := range leaguesOf(s.SourceID) {
			o := byLeague[l]
			if o == nil {
				o = &LeagueRunOutcome{League: l}
				byLeague[l] = o
			}
			o.SourcesChecked++
			if len(s.Errors) == 0 {
				o.SourcesSucceeded++
			}
			o.EntriesFetched += s.EntriesFetched
			o.StoriesCreated += s.StoriesCreated
			o.StoriesUpdated += s.StoriesUpdated
			if g := s.Relevance; g != nil {
				o.Classified += g.Classified
				o.Accepted += g.Accepted
				o.Rejected += g.Rejected
				o.Ambiguous += g.Ambiguous
			}
		}
	}
	rank := map[string]int{}
	for i, l := range leagueOrder {
		rank[l] = i + 1
	}
	out := make([]LeagueRunOutcome, 0, len(byLeague))
	for _, o := range byLeague {
		failed := o.SourcesChecked - o.SourcesSucceeded
		switch failed {
		case 0:
			o.Status = IngestRunOK
		case o.SourcesChecked:
			o.Status = IngestRunFailed
		default:
			o.Status = IngestRunPartial
		}
		out = append(out, *o)
	}
	sort.Slice(out, func(i, j int) bool {
		ri, rj := rank[out[i].League], rank[out[j].League]
		if ri == 0 {
			ri = len(leagueOrder) + 1
		}
		if rj == 0 {
			rj = len(leagueOrder) + 1
		}
		if ri != rj {
			return ri < rj
		}
		return out[i].League < out[j].League
	})
	return out
}

// IsSuccess reports whether this run updates last_successful_ingest_at.
func (r IngestRun) IsSuccess() bool {
	return r.Status.IsSuccess()
}

// NewIngestRunFromRecord derives a persisted run from the pipeline's RunRecord.
// Status is RECOMPUTED from per-source outcomes (plan §1.4): RunRecord.Status
// is RunStatusPartial for every source failure and never demotes to Failed
// when all sources fail, which would wrongly count an all-feeds-failed round
// as a success. Derivation:
//   - all checked sources failed (or no sources checked with an error) -> failed
//   - >=1 succeeded and >=1 failed                                    -> partial
//   - none failed                                                     -> ok
//
// (a zero-new-entries run with no failures is still ok; AC-2)
func NewIngestRunFromRecord(rec RunRecord, origin string) IngestRun {
	succeeded := 0
	checked := 0
	var firstErr error
	for _, s := range rec.Sources {
		if s.Skipped() {
			// Skipped while backing off (issue #27) or not yet due under its
			// poll interval (issue #175): not checked this run.
			continue
		}
		checked++
		if len(s.Errors) > 0 {
			if firstErr == nil {
				firstErr = s.Errors[0]
			}
		} else {
			succeeded++
		}
	}
	failed := checked - succeeded

	status := IngestRunOK
	if checked > 0 && failed == checked {
		status = IngestRunFailed
	} else if failed > 0 {
		status = IngestRunPartial
	}

	// A RunRecord-level error (e.g., publish failure) always means the run
	// did not complete successfully.
	if len(rec.Errors) > 0 {
		if firstErr == nil {
			firstErr = rec.Errors[0]
		}
		if status != IngestRunFailed {
			// If sources were all fine but the run still has errors the
			// completion was compromised: degrade, never claim full ok.
			if status == IngestRunOK {
				status = IngestRunFailed
			} else {
				status = IngestRunPartial
			}
		}
	}

	run := IngestRun{
		RunID:            string(rec.RunID),
		Origin:           origin,
		StartedAt:        rec.StartedAt.UTC(),
		Status:           status,
		SourcesChecked:   checked,
		SourcesSucceeded: succeeded,
		EntriesFetched:   rec.EntriesFetched,
		StoriesCreated:   rec.StoriesCreated,
		StoriesUpdated:   rec.StoriesUpdated,
	}
	if rec.EndedAt != nil {
		end := rec.EndedAt.UTC()
		run.FinishedAt = &end
	}
	if firstErr != nil {
		// Sanitize (token/password/DSN redaction, 500-char cap) and strip
		// newlines/control chars so the value is a single-line summary.
		run.ErrorSummary = sanitizeRunError(firstErr)
	}
	return run
}

// sanitizeRunError redacts secrets and returns a single-line summary.
// It uses the existing SanitizeFeedError (keyword-level redaction) and then
// applies the regex-based secret detectors so that secret *values* are
// masked too (the keyword replacer alone leaves the value intact).
func sanitizeRunError(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	s = redactSecretValues(s)
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r < 0x20 {
			return ' '
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if len(s) > 500 {
		s = s[:497] + "..."
	}
	return s
}

// redactSecretValues masks the value of secret-looking assignments and
// bearer tokens using the same regexes that FeedHealth.Validate() uses for
// detection. This closes the gap where the keyword replacer redacts the
// keyword but leaves the secret value verbatim.
func redactSecretValues(s string) string {
	if s == "" {
		return s
	}
	s = secretAssignRe.ReplaceAllStringFunc(s, func(m string) string {
		if i := strings.IndexAny(m, ":="); i >= 0 {
			return m[:i+1] + "[REDACTED]"
		}
		return "[REDACTED]"
	})
	s = secretConnRe.ReplaceAllStringFunc(s, func(m string) string {
		if i := strings.Index(m, "://"); i >= 0 {
			return m[:i] + "://[REDACTED]"
		}
		return m
	})
	s = bearerRe.ReplaceAllString(s, "Bearer [REDACTED]")
	return s
}

// ShouldRunDecision is the outcome of a freshness check (plan §2/AC-5).
type ShouldRunDecision struct {
	ShouldRun bool
	// Reason is one of "fresh", "stale", "never_succeeded" (stable contract).
	Reason string
	// LastSuccessfulAt is nil when no successful run exists yet.
	LastSuccessfulAt *time.Time
	// Age is now - LastSuccessfulAt clamped to >= 0 (clock-skew safe, AC-1).
	Age time.Duration
}

// Reason constants (stable JSON contract values).
const (
	ReasonFresh          = "fresh"
	ReasonStale          = "stale"
	ReasonNeverSucceeded = "never_succeeded"
)

// DecideShouldRun decides whether a backup ingest should run, purely from the
// DB-sourced last success (never from local files/clock-relative heuristics
// beyond the provided now). Age is clamped to >= 0 so a host whose clock is
// skewed ahead of the DB never reports negative age (AC-1).
//
// Semantics:
//   - lastSuccess nil                      -> should_run=true, "never_succeeded"
//   - age > staleAfter                     -> should_run=true, "stale"
//   - age <= staleAfter (incl. exactly)    -> should_run=false, "fresh"
func DecideShouldRun(lastSuccess *IngestRun, now time.Time, staleAfter time.Duration) ShouldRunDecision {
	if lastSuccess == nil || lastSuccess.FinishedAt == nil {
		return ShouldRunDecision{ShouldRun: true, Reason: ReasonNeverSucceeded}
	}
	age := now.Sub(lastSuccess.FinishedAt.UTC())
	if age < 0 {
		age = 0
	}
	fin := lastSuccess.FinishedAt.UTC()
	decision := ShouldRunDecision{
		LastSuccessfulAt: &fin,
		Age:              age,
	}
	if age > staleAfter {
		decision.ShouldRun = true
		decision.Reason = ReasonStale
	} else {
		decision.ShouldRun = false
		decision.Reason = ReasonFresh
	}
	return decision
}

// IngestRunRepository is the persistence contract for run-level ingest
// history. Implementations: sqlite (driver-agnostic over *sql.DB), turso
// (lazy libsql wrapper), memory (per-host, fail-closed for freshness CLI).
type IngestRunRepository interface {
	// Create inserts a run row with status forced to running (the run just
	// started). Idempotent per run_id (INSERT OR REPLACE semantics).
	Create(ctx context.Context, run IngestRun) error
	// Finish updates an existing run row by run_id: status, finished_at,
	// counters, and (sanitized) error summary.
	Finish(ctx context.Context, run IngestRun) error
	// LastSuccess returns the most recent successful full run (status
	// ok/partial with finished_at, not Selective), ordered by finished_at.
	// ok=false when no such run.
	LastSuccess(ctx context.Context) (*IngestRun, bool, error)
	// LastAttempt returns the most recent run of any status, ordered by
	// COALESCE(finished_at, started_at). ok=false when no runs at all.
	LastAttempt(ctx context.Context) (*IngestRun, bool, error)
	Close() error
}
