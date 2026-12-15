package budgetalert

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/readbudget"
)

// alertPolicy returns a valid enabled budget policy for tests: a 31-day
// December window, 100M quota, 10M reserve, default thresholds.
func alertPolicy() readbudget.Policy {
	return readbudget.Policy{
		Enabled:          true,
		Quota:            100_000_000,
		TargetPerDay:     3_333_333,
		Reserve:          10_000_000,
		Cadence:          30 * time.Minute,
		RollingWindow:    24 * time.Hour,
		WarnFraction:     0.60,
		DangerFraction:   0.75,
		CriticalFraction: 0.90,
		WindowStart:      time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		WindowEnd:        time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
	}
}

// statusAt builds the budget status for a consumed total under the test
// policy, evaluated at mid-window with the given burn rate.
func statusAt(t *testing.T, consumed int64, burnPerDay float64) readbudget.Status {
	t.Helper()
	p := alertPolicy()
	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	burn := readbudget.Burn{PerDay: burnPerDay, TotalReads: int64(burnPerDay)}
	st, err := readbudget.Evaluate(p, now, readbudget.Consumption{TotalReads: consumed, PipelineReads: consumed}, burn)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	return st
}

func TestAlerterDisabledStatusFiresNothing(t *testing.T) {
	st, err := readbudget.Evaluate(readbudget.DefaultPolicy(), time.Now(), readbudget.Consumption{}, readbudget.Burn{})
	if err != nil {
		t.Fatal(err)
	}
	a := NewAlerter(State{})
	if alerts := a.Evaluate(st, nil); len(alerts) != 0 {
		t.Errorf("disabled status must fire nothing, got %v", alerts)
	}
	if a.State() != (State{}) {
		t.Errorf("disabled status must not change state, got %+v", a.State())
	}
}

// TestAlerterThresholdAlerts exercises every configured threshold (60/75/90%
// of quota) and the deduplication between them (issue #533 AC-2/AC-3).
// The burn rate is zero so the projection equals the consumed total: the
// exhaustion alert then only fires once consumption reaches the reserve-
// protected allowance (90% of quota minus reserve), which is necessarily
// below the critical threshold — so the critical row co-fires the
// exhaustion alert, exactly as an operator would experience it.
func TestAlerterThresholdAlerts(t *testing.T) {
	a := NewAlerter(State{})
	cases := []struct {
		name             string
		consumed         int64
		wantLevel        readbudget.Level
		wantLevelFires   int
		wantExhaustFires int
	}{
		{"below warn", 50_000_000, readbudget.LevelOK, 0, 0},
		{"at warn", 60_000_000, readbudget.LevelWarn, 1, 0},
		{"warn again deduplicated", 65_000_000, readbudget.LevelWarn, 0, 0},
		{"escalate to danger", 75_000_000, readbudget.LevelDanger, 1, 0},
		{"danger again deduplicated", 79_000_000, readbudget.LevelDanger, 0, 0},
		{"escalate to critical co-fires exhaustion", 90_000_000, readbudget.LevelCritical, 1, 1},
		{"critical again deduplicated", 95_000_000, readbudget.LevelCritical, 0, 0},
		{"de-escalation never fires", 70_000_000, readbudget.LevelWarn, 0, 0},
		{"re-escalation to same level deduplicated", 90_000_000, readbudget.LevelCritical, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := statusAt(t, tc.consumed, 0)
			if st.Level != tc.wantLevel {
				t.Fatalf("status level = %v, want %v", st.Level, tc.wantLevel)
			}
			alerts := a.Evaluate(st, nil)
			var levelFires, exhaustFires int
			for _, al := range alerts {
				switch al.Kind {
				case KindLevel:
					levelFires++
					if al.Level != tc.wantLevel {
						t.Errorf("alert level = %v, want %v", al.Level, tc.wantLevel)
					}
					if !strings.Contains(al.Message, "read-consumption budget at") {
						t.Errorf("unexpected message: %q", al.Message)
					}
				case KindExhaustion:
					exhaustFires++
				}
			}
			if levelFires != tc.wantLevelFires || exhaustFires != tc.wantExhaustFires {
				t.Fatalf("fired %d level + %d exhaustion alerts, want %d + %d: %v",
					levelFires, exhaustFires, tc.wantLevelFires, tc.wantExhaustFires, alerts)
			}
		})
	}
	// The state tracks the highest fired level and the exhaustion alert.
	if a.State().LastLevel != int(readbudget.LevelCritical) {
		t.Errorf("LastLevel = %d, want critical", a.State().LastLevel)
	}
	if !a.State().ExhaustionFired {
		t.Error("ExhaustionFired must be set after the critical row")
	}
}

