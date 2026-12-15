package usage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeOperatorFile(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "usage.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write operator file: %v", err)
	}
	return path
}

func TestOperatorSourceFetchComplete(t *testing.T) {
	observedAt := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	path := writeOperatorFile(t, `{
		"observed_at": "2026-12-15T10:00:00Z",
		"rows_read": 402019743,
		"rows_written": 565484,
		"storage_bytes": 100663296,
		"sync_bytes": 37748736
	}`)
	src := &OperatorSource{Path: path}
	snap, err := src.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch error: %v", err)
	}
	if snap.Source != "operator" {
		t.Errorf("source = %q, want operator", snap.Source)
	}
	if !snap.ObservedAt.Equal(observedAt) {
		t.Errorf("observedAt = %v, want %v", snap.ObservedAt, observedAt)
	}
	if len(snap.Metrics) != 4 {
		t.Fatalf("metrics = %d, want 4", len(snap.Metrics))
	}
	for _, m := range snap.Metrics {
		if m.Confidence != ConfidenceObserved {
			t.Errorf("metric %v confidence = %v, want observed", m.Kind, m.Confidence)
		}
		if m.Value <= 0 {
			t.Errorf("metric %v value = %d, want > 0", m.Kind, m.Value)
		}
	}
}

func TestOperatorSourceMissingFieldsAreUnavailable(t *testing.T) {
	// Only rows_read is provided; the rest must be Unavailable, never zero.
	path := writeOperatorFile(t, `{"rows_read": 123}`)
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	src := &OperatorSource{Path: path, Now: func() time.Time { return now }}
	snap, err := src.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch error: %v", err)
	}
	byKind := map[MetricKind]Metric{}
	for _, m := range snap.Metrics {
		byKind[m.Kind] = m
	}
	if m := byKind[MetricRowsRead]; m.Value != 123 || m.Confidence != ConfidenceObserved {
		t.Errorf("rows_read = %+v, want 123 observed", m)
	}
	for _, kind := range []MetricKind{MetricRowsWritten, MetricStorageBytes, MetricSyncBytes} {
		m := byKind[kind]
		if m.Confidence != ConfidenceUnavailable {
			t.Errorf("metric %v confidence = %v, want unavailable", kind, m.Confidence)
		}
		if m.Value != 0 {
			t.Errorf("metric %v value = %d, want 0 for unavailable", kind, m.Value)
		}
	}
}

func TestOperatorSourceDefaultsObservedAtToNow(t *testing.T) {
	path := writeOperatorFile(t, `{"rows_read": 1}`)
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	src := &OperatorSource{Path: path, Now: func() time.Time { return now }}
	snap, err := src.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch error: %v", err)
	}
	if !snap.ObservedAt.Equal(now) {
		t.Errorf("observedAt = %v, want %v", snap.ObservedAt, now)
	}
}

func TestOperatorSourceErrors(t *testing.T) {
	t.Run("no path", func(t *testing.T) {
		src := &OperatorSource{}
		if _, err := src.Fetch(context.Background()); err == nil {
			t.Errorf("expected error for empty path")
		}
	})
	t.Run("missing file", func(t *testing.T) {
		src := &OperatorSource{Path: filepath.Join(t.TempDir(), "nope.json")}
		if _, err := src.Fetch(context.Background()); err == nil {
			t.Errorf("expected error for missing file")
		}
	})
	t.Run("invalid json", func(t *testing.T) {
		path := writeOperatorFile(t, `{not json`)
		src := &OperatorSource{Path: path}
		if _, err := src.Fetch(context.Background()); err == nil {
			t.Errorf("expected error for invalid JSON")
		}
	})
	t.Run("invalid observed_at", func(t *testing.T) {
		path := writeOperatorFile(t, `{"observed_at": "not-a-time", "rows_read": 1}`)
		src := &OperatorSource{Path: path}
		if _, err := src.Fetch(context.Background()); err == nil {
			t.Errorf("expected error for invalid observed_at")
		}
	})
}
