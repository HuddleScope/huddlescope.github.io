package readbudget

import (
	"testing"
	"time"
)

// enabledPolicy returns a valid enabled policy for tests: a 30-day window
// starting 2026-12-01T00:00:00Z, a 100M quota, a 10M reserve, the documented
// long-term target and the default cadence/thresholds.
func enabledPolicy() Policy {
	return Policy{
		Enabled:          true,
		Quota:            100_000_000,
		TargetPerDay:     3_333_333,
		Reserve:          10_000_000,
		Cadence:          DefaultCadence,
		RollingWindow:    DefaultRollingWindow,
		WarnFraction:     DefaultWarnFraction,
		DangerFraction:   DefaultDangerFraction,
		CriticalFraction: DefaultCriticalFraction,
		WindowStart:      time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		WindowEnd:        time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
	}
}

func TestDefaultPolicyIsValidAndDisabled(t *testing.T) {
	p := DefaultPolicy()
	if err := p.Validate(); err != nil {
		t.Fatalf("DefaultPolicy must validate: %v", err)
	}
	if p.Enabled {
		t.Error("DefaultPolicy must be disabled until an operator opts in")
	}
	if p.Quota != 0 || p.TargetPerDay != 0 || p.Reserve != 0 {
		t.Errorf("DefaultPolicy must not invent quota/target/reserve: %+v", p)
	}
	if p.Cadence != 30*time.Minute || p.RollingWindow != 24*time.Hour {
		t.Errorf("unexpected defaults: cadence=%s rolling=%s", p.Cadence, p.RollingWindow)
	}
	if p.WarnFraction != 0.60 || p.DangerFraction != 0.75 || p.CriticalFraction != 0.90 {
		t.Errorf("unexpected default thresholds: %v/%v/%v", p.WarnFraction, p.DangerFraction, p.CriticalFraction)
	}
}

