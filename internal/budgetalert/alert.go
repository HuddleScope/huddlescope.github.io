// Package budgetalert turns read-consumption budget statuses into
// deduplicated operator alerts (issue #533, DB-PERF-07c).
//
// The package consumes the pure computation of internal/readbudget
// (issue #532) and never touches credentials: alert payloads are built
// from budget numbers, times and telemetry metadata only, and the alert
// state persisted between runs holds the same whitelist of fields. Alerts
// fire on threshold escalation (the configured 60/75/90% levels) and on
// predicted exhaustion before the billing-window reset, and are
// deduplicated so repeated runs do not spam operators: a level fires once
// per escalation and the exhaustion alert fires once per window, re-armed
// when the billing window resets.
package budgetalert

import (
	"fmt"
	"strings"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/readbudget"
)

// Kind distinguishes the two alert families.
type Kind int

// The alert families: a threshold-level warning and the urgent
// predicted-exhaustion-before-reset notification.
const (
	KindLevel Kind = iota
	KindExhaustion
)

// String renders the kind for logs.
func (k Kind) String() string {
	switch k {
	case KindLevel:
		return "level"
	case KindExhaustion:
		return "exhaustion"
	default:
		return "unknown"
	}
}

// MetricInfo is the telemetry provenance attached to an alert: where the
// consumption number came from, when it was observed and how much to trust
// it (internal/usage confidence). An empty Source means no snapshot was
// available; the alert then carries budget numbers only.
type MetricInfo struct {
	Source     string
	ObservedAt time.Time
	Confidence string
}

// Alert is one deduplicated notification. Every field is a budget number,
// a time or telemetry provenance: alert payloads never carry credentials or
// any other secret (the JSON payload is a fixed whitelist — see Payload).
type Alert struct {
	Kind        Kind
	Level       readbudget.Level
	Message     string
	EvaluatedAt time.Time
	// Budget numbers at evaluation time.
	Consumed         int64
	Quota            int64
	RemainingAllowed int64
	UsedFraction     float64
	BurnPerDay       float64
	Projection       int64
	// Exhaustion projection (zero time when none).
	ProjectedExhaustion time.Time
	WindowStart         time.Time
	WindowEnd           time.Time // the reset instant
	// Telemetry provenance (empty when no snapshot was available).
	Metric MetricInfo
}

// Payload is the JSON-serialisable form of an alert: a fixed field
// whitelist of budget numbers, times and telemetry provenance. It exists so
// logs and any downstream consumer can serialise an alert without ever
// reaching for credentials, and so the whitelist is testable.
type Payload struct {
	Kind                string  `json:"kind"`
	Level               string  `json:"level"`
	Message             string  `json:"message"`
	EvaluatedAt         string  `json:"evaluated_at"`
	Consumed            int64   `json:"consumed"`
	Quota               int64   `json:"quota"`
	RemainingAllowed    int64   `json:"remaining_allowed"`
	UsedFraction        float64 `json:"used_fraction"`
	BurnPerDay          float64 `json:"burn_per_day"`
	Projection          int64   `json:"projection"`
	ProjectedExhaustion string  `json:"projected_exhaustion,omitempty"`
	WindowStart         string  `json:"window_start"`
	WindowEnd           string  `json:"window_end"`
	MetricSource        string  `json:"metric_source,omitempty"`
	MetricObservedAt    string  `json:"metric_observed_at,omitempty"`
	MetricConfidence    string  `json:"metric_confidence,omitempty"`
}

