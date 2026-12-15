package readbudget

import (
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/usage"
)

func TestEvaluateDisabledPolicy(t *testing.T) {
	p := DefaultPolicy() // disabled
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	st, err := Evaluate(p, now, Consumption{TotalReads: 10}, Burn{PerDay: 5})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if st.Enabled {
		t.Error("disabled policy must yield Enabled=false")
	}
	if st.Quota != 0 || st.Consumed != 0 || st.Level != LevelOK {
		t.Errorf("disabled status must be empty, got %+v", st)
	}
	if !st.EvaluatedAt.Equal(now) {
		t.Errorf("EvaluatedAt = %v, want %v", st.EvaluatedAt, now)
	}
}

func TestEvaluateRequiresValidWindowWhenEnabled(t *testing.T) {
	p := enabledPolicy()
	p.WindowStart = time.Time{}
	if _, err := Evaluate(p, time.Now(), Consumption{}, Burn{}); err == nil {
		t.Error("expected an error for an enabled policy without a window")
	}
}

func TestEvaluateRejectsInvalidConsumption(t *testing.T) {
	p := enabledPolicy()
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name        string
		consumption Consumption
	}{
		{"negative total", Consumption{TotalReads: -1}},
		{"negative pipeline", Consumption{TotalReads: 10, PipelineReads: -1}},
		{"pipeline above total", Consumption{TotalReads: 10, PipelineReads: 11}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Evaluate(p, now, tc.consumption, Burn{}); err == nil {
				t.Errorf("expected an error for %s", tc.name)
			}
		})
	}
}

func TestEvaluateMidWindowHealthy(t *testing.T) {
	p := enabledPolicy()
	// 20 days into the 31-day window: 11 days remain.
	now := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	burn := Burn{
		WindowStart:   now.Add(-24 * time.Hour),
		PipelineReads: 800_000,
		OtherReads:    200_000,
		TotalReads:    1_000_000,
		PerDay:        1_000_000,
	}
	st, err := Evaluate(p, now, Consumption{TotalReads: 20_000_000, PipelineReads: 15_000_000}, burn)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if !st.Enabled {
		t.Error("expected Enabled=true")
	}
	if st.Allowed != 90_000_000 {
		t.Errorf("Allowed = %d, want 90,000,000", st.Allowed)
	}
	if st.Consumed != 20_000_000 || st.PipelineConsumed != 15_000_000 || st.OtherConsumed != 5_000_000 {
		t.Errorf("other-consumer accounting wrong: %+v", st)
	}
	if st.RemainingAllowed != 70_000_000 {
		t.Errorf("RemainingAllowed = %d, want 70,000,000", st.RemainingAllowed)
	}
	if st.RemainingTime != 11*24*time.Hour {
		t.Errorf("RemainingTime = %s, want 264h", st.RemainingTime)
	}
	if st.BurnPerDay != 1_000_000 {
		t.Errorf("BurnPerDay = %v, want 1,000,000", st.BurnPerDay)
	}
	// Projection: 20M consumed + 1M/day * 11 days = 31M.
	if st.Projection != 31_000_000 {
		t.Errorf("Projection = %d, want 31,000,000", st.Projection)
	}
	if st.ExhaustsBeforeReset {
		t.Error("exhaustion (70 days at this burn) must not fall before the reset")
	}
	if !st.ProjectedExhaustion.IsZero() {
		t.Errorf("ProjectedExhaustion = %v, want zero", st.ProjectedExhaustion)
	}
	if st.UsedFraction != 0.20 {
		t.Errorf("UsedFraction = %v, want 0.20", st.UsedFraction)
	}
	if st.Level != LevelOK {
		t.Errorf("Level = %v, want ok", st.Level)
	}
	if st.Window.Start.Location() != time.UTC || st.Window.End.Location() != time.UTC {
		t.Error("status window must be UTC")
	}
}

