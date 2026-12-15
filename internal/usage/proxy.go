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
func (s *ProxySource) Fetch(_ context.Context) (Snapshot, error) {
	if s.Counters == nil {
		return Snapshot{}, fmt.Errorf("usage: proxy source requires a counters function")
	}
	now := time.Now().UTC()
	if s.Now != nil {
		now = s.Now().UTC()
	}
	c := s.Counters()
	return Snapshot{
		Source:     s.Name(),
		ObservedAt: now,
		Metrics: []Metric{
			{Kind: MetricRowsRead, Value: c.StoryReads, Confidence: ConfidenceEstimated, Source: s.Name(), ObservedAt: now},
			{Kind: MetricRowsWritten, Value: c.StoryWrites, Confidence: ConfidenceEstimated, Source: s.Name(), ObservedAt: now},
		},
	}, nil
}
