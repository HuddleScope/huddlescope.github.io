package budgetalert

import "time"

// BurnFromObservations derives the per-day billed-read burn rate between
// two observations of the window-to-date total (issue #533). It returns
// ok=false — and never invents a rate — when there is no previous
// observation, the observations are not ordered, or the span is not
// positive. The rate is (total - prevTotal) scaled to reads per day.
func BurnFromObservations(prevTotal int64, prevAt time.Time, total int64, now time.Time) (perDay float64, ok bool) {
	if prevAt.IsZero() || now.IsZero() {
		return 0, false
	}
	span := now.Sub(prevAt)
	if span <= 0 {
		return 0, false
	}
	delta := total - prevTotal
	if delta < 0 {
		// A counter reset or a stale observation: never a negative burn.
		return 0, false
	}
	return float64(delta) / (span.Hours() / 24), true
}
