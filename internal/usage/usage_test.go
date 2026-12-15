package usage

import (
	"testing"
	"time"
)

func TestConfidenceString(t *testing.T) {
	cases := []struct {
		conf Confidence
		want string
	}{
		{ConfidenceUnavailable, "unavailable"},
		{ConfidenceEstimated, "estimated"},
		{ConfidenceStale, "stale"},
		{ConfidenceObserved, "observed"},
		{Confidence(99), "unknown"},
	}
	for _, tc := range cases {
		if got := tc.conf.String(); got != tc.want {
			t.Errorf("Confidence(%d).String() = %q, want %q", int(tc.conf), got, tc.want)
		}
	}
}

func TestConfidenceZeroValueIsUnavailable(t *testing.T) {
	// The zero value must be Unavailable so a missing metric is never silently
	// treated as a real (possibly zero) observation.
	var zero Confidence
	if zero != ConfidenceUnavailable {
		t.Errorf("zero Confidence = %v, want ConfidenceUnavailable", zero)
	}
	if zero.String() != "unavailable" {
		t.Errorf("zero Confidence.String() = %q, want %q", zero.String(), "unavailable")
	}
}

func TestMetricKindStringAndUnit(t *testing.T) {
	cases := []struct {
		kind     MetricKind
		wantName string
		wantUnit string
	}{
		{MetricRowsRead, "rows_read", "rows"},
		{MetricRowsWritten, "rows_written", "rows"},
		{MetricStorageBytes, "storage_bytes", "bytes"},
		{MetricSyncBytes, "sync_bytes", "bytes"},
		{MetricKind(99), "unknown", ""},
	}
	for _, tc := range cases {
		if got := tc.kind.String(); got != tc.wantName {
			t.Errorf("MetricKind(%d).String() = %q, want %q", int(tc.kind), got, tc.wantName)
		}
		if got := tc.kind.Unit(); got != tc.wantUnit {
			t.Errorf("MetricKind(%d).Unit() = %q, want %q", int(tc.kind), got, tc.wantUnit)
		}
	}
}

func TestMetricEffective(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	maxAge := time.Hour

	t.Run("unavailable stays unavailable", func(t *testing.T) {
		m := Metric{Confidence: ConfidenceUnavailable, ObservedAt: now.Add(-48 * time.Hour)}
		if got := m.Effective(now, maxAge); got != ConfidenceUnavailable {
			t.Errorf("Effective = %v, want unavailable", got)
		}
	})

	t.Run("fresh observed stays observed", func(t *testing.T) {
		m := Metric{Confidence: ConfidenceObserved, ObservedAt: now.Add(-30 * time.Minute)}
		if got := m.Effective(now, maxAge); got != ConfidenceObserved {
			t.Errorf("Effective = %v, want observed", got)
		}
	})

	t.Run("old observed becomes stale", func(t *testing.T) {
		m := Metric{Confidence: ConfidenceObserved, ObservedAt: now.Add(-2 * time.Hour)}
		if got := m.Effective(now, maxAge); got != ConfidenceStale {
			t.Errorf("Effective = %v, want stale", got)
		}
	})

	t.Run("old estimated becomes stale", func(t *testing.T) {
		m := Metric{Confidence: ConfidenceEstimated, ObservedAt: now.Add(-2 * time.Hour)}
		if got := m.Effective(now, maxAge); got != ConfidenceStale {
			t.Errorf("Effective = %v, want stale", got)
		}
	})

	t.Run("non-positive maxAge disables downgrade", func(t *testing.T) {
		m := Metric{Confidence: ConfidenceObserved, ObservedAt: now.Add(-100 * time.Hour)}
		if got := m.Effective(now, 0); got != ConfidenceObserved {
			t.Errorf("Effective with maxAge=0 = %v, want observed", got)
		}
	})

	t.Run("zero ObservedAt is not downgraded", func(t *testing.T) {
		m := Metric{Confidence: ConfidenceObserved}
		if got := m.Effective(now, maxAge); got != ConfidenceObserved {
			t.Errorf("Effective with zero time = %v, want observed", got)
		}
	})
}

func TestSnapshotMetricLookup(t *testing.T) {
	now := time.Now()
	snap := Snapshot{
		Source: "test",
		Metrics: []Metric{
			{Kind: MetricRowsRead, Value: 10, Confidence: ConfidenceObserved, ObservedAt: now},
			{Kind: MetricStorageBytes, Value: 20, Confidence: ConfidenceObserved, ObservedAt: now},
		},
	}
	if m, ok := snap.Metric(MetricRowsRead); !ok || m.Value != 10 {
		t.Errorf("Metric(rows_read) = %+v, %v; want value 10, true", m, ok)
	}
	if _, ok := snap.Metric(MetricRowsWritten); ok {
		t.Errorf("Metric(rows_written) should not be present")
	}
	if _, ok := snap.Metric(MetricSyncBytes); ok {
		t.Errorf("Metric(sync_bytes) should not be present")
	}
}
