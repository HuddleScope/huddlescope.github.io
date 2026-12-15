package budgetalert

import "time"

// MinBurnSpan is the minimum observation span a daily rate may be derived
// from (issue #535, DB-PERF-07e). Rates extrapolated from shorter
// partial-day windows are statistically thin: a burst inside one cadence
// interval would otherwise project a fictitious exhaustion and drive
// overly aggressive auto-scheduling (deferral or cycle skips) while the
// billing window is still young. Below this span BurnFromObservations
// returns ok=false — no rate, no projection, no exhaustion alert — while
// the span-free signals (consumed, remaining allowance, fraction
// thresholds and the actual-exhaustion trigger) remain fully available.
const MinBurnSpan = time.Hour

// BurnFromObservations derives the per-day billed-read burn rate between
// two observations of the window-to-date total (issue #533). It returns
// ok=false — and never invents a rate — when there is no previous
// observation, the observations are not ordered, the span is not positive,
// or the span is shorter than MinBurnSpan (a partial-day observation must
// not drive schedule decisions, issue #535). The rate is (total -
// prevTotal) scaled to reads per day.
func BurnFromObservations(prevTotal int64, prevAt time.Time, total int64, now time.Time) (perDay float64, ok bool) {
	if prevAt.IsZero() || now.IsZero() {
		return 0, false
	}
	span := now.Sub(prevAt)
	if span <= 0 {
		return 0, false
	}
	if span < MinBurnSpan {
		// Partial-day observation: too thin to extrapolate (#535).
		return 0, false
	}
	delta := total - prevTotal
	if delta < 0 {
		// A counter reset or a stale observation: never a negative burn.
		return 0, false
	}
	return float64(delta) / (span.Hours() / 24), true
}
