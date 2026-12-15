// Package domain contains domain models and interfaces for heartbeat and observability.
package domain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// HeartbeatStatus represents the outcome of a refresh run.
type HeartbeatStatus int

const (
	HeartbeatStatusOK      HeartbeatStatus = iota // Refresh completed successfully
	HeartbeatStatusPartial                        // Ingestion or export succeeded with warnings
	HeartbeatStatusFailed                         // Critical failure: run did not complete
)

func (s HeartbeatStatus) String() string {
	switch s {
	case HeartbeatStatusOK:
		return "ok"
	case HeartbeatStatusPartial:
		return "partial"
	case HeartbeatStatusFailed:
		return "failed"
	default:
		return fmt.Sprintf("unknown(%d)", s)
	}
}

// UnmarshalJSON implements json.Unmarshaler for HeartbeatStatus,
// parsing a JSON string back to the correct const value.
func (s *HeartbeatStatus) UnmarshalJSON(data []byte) error {
	var str string
	if err := json.Unmarshal(data, &str); err != nil {
		return err
	}
	switch str {
	case "ok":
		*s = HeartbeatStatusOK
	case "partial":
		*s = HeartbeatStatusPartial
	case "failed":
		*s = HeartbeatStatusFailed
	default:
		*s = HeartbeatStatusOK
	}
	return nil
}

// Heartbeat represents the state and freshness of a refresh run.
type Heartbeat struct {
	Version        string          `json:"version"`
	Status         HeartbeatStatus `json:"status"`
	RunID          string          `json:"run_id"`
	AttemptedAt    string          `json:"attempted_at"`
	IngestedAt     *string         `json:"ingested_at,omitempty"`
	PublishedAt    *string         `json:"published_at,omitempty"`
	SourcesChecked int             `json:"sources_checked"`
	SourcesFailed  int             `json:"sources_failed"`
	Errors         []string        `json:"errors,omitempty"`
	// Budget is the read-consumption budget status (issue #533), omitted
	// when the budget policy is disabled or no usage source is configured.
	Budget *HeartbeatBudget `json:"budget,omitempty"`
}

// HeartbeatBudget is the read-consumption budget status attached to a
// heartbeat (issue #533, DB-PERF-07c). It carries budget numbers, times and
// telemetry provenance only — never credentials — so the heartbeat file
// stays safe to publish and to serve.
type HeartbeatBudget struct {
	Level    string `json:"level"`
	Consumed int64  `json:"consumed"`
	// OtherConsumed is the window-to-date billed reads not attributed to
	// this pipeline (other consumers of the quota, issue #532/#533).
	OtherConsumed    int64   `json:"other_consumed"`
	Quota            int64   `json:"quota"`
	RemainingAllowed int64   `json:"remaining_allowed"`
	UsedFraction     float64 `json:"used_fraction"`
	BurnPerDay       float64 `json:"burn_per_day"`
	Projection       int64   `json:"projection"`
	// ProjectedExhaustion is RFC 3339 UTC; omitted when the burn does not
	// exhaust the allowance before the reset.
	ProjectedExhaustion string `json:"projected_exhaustion,omitempty"`
	WindowStart         string `json:"window_start"`
	// WindowEnd is the billing-window reset instant (RFC 3339 UTC).
	WindowEnd           string `json:"window_end"`
	ExhaustsBeforeReset bool   `json:"exhausts_before_reset"`
	// Degraded reports that the cycle ran under budget degradation (issue
	// #534 / DB-PERF-07d): the opt-in policy deferred non-essential work
	// (media preparation) or the allowance was exhausted. Omitted (false)
	// when the budget is healthy or degradation is not enabled, so an
	// undegraded heartbeat file is byte-identical to the pre-#534 shape.
	Degraded bool `json:"degraded,omitempty"`
	// DegradationReason is the stable, secret-free reason degradation is
	// active ("exhausted" or "tight_budget"); omitted when not degraded.
	// Budget numbers, times and provenance only — never credentials.
	DegradationReason string `json:"degradation_reason,omitempty"`
	// Metric provenance: where the consumption number came from, when it
	// was observed and how much to trust it (internal/usage confidence).
	// All omitted when no usage snapshot was available.
	MetricSource     string `json:"metric_source,omitempty"`
	MetricObservedAt string `json:"metric_observed_at,omitempty"`
	MetricConfidence string `json:"metric_confidence,omitempty"`
}