func TestAlerterExhaustionAlertFiresOncePerWindow(t *testing.T) {
	a := NewAlerter(State{})
	// 85M consumed with 5M/day burn exhausts the 90M allowance in one day,
	// before the reset.
	st := statusAt(t, 85_000_000, 5_000_000)
	if !st.ExhaustsBeforeReset {
		t.Fatal("expected ExhaustsBeforeReset")
	}
	alerts := a.Evaluate(st, nil)
	var exhaustions int
	for _, al := range alerts {
		if al.Kind != KindExhaustion {
			continue
		}
		exhaustions++
		if !strings.Contains(al.Message, "predicted to exhaust before reset") {
			t.Errorf("unexpected message: %q", al.Message)
		}
	}
	if exhaustions != 1 {
		t.Fatalf("expected exactly one exhaustion alert, got %d in %v", exhaustions, alerts)
	}
	// The level alert for 85% (danger) fires in the same evaluation.
	if a.State().LastLevel != int(readbudget.LevelDanger) {
		t.Errorf("LastLevel = %d, want danger", a.State().LastLevel)
	}
	// Repeated runs do not spam: the exhaustion alert does not fire again.
	alerts = a.Evaluate(st, nil)
	for _, al := range alerts {
		if al.Kind == KindExhaustion {
			t.Errorf("exhaustion alert must be deduplicated, got %v", alerts)
		}
	}
	if !a.State().ExhaustionFired {
		t.Error("ExhaustionFired must be set")
	}
}

func TestAlerterExhaustedAllowanceAlert(t *testing.T) {
	a := NewAlerter(State{})
	// Consumed past the allowance: other consumers ate the reserve.
	st := statusAt(t, 95_000_000, 0)
	if st.RemainingAllowed > 0 {
		t.Fatalf("expected a spent allowance, got %d", st.RemainingAllowed)
	}
	alerts := a.Evaluate(st, nil)
	var exhaustion *Alert
	for i := range alerts {
		if alerts[i].Kind == KindExhaustion {
			exhaustion = &alerts[i]
		}
	}
	if exhaustion == nil {
		t.Fatalf("expected an exhaustion alert, got %v", alerts)
	}
	if !strings.Contains(exhaustion.Message, "exhausted") {
		t.Errorf("unexpected message: %q", exhaustion.Message)
	}
}

// TestAlerterRearmsOnReset covers the "on reset" acceptance criterion: a
// new billing window re-arms both the level and the exhaustion alerts.
func TestAlerterRearmsOnReset(t *testing.T) {
	a := NewAlerter(State{})
	// Window 1: fire critical + exhaustion.
	st1 := statusAt(t, 95_000_000, 5_000_000)
	if alerts := a.Evaluate(st1, nil); len(alerts) != 2 {
		t.Fatalf("window 1: expected critical + exhaustion alerts, got %v", alerts)
	}
	if alerts := a.Evaluate(st1, nil); len(alerts) != 0 {
		t.Fatalf("window 1: expected deduplication, got %v", alerts)
	}

	// Reset boundary: the same consumption shape in a NEW window re-arms.
	p := alertPolicy()
	p.WindowStart = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	p.WindowEnd = time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	now := time.Date(2027, 1, 20, 0, 0, 0, 0, time.UTC)
	st2, err := readbudget.Evaluate(p, now, readbudget.Consumption{TotalReads: 95_000_000}, readbudget.Burn{PerDay: 5_000_000})
	if err != nil {
		t.Fatal(err)
	}
	if !st2.ExhaustsBeforeReset {
		t.Fatal("expected exhaustion in the new window")
	}
	alerts := a.Evaluate(st2, nil)
	if len(alerts) != 2 {
		t.Fatalf("new window: expected re-armed critical + exhaustion alerts, got %v", alerts)
	}
	if a.State().WindowStart != st2.Window.Start.UTC().Format(time.RFC3339) {
		t.Errorf("state window = %q, want %q", a.State().WindowStart, st2.Window.Start.UTC().Format(time.RFC3339))
	}
}