// Payload converts the alert to its fixed-whitelist JSON form.
func (a Alert) Payload() Payload {
	p := Payload{
		Kind:             a.Kind.String(),
		Level:            a.Level.String(),
		Message:          a.Message,
		EvaluatedAt:      a.EvaluatedAt.UTC().Format(time.RFC3339),
		Consumed:         a.Consumed,
		Quota:            a.Quota,
		RemainingAllowed: a.RemainingAllowed,
		UsedFraction:     a.UsedFraction,
		BurnPerDay:       a.BurnPerDay,
		Projection:       a.Projection,
		WindowStart:      a.WindowStart.UTC().Format(time.RFC3339),
		WindowEnd:        a.WindowEnd.UTC().Format(time.RFC3339),
		MetricSource:     a.Metric.Source,
	}
	if !a.ProjectedExhaustion.IsZero() {
		p.ProjectedExhaustion = a.ProjectedExhaustion.UTC().Format(time.RFC3339)
	}
	if !a.Metric.ObservedAt.IsZero() {
		p.MetricObservedAt = a.Metric.ObservedAt.UTC().Format(time.RFC3339)
		p.MetricConfidence = a.Metric.Confidence
	}
	return p
}

// String renders the alert as one log line.
func (a Alert) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "budget alert [%s/%s]: %s", a.Kind, a.Level, a.Message)
	if a.Metric.Source != "" {
		fmt.Fprintf(&b, " (metric %s observed %s, confidence %s)",
			a.Metric.Source, a.Metric.ObservedAt.UTC().Format(time.RFC3339), a.Metric.Confidence)
	}
	return b.String()
}

// levelAlert builds the threshold alert for a status at the given level.
func levelAlert(status readbudget.Status, metric MetricInfo) Alert {
	a := baseAlert(KindLevel, status, metric)
	a.Level = status.Level
	a.Message = fmt.Sprintf("read-consumption budget at %s: %.1f%% of quota consumed (%s of %s reads); %s allowance remaining",
		status.Level, status.UsedFraction*100, formatReads(status.Consumed), formatReads(status.Quota), formatReads(status.RemainingAllowed))
	return a
}

// exhaustionAlert builds the urgent predicted-exhaustion notification.
func exhaustionAlert(status readbudget.Status, metric MetricInfo) Alert {
	a := baseAlert(KindExhaustion, status, metric)
	a.Level = status.Level
	if status.RemainingAllowed <= 0 {
		a.Message = fmt.Sprintf("URGENT read-consumption budget exhausted: %s of %s reads consumed; allowance %s, reserve %s; window resets %s",
			formatReads(status.Consumed), formatReads(status.Quota), formatReads(status.RemainingAllowed),
			formatReads(status.Reserve), status.Window.End.UTC().Format(time.RFC3339))
		return a
	}
	a.Message = fmt.Sprintf("URGENT read-consumption budget predicted to exhaust before reset: %s allowance remaining at %.0f reads/day; projected exhaustion %s; window resets %s",
		formatReads(status.RemainingAllowed), status.BurnPerDay,
		status.ProjectedExhaustion.UTC().Format(time.RFC3339), status.Window.End.UTC().Format(time.RFC3339))
	return a
}

func baseAlert(kind Kind, status readbudget.Status, metric MetricInfo) Alert {
	return Alert{
		Kind:                kind,
		EvaluatedAt:         status.EvaluatedAt,
		Consumed:            status.Consumed,
		Quota:               status.Quota,
		RemainingAllowed:    status.RemainingAllowed,
		UsedFraction:        status.UsedFraction,
		BurnPerDay:          status.BurnPerDay,
		Projection:          status.Projection,
		ProjectedExhaustion: status.ProjectedExhaustion,
		WindowStart:         status.Window.Start,
		WindowEnd:           status.Window.End,
		Metric:              metric,
	}
}

// formatReads renders a read count compactly for alert messages.
func formatReads(n int64) string {
	abs := n
	if abs < 0 {
		abs = -abs
	}
	sign := ""
	if n < 0 {
		sign = "-"
	}
	switch {
	case abs >= 1_000_000_000:
		return fmt.Sprintf("%s%.2fB", sign, float64(abs)/1_000_000_000)
	case abs >= 1_000_000:
		return fmt.Sprintf("%s%.2fM", sign, float64(abs)/1_000_000)
	case abs >= 1_000:
		return fmt.Sprintf("%s%.1fK", sign, float64(abs)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}
