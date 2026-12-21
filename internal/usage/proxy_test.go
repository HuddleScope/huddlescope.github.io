package usage

import (
	"context"
	"testing"
	"time"
)

func TestProxySourceFetch(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	src := &ProxySource{
		Counters: func() Counters {
			return Counters{StoryReads: 500, StoryWrites: 20, StatementsExecuted: 100}
		},
		Now: func() time.Time { return now },
	}
	snap, err := src.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch error: %v", err)
	}
	if snap.Source != "app-proxy" {
		t.Errorf("source = %q, want app-proxy", snap.Source)
	}
	if !snap.ObservedAt.Equal(now) {
		t.Errorf("observedAt = %v, want %v", snap.ObservedAt, now)
	}
	if len(snap.Metrics) != 2 {
		t.Fatalf("metrics = %d, want 2", len(snap.Metrics))
	}
	byKind := map[MetricKind]Metric{}
	for _, m := range snap.Metrics {
		byKind[m.Kind] = m
	}
	if m := byKind[MetricRowsRead]; m.Value != 500 || m.Confidence != ConfidenceEstimated {
		t.Errorf("rows_read = %+v, want 500 estimated", m)
	}
	if m := byKind[MetricRowsWritten]; m.Value != 20 || m.Confidence != ConfidenceEstimated {
		t.Errorf("rows_written = %+v, want 20 estimated", m)
	}
}

func TestProxySourceRequiresCounters(t *testing.T) {
	src := &ProxySource{}
	if _, err := src.Fetch(context.Background()); err == nil {
		t.Errorf("expected error for nil counters, got nil")
	}
}

func TestProxySourceEstimatedNeverObserved(t *testing.T) {
	// Proxy metrics must always be Estimated so they are never confused with
	// provider-billed counts (#431 honesty rule).
	src := &ProxySource{Counters: func() Counters { return Counters{StoryReads: 1} }}
	snap, err := src.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch error: %v", err)
	}
	for _, m := range snap.Metrics {
		if m.Confidence == ConfidenceObserved {
			t.Errorf("proxy metric %v must not be Observed", m.Kind)
		}
	}
}

// TestProxySourceZeroActivityIsUnavailable (parent issue #431): a process
// that has instrumented no statement yet knows nothing about consumption.
// The estimate would be zero, which is indistinguishable from unknown
// usage, so the metrics must be Unavailable — never an estimated zero.
func TestProxySourceZeroActivityIsUnavailable(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	src := &ProxySource{
		Counters: func() Counters { return Counters{} },
		Now:      func() time.Time { return now },
	}
	snap, err := src.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch error: %v", err)
	}
	rowsRead, ok := snap.Metric(MetricRowsRead)
	if !ok {
		t.Fatal("snapshot must still carry the rows_read metric slot")
	}
	if rowsRead.Confidence != ConfidenceUnavailable {
		t.Errorf("rows_read confidence = %v, want unavailable (never an estimated zero)", rowsRead.Confidence)
	}
	if rowsRead.Value != 0 || !rowsRead.ObservedAt.IsZero() {
		t.Errorf("unavailable metric must carry no value or timestamp: %+v", rowsRead)
	}
	rowsWritten, ok := snap.Metric(MetricRowsWritten)
	if !ok || rowsWritten.Confidence != ConfidenceUnavailable {
		t.Errorf("rows_written = %+v (ok=%v), want unavailable", rowsWritten, ok)
	}
}

// TestProxySourcePartialActivityIsEstimated: any observed activity makes
// the snapshot estimable again; the counters remain Estimated because they
// are not provider-billed.
func TestProxySourcePartialActivityIsEstimated(t *testing.T) {
	src := &ProxySource{Counters: func() Counters { return Counters{StatementsExecuted: 1} }}
	snap, err := src.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch error: %v", err)
	}
	rowsRead, _ := snap.Metric(MetricRowsRead)
	if rowsRead.Confidence != ConfidenceEstimated {
		t.Errorf("rows_read confidence = %v, want estimated once any statement ran", rowsRead.Confidence)
	}
}
