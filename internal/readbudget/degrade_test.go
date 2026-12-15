package readbudget

import (
	"testing"
	"time"
)

// degradeTestPolicy builds a valid enabled policy with degradation enabled
// (issue #534): 100M quota, 10M reserve (90M allowed), December 2026
// window, defer at 90% of the quota.
func degradeTestPolicy() Policy {
	p := DefaultPolicy()
	p.Enabled = true
	p.Quota = 100_000_000
	p.TargetPerDay = 3_333_333
	p.Reserve = 10_000_000
	p.WindowStart = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	p.WindowEnd = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	p.Degradation = Degradation{Enabled: true, DeferFraction: 0.90, SkipWhenExhausted: true}
	return p
}

// degradeStatus evaluates a status at the given consumption under a burn.
func degradeStatus(t *testing.T, p Policy, now time.Time, total int64, burnPerDay float64) Status {
	t.Helper()
	st, err := Evaluate(p, now, Consumption{TotalReads: total}, Burn{PerDay: burnPerDay})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// TestDefaultDegradation: the zero-configuration degradation policy is
// disabled with the documented defaults (issue #534 AC-1: opt-in).
func TestDefaultDegradation(t *testing.T) {
	d := DefaultDegradation()
	if d.Enabled {
		t.Error("degradation must default to disabled (opt-in)")
	}
	if d.DeferFraction != DefaultDeferFraction {
		t.Errorf("defer fraction = %v, want %v", d.DeferFraction, DefaultDeferFraction)
	}
	if !d.SkipWhenExhausted {
		t.Error("skip_when_exhausted must default to true (conservative)")
	}
	if err := d.Validate(); err != nil {
		t.Errorf("default degradation must validate: %v", err)
	}
	if got := DefaultPolicy().Degradation; got != DefaultDegradation() {
		t.Errorf("DefaultPolicy must carry the default degradation: %+v", got)
	}
}

// TestDegradationValidate: the defer fraction must be in (0, 1].
func TestDegradationValidate(t *testing.T) {
	for _, bad := range []float64{0, -0.1, 1.5} {
		d := Degradation{Enabled: true, DeferFraction: bad, SkipWhenExhausted: true}
		if err := d.Validate(); err == nil {
			t.Errorf("defer_fraction %v must be rejected", bad)
		}
	}
	for _, good := range []float64{0.01, 0.9, 1.0} {
		d := Degradation{Enabled: true, DeferFraction: good, SkipWhenExhausted: true}
		if err := d.Validate(); err != nil {
			t.Errorf("defer_fraction %v must validate: %v", good, err)
		}
	}
}

// TestPolicyValidateDegradationFraction: an enabled policy with a malformed
// degradation fraction fails validation at config load time.
func TestPolicyValidateDegradationFraction(t *testing.T) {
	p := degradeTestPolicy()
	p.Degradation.DeferFraction = 2
	if err := p.Validate(); err == nil {
		t.Error("enabled policy with defer_fraction 2 must fail validation")
	}
	p.Degradation.DeferFraction = 0.90
	if err := p.Validate(); err != nil {
		t.Errorf("valid degradation policy must validate: %v", err)
	}
	// A disabled policy is always valid (its fields are inert).
	p.Enabled = false
	if err := p.Validate(); err != nil {
		t.Errorf("disabled policy must stay valid: %v", err)
	}
}

// TestDegradationForExhaustedSkips: an exhausted allowance with
// skip_when_exhausted yields Skip ("exhausted"), which outranks Defer
// (issue #534 AC-1/AC-2).
func TestDegradationForExhaustedSkips(t *testing.T) {
	p := degradeTestPolicy()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	// 95M consumed of a 90M allowance: RemainingAllowed = -5M.
	st := degradeStatus(t, p, now, 95_000_000, 0)
	d := p.DegradationFor(st)
	if !d.Active || !d.Skip || d.Defer {
		t.Errorf("exhausted allowance must skip: %+v", d)
	}
	if d.Reason != DegradationReasonExhausted {
		t.Errorf("reason = %q, want %q", d.Reason, DegradationReasonExhausted)
	}
}

// TestDegradationForExhaustedWithoutSkipDefers: an exhausted allowance
// WITHOUT skip_when_exhausted falls through to Defer ("tight_budget") —
// the operator can choose "defer, do not skip".
func TestDegradationForExhaustedWithoutSkipDefers(t *testing.T) {
	p := degradeTestPolicy()
	p.Degradation.SkipWhenExhausted = false
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	st := degradeStatus(t, p, now, 95_000_000, 0)
	d := p.DegradationFor(st)
	if !d.Active || !d.Defer || d.Skip {
		t.Errorf("exhausted allowance without skip must defer: %+v", d)
	}
	if d.Reason != DegradationReasonTightBudget {
		t.Errorf("reason = %q, want %q", d.Reason, DegradationReasonTightBudget)
	}
}

// TestDegradationForTightBudgetDefers: consumption at or above the defer
// fraction OF THE ALLOWANCE (0.90 x 90M = 81M), or exhaustion projected
// before the reset, yields Defer.
func TestDegradationForTightBudgetDefers(t *testing.T) {
	p := degradeTestPolicy()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	// 85M consumed of a 90M allowance: at/above 0.90 of the allowance,
	// still 5M of headroom (not exhausted) -> defer, do not skip.
	st := degradeStatus(t, p, now, 85_000_000, 0)
	if d := p.DegradationFor(st); !d.Active || !d.Defer || d.Skip || d.Reason != DegradationReasonTightBudget {
		t.Errorf("85M consumed (>= 0.90 of the 90M allowance) must defer: %+v", d)
	}

	// Exactly at the defer fraction defers too (>= semantics).
	st = degradeStatus(t, p, now, 81_000_000, 0)
	if d := p.DegradationFor(st); !d.Defer {
		t.Errorf("exactly at the defer fraction must defer: %+v", d)
	}

	// Below the fraction but projected to exhaust before the reset defers.
	st = degradeStatus(t, p, now, 50_000_000, 5_000_000) // 5M/day leaves 40M -> 8 days < 12 days left
	if !st.ExhaustsBeforeReset {
		t.Fatal("test setup: expected projected exhaustion")
	}
	if d := p.DegradationFor(st); !d.Active || !d.Defer || d.Reason != DegradationReasonTightBudget {
		t.Errorf("projected exhaustion must defer: %+v", d)
	}
}

// TestDegradationForDeferBandPrecedesSkip: the defer fraction is measured
// against the allowance, so a deferral band exists even when a reserve is
// configured (a quota-based trigger would only fire at 100% allowance).
func TestDegradationForDeferBandPrecedesSkip(t *testing.T) {
	p := degradeTestPolicy() // quota 100M, reserve 10M, allowance 90M
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	// 81M..89M consumed: within the allowance, above the defer band.
	for _, consumed := range []int64{81_000_000, 85_000_000, 89_999_999} {
		st := degradeStatus(t, p, now, consumed, 0)
		if d := p.DegradationFor(st); !d.Defer || d.Skip {
			t.Errorf("consumed %d must defer within the allowance band: %+v", consumed, d)
		}
	}
	// 90M consumed: the allowance is exactly spent -> exhausted -> skip.
	st := degradeStatus(t, p, now, 90_000_000, 0)
	if d := p.DegradationFor(st); !d.Skip {
		t.Errorf("consumed == allowance must skip: %+v", d)
	}
}

// TestDegradationForHealthyNoDegradation: a healthy budget yields the zero
// decision — normal cadence, no deferred work (issue #534 AC-4).
func TestDegradationForHealthyNoDegradation(t *testing.T) {
	p := degradeTestPolicy()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	// 10M consumed (11% of the allowance), 1M/day burn -> projection 22M,
	// exhaustion in 80 days: well past the reset.
	st := degradeStatus(t, p, now, 10_000_000, 1_000_000)
	if d := p.DegradationFor(st); d.Active || d.Defer || d.Skip || d.Reason != "" {
		t.Errorf("healthy budget must not degrade: %+v", d)
	}
}

// TestDegradationForInert: degradation is inert without the opt-in — a
// disabled policy, a disabled degradation block or a disabled status all
// yield the zero decision, even when the allowance is exhausted (issue
// #534 AC-1/AC-5: nothing is ever deferred or skipped without opt-in, and
// the decision can never enable overages).
func TestDegradationForInert(t *testing.T) {
	p := degradeTestPolicy()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	st := degradeStatus(t, p, now, 95_000_000, 0) // exhausted

	// Degradation block disabled: inert.
	noDegradation := p
	noDegradation.Degradation.Enabled = false
	if d := noDegradation.DegradationFor(st); d.Active || d.Defer || d.Skip {
		t.Errorf("disabled degradation block must be inert: %+v", d)
	}

	// Budget policy disabled: inert (and the status would be disabled too).
	noPolicy := p
	noPolicy.Enabled = false
	zeroStatus, err := Evaluate(noPolicy, now, Consumption{}, Burn{})
	if err != nil {
		t.Fatal(err)
	}
	if d := noPolicy.DegradationFor(zeroStatus); d.Active || d.Defer || d.Skip {
		t.Errorf("disabled policy must be inert: %+v", d)
	}

	// Disabled status: inert even under an enabled policy.
	if d := p.DegradationFor(Status{Enabled: false}); d.Active || d.Defer || d.Skip {
		t.Errorf("disabled status must be inert: %+v", d)
	}
}

// TestDegradationForIsPure: the decision is a pure function of the policy
// and the status — repeated calls agree and never panic on edge statuses
// (issue #534 AC-5: no code path can enable paid overages or upgrade a
// plan; the decision performs no I/O).
func TestDegradationForIsPure(t *testing.T) {
	p := degradeTestPolicy()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	st := degradeStatus(t, p, now, 95_000_000, 0)
	first := p.DegradationFor(st)
	second := p.DegradationFor(st)
	if first != second {
		t.Errorf("decision must be deterministic: %+v vs %+v", first, second)
	}
	// Edge statuses must not panic.
	for _, edge := range []Status{
		{},
		{Enabled: true, RemainingAllowed: 0},
		{Enabled: true, RemainingAllowed: -1, ExhaustsBeforeReset: true},
		{Enabled: true, UsedFraction: 1, ExhaustsBeforeReset: true},
	} {
		_ = p.DegradationFor(edge)
	}
}
