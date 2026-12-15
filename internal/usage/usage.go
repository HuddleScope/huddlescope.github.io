// Package usage models Turso consumption telemetry for read-budget monitoring.
//
// The quota incident that motivated this package (#425, #431) was caused by
// reading far more rows than the plan allowed, with no visibility into
// consumption until the quota was exhausted. This package provides a common
// telemetry model and a set of usage sources so that later work (#532 budgets,
// #533 alerting) can reason about consumption uniformly regardless of where the
// numbers came from.
//
// Honesty rules (from #431):
//
//   - Never fabricate billed counts. A metric with no data is Unavailable,
//     never zero.
//   - Every metric carries the confidence it deserves: Observed (provider
//     reported), Estimated (local proxy), Stale (too old to trust), or
//     Unavailable (no data).
//   - Billed row reads are distinct from storage, sync bytes, and statement
//     counts.
package usage

import (
	"context"
	"time"
)

// Confidence classifies how a metric value was obtained and how much it can be
// trusted. The zero value is ConfidenceUnavailable so that a missing value is
// never silently treated as zero.
type Confidence int

const (
	// ConfidenceUnavailable means no data exists. Consumers must not treat an
	// unavailable metric as zero.
	ConfidenceUnavailable Confidence = iota
	// ConfidenceEstimated means the value is a local proxy or estimate, not
	// provider-billed.
	ConfidenceEstimated
	// ConfidenceStale means the value was observed but is older than the
	// staleness window, so it may no longer be accurate.
	ConfidenceStale
	// ConfidenceObserved means the value was reported by the source and is
	// within the staleness window.
	ConfidenceObserved
)

// String returns a lower-case label for the confidence.
func (c Confidence) String() string {
	switch c {
	case ConfidenceUnavailable:
		return "unavailable"
	case ConfidenceEstimated:
		return "estimated"
	case ConfidenceStale:
		return "stale"
	case ConfidenceObserved:
		return "observed"
	default:
		return "unknown"
	}
}

// MetricKind identifies a consumption dimension. Billed row reads are tracked
// separately from storage, sync bytes, and statement counts (#425).
type MetricKind int

const (
	// MetricRowsRead is the number of rows read (the billed read unit).
	MetricRowsRead MetricKind = iota
	// MetricRowsWritten is the number of rows written.
	MetricRowsWritten
	// MetricStorageBytes is storage consumed, in bytes.
	MetricStorageBytes
	// MetricSyncBytes is embedded-sync traffic, in bytes.
	MetricSyncBytes
)

// String returns a stable identifier for the metric kind.
func (k MetricKind) String() string {
	switch k {
	case MetricRowsRead:
		return "rows_read"
	case MetricRowsWritten:
		return "rows_written"
	case MetricStorageBytes:
		return "storage_bytes"
	case MetricSyncBytes:
		return "sync_bytes"
	default:
		return "unknown"
	}
}

// Unit returns the unit of the metric value ("rows" or "bytes").
func (k MetricKind) Unit() string {
	switch k {
	case MetricRowsRead, MetricRowsWritten:
		return "rows"
	case MetricStorageBytes, MetricSyncBytes:
		return "bytes"
	default:
		return ""
	}
}

// Metric is a single consumption measurement with its provenance.
type Metric struct {
	// Kind is the consumption dimension this metric measures.
	Kind MetricKind
	// Value is the measured amount in the kind's unit. It is only meaningful
	// when Confidence is not Unavailable.
	Value int64
	// Confidence classifies how the value was obtained.
	Confidence Confidence
	// Source names where the value came from (e.g. "turso-cli", "operator",
	// "app-proxy").
	Source string
	// ObservedAt is when the value was measured or reported. Zero for
	// unavailable metrics.
	ObservedAt time.Time
}

// Effective returns the metric's confidence adjusted for staleness. An
// unavailable metric stays unavailable; an observed or estimated metric older
// than maxAge is downgraded to stale. A non-positive maxAge disables the
// staleness downgrade.
func (m Metric) Effective(now time.Time, maxAge time.Duration) Confidence {
	if m.Confidence == ConfidenceUnavailable {
		return ConfidenceUnavailable
	}
	if maxAge > 0 && !m.ObservedAt.IsZero() && now.Sub(m.ObservedAt) > maxAge {
		return ConfidenceStale
	}
	return m.Confidence
}

// QueryStat is per-statement consumption reported by a usage source. Sources
// that cannot provide per-statement data leave this empty rather than
// fabricating values.
type QueryStat struct {
	// Statement is the normalized statement text (whitespace collapsed).
	Statement string
	// RowsRead is the number of rows this statement read.
	RowsRead int64
	// RowsWritten is the number of rows this statement wrote.
	RowsWritten int64
}

// Snapshot is a point-in-time consumption view produced by a single source.
type Snapshot struct {
	// Source names the usage source that produced the snapshot.
	Source string
	// ObservedAt is when the snapshot was taken.
	ObservedAt time.Time
	// Metrics are the aggregate consumption metrics.
	Metrics []Metric
	// Queries are per-statement stats, when the source provides them.
	Queries []QueryStat
}

// Metric returns the metric of the given kind, if present.
func (s Snapshot) Metric(kind MetricKind) (Metric, bool) {
	for _, m := range s.Metrics {
		if m.Kind == kind {
			return m, true
		}
	}
	return Metric{}, false
}

// UsageSource provides consumption snapshots from a backing store.
// Implementations must be safe for bounded, low-frequency polling and must
// never fabricate values: when a source cannot provide data it returns an error
// or an Unavailable metric rather than a plausible-looking zero.
type UsageSource interface {
	// Name identifies the source (e.g. "turso-cli", "operator", "app-proxy").
	Name() string
	// Fetch returns a consumption snapshot. It should be cheap enough to call
	// at low frequency and must not run costly full-table counts.
	Fetch(ctx context.Context) (Snapshot, error)
}
