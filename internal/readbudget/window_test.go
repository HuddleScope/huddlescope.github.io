package readbudget

import (
	"testing"
	"time"
)

func testWindow() Window {
	return Window{
		Start: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		End:   time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
	}
}

func TestWindowIsValid(t *testing.T) {
	if !testWindow().IsValid() {
		t.Error("expected the test window to be valid")
	}
	cases := []struct {
		name   string
		window Window
	}{
		{"zero start", Window{End: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}},
		{"zero end", Window{Start: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}},
		{"start after end", Window{
			Start: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
			End:   time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		}},
		{"start equals end", Window{
			Start: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
			End:   time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		}},
	}
	for _, tc := range cases {
		if tc.window.IsValid() {
			t.Errorf("%s: expected invalid window", tc.name)
		}
	}
}

func TestWindowLengthAndContains(t *testing.T) {
	w := testWindow()
	if got := w.Length(); got != 31*24*time.Hour {
		t.Errorf("Length() = %s, want 744h", got)
	}
	cases := []struct {
		name string
		now  time.Time
		want bool
	}{
		{"before start", time.Date(2026, 11, 30, 23, 59, 59, 0, time.UTC), false},
		{"at start (inclusive)", w.Start, true},
		{"mid window", time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC), true},
		{"at end (exclusive)", w.End, false},
		{"after end", w.End.Add(time.Hour), false},
	}
	for _, tc := range cases {
		if got := w.Contains(tc.now); got != tc.want {
			t.Errorf("%s: Contains(%v) = %v, want %v", tc.name, tc.now, got, tc.want)
		}
	}
}

func TestWindowRemaining(t *testing.T) {
	w := testWindow()
	cases := []struct {
		name string
		now  time.Time
		want time.Duration
	}{
		{"before start still measures to reset", time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC), 32 * 24 * time.Hour},
		{"mid window", time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC), 24 * time.Hour},
		{"at end clamps to zero", w.End, 0},
		{"after end clamps to zero", w.End.Add(48 * time.Hour), 0},
	}
	for _, tc := range cases {
		if got := w.Remaining(tc.now); got != tc.want {
			t.Errorf("%s: Remaining() = %s, want %s", tc.name, got, tc.want)
		}
	}
}
