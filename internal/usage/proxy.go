package usage

import (
	"context"
	"fmt"
	"time"
)

// Counters are application-side consumption counters. They approximate the rows
// the application believes it read or wrote. They are estimates, not
// provider-billed counts, and typically undercount total billed reads because
// they only track the statements the application explicitly instruments.
type Counters struct {
	// StoryReads is the number of story rows the application read.
	StoryReads int64
	// StoryWrites is the number of story rows the application wrote.
	StoryWrites int64
	// StatementsExecuted is the number of SQL statements executed.
	StatementsExecuted int64
}

// ProxySource estimates consumption from application-side counters. It is
// clearly labelled Estimated (never confused with provider-billed counts) so
// that budget logic has an honest fallback when the provider is unreachable,
// while making the estimate's provenance explicit.
type ProxySource struct {
	// Counters provides the current counter values.
	Counters func() Counters
	// Now overrides the clock used for ObservedAt. Defaults to time.Now.
	Now func() time.Time
}

// Name identifies this source.
func (s *ProxySource) Name() string { return "app-proxy" }

// Fetch returns the current counters as Estimated metrics. Counters that are
// zero are still reported (the application genuinely observed zero of its own
// activity), but they remain Estimated because they are not provider-billed.
//
// Zero observed activity across the board is the exception (parent issue
// #431): a process that has instrumented no statement yet knows nothing about
// consumption, and an estimated zero is indistinguishable from unknown usage.
// In that case the metrics are reported Unavailable — never an estimated zero
// — so budget logic applies the operator-defined telemetry fallback instead of
// treating the missing data as zero.
func (s *ProxySource) Fetch(_ context.Context) (Snapshot, error) {
	if s.Counters == nil {
		return Snapshot{}, fmt.Errorf("usage: proxy source requires a counters function")
	}
	now := time.Now().UTC()
	if s.Now != nil {
		now = s.Now().UTC()
	}
	c := s.Counters()
	if c.StoryReads == 0 && c.StoryWrites == 0 && c.StatementsExecuted == 0 {
		return Snapshot{
			Source:     s.Name(),
			ObservedAt: now,
			Metrics: []Metric{
				{Kind: MetricRowsRead, Confidence: ConfidenceUnavailable, Source: s.Name()},
				{Kind: MetricRowsWritten, Confidence: ConfidenceUnavailable, Source: s.Name()},
			},
		}, nil
	}
	return Snapshot{
		Source:     s.Name(),
		ObservedAt: now,
		Metrics: []Metric{
			{Kind: MetricRowsRead, Value: c.StoryReads, Confidence: ConfidenceEstimated, Source: s.Name(), ObservedAt: now},
			{Kind: MetricRowsWritten, Value: c.StoryWrites, Confidence: ConfidenceEstimated, Source: s.Name(), ObservedAt: now},
		},
	}, nil
}
