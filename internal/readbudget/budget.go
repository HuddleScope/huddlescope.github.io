package readbudget

import (
	"fmt"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/usage"
)

// Consumption is the billed consumption observed inside the billing window
// so far (issue #532). TotalReads counts every consumer of the quota;
// PipelineReads is the subset attributable to the HuddleScope pipeline, so
// OtherConsumed (derived) is what dashboards, ad-hoc queries and future
// services have burned.
type Consumption struct {
	TotalReads    int64
	PipelineReads int64
}

// Level is the alert level of the budget state, derived by comparing the
// consumed fraction of the quota against the policy's thresholds.
type Level int

// The alert levels, from benign to urgent.
const (
	LevelOK Level = iota
	LevelWarn
	LevelDanger
	LevelCritical
)

// String renders the level for logs and alerts.
func (l Level) String() string {
	switch l {
	case LevelOK:
		return "ok"
	case LevelWarn:
		return "warn"
	case LevelDanger:
		return "danger"
	case LevelCritical:
		return "critical"
	default:
		return "unknown"
	}
}

// Level returns the alert level for a consumed fraction of the quota under
// the policy's thresholds. Fractions at or above the critical threshold are
// critical, then danger, then warn; anything below the warn threshold is
// ok.
func (p Policy) Level(consumedFraction float64) Level {
	switch {
	case consumedFraction >= p.CriticalFraction:
		return LevelCritical
	case consumedFraction >= p.DangerFraction:
		return LevelDanger
	case consumedFraction >= p.WarnFraction:
		return LevelWarn
	default:
		return LevelOK
	}
}

// Status is the computed budget state at an instant (issue #532). It
// records the UTC billing window and reset time, the remaining allowance,
// the rolling burn, the projection to the reset instant, the predicted
// exhaustion time and the other-consumer accounting, so downstream tickets
// (#533 exposure/alerting, #534 degradation, #535 resilience) can consume
// it without recomputing anything.
type Status struct {
	// Enabled mirrors the policy; a disabled policy yields a zero status
	// with Enabled false.
	Enabled bool
	// EvaluatedAt is the instant the status was computed, in UTC.
	EvaluatedAt time.Time
	// Window is the UTC billing window; End is the reset instant.
	Window Window
	// Quota, Reserve and Allowed are the policy's inputs; Allowed is
	// Quota - Reserve, the pipeline's share.
	Quota   int64
	Reserve int64
	Allowed int64
	// Consumed, PipelineConsumed and OtherConsumed are the window-to-date
	// billed reads; OtherConsumed is Consumed - PipelineConsumed.
	Consumed         int64
	PipelineConsumed int64
	OtherConsumed    int64
	// RemainingAllowed is Allowed - Consumed. It goes negative when other
	// consumers exhaust the reserve: the pipeline is over its share but the
	// quota itself is not necessarily spent.
	RemainingAllowed int64
	// RemainingTime is the time left until the reset instant, clamped to
	// zero once the window is over.
	RemainingTime time.Duration
	// Burn is the rolling burn snapshot at EvaluatedAt.
	Burn Burn
	// BurnPerDay is Burn.PerDay: the rolling per-day rate across all
	// consumers.
	BurnPerDay float64
	// Projection is the predicted total window consumption at the reset
	// instant if the rolling burn persists: Consumed + BurnPerDay scaled
	// by RemainingTime. With zero remaining time or no burn it equals
	// Consumed.
	Projection int64
	// ExhaustsBeforeReset reports whether the budget (allowance included)
	// is projected to run out before the reset instant, or has already run
	// out while the window is still open.
	ExhaustsBeforeReset bool
	// ProjectedExhaustion is the predicted instant the allowance is
	// exhausted. It is the evaluation instant when the allowance is
	// already spent, and the zero time when no exhaustion is projected
	// (no burn, or exhaustion projected after the reset).
	ProjectedExhaustion time.Time
	// UsedFraction is Consumed / Quota, the fraction the alert thresholds
	// compare against.
	UsedFraction float64
	// Level is the alert level for UsedFraction.
	Level Level
}

