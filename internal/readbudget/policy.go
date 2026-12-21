// Package readbudget computes HuddleScope's read-consumption budgets from
// the configured quota, targets, safety reserve, cadence and alert
// thresholds (issue #532, DB-PERF-07b).
//
// The package is a pure computation engine: it never calls Turso, the
// platform API or any network service. Billing-window consumption arrives as
// values (typically extracted from internal/usage snapshots, issue #531),
// the remaining time always derives from the configured billing window and
// the caller's clock, and no reset date is ever hardcoded — the window is
// an operator input, so a provider reset change is a config change, not a
// code change.
package readbudget

import (
	"fmt"
	"time"
)

// Default values for a budget policy. The defaults keep the policy disabled
// until an operator opts in: no quota, target or window is invented, and
// loading a configuration without conf/read-budget.yaml therefore changes
// no behaviour.
const (
	// DefaultCadence is the nominal interval between pipeline cycles that
	// the budget math assumes (48 cycles per day).
	DefaultCadence = 30 * time.Minute
	// DefaultRollingWindow is the span the rolling burn rate averages over.
	DefaultRollingWindow = 24 * time.Hour
	// DefaultWarnFraction, DefaultDangerFraction and DefaultCriticalFraction
	// are the proposed alert thresholds: 60%, 75% and 90% of the quota.
	DefaultWarnFraction     = 0.60
	DefaultDangerFraction   = 0.75
	DefaultCriticalFraction = 0.90
)

// Policy is the configurable read-consumption budget (issue #532).
//
// Every field is an operator input; nothing here encodes a provider limit.
// The documented planning targets (a temporary ceiling of 2M billed reads
// per day and a long-term ceiling of 100M reads per 30-day month, roughly
// 3.33M per day and 69,444 per nominal 30-minute cycle) live in the
// configuration and in docs/db-perf-07b-read-consumption-budgets.md, not in
// this package.
type Policy struct {
	// Enabled turns budget evaluation on. A disabled policy evaluates to an
	// empty status, so downstream consumers can no-op safely.
	Enabled bool
	// Quota is the billed row-reads allowed inside the billing window
	// (all consumers combined). It must be positive when enabled.
	Quota int64
	// TargetPerDay is the row-reads-per-day target the pipeline steers
	// towards. It may be zero (no daily target); it is a planning input,
	// not a provider limit.
	TargetPerDay int64
	// Reserve is the safety reserve held back from the pipeline for other
	// consumers of the quota (dashboards, ad-hoc queries, future
	// services). The pipeline's share is Quota - Reserve. It must be in
	// [0, Quota] when enabled.
	Reserve int64
	// Cadence is the nominal interval between pipeline cycles. It must be
	// positive when enabled.
	Cadence time.Duration
	// RollingWindow is the span the rolling burn rate averages over. It
	// must be positive when enabled.
	RollingWindow time.Duration
	// WarnFraction, DangerFraction and CriticalFraction are alert
	// thresholds expressed as fractions of the quota. Each must be in
	// (0, 1] and the three must be non-decreasing when enabled.
	WarnFraction     float64
	DangerFraction   float64
	CriticalFraction float64
	// WindowStart and WindowEnd delimit the billing window the quota
	// applies to, as UTC instants; the window is half-open [Start, End).
	// End is the reset instant. Both must be set, with Start before End,
	// when enabled. The window is never derived from a hardcoded date.
	WindowStart time.Time
	WindowEnd   time.Time
	// Degradation is the opt-in degradation policy (issue #534, DB-PERF-
	// 07d): when enabled together with the budget, constrained cycles
	// defer non-essential work and exhausted cycles skip entirely. It is
	// inert unless Enabled is set, so a policy without the block behaves
	// exactly as before the ticket.
	Degradation Degradation
	// Telemetry is the operator-defined telemetry resilience policy (issue
	// #535, DB-PERF-07e): bounded retries for failed or stale usage
	// fetches, the staleness horizon, and the fallback applied while the
	// usage metric is unavailable. It is inert unless Enabled is set, so a
	// policy without the block behaves exactly as before the ticket.
	Telemetry Telemetry
	// AppProxy is the opt-in application-proxy usage source (parent issue
	// #431): when no operator-provided usage file is configured, the
	// budget may be driven by the application's own consumption counters
	// instead of staying blind. The proxy is an estimate, never a
	// provider-billed count. It is inert unless Enabled is set.
	AppProxy AppProxy
}