func TestEvaluateExhaustsBeforeReset(t *testing.T) {
	p := enabledPolicy()
	// 2 days remain; 5M of the 90M allowance left; burn 5M/day exhausts in
	// exactly 1 day, before the reset.
	now := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	burn := Burn{PerDay: 5_000_000, TotalReads: 5_000_000}
	st, err := Evaluate(p, now, Consumption{TotalReads: 85_000_000, PipelineReads: 85_000_000}, burn)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if st.RemainingAllowed != 5_000_000 {
		t.Errorf("RemainingAllowed = %d, want 5,000,000", st.RemainingAllowed)
	}
	if !st.ExhaustsBeforeReset {
		t.Error("expected ExhaustsBeforeReset=true")
	}
	want := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	if !st.ProjectedExhaustion.Equal(want) {
		t.Errorf("ProjectedExhaustion = %v, want %v", st.ProjectedExhaustion, want)
	}
	// Projection: 85M + 5M/day * 2 days = 95M (overshoots the allowance).
	if st.Projection != 95_000_000 {
		t.Errorf("Projection = %d, want 95,000,000", st.Projection)
	}
	if st.Level != LevelDanger { // 85% of quota
		t.Errorf("Level = %v, want danger", st.Level)
	}
}

func TestEvaluateExhaustionAfterResetIsNotReported(t *testing.T) {
	p := enabledPolicy()
	// 1 hour remains; 10M allowance left; burn 1M/day needs 10 days, so
	// exhaustion lands after the reset and must not be reported.
	now := time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC)
	burn := Burn{PerDay: 1_000_000}
	st, err := Evaluate(p, now, Consumption{TotalReads: 80_000_000}, burn)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if st.ExhaustsBeforeReset {
		t.Error("exhaustion projected after the reset must not be reported")
	}
	if !st.ProjectedExhaustion.IsZero() {
		t.Errorf("ProjectedExhaustion = %v, want zero", st.ProjectedExhaustion)
	}
	// The projection to the reset instant still happens: 80M + 1M/day over
	// one hour is 80,041,666.
	if st.Projection != 80_041_666 {
		t.Errorf("Projection = %d, want 80,041,666", st.Projection)
	}
}

func TestEvaluateReserveExhausted(t *testing.T) {
	p := enabledPolicy()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	// Consumed exactly equals the allowance: other consumers burned the
	// whole reserve.
	st, err := Evaluate(p, now, Consumption{TotalReads: 90_000_000, PipelineReads: 60_000_000}, Burn{PerDay: 1_000_000})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if st.RemainingAllowed != 0 {
		t.Errorf("RemainingAllowed = %d, want 0", st.RemainingAllowed)
	}
	if !st.ExhaustsBeforeReset {
		t.Error("spent allowance while the window is open must report ExhaustsBeforeReset")
	}
	if !st.ProjectedExhaustion.Equal(now) {
		t.Errorf("ProjectedExhaustion = %v, want the evaluation instant %v", st.ProjectedExhaustion, now)
	}
	if st.OtherConsumed != 30_000_000 {
		t.Errorf("OtherConsumed = %d, want 30,000,000", st.OtherConsumed)
	}
}

func TestEvaluateReserveOverrunByOtherConsumers(t *testing.T) {
	p := enabledPolicy()
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	// Consumption past the allowance: the reserve is fully eaten and the
	// quota itself is overspent. RemainingAllowed goes negative.
	st, err := Evaluate(p, now, Consumption{TotalReads: 120_000_000, PipelineReads: 70_000_000}, Burn{PerDay: 2_000_000})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if st.RemainingAllowed != -30_000_000 {
		t.Errorf("RemainingAllowed = %d, want -30,000,000", st.RemainingAllowed)
	}
	if !st.ExhaustsBeforeReset {
		t.Error("expected ExhaustsBeforeReset=true for an overspent quota")
	}
	if !st.ProjectedExhaustion.Equal(now) {
		t.Errorf("ProjectedExhaustion = %v, want %v", st.ProjectedExhaustion, now)
	}
	if st.Level != LevelCritical { // 120% of quota
		t.Errorf("Level = %v, want critical", st.Level)
	}
}

func TestEvaluateReserveExhaustedAtResetBoundary(t *testing.T) {
	p := enabledPolicy()
	// now is exactly the reset instant: the window is over, so the spent
	// allowance belongs to the ended window and must not be reported as
	// exhausting "before reset".
	end := p.WindowEnd
	st, err := Evaluate(p, end, Consumption{TotalReads: 95_000_000}, Burn{PerDay: 1_000_000})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if st.RemainingTime != 0 {
		t.Errorf("RemainingTime = %s, want 0 at the reset instant", st.RemainingTime)
	}
	if st.ExhaustsBeforeReset {
		t.Error("at the reset instant the window is over: ExhaustsBeforeReset must be false")
	}
	if !st.ProjectedExhaustion.Equal(end) {
		t.Errorf("ProjectedExhaustion = %v, want the evaluation instant %v", st.ProjectedExhaustion, end)
	}
}

