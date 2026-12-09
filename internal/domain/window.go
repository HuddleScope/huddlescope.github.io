package domain

import (
	"context"
	"strings"
	"time"
)

// DefaultContentRetentionDays is the routine editorial window (issue #427):
// stories published in the last 14 days are eligible for clustering, ranking
// and publication. It bounds the production list query to the range the
// (published_at DESC, story_id ASC) index serves instead of reading every
// stored story. It is a logical window; physical deletion is a separate,
// longer retention (domain.DefaultRetentionDays).
const DefaultContentRetentionDays = 14

// PublicationSkew is how far ahead of the export's as-of a stored publication
// timestamp may sit and still count as published: publisher clock skew, not a
// future date. It matches the tolerance the feed layer applies before a date
// is treated as invalid (issue #446). A timestamp further ahead is withheld
// from the working set until it is eligible; it is never clamped.
const PublicationSkew = 5 * time.Minute

// StoredTimestampLayout is the canonical form of stories.published_at: UTC,
// fixed width, so a bound parameter compares and orders lexicographically as
// time. Every routine range query binds its bounds in this form.
const StoredTimestampLayout = "2006-01-02T15:04:05Z"

// FormatStoredTimestamp formats t in the canonical stored form (UTC).
func FormatStoredTimestamp(t time.Time) string {
	return t.UTC().Format(StoredTimestampLayout)
}

// storedTimestampLayouts are the shapes a stored timestamp may have. The
// canonical form is tried first; the rest cover legacy rows and RFC3339
// offsets. Parsing never guesses: an unrecognized value is reported by the
// audit instead of being coerced.
var storedTimestampLayouts = []string{
	StoredTimestampLayout,
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02T15:04:05.999999999",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05",
	"2006-01-02",
}

// ParseStoredTimestamp parses a stored timestamp in any known shape and
// returns it in UTC. ok is false for an empty or unrecognized value.
func ParseStoredTimestamp(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range storedTimestampLayouts {
		t, err := time.Parse(layout, s)
		if err != nil {
			continue
		}
		if t.Year() < 1 || t.Year() > 9999 {
			return time.Time{}, false
		}
		return t.UTC(), true
	}
	return time.Time{}, false
}

// IsCanonicalStoredTimestamp reports whether s is exactly the canonical
// stored form of the instant it denotes.
func IsCanonicalStoredTimestamp(s string) bool {
	t, ok := ParseStoredTimestamp(s)
	return ok && FormatStoredTimestamp(t) == s
}

// IsMissingStoredTimestamp reports whether s denotes no publication time:
// empty, unparseable, or the zero instant the repository writes for an undated
// entry. A missing date is never assumed to be recent.
func IsMissingStoredTimestamp(s string) bool {
	t, ok := ParseStoredTimestamp(s)
	return !ok || t.IsZero()
}

// IsFutureDated reports whether a publication timestamp sits more than the
// clock skew tolerance ahead of the run's clock: a substantially future-dated
// entry, withheld (never stored, never ranked) until it is eligible or the
// publisher corrects it. A missing date is not a future date: it is handled
// by the undated path (kept, never assumed recent). A non-positive skew uses
// the default PublicationSkew tolerance.
func IsFutureDated(publishedAt, now time.Time, skew time.Duration) bool {
	if publishedAt.IsZero() {
		return false
	}
	if skew <= 0 {
		skew = PublicationSkew
	}
	return publishedAt.After(now.Add(skew))
}

// ContentWindow is the routine editorial time window: published in
// [From, Until], both inclusive, with one injected UTC as-of. A zero window
// is unbounded and only the explicit full-history APIs use it.
type ContentWindow struct {
	AsOf      time.Time
	Retention time.Duration
}

// NewContentWindow builds the window ending at asOf (UTC) and lasting days;
// a non-positive days value uses DefaultContentRetentionDays.
func NewContentWindow(asOf time.Time, days int) ContentWindow {
	if days <= 0 {
		days = DefaultContentRetentionDays
	}
	return ContentWindow{
		AsOf:      asOf.UTC(),
		Retention: time.Duration(days) * 24 * time.Hour,
	}
}

// From is the inclusive lower bound: AsOf minus Retention.
func (w ContentWindow) From() time.Time {
	return w.AsOf.Add(-w.Retention)
}

// Until is the inclusive upper bound: AsOf plus PublicationSkew. Anything
// later is a future date and is withheld.
func (w ContentWindow) Until() time.Time {
	return w.AsOf.Add(PublicationSkew)
}

// IsZero reports whether the window is unbounded.
func (w ContentWindow) IsZero() bool {
	return w.AsOf.IsZero() || w.Retention <= 0
}

// Contains reports whether t is inside the window (boundaries included).
func (w ContentWindow) Contains(t time.Time) bool {
	if w.IsZero() {
		return true
	}
	t = t.UTC()
	return !t.Before(w.From()) && !t.After(w.Until())
}

// Scope returns the story scope of the window for the given competitions.
func (w ContentWindow) Scope(competitions []string) StoryScope {
	if w.IsZero() {
		return StoryScope{Competitions: competitions}
	}
	return StoryScope{Competitions: competitions, From: w.From(), Until: w.Until()}
}

// StoryWindowReport is the read-only diagnostic of the stored visible rows
// against a window (issue #427). Routine reads never need it; it explains an
// empty routine working set and measures candidate reduction.
type StoryWindowReport struct {
	From     time.Time `json:"from"`
	Until    time.Time `json:"until"`
	Stored   int       `json:"stored"`
	InWindow int       `json:"inWindow"`
	// Expired counts rows published before From; Undated counts rows with no
	// usable publication time (a subset of Expired in the query's terms).
	Expired int `json:"expired"`
	Future  int `json:"future"`
	Undated int `json:"undated"`
	// Groups counts persisted story groups whose representative is outside
	// the window but which still carry a member inside it.
	Groups int `json:"groups"`
}

// StoryWindowReporter reports the window distribution of the stored stories.
// It is implemented by the storage adapters that can list scoped stories.
type StoryWindowReporter interface {
	ReportStoryWindow(ctx context.Context, scope StoryScope) (StoryWindowReport, error)
}
