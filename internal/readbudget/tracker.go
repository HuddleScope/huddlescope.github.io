package readbudget

import (
	"fmt"
	"sync"
	"time"
)

// Sample is one observation of billed reads consumed since the previous
// observation, split by consumer. PipelineReads are the reads attributable
// to the HuddleScope pipeline; OtherReads are reads by every other consumer
// of the quota (dashboards, ad-hoc queries, future services). Deltas are
// never negative: a counter reset or a regression is recorded as zero, not
// as a negative burn.
type Sample struct {
	At            time.Time
	PipelineReads int64
	OtherReads    int64
}

// Burn is the rolling burn snapshot over the tracked span: the reads
// observed in the rolling window, split by consumer, plus the per-day rate
// extrapolated from them.
type Burn struct {
	// WindowStart is the horizon of the burn: the instant the rate is
	// measured backwards from. It is the earlier of (now - span) and the
	// first observation, so a young tracker never divides by time it did
	// not observe.
	WindowStart   time.Time
	PipelineReads int64
	OtherReads    int64
	TotalReads    int64
	// PerDay is TotalReads scaled to a per-day rate over the observed
	// span. It is 0 when nothing has been observed yet.
	PerDay float64
}

// Tracker accumulates billed-read observations over a rolling span and
// reports the rolling burn. It is safe for concurrent use.
//
// Observations are deltas: each Record call carries the reads consumed since
// the previous call (typically one pipeline cycle's worth, measured from the
// usage sources of issue #531). The tracker prunes samples older than the
// span and computes the per-day rate over min(span, time since the first
// observation), so the rate is never extrapolated across unobserved time.
type Tracker struct {
	mu       sync.Mutex
	span     time.Duration
	samples  []Sample
	firstAt  time.Time
	hasFirst bool
}

// NewTracker returns a tracker averaging over the given span. The span must
// be positive.
func NewTracker(span time.Duration) (*Tracker, error) {
	if span <= 0 {
		return nil, fmt.Errorf("readbudget: rolling window must be positive (got %s)", span)
	}
	return &Tracker{span: span}, nil
}

// Span is the configured rolling span.
func (t *Tracker) Span() time.Duration { return t.span }

// Record appends one observation. pipelineReads and otherReads are the
// billed reads consumed since the previous Record call; negative deltas are
// clamped to zero (a counter reset must not masquerade as negative burn).
// now should be monotonic with respect to previous calls; out-of-order
// instants are stored as given.
func (t *Tracker) Record(now time.Time, pipelineReads, otherReads int64) {
	if pipelineReads < 0 {
		pipelineReads = 0
	}
	if otherReads < 0 {
		otherReads = 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.hasFirst {
		t.firstAt = now
		t.hasFirst = true
	}
	t.samples = append(t.samples, Sample{At: now.UTC(), PipelineReads: pipelineReads, OtherReads: otherReads})
	t.pruneLocked(now)
}

// pruneLocked drops samples whose observation instant is older than
// now-span. It holds no lock of its own; callers must hold t.mu.
func (t *Tracker) pruneLocked(now time.Time) {
	cutoff := now.Add(-t.span)
	keep := t.samples[:0]
	for _, s := range t.samples {
		if !s.At.Before(cutoff) {
			keep = append(keep, s)
		}
	}
	t.samples = keep
}

// Burn reports the rolling burn as of now: the reads observed within the
// rolling span, split by consumer, and the per-day rate over the observed
// span. With no observations it returns a zero Burn.
func (t *Tracker) Burn(now time.Time) Burn {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pruneLocked(now)
	if len(t.samples) == 0 {
		return Burn{}
	}
	var burn Burn
	burn.WindowStart = now.Add(-t.span)
	if t.firstAt.UTC().After(burn.WindowStart) {
		// The tracker is younger than the span: measure from the first
		// observation instead of extrapolating over unobserved time.
		burn.WindowStart = t.firstAt.UTC()
	}
	for _, s := range t.samples {
		burn.PipelineReads += s.PipelineReads
		burn.OtherReads += s.OtherReads
	}
	burn.TotalReads = burn.PipelineReads + burn.OtherReads
	span := now.Sub(burn.WindowStart)
	if span > 0 {
		burn.PerDay = float64(burn.TotalReads) / (span.Hours() / 24)
	}
	return burn
}