func TestAlerterMetricProvenance(t *testing.T) {
	a := NewAlerter(State{})
	st := statusAt(t, 60_000_000, 1_000_000)
	metric := &MetricInfo{Source: "operator", ObservedAt: time.Date(2026, 12, 20, 6, 0, 0, 0, time.UTC), Confidence: "observed"}
	alerts := a.Evaluate(st, metric)
	if len(alerts) != 1 {
		t.Fatalf("expected one alert, got %v", alerts)
	}
	if alerts[0].Metric.Source != "operator" || alerts[0].Metric.Confidence != "observed" {
		t.Errorf("metric provenance not attached: %+v", alerts[0].Metric)
	}
	line := alerts[0].String()
	if !strings.Contains(line, "metric operator") || !strings.Contains(line, "confidence observed") {
		t.Errorf("log line must carry provenance: %q", line)
	}
	// A nil metric leaves the alert carrying budget numbers only.
	a2 := NewAlerter(State{})
	alerts = a2.Evaluate(st, nil)
	if alerts[0].Metric.Source != "" {
		t.Errorf("expected empty metric source, got %q", alerts[0].Metric.Source)
	}
	if strings.Contains(alerts[0].String(), "metric ") {
		t.Errorf("log line without provenance: %q", alerts[0].String())
	}
}

func TestAlerterObserve(t *testing.T) {
	a := NewAlerter(State{})
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	a.Observe(12_345_678, at)
	st := a.State()
	if st.PrevTotalReads != 12_345_678 {
		t.Errorf("PrevTotalReads = %d", st.PrevTotalReads)
	}
	if st.PrevTotalAt != "2026-12-20T12:00:00Z" {
		t.Errorf("PrevTotalAt = %q", st.PrevTotalAt)
	}
}

func TestAlertPayloadWhitelist(t *testing.T) {
	st := statusAt(t, 60_000_000, 1_000_000)
	a := NewAlerter(State{})
	alerts := a.Evaluate(st, &MetricInfo{Source: "operator", ObservedAt: time.Date(2026, 12, 20, 6, 0, 0, 0, time.UTC), Confidence: "observed"})
	data, err := json.Marshal(alerts[0].Payload())
	if err != nil {
		t.Fatal(err)
	}
	// The payload is a fixed whitelist: budget numbers, times and telemetry
	// provenance. No credential-bearing field can ever appear (issue #533
	// AC-4).
	var keys map[string]any
	if err := json.Unmarshal(data, &keys); err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{
		"kind": true, "level": true, "message": true, "evaluated_at": true,
		"consumed": true, "quota": true, "remaining_allowed": true, "used_fraction": true,
		"burn_per_day": true, "projection": true, "projected_exhaustion": true,
		"window_start": true, "window_end": true,
		"metric_source": true, "metric_observed_at": true, "metric_confidence": true,
	}
	for k := range keys {
		if !allowed[k] {
			t.Errorf("payload key %q is outside the whitelist", k)
		}
	}
	lower := strings.ToLower(string(data))
	for _, secret := range []string{"token", "secret", "password", "auth"} {
		if strings.Contains(lower, secret) {
			t.Errorf("payload must not carry %q: %s", secret, data)
		}
	}
}

func TestFormatReads(t *testing.T) {
	cases := []struct {
		in   int64
		want string
	}{
		{0, "0"},
		{999, "999"},
		{1500, "1.5K"},
		{1_500_000, "1.50M"},
		{1_500_000_000, "1.50B"},
		{-5_000_000, "-5.00M"},
	}
	for _, tc := range cases {
		if got := formatReads(tc.in); got != tc.want {
			t.Errorf("formatReads(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestKindString(t *testing.T) {
	if KindLevel.String() != "level" || KindExhaustion.String() != "exhaustion" || Kind(9).String() != "unknown" {
		t.Error("unexpected kind strings")
	}
}
