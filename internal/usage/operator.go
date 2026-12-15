package usage

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"
)

// OperatorInput is the operator-provided usage file format. Operators fill it in
// from a trusted source (the Turso dashboard or the turso CLI) when automated
// polling is unavailable. Values are treated as Observed (manually relayed from
// the provider); omitted fields are reported as Unavailable, never zero.
//
//	{
//	  "observed_at": "2026-12-15T10:00:00Z",
//	  "rows_read": 402019743,
//	  "rows_written": 565484,
//	  "storage_bytes": 100663296,
//	  "sync_bytes": 37748736
//	}
type OperatorInput struct {
	// ObservedAt is when the usage was measured/reported (RFC3339). Optional;
	// defaults to the file's read time if omitted.
	ObservedAt string `json:"observed_at"`
	// RowsRead is the billed row reads. Optional.
	RowsRead *int64 `json:"rows_read"`
	// RowsWritten is the row writes. Optional.
	RowsWritten *int64 `json:"rows_written"`
	// StorageBytes is storage consumed, in bytes. Optional.
	StorageBytes *int64 `json:"storage_bytes"`
	// SyncBytes is sync traffic, in bytes. Optional.
	SyncBytes *int64 `json:"sync_bytes"`
}

// OperatorSource reads operator-provided usage from a JSON file. It supports the
// "explicit operator-provided usage" requirement from #431: when the app cannot
// poll the provider directly, an operator can supply the numbers.
type OperatorSource struct {
	// Path is the JSON file to read.
	Path string
	// Now overrides the clock used when observed_at is omitted. Defaults to
	// time.Now.
	Now func() time.Time
}

// Name identifies this source.
func (s *OperatorSource) Name() string { return "operator" }

// Fetch reads and parses the operator-provided usage file. Fields that are
// absent are reported as Unavailable metrics so downstream budget logic can
// distinguish "operator did not provide this" from "operator reported zero".
func (s *OperatorSource) Fetch(_ context.Context) (Snapshot, error) {
	if s.Path == "" {
		return Snapshot{}, fmt.Errorf("usage: operator source requires a path")
	}
	data, err := os.ReadFile(s.Path)
	if err != nil {
		return Snapshot{}, fmt.Errorf("usage: read operator file %q: %w", s.Path, err)
	}
	var input OperatorInput
	if err := json.Unmarshal(data, &input); err != nil {
		return Snapshot{}, fmt.Errorf("usage: parse operator file %q: %w", s.Path, err)
	}
	now := time.Now().UTC()
	if s.Now != nil {
		now = s.Now().UTC()
	}
	observedAt := now
	if input.ObservedAt != "" {
		t, err := time.Parse(time.RFC3339, input.ObservedAt)
		if err != nil {
			return Snapshot{}, fmt.Errorf("usage: operator file %q has invalid observed_at: %w", s.Path, err)
		}
		observedAt = t.UTC()
	}
	snapshot := Snapshot{Source: s.Name(), ObservedAt: observedAt}
	add := func(kind MetricKind, v *int64) {
		if v != nil {
			snapshot.Metrics = append(snapshot.Metrics, Metric{
				Kind:       kind,
				Value:      *v,
				Confidence: ConfidenceObserved,
				Source:     s.Name(),
				ObservedAt: observedAt,
			})
		} else {
			snapshot.Metrics = append(snapshot.Metrics, Metric{
				Kind:       kind,
				Confidence: ConfidenceUnavailable,
				Source:     s.Name(),
			})
		}
	}
	add(MetricRowsRead, input.RowsRead)
	add(MetricRowsWritten, input.RowsWritten)
	add(MetricStorageBytes, input.StorageBytes)
	add(MetricSyncBytes, input.SyncBytes)
	return snapshot, nil
}