// Evaluate computes the budget status at now under the policy. burn is the
// rolling burn snapshot (typically Tracker.Burn(now)); consumption is the
// window-to-date billed reads.
//
// The math derives everything from actual remaining time: the projection
// extends the rolling burn across Window.Remaining(now), and the predicted
// exhaustion is the instant the remaining allowance is consumed at that
// rate. No reset date is hardcoded anywhere — the window comes from the
// policy, and a provider reset change is a configuration change.
//
// A disabled policy yields a zero status with Enabled false and no error.
// Errors: an enabled policy with an invalid billing window, negative
// consumption totals, or PipelineReads above TotalReads.
func Evaluate(p Policy, now time.Time, consumption Consumption, burn Burn) (Status, error) {
	if !p.Enabled {
		return Status{Enabled: false, EvaluatedAt: now.UTC()}, nil
	}
	window, ok := p.Window()
	if !ok || !window.IsValid() {
		return Status{}, fmt.Errorf("readbudget: enabled policy requires a valid billing window")
	}
	if consumption.TotalReads < 0 || consumption.PipelineReads < 0 {
		return Status{}, fmt.Errorf("readbudget: consumption totals must not be negative (total %d, pipeline %d)",
			consumption.TotalReads, consumption.PipelineReads)
	}
	if consumption.PipelineReads > consumption.TotalReads {
		return Status{}, fmt.Errorf("readbudget: pipeline reads %d exceed total reads %d",
			consumption.PipelineReads, consumption.TotalReads)
	}

	allowed := p.Allowed()
	remainingAllowed := allowed - consumption.TotalReads
	remainingTime := window.Remaining(now)
	usedFraction := float64(consumption.TotalReads) / float64(p.Quota)

	st := Status{
		Enabled:          true,
		EvaluatedAt:      now.UTC(),
		Window:           window,
		Quota:            p.Quota,
		Reserve:          p.Reserve,
		Allowed:          allowed,
		Consumed:         consumption.TotalReads,
		PipelineConsumed: consumption.PipelineReads,
		OtherConsumed:    consumption.TotalReads - consumption.PipelineReads,
		RemainingAllowed: remainingAllowed,
		RemainingTime:    remainingTime,
		Burn:             burn,
		BurnPerDay:       burn.PerDay,
		Projection:       consumption.TotalReads,
		UsedFraction:     usedFraction,
		Level:            p.Level(usedFraction),
	}

	exhausted := remainingAllowed <= 0
	if remainingTime > 0 && burn.PerDay > 0 {
		// Project the window consumption to the reset instant: the rolling
		// burn extended across the actual remaining time.
		st.Projection = consumption.TotalReads + int64(burn.PerDay*remainingTime.Hours()/24)
	}
	switch {
	case exhausted:
		// The allowance (including the reserve) is already spent. Record
		// the evaluation instant as the exhaustion; it counts as
		// "before reset" only while the window is still open.
		st.ProjectedExhaustion = now.UTC()
		st.ExhaustsBeforeReset = now.Before(window.End)
	case burn.PerDay <= 0:
		// No observed burn: nothing exhausts on its own before the reset.
	case remainingTime > 0:
		// Project the remaining allowance against the rolling burn: the
		// exhaustion instant is RemainingAllowed / BurnPerDay from now.
		exhaustIn := time.Duration(float64(remainingAllowed) / burn.PerDay * 24 * float64(time.Hour))
		at := now.Add(exhaustIn)
		if at.Before(window.End) {
			st.ExhaustsBeforeReset = true
			st.ProjectedExhaustion = at.UTC()
		}
	default:
		// Zero remaining time: the window is over; the projection stays at
		// the observed consumption and no further exhaustion is predicted.
	}
	return st, nil
}

// ReadsFromSnapshot extracts the billed row-read count from a usage
// snapshot (issue #531, internal/usage) for budget accounting. It returns
// the rows_read value together with its confidence, so downstream consumers
// can distinguish observed, estimated and stale telemetry instead of
// conflating them. ok is false when the snapshot carries no rows_read
// metric.
func ReadsFromSnapshot(snap usage.Snapshot) (reads int64, confidence usage.Confidence, ok bool) {
	m, found := snap.Metric(usage.MetricRowsRead)
	if !found {
		return 0, usage.ConfidenceUnavailable, false
	}
	return m.Value, m.Confidence, true
}