// NewHeartbeat creates a new heartbeat with the given run ID.
func NewHeartbeat(runID string) *Heartbeat {
	return &Heartbeat{
		Version:        HeartbeatVersion,
		RunID:          runID,
		Status:         HeartbeatStatusOK,
		SourcesChecked: 0,
		SourcesFailed:  0,
	}
}

// HeartbeatVersion is the current version of the heartbeat format.
const HeartbeatVersion = "1"

// Validate checks the heartbeat for required fields and valid values.
func (h *Heartbeat) Validate() error {
	if h.Version == "" {
		return errors.New("version required")
	}
	if h.Version != HeartbeatVersion {
		return fmt.Errorf("unsupported version %q; expected %q", h.Version, HeartbeatVersion)
	}
	if h.RunID == "" {
		return errors.New("run_id required")
	}
	if h.AttemptedAt == "" {
		return errors.New("attempted_at required")
	}
	// Validate attempted_at is parseable RFC3339
	if _, err := time.Parse(time.RFC3339, h.AttemptedAt); err != nil {
		return fmt.Errorf("invalid attempted_at format: %w", err)
	}
	if h.IngestedAt != nil {
		if _, err := time.Parse(time.RFC3339, *h.IngestedAt); err != nil {
			return fmt.Errorf("invalid ingested_at format: %w", err)
		}
	}
	if h.PublishedAt != nil {
		if _, err := time.Parse(time.RFC3339, *h.PublishedAt); err != nil {
			return fmt.Errorf("invalid published_at format: %w", err)
		}
	}
	return nil
}

// IsStale returns true if the heartbeat is stale (no published_at or age > threshold).
func (h *Heartbeat) IsStale(now time.Time, threshold time.Duration) bool {
	if h.PublishedAt == nil {
		return true
	}
	published, err := time.Parse(time.RFC3339, *h.PublishedAt)
	if err != nil {
		return true
	}
	return now.Sub(published) > threshold
}

// MarshalJSON implements json.Marshaler for Heartbeat, ensuring the status
// field is output as a string instead of an integer.
func (h *Heartbeat) MarshalJSON() ([]byte, error) {
	type Alias struct {
		Version        string           `json:"version"`
		Status         string           `json:"status"`
		RunID          string           `json:"run_id"`
		AttemptedAt    string           `json:"attempted_at"`
		IngestedAt     *string          `json:"ingested_at,omitempty"`
		PublishedAt    *string          `json:"published_at,omitempty"`
		SourcesChecked int              `json:"sources_checked"`
		SourcesFailed  int              `json:"sources_failed"`
		Errors         []string         `json:"errors,omitempty"`
		Budget         *HeartbeatBudget `json:"budget,omitempty"`
	}

	alias := &Alias{
		Version:        h.Version,
		Status:         h.Status.String(),
		RunID:          h.RunID,
		AttemptedAt:    h.AttemptedAt,
		IngestedAt:     h.IngestedAt,
		PublishedAt:    h.PublishedAt,
		SourcesChecked: h.SourcesChecked,
		SourcesFailed:  h.SourcesFailed,
		Errors:         h.Errors,
		Budget:         h.Budget,
	}

	return json.Marshal(alias)
}