func TestPolicyValidateRejectsInvalidEnabledPolicies(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Policy)
	}{
		{"zero quota", func(p *Policy) { p.Quota = 0 }},
		{"negative quota", func(p *Policy) { p.Quota = -1 }},
		{"negative reserve", func(p *Policy) { p.Reserve = -1 }},
		{"reserve above quota", func(p *Policy) { p.Reserve = p.Quota + 1 }},
		{"negative target", func(p *Policy) { p.TargetPerDay = -1 }},
		{"zero cadence", func(p *Policy) { p.Cadence = 0 }},
		{"negative cadence", func(p *Policy) { p.Cadence = -time.Minute }},
		{"zero rolling window", func(p *Policy) { p.RollingWindow = 0 }},
		{"warn fraction zero", func(p *Policy) { p.WarnFraction = 0 }},
		{"warn fraction above one", func(p *Policy) { p.WarnFraction = 1.5 }},
		{"critical fraction zero", func(p *Policy) { p.CriticalFraction = 0 }},
		{"critical fraction above one", func(p *Policy) { p.CriticalFraction = 2 }},
		{"warn above danger", func(p *Policy) { p.WarnFraction = 0.8 }},
		{"danger above critical", func(p *Policy) { p.DangerFraction = 0.95 }},
		{"missing window start", func(p *Policy) { p.WindowStart = time.Time{} }},
		{"missing window end", func(p *Policy) { p.WindowEnd = time.Time{} }},
		{"window start not before end", func(p *Policy) {
			p.WindowStart, p.WindowEnd = p.WindowEnd, p.WindowStart
		}},
		{"window start equals end", func(p *Policy) { p.WindowEnd = p.WindowStart }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := enabledPolicy()
			tc.mutate(&p)
			if err := p.Validate(); err == nil {
				t.Errorf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestPolicyValidateAcceptsEdgeValues(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Policy)
	}{
		{"reserve equals quota", func(p *Policy) { p.Reserve = p.Quota }},
		{"zero reserve", func(p *Policy) { p.Reserve = 0 }},
		{"zero target", func(p *Policy) { p.TargetPerDay = 0 }},
		{"equal thresholds", func(p *Policy) {
			p.WarnFraction, p.DangerFraction, p.CriticalFraction = 0.5, 0.5, 0.5
		}},
		{"thresholds at one", func(p *Policy) {
			p.WarnFraction, p.DangerFraction, p.CriticalFraction = 1, 1, 1
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := enabledPolicy()
			tc.mutate(&p)
			if err := p.Validate(); err != nil {
				t.Errorf("expected %s to validate: %v", tc.name, err)
			}
		})
	}
}

func TestPolicyValidateSkipsChecksWhenDisabled(t *testing.T) {
	p := Policy{Enabled: false} // everything zero, including the window
	if err := p.Validate(); err != nil {
		t.Errorf("disabled policy must be valid regardless of other fields: %v", err)
	}
}

func TestPolicyWindowNormalizesToUTC(t *testing.T) {
	loc := time.FixedZone("plus-two", 2*60*60)
	p := enabledPolicy()
	p.WindowStart = p.WindowStart.In(loc)
	p.WindowEnd = p.WindowEnd.In(loc)
	w, ok := p.Window()
	if !ok {
		t.Fatal("expected a window")
	}
	if w.Start.Location() != time.UTC || w.End.Location() != time.UTC {
		t.Errorf("window must be normalized to UTC, got %s / %s", w.Start.Location(), w.End.Location())
	}
	if !w.Start.Equal(enabledPolicy().WindowStart) || !w.End.Equal(enabledPolicy().WindowEnd) {
		t.Errorf("UTC normalization changed the instants: %v / %v", w.Start, w.End)
	}
}

func TestPolicyWindowMissing(t *testing.T) {
	p := enabledPolicy()
	p.WindowStart = time.Time{}
	if _, ok := p.Window(); ok {
		t.Error("expected no window when window_start is unset")
	}
}

func TestCycleAllowance(t *testing.T) {
	cases := []struct {
		name    string
		target  int64
		cadence time.Duration
		want    int64
	}{
		{"documented long-term target at 30m", 3_333_333, 30 * time.Minute, 69_444},
		{"temporary target at 30m", 2_000_000, 30 * time.Minute, 41_666},
		{"daily target at 1h cadence", 2_000_000, time.Hour, 83_333},
		{"no target", 0, 30 * time.Minute, 0},
		{"no cadence", 2_000_000, 0, 0},
		{"negative target", -1, 30 * time.Minute, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := enabledPolicy()
			p.TargetPerDay = tc.target
			p.Cadence = tc.cadence
			if got := p.CycleAllowance(); got != tc.want {
				t.Errorf("CycleAllowance() = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestPolicyAllowed(t *testing.T) {
	p := enabledPolicy()
	if got := p.Allowed(); got != 90_000_000 {
		t.Errorf("Allowed() = %d, want %d", got, 90_000_000)
	}
}

func TestLevelThresholds(t *testing.T) {
	p := enabledPolicy()
	cases := []struct {
		fraction float64
		want     Level
	}{
		{0, LevelOK},
		{0.599999, LevelOK},
		{0.60, LevelWarn},
		{0.749999, LevelWarn},
		{0.75, LevelDanger},
		{0.899999, LevelDanger},
		{0.90, LevelCritical},
		{1.0, LevelCritical},
		{1.5, LevelCritical},
	}
	for _, tc := range cases {
		if got := p.Level(tc.fraction); got != tc.want {
			t.Errorf("Level(%v) = %v, want %v", tc.fraction, got, tc.want)
		}
	}
}

func TestLevelString(t *testing.T) {
	cases := []struct {
		level Level
		want  string
	}{
		{LevelOK, "ok"},
		{LevelWarn, "warn"},
		{LevelDanger, "danger"},
		{LevelCritical, "critical"},
		{Level(99), "unknown"},
	}
	for _, tc := range cases {
		if got := tc.level.String(); got != tc.want {
			t.Errorf("Level(%d).String() = %q, want %q", tc.level, got, tc.want)
		}
	}
}
