package readbudget

import "fmt"

// This file adds the opt-in budget-degradation policy (issue #534,
// DB-PERF-07d): when the read-consumption budget is constrained, the
// pipeline defers non-essential work and, once the allowance is exhausted,
// skips cycles entirely so the last-known-good site is preserved and no
// paid overage is ever enabled.
//
// The decision is a pure function of the policy and a computed Status: it
// performs no I/O, calls no provider API and can never enable paid
// overages or upgrade a plan. Degradation only ever DEFERS or SKIPS work;
// it never disables quarantine, validation or the distributed lease, and
// it never fabricates consumption numbers.

// DefaultDeferFraction is the default consumed-allowance fraction at which
// non-essential work (media preparation, redundant export work) is deferred
// when degradation is enabled. It matches the critical alert threshold: at
// 90% of the pipeline's share the pipeline stops spending on enhancements.
const DefaultDeferFraction = 0.90

// Degradation is the opt-in degradation policy (issue #534). It is inert
// unless both the budget policy and the degradation block are enabled, so
// a deployment without the block behaves exactly as before the ticket.
type Degradation struct {
	// Enabled opts in to degradation. Default false: nothing is ever
	// deferred or skipped without an explicit operator opt-in.
	Enabled bool
	// DeferFraction is the consumed-fraction (in (0, 1]) of the pipeline
	// allowance (Quota - Reserve) at which non-essential work is deferred.
	// It is measured against the allowance, not the quota: a defer trigger
	// tied to the quota would only fire once the allowance was already
	// spent (whenever a reserve exists), leaving no deferral band before
	// the skip. Default DefaultDeferFraction (0.90).
	DeferFraction float64
	// SkipWhenExhausted skips ingest cycles entirely once the remaining
	// allowance is spent (RemainingAllowed <= 0). Default true: the
	// conservative behaviour is to stop spending reads, not to keep going.
	SkipWhenExhausted bool
}

// DefaultDegradation returns the zero-configuration degradation policy:
// disabled, with the documented default defer fraction and the conservative
// skip-when-exhausted behaviour. It is valid whether or not it is enabled.
func DefaultDegradation() Degradation {
	return Degradation{
		Enabled:           false,
		DeferFraction:     DefaultDeferFraction,
		SkipWhenExhausted: true,
	}
}

// Validate reports whether the degradation policy is well-formed. The
// enabled flag, skip behaviour and defer fraction only matter inside an
// enabled budget policy, and the fraction is only meaningful when the
// degradation block is enabled: an inert (disabled) block validates
// regardless of its other fields, exactly like the inert fields of a
// disabled policy. An enabled block requires the defer fraction in
// (0, 1], so a malformed file fails at config load time.
func (d Degradation) Validate() error {
	if !d.Enabled {
		return nil
	}
	if d.DeferFraction <= 0 || d.DeferFraction > 1 {
		return fmt.Errorf("readbudget: degradation defer_fraction must be in (0, 1] (got %v)", d.DeferFraction)
	}
	return nil
}

// Degradation reasons (stable contract values, secret-free).
const (
	// DegradationReasonExhausted: the remaining allowance is spent. The
	// cycle is skipped (when skip_when_exhausted is set).
	DegradationReasonExhausted = "exhausted"
	// DegradationReasonTightBudget: the budget is tight (consumption at or
	// above the defer fraction, or exhaustion projected before reset).
	// Non-essential work is deferred; the cycle still runs.
	DegradationReasonTightBudget = "tight_budget"
	// DegradationReasonTelemetryUnavailable: the usage metric could not be
	// fetched (or carries no rows_read value) and the operator-configured
	// telemetry fallback (issue #535) is defer or skip. Unknown usage is
	// never treated as zero; the decision acts conservatively on the
	// missing data.
	DegradationReasonTelemetryUnavailable = "telemetry_unavailable"
)

// DegradationDecision is the outcome of evaluating the opt-in degradation
// policy against a computed budget status (issue #534).
type DegradationDecision struct {
	// Active reports whether any degradation applies. False when the
	// budget, the degradation policy or the status is disabled: the
	// pipeline then runs at normal cadence with no deferred work.
	Active bool
	// Defer reports that non-essential work (media preparation, redundant
	// export work) should be deferred this cycle. Essential work (fetch,
	// admit, commit, artifact build, honest freshness publication) always
	// runs.
	Defer bool
	// Skip reports that the ingest cycle should be skipped entirely: no
	// fetch, no commit, no publish. The last-known-good site is preserved
	// and the cycle spends no story reads.
	Skip bool
	// Reason is the stable, secret-free explanation: "exhausted",
	// "tight_budget", "telemetry_unavailable", or "" when no degradation
	// applies.
	Reason string
}

// DegradationFor decides the degradation for one cycle from the policy and
// the computed status (issue #534). It is pure: no I/O, no state, no
// provider calls.
//
// Precedence:
//   - A disabled budget policy, a disabled degradation block or a disabled
//     status yields the zero decision (never degrade without opt-in).
//   - An exhausted allowance (RemainingAllowed <= 0) with
//     skip_when_exhausted yields Skip ("exhausted"); this outranks Defer
//     because a skipped cycle defers everything.
//   - Otherwise, consumption at or above the defer fraction OF THE
//     ALLOWANCE, or exhaustion projected before the reset, yields Defer
//     ("tight_budget"). The fraction is measured against the allowance
//     (Quota - Reserve) so a deferral band exists before the skip even
//     when a reserve is configured.
//
// An exhausted allowance WITHOUT skip_when_exhausted falls through to the
// defer branch (an exhausted, still-open window projects exhaustion), so
// the operator can choose "defer, do not skip" — the cycle still ingests
// but spends nothing on non-essential work.
func (p Policy) DegradationFor(st Status) DegradationDecision {
	if !p.Enabled || !st.Enabled || !p.Degradation.Enabled {
		return DegradationDecision{}
	}
	if st.RemainingAllowed <= 0 && p.Degradation.SkipWhenExhausted {
		return DegradationDecision{Active: true, Skip: true, Reason: DegradationReasonExhausted}
	}
	byFraction := p.Degradation.DeferFraction > 0 && st.Allowed > 0 &&
		float64(st.Consumed) >= p.Degradation.DeferFraction*float64(st.Allowed)
	if byFraction || st.ExhaustsBeforeReset {
		return DegradationDecision{Active: true, Defer: true, Reason: DegradationReasonTightBudget}
	}
	return DegradationDecision{}
}