// FromRunRecord builds a heartbeat from a run record.
// Error strings are capped at 200 chars and limited to 5 per source and 20 total.
// IngestedAt is set to EndedAt when available (end of ingest phase).
// Top-level record.Errors are appended to per-source errors.
func (h *Heartbeat) FromRunRecord(record RunRecord, now time.Time) {
	h.AttemptedAt = now.UTC().Format(time.RFC3339)
	h.Status = heartbeatStatusFromRunStatus(record.Status)
	if record.EndedAt != nil {
		t := record.EndedAt.UTC().Format(time.RFC3339)
		h.IngestedAt = &t
	}

	// Sources checked/failed from per-source status
	h.SourcesChecked = len(record.Sources)
	for _, src := range record.Sources {
		if src.HasErrors() {
			h.SourcesFailed++
		}
		// Collect up to 5 errors per source, capped to 200 chars each
		sourceErrors := make([]string, 0, len(src.Errors))
		for _, err := range src.Errors {
			sourceErrors = append(sourceErrors, limitString(err.Error(), 200))
			if len(sourceErrors) >= 5 {
				break
			}
		}
		if len(sourceErrors) > 0 {
			h.Errors = append(h.Errors, fmt.Sprintf("[source:%s] %s", src.SourceID, strings.Join(sourceErrors, "; ")))
		}
	}

	// Append top-level run errors (pipeline-level failures)
	for _, err := range record.Errors {
		h.Errors = append(h.Errors, limitString(err.Error(), 200))
	}

	// Limit total error count to 20
	if len(h.Errors) > 20 {
		h.Errors = h.Errors[:20]
	}
}

// MergePublication merges publish outcome into the heartbeat.
// If committed, sets published_at. If failed, keeps published_at (last known good).
func (h *Heartbeat) MergePublication(result PublicationResult, now time.Time) {
	h.AttemptedAt = now.UTC().Format(time.RFC3339)
	if result.Committed {
		if h.PublishedAt == nil {
			h.PublishedAt = &result.PublishedAt
		} else {
			// Update to latest if new is newer
			newTime, err := time.Parse(time.RFC3339, result.PublishedAt)
			if err == nil {
				oldTime, _ := time.Parse(time.RFC3339, *h.PublishedAt)
				if newTime.After(oldTime) {
					h.PublishedAt = &result.PublishedAt
				}
			}
		}
		// Update status if success
		if h.Status != HeartbeatStatusFailed {
			h.Status = HeartbeatStatusOK
		}
	} else if len(result.Errors) > 0 {
		// Failed publish: keep published_at (don't update), set status to failed
		h.Status = HeartbeatStatusFailed
		// Add publish error(s)
		pubErrors := make([]string, 0, len(result.Errors))
		for _, err := range result.Errors {
			pubErrors = append(pubErrors, limitString(err.Error(), 200))
			if len(pubErrors) >= 5 {
				break
			}
		}
		h.Errors = append(h.Errors, fmt.Sprintf("[publish] %s", strings.Join(pubErrors, "; ")))
		// Limit total error count
		if len(h.Errors) > 20 {
			h.Errors = h.Errors[:20]
		}
	}
}

// limitString truncates a string to maxLen and adds "..." if truncated.
func limitString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	trunc := maxLen - 3
	if trunc < 0 {
		trunc = 0
	}
	return s[:trunc] + "..."
}

// DefaultHeartbeatPublisher is a no-op publisher for offline/dev.
type DefaultHeartbeatPublisher struct{}

func (p *DefaultHeartbeatPublisher) Publish(ctx context.Context, hb *Heartbeat) error {
	// No-op: in production, this would write to file or other storage
	return nil
}

// HeartbeatPublisher is the interface for publishing heartbeat files.
type HeartbeatPublisher interface {
	Publish(ctx context.Context, hb *Heartbeat) error
}

// HeartbeatStatusFromRunStatus converts RunStatus to HeartbeatStatus.
func heartbeatStatusFromRunStatus(s RunStatus) HeartbeatStatus {
	switch s {
	case RunStatusOK:
		return HeartbeatStatusOK
	case RunStatusPartial:
		return HeartbeatStatusPartial
	case RunStatusFailed:
		return HeartbeatStatusFailed
	default:
		return HeartbeatStatusFailed
	}
}
