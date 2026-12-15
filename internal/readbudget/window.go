package readbudget

import "time"

// Window is a billing window the quota applies to, as UTC instants. The
// window is half-open: [Start, End). End is the reset instant, when the
// provider starts counting the next window.
type Window struct {
	Start time.Time
	End   time.Time
}

// IsValid reports whether the window is well formed: both instants set and
// Start strictly before End.
func (w Window) IsValid() bool {
	return !w.Start.IsZero() && !w.End.IsZero() && w.Start.Before(w.End)
}

// Length is the wall-clock length of the window.
func (w Window) Length() time.Duration {
	return w.End.Sub(w.Start)
}

// Contains reports whether now falls inside the half-open window
// [Start, End).
func (w Window) Contains(now time.Time) bool {
	return !w.Start.After(now) && w.End.After(now)
}

// Remaining is the time left until the reset instant, clamped to zero once
// now has reached or passed Window.End (the "zero remaining time" case: the
// window is over and the next one has not been observed yet). It does not
// care whether now has reached Window.Start yet; Contains answers that.
func (w Window) Remaining(now time.Time) time.Duration {
	if !w.End.After(now) {
		return 0
	}
	return w.End.Sub(now)
}
