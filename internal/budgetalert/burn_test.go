package budgetalert

import (
	"math"
	"testing"
	"time"
)

func TestBurnFromObservations(t *testing.T) {
	base := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	t.Run("no previous observation", func(t *testing.T) {
		if _, ok := BurnFromObservations(0, time.Time{}, 100, base); ok {
			t.Error("must not invent a rate without a previous observation")
		}
	})
	t.Run("unordered observations", func(t *testing.T) {
		prev := base.Add(-time.Hour)
		if _, ok := BurnFromObservations(100, prev, 100, prev.Add(-time.Minute)); ok {
			t.Error("must not compute a negative span")
		}
	})
	t.Run("zero span", func(t *testing.T) {
		if _, ok := BurnFromObservations(100, base, 200, base); ok {
			t.Error("zero span must not yield a rate")
		}
	})
	t.Run("counter reset is not a negative burn", func(t *testing.T) {
		prev := base.Add(-time.Hour)
		if _, ok := BurnFromObservations(500, prev, 100, base); ok {
			t.Error("a decreasing total must not yield a negative rate")
		}
	})
	t.Run("steady rate", func(t *testing.T) {
		prev := base.Add(-12 * time.Hour)
		got, ok := BurnFromObservations(1_000_000, prev, 2_200_000, base)
		if !ok {
			t.Fatal("expected a rate")
		}
		// 1.2M reads over half a day = 2.4M per day.
		if math.Abs(got-2_400_000) > 1 {
			t.Errorf("burn = %v, want 2.4M/day", got)
		}
	})
	t.Run("zero now", func(t *testing.T) {
		if _, ok := BurnFromObservations(0, base, 100, time.Time{}); ok {
			t.Error("zero now must not yield a rate")
		}
	})
	// Issue #535: partial-day observations must not drive schedule
	// decisions. A huge burst inside a short span must not extrapolate
	// into a fictitious daily rate.
	t.Run("partial-day span yields no rate", func(t *testing.T) {
		prev := base.Add(-30 * time.Minute)
		if _, ok := BurnFromObservations(0, prev, 40_000_000, base); ok {
			t.Error("a 30-minute span must not extrapolate a daily rate")
		}
	})
	t.Run("span just below the minimum yields no rate", func(t *testing.T) {
		prev := base.Add(-MinBurnSpan + time.Second)
		if _, ok := BurnFromObservations(0, prev, 1_000_000, base); ok {
			t.Error("a span below MinBurnSpan must not yield a rate")
		}
	})
	t.Run("span at the minimum yields a rate", func(t *testing.T) {
		prev := base.Add(-MinBurnSpan)
		got, ok := BurnFromObservations(0, prev, 2_000_000, base)
		if !ok {
			t.Fatal("a span at MinBurnSpan must yield a rate")
		}
		// 2M reads per hour = 48M per day.
		if math.Abs(got-48_000_000) > 1 {
			t.Errorf("burn = %v, want 48M/day", got)
		}
	})
}
