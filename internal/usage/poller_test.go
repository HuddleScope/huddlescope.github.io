package usage

import (
	"context"
	"errors"
	"testing"
	"time"
)

// fakeSource is a UsageSource whose snapshot and error can be controlled, and
// which records how many times it was fetched.
type fakeSource struct {
	name     string
	snapshot Snapshot
	err      error
	calls    int
}

func (f *fakeSource) Name() string { return f.name }

func (f *fakeSource) Fetch(_ context.Context) (Snapshot, error) {
	f.calls++
	if f.err != nil {
		return Snapshot{}, f.err
	}
	return f.snapshot, nil
}

// note: the Poller's interval check compares against the real wall clock, so
// these tests build snapshot timestamps relative to time.Now() to stay
// deterministic regardless of when the suite runs.

func TestPollerCachesWithinInterval(t *testing.T) {
	src := &fakeSource{
		name:     "fake",
		snapshot: Snapshot{Source: "fake", ObservedAt: time.Now(), Metrics: []Metric{{Kind: MetricRowsRead, Value: 1, Confidence: ConfidenceObserved, ObservedAt: time.Now()}}},
	}
	p := &Poller{Source: src, Interval: time.Hour}

	first, err := p.Get(context.Background())
	if err != nil {
		t.Fatalf("first Get error: %v", err)
	}
	second, err := p.Get(context.Background())
	if err != nil {
		t.Fatalf("second Get error: %v", err)
	}
	if src.calls != 1 {
		t.Errorf("source calls = %d, want 1 (second Get served from cache)", src.calls)
	}
	if !first.ObservedAt.Equal(second.ObservedAt) {
		t.Errorf("cached snapshot changed between calls")
	}
	if p.Name() != "fake" {
		t.Errorf("Name = %q, want fake", p.Name())
	}
}

func TestPollerRefetchesAfterInterval(t *testing.T) {
	// Snapshot is older than the interval, so each Get must re-fetch.
	src := &fakeSource{
		name:     "fake",
		snapshot: Snapshot{Source: "fake", ObservedAt: time.Now().Add(-2 * time.Hour)},
	}
	p := &Poller{Source: src, Interval: time.Hour}

	if _, err := p.Get(context.Background()); err != nil {
		t.Fatalf("first Get error: %v", err)
	}
	if _, err := p.Get(context.Background()); err != nil {
		t.Fatalf("second Get error: %v", err)
	}
	if src.calls != 2 {
		t.Errorf("source calls = %d, want 2 (cache older than interval)", src.calls)
	}
}

func TestPollerReturnsCacheOnError(t *testing.T) {
	src := &fakeSource{
		name:     "fake",
		snapshot: Snapshot{Source: "fake", ObservedAt: time.Now().Add(-2 * time.Hour), Metrics: []Metric{{Kind: MetricRowsRead, Value: 999, Confidence: ConfidenceObserved, ObservedAt: time.Now().Add(-2 * time.Hour)}}},
	}
	p := &Poller{Source: src, Interval: time.Hour}

	// Prime the cache.
	if _, err := p.Get(context.Background()); err != nil {
		t.Fatalf("prime Get error: %v", err)
	}
	// Now make the source fail.
	src.err = errors.New("provider unreachable")
	snap, err := p.Get(context.Background())
	if err == nil {
		t.Fatal("expected error from failing fetch, got nil")
	}
	// The last known snapshot must still be returned (stale, not zero).
	if len(snap.Metrics) == 0 {
		t.Errorf("expected cached snapshot on error, got none")
	} else if snap.Metrics[0].Value != 999 {
		t.Errorf("cached value = %d, want 999", snap.Metrics[0].Value)
	}
}

func TestPollerNoCacheOnError(t *testing.T) {
	src := &fakeSource{name: "fake", err: errors.New("provider unreachable")}
	p := &Poller{Source: src, Interval: time.Hour}
	snap, err := p.Get(context.Background())
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if len(snap.Metrics) != 0 {
		t.Errorf("expected empty snapshot on error with no cache, got %+v", snap)
	}
}

func TestPollerCached(t *testing.T) {
	src := &fakeSource{name: "fake", snapshot: Snapshot{Source: "fake", ObservedAt: time.Now()}}
	p := &Poller{Source: src, Interval: time.Hour}

	if _, ok := p.Cached(); ok {
		t.Errorf("Cached before any fetch should report false")
	}
	if _, err := p.Get(context.Background()); err != nil {
		t.Fatalf("Get error: %v", err)
	}
	snap, ok := p.Cached()
	if !ok {
		t.Errorf("Cached after fetch should report true")
	}
	if snap.Source != "fake" {
		t.Errorf("cached source = %q, want fake", snap.Source)
	}
}

func TestPollerRequiresSource(t *testing.T) {
	p := &Poller{}
	if _, err := p.Get(context.Background()); err == nil {
		t.Errorf("expected error for nil source, got nil")
	}
}

func TestPollerDefaultInterval(t *testing.T) {
	// With no Interval set, the default (15m) applies. A snapshot older than
	// the default must trigger a re-fetch.
	src := &fakeSource{name: "fake", snapshot: Snapshot{Source: "fake", ObservedAt: time.Now().Add(-time.Hour)}}
	p := &Poller{Source: src}
	if _, err := p.Get(context.Background()); err != nil {
		t.Fatalf("Get error: %v", err)
	}
	if _, err := p.Get(context.Background()); err != nil {
		t.Fatalf("Get error: %v", err)
	}
	if src.calls != 2 {
		t.Errorf("source calls = %d, want 2 with default interval", src.calls)
	}
}
