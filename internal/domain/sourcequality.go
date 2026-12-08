package domain

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Feed quality scoring and self-diagnostics (issue #27 / HS-027).
//
// A source's availability and freshness are assessed independently of story
// importance: every ingest run folds one observation per source into a small
// persisted SourceHealthState, and DiagnoseSource turns that state into an
// operator-facing verdict that keeps a source outage apart from a source that
// simply had no news.

// FetchOutcome is the result class of one fetch attempt.
type FetchOutcome string

const (
	// FetchOutcomeOK: the feed was fetched and parsed.
	FetchOutcomeOK FetchOutcome = "ok"
	// FetchOutcomeNotModified: the server answered 304 Not Modified.
	FetchOutcomeNotModified FetchOutcome = "not_modified"
	// FetchOutcomeFailed: HTTP, network, timeout or parse failure.
	FetchOutcomeFailed FetchOutcome = "failed"
	// FetchOutcomeSkipped: not attempted because the source is backing off.
	// Skips never count towards the failure rate.
	FetchOutcomeSkipped FetchOutcome = "skipped"
)

// recentCode is the one-character encoding of an outcome in
// SourceHealthState.Recent (compact to persist, easy to read in a DB shell).
func (o FetchOutcome) recentCode() byte {
	switch o {
	case FetchOutcomeOK:
		return 'o'
	case FetchOutcomeNotModified:
		return 'n'
	default:
		return 'f'
	}
}

// FetchDiagnostics is what a fetcher can report about its last fetch beyond
// the entries themselves.
type FetchDiagnostics struct {
	NotModified bool // the server answered 304 Not Modified
	Malformed   int  // items dropped or degraded (no title, no link, no date)
	// LogoChecked is set when a complete feed document was parsed for a
	// source whose logo policy is allowed (issue #407): Logo is then the
	// authoritative current logo, nil when the feed declares none usable.
	LogoChecked bool
	Logo        *PublisherLogo
}

// FetchDiagnoser is an optional FeedFetcher capability exposing the
// diagnostics of the last fetch.
type FetchDiagnoser interface {
	LastFetchDiagnostics() FetchDiagnostics
}

// SourceHealthPolicy holds the operator-tunable thresholds
// (conf/sources.yaml `health:` block, overridable per source).
type SourceHealthPolicy struct {
	// Window is how many recent attempts the failure rate is computed over.
	Window int
	// BackoffAfter is the number of consecutive failures after which the
	// source is skipped for a while. 0 disables backoff.
	BackoffAfter int
	// BackoffBase is the first backoff delay; it doubles with every further
	// consecutive failure up to BackoffMax.
	BackoffBase time.Duration
	BackoffMax  time.Duration
	// RepeatedNotModified is the number of consecutive 304 answers after
	// which a source is flagged as unchanged.
	RepeatedNotModified int
	// QuietAfter is how long a reachable source may go without new items
	// before it is reported as quiet (lack of news, not an outage).
	QuietAfter time.Duration
}

// DefaultSourceHealthPolicy returns the built-in thresholds used when the
// configuration does not set them.
func DefaultSourceHealthPolicy() SourceHealthPolicy {
	return SourceHealthPolicy{
		Window:              20,
		BackoffAfter:        3,
		BackoffBase:         time.Hour,
		BackoffMax:          24 * time.Hour,
		RepeatedNotModified: 6,
		QuietAfter:          72 * time.Hour,
	}
}

// Validate rejects nonsensical thresholds.
func (p SourceHealthPolicy) Validate() error {
	switch {
	case p.Window < 1:
		return fmt.Errorf("health window must be >= 1, got %d", p.Window)
	case p.BackoffAfter < 0:
		return fmt.Errorf("health backoff_after must be >= 0, got %d", p.BackoffAfter)
	case p.BackoffAfter > 0 && p.BackoffBase <= 0:
		return fmt.Errorf("health backoff_base must be > 0 when backoff is enabled")
	case p.BackoffMax < p.BackoffBase:
		return fmt.Errorf("health backoff_max (%s) must be >= backoff_base (%s)", p.BackoffMax, p.BackoffBase)
	case p.RepeatedNotModified < 1:
		return fmt.Errorf("health repeated_not_modified must be >= 1, got %d", p.RepeatedNotModified)
	case p.QuietAfter <= 0:
		return fmt.Errorf("health quiet_after must be > 0")
	}
	return nil
}

// BackoffDelay returns how long to skip a source after `failures`
// consecutive failures (0 when backoff does not apply yet).
func (p SourceHealthPolicy) BackoffDelay(failures int) time.Duration {
	if p.BackoffAfter <= 0 || failures < p.BackoffAfter {
		return 0
	}
	delay := p.BackoffBase
	for i := p.BackoffAfter; i < failures && delay < p.BackoffMax; i++ {
		delay *= 2
	}
	if delay > p.BackoffMax {
		delay = p.BackoffMax
	}
	return delay
}

// SourceFetchObservation is one source's outcome in one run.
type SourceFetchObservation struct {
	SourceID   string
	RunID      string
	At         time.Time
	Outcome    FetchOutcome
	HTTPStatus int
	NewItems   int
	Malformed  int
	Error      string // already sanitized
	// Reason is the classified failure (issue #329); empty on success or
	// for an unclassified error.
	Reason FeedReason
	// RetryAt is the publisher's Retry-After instant, zero when absent. The
	// source is not requested again before it, whatever the backoff policy.
	RetryAt time.Time
	// Gate holds the NFL relevance gate counters of a gated source in this
	// run (issue #178); nil for ungated sources.
	Gate *RelevanceCounts
	// LogoChecked and Logo carry the feed-level publisher logo of a
	// complete refresh (issue #407). Without LogoChecked (304, failure,
	// skip, a check that did not look) the stored logo is kept.
	LogoChecked bool
	Logo        *PublisherLogo
}

// SourceHealthState is the persisted, cross-run quality record of a source.
type SourceHealthState struct {
	SourceID               string
	LastRunID              string // idempotency key: a run is applied once
	LastAttemptAt          *time.Time
	LastSuccessAt          *time.Time
	LastNewItemsAt         *time.Time
	ConsecutiveFailures    int
	ConsecutiveNotModified int
	// Recent holds the last Window outcomes, oldest first, one character
	// per attempt: o = ok, n = not modified, f = failed.
	Recent         string
	MalformedLast  int
	MalformedTotal int
	LastHTTPStatus int
	LastError      string
	// LastReason is the reason code of the latest failure (issue #329);
	// cleared by a success.
	LastReason   FeedReason
	BackoffUntil *time.Time
	// LastGate holds the NFL relevance gate counters of the latest
	// successful fetch of a gated source (issue #178): how many entries the
	// gate admitted or withheld. Nil for ungated sources. Withheld content is
	// a content decision, never a fetch failure.
	LastGate *RelevanceCounts
	// Logo is the current publisher logo metadata (issue #407): one bounded
	// reference per source, no history and no image bytes. Nil when the
	// source has none, its policy does not allow it, or it was revoked.
	Logo *PublisherLogo
}

// Apply folds one observation into the state and returns the new state.
// It is pure and idempotent: re-applying an observation of the run already
// recorded (same non-empty RunID) returns the state unchanged.
func (s SourceHealthState) Apply(obs SourceFetchObservation, p SourceHealthPolicy) SourceHealthState {
	if obs.RunID != "" && obs.RunID == s.LastRunID {
		return s
	}
	next := s
	next.SourceID = obs.SourceID
	next.LastRunID = obs.RunID
	if obs.Outcome == FetchOutcomeSkipped {
		return next
	}

	at := obs.At.UTC()
	next.LastAttemptAt = &at
	next.LastHTTPStatus = obs.HTTPStatus
	next.Recent = appendRecent(s.Recent, obs.Outcome.recentCode(), p.Window)

	if obs.Outcome == FetchOutcomeFailed {
		next.ConsecutiveFailures++
		next.ConsecutiveNotModified = 0
		next.LastError = obs.Error
		next.LastReason = obs.Reason
		next.MalformedLast = 0
		var until time.Time
		if d := p.BackoffDelay(next.ConsecutiveFailures); d > 0 {
			until = at.Add(d)
		}
		// A publisher's Retry-After is honoured from the first failure and
		// wins over a shorter policy backoff (issue #329).
		if retry := capRetryAt(obs.RetryAt, at); retry.After(until) {
			until = retry
		}
		// Never shorten a cooldown that is still running.
		if s.BackoffUntil != nil && s.BackoffUntil.After(until) {
			until = *s.BackoffUntil
		}
		if until.After(at) {
			next.BackoffUntil = &until
		} else {
			next.BackoffUntil = nil
		}
		return next
	}

	next.ConsecutiveFailures = 0
	next.BackoffUntil = nil
	next.LastError = ""
	next.LastReason = ""
	next.LastSuccessAt = &at
	next.MalformedLast = obs.Malformed
	next.MalformedTotal += obs.Malformed
	if obs.Outcome == FetchOutcomeNotModified {
		next.ConsecutiveNotModified++
	} else {
		next.ConsecutiveNotModified = 0
	}
	if obs.NewItems > 0 {
		next.LastNewItemsAt = &at
	}
	// A complete refresh replaces the logo (nil removes an obsolete one);
	// a 304 or a fetch that did not look keeps the stored metadata.
	if obs.Outcome == FetchOutcomeOK && obs.LogoChecked {
		next.Logo = nil
		if obs.Logo != nil {
			l := *obs.Logo
			next.Logo = &l
		}
	}
	// A 304 classified nothing new: keep the previous gate counters.
	if obs.Outcome == FetchOutcomeOK {
		next.LastGate = nil
		if obs.Gate != nil {
			g := *obs.Gate
			next.LastGate = &g
		}
	}
	return next
}

// capRetryAt bounds a Retry-After instant to MaxRetryAfter past at.
func capRetryAt(retryAt, at time.Time) time.Time {
	if retryAt.IsZero() {
		return retryAt
	}
	retryAt = retryAt.UTC()
	if limit := at.Add(MaxRetryAfter); retryAt.After(limit) {
		return limit
	}
	return retryAt
}

func appendRecent(recent string, code byte, window int) string {
	if window < 1 {
		window = 1
	}
	out := recent + string(code)
	if len(out) > window {
		out = out[len(out)-window:]
	}
	return out
}

// Attempts returns the number of attempts in the failure-rate window.
func (s SourceHealthState) Attempts() int { return len(s.Recent) }

// FailureRate returns failed attempts / attempts over the recent window
// (0 when the source was never attempted).
func (s SourceHealthState) FailureRate() float64 {
	if len(s.Recent) == 0 {
		return 0
	}
	return float64(strings.Count(s.Recent, "f")) / float64(len(s.Recent))
}

// InBackoff reports whether the source must be skipped at `now`.
func (s SourceHealthState) InBackoff(now time.Time) bool {
	return s.BackoffUntil != nil && now.Before(*s.BackoffUntil)
}

// SourceDiagnosis is the operator-facing verdict on a source.
type SourceDiagnosis string

const (
	// DiagnosisHealthy: reachable and recently publishing.
	DiagnosisHealthy SourceDiagnosis = "healthy"
	// DiagnosisQuiet: reachable, but nothing new for longer than QuietAfter.
	// Lack of news, not an outage.
	DiagnosisQuiet SourceDiagnosis = "quiet"
	// DiagnosisFiltered: a gated (mixed-sport) source that is reachable and
	// serving entries, but has had nothing new for longer than QuietAfter
	// because the NFL relevance gate withheld every entry of its latest
	// fetch (issue #178). Like quiet, a content decision, not an outage.
	DiagnosisFiltered SourceDiagnosis = "filtered"
	// DiagnosisOffSeason: reachable, nothing new for longer than QuietAfter,
	// and every league the source covers is off-season (issue #310). The
	// expected silence of a competition between seasons, never an error.
	DiagnosisOffSeason SourceDiagnosis = "off_season"
	// DiagnosisUnchanged: repeated 304 Not Modified answers.
	DiagnosisUnchanged SourceDiagnosis = "unchanged"
	// DiagnosisDegraded: reachable, but the last fetch had malformed entries.
	DiagnosisDegraded SourceDiagnosis = "degraded"
	// DiagnosisOutage: the latest attempt(s) failed.
	DiagnosisOutage SourceDiagnosis = "outage"
	// DiagnosisBackingOff: failing repeatedly; skipped until BackoffUntil.
	DiagnosisBackingOff SourceDiagnosis = "backing_off"
	// DiagnosisDisabled: disabled in configuration.
	DiagnosisDisabled SourceDiagnosis = "disabled"
	// DiagnosisUnknown: never attempted.
	DiagnosisUnknown SourceDiagnosis = "unknown"
)

// IsOutage reports whether the diagnosis means the source is unreachable.
func (d SourceDiagnosis) IsOutage() bool {
	return d == DiagnosisOutage || d == DiagnosisBackingOff
}

// DiagnoseSource classifies a source. Outages (failing fetches) take
// precedence over freshness signals, and a reachable source with no news is
// "quiet" (or "filtered" when the NFL gate withheld everything it served),
// never an outage.
func DiagnoseSource(enabled bool, s *SourceHealthState, p SourceHealthPolicy, now time.Time) SourceDiagnosis {
	return DiagnoseSourceInSeason(enabled, s, p, now, false)
}

// DiagnoseSourceInSeason is DiagnoseSource for a source whose leagues may
// all be off-season (issue #310): a quiet source of off-season leagues is
// "off_season". Failures are diagnosed exactly as in season: an outage is
// never excused by the calendar.
func DiagnoseSourceInSeason(enabled bool, s *SourceHealthState, p SourceHealthPolicy, now time.Time, offSeason bool) SourceDiagnosis {
	switch {
	case !enabled:
		return DiagnosisDisabled
	case s == nil || s.LastAttemptAt == nil:
		return DiagnosisUnknown
	case s.InBackoff(now):
		return DiagnosisBackingOff
	case s.ConsecutiveFailures > 0:
		return DiagnosisOutage
	case s.ConsecutiveNotModified >= p.RepeatedNotModified:
		return DiagnosisUnchanged
	case s.MalformedLast > 0:
		return DiagnosisDegraded
	case s.LastNewItemsAt == nil || now.Sub(*s.LastNewItemsAt) > p.QuietAfter:
		if s.LastGate.AllWithheld() {
			return DiagnosisFiltered
		}
		if offSeason {
			return DiagnosisOffSeason
		}
		return DiagnosisQuiet
	default:
		return DiagnosisHealthy
	}
}

// ObservationFromSourceStatus converts a pipeline source result into an
// observation (at = run time used when the status carries no CheckedAt).
func ObservationFromSourceStatus(runID string, st SourceRunStatus, at time.Time) SourceFetchObservation {
	obs := SourceFetchObservation{
		SourceID:   st.SourceID,
		RunID:      runID,
		At:         at,
		HTTPStatus: st.HTTPStatus,
		NewItems:   st.StoriesCreated,
		Malformed:  st.Malformed,
	}
	if st.Relevance != nil {
		g := *st.Relevance
		obs.Gate = &g
	}
	obs.LogoChecked = st.LogoChecked
	if st.Logo != nil {
		l := *st.Logo
		obs.Logo = &l
	}
	if st.CheckedAt != nil {
		obs.At = *st.CheckedAt
	}
	switch {
	case st.Skipped():
		obs.Outcome = FetchOutcomeSkipped
	case len(st.Errors) > 0:
		obs.Outcome = FetchOutcomeFailed
		last := st.Errors[len(st.Errors)-1]
		obs.Error = SanitizeFeedError(last)
		if ae, ok := AsFeedAccessError(last); ok {
			obs.Reason = ae.Reason
			obs.RetryAt = ae.RetryAt
		}
	case st.NotModified:
		obs.Outcome = FetchOutcomeNotModified
	default:
		obs.Outcome = FetchOutcomeOK
	}
	return obs
}

// ApplyRunToSourceHealth folds every source of a run into the states and
// returns the updated map (the input map is not modified). policyFor
// resolves the per-source policy.
func ApplyRunToSourceHealth(states map[string]SourceHealthState, rec RunRecord, policyFor func(string) SourceHealthPolicy) map[string]SourceHealthState {
	out := make(map[string]SourceHealthState, len(states)+len(rec.Sources))
	for k, v := range states {
		out[k] = v
	}
	for _, st := range rec.Sources {
		obs := ObservationFromSourceStatus(rec.RunID.String(), st, rec.StartedAt)
		out[st.SourceID] = out[st.SourceID].Apply(obs, policyFor(st.SourceID))
	}
	return out
}

// SourceHealthStore persists SourceHealthState per source. It is an optional
// capability of the ingest-run repositories (same database, same lifecycle).
type SourceHealthStore interface {
	LoadSourceHealth(ctx context.Context) (map[string]SourceHealthState, error)
	SaveSourceHealth(ctx context.Context, states []SourceHealthState) error
}

// EnrichFeedHealth completes a feed-health snapshot with the cross-run
// quality signals (issue #27):
//   - every configured source is listed, including disabled sources and
//     enabled sources absent from the run (status derived from their state);
//   - each feed carries its failure rate, consecutive failures and 304s,
//     malformed entries, backoff and a SourceDiagnosis;
//   - LastSucceeded comes from the persisted state, independent of the run;
//   - the per-status and per-diagnosis summary counts are recomputed.
//
// Feeds are ordered as the configured sources (priority, then ID); feeds of
// unknown sources keep their relative order at the end.
func EnrichFeedHealth(fh FeedHealth, sources []FeedSource, states map[string]SourceHealthState, policyFor func(string) SourceHealthPolicy, now time.Time) FeedHealth {
	if policyFor == nil {
		policyFor = func(string) SourceHealthPolicy { return DefaultSourceHealthPolicy() }
	}
	byID := make(map[string]FeedHealthFeed, len(fh.Sources))
	for _, f := range fh.Sources {
		byID[f.SourceID] = f
	}
	configured := make(map[string]FeedSource, len(sources))
	feeds := make([]FeedHealthFeed, 0, len(sources)+len(fh.Sources))
	for _, src := range sources {
		configured[src.ID] = src
		f, ok := byID[src.ID]
		if !ok {
			f = feedFromState(src, states)
		}
		feeds = append(feeds, f)
	}
	for _, f := range fh.Sources {
		if _, ok := configured[f.SourceID]; !ok {
			feeds = append(feeds, f)
		}
	}

	s := FeedHealthSummary{
		Processed:  fh.Summary.Processed,
		Entries:    fh.Summary.Entries,
		New:        fh.Summary.New,
		Duplicates: fh.Summary.Duplicates,
		Groups:     fh.Summary.Groups,
	}
	for i := range feeds {
		f := &feeds[i]
		src, known := configured[f.SourceID]
		enabled := !known || src.Enabled
		if known {
			f.Name = SanitizeName(src.Name)
			f.URL, _ = PublicFeedURL(src.URL) // issue #408: keyed URLs are withheld
			f.Category = src.Category
		}
		var state *SourceHealthState
		if st, ok := states[f.SourceID]; ok {
			state = &st
			f.LastSucceeded = st.LastSuccessAt
			f.FailureRate = roundRate(st.FailureRate())
			f.Attempts = st.Attempts()
			f.ConsecutiveFailures = st.ConsecutiveFailures
			f.ConsecutiveNotModified = st.ConsecutiveNotModified
			f.MalformedEntries = st.MalformedLast
			f.LastNewItems = st.LastNewItemsAt
			f.BackoffUntil = st.BackoffUntil
			if f.Reason == "" && f.Status == FeedStatusFailed {
				f.Reason = st.LastReason
			}
			// Rows re-projected from the database carry no run detail:
			// the persisted gate counters stand in for them.
			if f.NFLGate == nil && st.LastGate != nil {
				g := *st.LastGate
				f.NFLGate = &g
			}
		}
		f.Stale = IsStale(enabled, f.LastSucceeded, now)
		f.Diagnosis = DiagnoseSource(enabled, state, policyFor(f.SourceID), now)
		// A disabled (rolled back) source keeps its last counters on its row
		// but no longer counts towards the run's gate totals.
		if f.NFLGate != nil && enabled {
			s.NFLGate = s.NFLGate.Merge(*f.NFLGate)
		}
		f.StatusCSS = f.Status.String()

		s.Configured++
		if enabled {
			s.Enabled++
		} else {
			s.Disabled++
		}
		switch f.Status {
		case FeedStatusFailed:
			s.Failed++
		case FeedStatusNoUpdates:
			s.NoUpdates++
		case FeedStatusHealthy:
			s.Healthy++
		case FeedStatusNotChecked:
			s.NotChecked++
		}
		if f.Stale {
			s.Stale++
		}
		switch f.Diagnosis {
		case DiagnosisOutage:
			s.Outages++
		case DiagnosisBackingOff:
			s.BackingOff++
		case DiagnosisQuiet:
			s.Quiet++
		case DiagnosisFiltered:
			s.Filtered++
		case DiagnosisUnchanged:
			s.Unchanged++
		case DiagnosisDegraded:
			s.Degraded++
		}
	}
	fh.Sources = feeds
	fh.Summary = s
	return fh
}

// feedFromState builds the row of a configured source that has no result in
// the run being reported (disabled, backing off, or re-projected from the
// database by the export path).
func feedFromState(src FeedSource, states map[string]SourceHealthState) FeedHealthFeed {
	f := FeedHealthFeed{SourceID: src.ID}
	st, ok := states[src.ID]
	switch {
	case !src.Enabled:
		f.Status = FeedStatusDisabled
	case !ok || st.LastAttemptAt == nil:
		f.Status = FeedStatusNotChecked
	case st.ConsecutiveFailures > 0:
		f.Status = FeedStatusFailed
	case st.LastNewItemsAt != nil && st.LastNewItemsAt.Equal(*st.LastAttemptAt):
		f.Status = FeedStatusHealthy
	default:
		f.Status = FeedStatusNoUpdates
	}
	if ok {
		f.LastChecked = st.LastAttemptAt
		f.HTTPStatus = st.LastHTTPStatus
		f.Error = st.LastError
		f.Reason = st.LastReason
	}
	return f
}

func roundRate(r float64) float64 {
	return float64(int(r*1000+0.5)) / 1000
}