// DefaultPolicy returns the zero-configuration policy: disabled, with the
// documented default cadence, rolling window and alert thresholds. It is
// valid whether or not it is enabled.
func DefaultPolicy() Policy {
	return Policy{
		Enabled:          false,
		Quota:            0,
		TargetPerDay:     0,
		Reserve:          0,
		Cadence:          DefaultCadence,
		RollingWindow:    DefaultRollingWindow,
		WarnFraction:     DefaultWarnFraction,
		DangerFraction:   DefaultDangerFraction,
		CriticalFraction: DefaultCriticalFraction,
		Degradation:      DefaultDegradation(),
		Telemetry:        DefaultTelemetry(),
		AppProxy:         DefaultAppProxy(),
	}
}

// Validate reports whether the policy can be evaluated. A disabled policy is
// always valid (its other fields are inert). An enabled policy requires a
// positive quota, a reserve within [0, Quota], a non-negative daily target,
// positive cadence and rolling window, alert thresholds in (0, 1] that are
// non-decreasing, and a well-formed billing window.
func (p Policy) Validate() error {
	if !p.Enabled {
		return nil
	}
	if p.Quota <= 0 {
		return fmt.Errorf("readbudget: quota must be positive when enabled (got %d)", p.Quota)
	}
	if p.Reserve < 0 {
		return fmt.Errorf("readbudget: reserve must not be negative (got %d)", p.Reserve)
	}
	if p.Reserve > p.Quota {
		return fmt.Errorf("readbudget: reserve %d exceeds quota %d", p.Reserve, p.Quota)
	}
	if p.TargetPerDay < 0 {
		return fmt.Errorf("readbudget: target_per_day must not be negative (got %d)", p.TargetPerDay)
	}
	if p.Cadence <= 0 {
		return fmt.Errorf("readbudget: cadence must be positive (got %s)", p.Cadence)
	}
	if p.RollingWindow <= 0 {
		return fmt.Errorf("readbudget: rolling_window must be positive (got %s)", p.RollingWindow)
	}
	for _, tf := range []struct {
		name  string
		value float64
	}{
		{"warn_fraction", p.WarnFraction},
		{"danger_fraction", p.DangerFraction},
		{"critical_fraction", p.CriticalFraction},
	} {
		if tf.value <= 0 || tf.value > 1 {
			return fmt.Errorf("readbudget: %s must be in (0, 1] (got %v)", tf.name, tf.value)
		}
	}
	if p.WarnFraction > p.DangerFraction || p.DangerFraction > p.CriticalFraction {
		return fmt.Errorf("readbudget: alert thresholds must be non-decreasing (warn %v, danger %v, critical %v)",
			p.WarnFraction, p.DangerFraction, p.CriticalFraction)
	}
	if p.WindowStart.IsZero() || p.WindowEnd.IsZero() {
		return fmt.Errorf("readbudget: billing window requires both window_start and window_end")
	}
	if !p.WindowStart.UTC().Before(p.WindowEnd.UTC()) {
		return fmt.Errorf("readbudget: window_start %s must be before window_end %s",
			p.WindowStart.UTC().Format(time.RFC3339), p.WindowEnd.UTC().Format(time.RFC3339))
	}
	if err := p.Degradation.Validate(); err != nil {
		return err
	}
	if err := p.Telemetry.Validate(); err != nil {
		return err
	}
	return nil
}

// Window returns the policy's billing window normalised to UTC, and whether
// the policy has one at all.
func (p Policy) Window() (Window, bool) {
	if p.WindowStart.IsZero() || p.WindowEnd.IsZero() {
		return Window{}, false
	}
	return Window{Start: p.WindowStart.UTC(), End: p.WindowEnd.UTC()}, true
}

// CycleAllowance is the billed row-reads one nominal pipeline cycle may
// consume to hold the daily target: TargetPerDay scaled by the cadence
// fraction of a day, truncated towards zero. With the documented long-term
// target of 3,333,333 reads/day and the default 30-minute cadence the
// allowance is 69,444 reads per cycle. It returns 0 when no daily target or
// cadence is configured.
func (p Policy) CycleAllowance() int64 {
	if p.TargetPerDay <= 0 || p.Cadence <= 0 {
		return 0
	}
	perDay := float64(p.TargetPerDay) * (p.Cadence.Hours() / 24)
	return int64(perDay)
}

// Allowed is the row-reads share of the quota available to the pipeline:
// Quota - Reserve.
func (p Policy) Allowed() int64 {
	return p.Quota - p.Reserve
}
