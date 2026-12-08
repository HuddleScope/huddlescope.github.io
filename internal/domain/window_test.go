package domain

import (
	"testing"
	"time"
)

// Issue #427: the routine content window and stored timestamp helpers.

func TestNewContentWindowBounds(t *testing.T) {
	asOf := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	w := NewContentWindow(asOf, 14)
	if got, want := w.From(), asOf.Add(-14*24*time.Hour); !got.Equal(want) {
		t.Errorf("From = %v; want %v", got, want)
	}
	if got, want := w.Until(), asOf.Add(PublicationSkew); !got.Equal(want) {
		t.Errorf("Until = %v; want %v", got, want)
	}
	if w.IsZero() {
		t.Error("a 14-day window is not zero")
	}
}

func TestNewContentWindowDefault(t *testing.T) {
	asOf := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	for _, days := range []int{0, -1} {
		w := NewContentWindow(asOf, days)
		if got, want := w.Retention, time.Duration(DefaultContentRetentionDays)*24*time.Hour; got != want {
			t.Errorf("NewContentWindow(%d).Retention = %v; want %v", days, got, want)
		}
	}
}

func TestContentWindowContainsBoundaries(t *testing.T) {
	asOf := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	w := NewContentWindow(asOf, 14)
	tests := []struct {
		name string
		at   time.Time
		want bool
	}{
		{"from inclusive", w.From(), true},
		{"one second before from", w.From().Add(-time.Second), false},
		{"until inclusive", w.Until(), true},
		{"one second after until", w.Until().Add(time.Second), false},
		{"as-of", asOf, true},
		{"old", w.From().Add(-24 * time.Hour), false},
		{"far future", asOf.Add(48 * time.Hour), false},
		{"zero", time.Time{}, false},
	}
	for _, tt := range tests {
		if got := w.Contains(tt.at); got != tt.want {
			t.Errorf("Contains(%s) = %v; want %v", tt.name, got, tt.want)
		}
	}
}

func TestContentWindowZeroIsUnbounded(t *testing.T) {
	var w ContentWindow
	if !w.IsZero() {
		t.Fatal("zero window should be unbounded")
	}
	if !w.Contains(time.Date(1999, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Error("an unbounded window contains every instant")
	}
	if s := w.Scope([]string{"nfl"}); s.HasTimeBounds() || s.IsGlobal() || len(s.Competitions) != 1 {
		t.Errorf("zero window scope = %+v; want competitions only", s)
	}
}

func TestContentWindowScope(t *testing.T) {
	asOf := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	w := NewContentWindow(asOf, 14)
	s := w.Scope([]string{"nfl"})
	if !s.HasTimeBounds() || s.From != w.From() || s.Until != w.Until() || s.IsGlobal() {
		t.Errorf("scope = %+v; want nfl with window bounds", s)
	}
}

func TestParseStoredTimestamp(t *testing.T) {
	instant := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		in   string
		want time.Time
		ok   bool
	}{
		{"2026-12-01T00:00:00Z", instant, true},
		{"2026-12-01T02:00:00+02:00", instant, true},
		{"2026-11-30T19:00:00-05:00", instant, true},
		{"2026-12-01T00:00:00.000Z", instant, true},
		{"2026-12-01 00:00:00", instant, true},
		{"2026-12-01T00:00:00", instant, true},
		{"2026-12-01", instant, true},
		{"  2026-12-01T00:00:00Z  ", instant, true},
		{"", time.Time{}, false},
		{"not-a-date", time.Time{}, false},
		{"2026-13-45T99:99:99Z", time.Time{}, false},
	}
	for _, tt := range tests {
		got, ok := ParseStoredTimestamp(tt.in)
		if ok != tt.ok {
			t.Errorf("ParseStoredTimestamp(%q) ok = %v; want %v", tt.in, ok, tt.ok)
			continue
		}
		if ok && !got.Equal(tt.want) {
			t.Errorf("ParseStoredTimestamp(%q) = %v; want %v", tt.in, got, tt.want)
		}
	}
}

func TestStoredTimestampCanonicalAndMissing(t *testing.T) {
	if !IsCanonicalStoredTimestamp("2026-12-01T00:00:00Z") {
		t.Error("canonical form rejected")
	}
	for _, s := range []string{"2026-12-01T02:00:00+02:00", "2026-12-01 00:00:00", "bad"} {
		if IsCanonicalStoredTimestamp(s) {
			t.Errorf("%q should not be canonical", s)
		}
	}
	for _, s := range []string{"", "0001-01-01T00:00:00Z", "bad"} {
		if !IsMissingStoredTimestamp(s) {
			t.Errorf("%q should be missing", s)
		}
	}
	if IsMissingStoredTimestamp("2026-12-01T00:00:00Z") {
		t.Error("a dated timestamp is not missing")
	}
}

func TestFormatStoredTimestampUTC(t *testing.T) {
	at := time.Date(2026, 12, 1, 2, 0, 0, 0, time.FixedZone("CET", 2*60*60))
	if got, want := FormatStoredTimestamp(at), "2026-12-01T00:00:00Z"; got != want {
		t.Errorf("FormatStoredTimestamp = %q; want %q", got, want)
	}
}
