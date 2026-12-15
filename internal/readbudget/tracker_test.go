package readbudget

import (
	"testing"
	"time"
)

func TestNewTrackerRejectsNonPositiveSpan(t *testing.T) {
	for _, span := range []time.Duration{0, -time.Hour} {
		if _, err := NewTracker(span); err == nil {
			t.Errorf("NewTracker(%s) must fail", span)
		}
	}
	tr, err := NewTracker(time.Hour)
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}
	if tr.Span() != time.Hour {
		t.Errorf("Span() = %s, want 1h", tr.Span())
	}
}

func TestTrackerBurnWithoutObservations(t *testing.T) {
	tr, err := NewTracker(24 * time.Hour)
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	burn := tr.Burn(now)
	if burn.TotalReads != 0 || burn.PerDay != 0 || !burn.WindowStart.IsZero() {
		t.Errorf("expected zero burn, got %+v", burn)
	}
}

func TestTrackerBurnSumsAndSplitsConsumers(t *testing.T) {
	tr, err := NewTracker(24 * time.Hour)
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}
	base := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	tr.Record(base.Add(6*time.Hour), 1000, 500)
	tr.Record(base.Add(12*time.Hour), 2000, 250)
	tr.Record(base.Add(18*time.Hour), 3000, 250)

	burn := tr.Burn(base.Add(18 * time.Hour))
	if burn.PipelineReads != 6000 {
		t.Errorf("PipelineReads = %d, want 6000", burn.PipelineReads)
	}
	if burn.OtherReads != 1000 {
		t.Errorf("OtherReads = %d, want 1000", burn.OtherReads)
	}
	if burn.TotalReads != 7000 {
		t.Errorf("TotalReads = %d, want 7000", burn.TotalReads)
	}
	// The tracker is younger than the span: the rate measures from the
	// first observation (12h of burn covering 7000 reads -> 14000/day).
	if want := base.Add(6 * time.Hour); !burn.WindowStart.Equal(want) {
		t.Errorf("WindowStart = %v, want the first observation %v", burn.WindowStart, want)
	}
	wantPerDay := 7000.0 / 12.0 * 24.0
	if burn.PerDay < wantPerDay-1e-6 || burn.PerDay > wantPerDay+1e-6 {
		t.Errorf("PerDay = %v, want %v", burn.PerDay, wantPerDay)
	}
}

func TestTrackerPrunesOldSamples(t *testing.T) {
	tr, err := NewTracker(12 * time.Hour)
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}
	base := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	tr.Record(base, 5000, 0) // outside a 12h span evaluated at base+24h
	tr.Record(base.Add(20*time.Hour), 1000, 500)
	tr.Record(base.Add(23*time.Hour), 2000, 250)

	burn := tr.Burn(base.Add(24 * time.Hour))
	if burn.PipelineReads != 3000 || burn.OtherReads != 750 {
		t.Errorf("expected only in-span samples, got %+v", burn)
	}
	// WindowStart is the span horizon (base+12h), which is later than the
	// first observation, so the full 12h span applies: 3750 reads over 12h
	// is 7500/day.
	if want := base.Add(12 * time.Hour); !burn.WindowStart.Equal(want) {
		t.Errorf("WindowStart = %v, want %v", burn.WindowStart, want)
	}
	wantPerDay := 3750.0 / 12.0 * 24.0
	if burn.PerDay < wantPerDay-1e-6 || burn.PerDay > wantPerDay+1e-6 {
		t.Errorf("PerDay = %v, want %v", burn.PerDay, wantPerDay)
	}
}

func TestTrackerClampsNegativeDeltas(t *testing.T) {
	tr, err := NewTracker(24 * time.Hour)
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	tr.Record(now, -100, -50)
	burn := tr.Burn(now)
	if burn.PipelineReads != 0 || burn.OtherReads != 0 || burn.TotalReads != 0 {
		t.Errorf("negative deltas must clamp to zero, got %+v", burn)
	}
}

func TestTrackerRecordNormalizesToUTC(t *testing.T) {
	tr, err := NewTracker(24 * time.Hour)
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}
	loc := time.FixedZone("minus-five", -5*60*60)
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, loc)
	tr.Record(now, 10, 0)
	burn := tr.Burn(now)
	if burn.WindowStart.Location() != time.UTC {
		t.Errorf("Burn.WindowStart must be UTC, got %v", burn.WindowStart.Location())
	}
}