func TestEvaluateZeroRemainingTimeNoExhaustion(t *testing.T) {
	p := enabledPolicy()
	// The window ended 12 hours ago with allowance left: zero remaining
	// time, no projection beyond the observed consumption, no exhaustion.
	now := p.WindowEnd.Add(12 * time.Hour)
	st, err := Evaluate(p, now, Consumption{TotalReads: 50_000_000}, Burn{PerDay: 1_000_000})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if st.RemainingTime != 0 {
		t.Errorf("RemainingTime = %s, want 0", st.RemainingTime)
	}
	if st.Projection != 50_000_000 {
		t.Errorf("Projection = %d, want the observed 50,000,000", st.Projection)
	}
	if st.ExhaustsBeforeReset || !st.ProjectedExhaustion.IsZero() {
		t.Errorf("no exhaustion may be projected with zero remaining time: %+v", st)
	}
}

func TestEvaluateAtWindowStartResetBoundary(t *testing.T) {
	p := enabledPolicy()
	// now is exactly the window start: the full window remains and nothing
	// is consumed yet.
	start := p.WindowStart
	st, err := Evaluate(p, start, Consumption{}, Burn{})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if !st.Window.Contains(start) {
		t.Error("the window must contain its start instant")
	}
	if st.RemainingTime != 31*24*time.Hour {
		t.Errorf("RemainingTime = %s, want the full 744h window", st.RemainingTime)
	}
	if st.UsedFraction != 0 || st.Level != LevelOK {
		t.Errorf("expected an untouched budget, got %+v", st)
	}
	if st.ExhaustsBeforeReset {
		t.Error("an untouched budget cannot exhaust")
	}
}

func TestEvaluateNoBurnNoExhaustion(t *testing.T) {
	p := enabledPolicy()
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	st, err := Evaluate(p, now, Consumption{TotalReads: 10_000_000}, Burn{})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if st.ExhaustsBeforeReset || !st.ProjectedExhaustion.IsZero() {
		t.Errorf("with no burn nothing may exhaust: %+v", st)
	}
	if st.Projection != 10_000_000 {
		t.Errorf("Projection = %d, want the observed 10,000,000", st.Projection)
	}
}

func TestEvaluateBeforeWindowStart(t *testing.T) {
	p := enabledPolicy()
	// Before the window opens: Remaining still measures to the reset, the
	// window does not contain now, and the status is otherwise computable.
	now := p.WindowStart.Add(-48 * time.Hour)
	st, err := Evaluate(p, now, Consumption{}, Burn{PerDay: 1_000_000})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if st.Window.Contains(now) {
		t.Error("now is before the window start")
	}
	if st.RemainingTime != 33*24*time.Hour {
		t.Errorf("RemainingTime = %s, want 792h", st.RemainingTime)
	}
	if st.Projection != 33_000_000 {
		t.Errorf("Projection = %d, want 33,000,000 (1M/day over 33 days)", st.Projection)
	}
}

func TestEvaluateNormalizesToUTC(t *testing.T) {
	p := enabledPolicy()
	loc := time.FixedZone("plus-two", 2*60*60)
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, loc)
	st, err := Evaluate(p, now, Consumption{}, Burn{})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if st.EvaluatedAt.Location() != time.UTC {
		t.Errorf("EvaluatedAt must be UTC, got %v", st.EvaluatedAt.Location())
	}
	if !st.EvaluatedAt.Equal(now) {
		t.Errorf("UTC normalization changed the instant: %v vs %v", st.EvaluatedAt, now)
	}
}

func TestReadsFromSnapshot(t *testing.T) {
	snap := usage.Snapshot{
		Source:     "operator",
		ObservedAt: time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC),
		Metrics: []usage.Metric{
			{Kind: usage.MetricStorageBytes, Value: 1024, Confidence: usage.ConfidenceObserved},
			{Kind: usage.MetricRowsRead, Value: 402_019_743, Confidence: usage.ConfidenceObserved},
		},
	}
	reads, conf, ok := ReadsFromSnapshot(snap)
	if !ok {
		t.Fatal("expected the rows_read metric")
	}
	if reads != 402_019_743 {
		t.Errorf("reads = %d, want 402,019,743", reads)
	}
	if conf != usage.ConfidenceObserved {
		t.Errorf("confidence = %v, want observed", conf)
	}

	empty := usage.Snapshot{Source: "app-proxy"}
	if _, _, ok := ReadsFromSnapshot(empty); ok {
		t.Error("a snapshot without rows_read must report ok=false")
	}
}
