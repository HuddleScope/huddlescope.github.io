package domain

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"
)

// Ranking history and trend indicators (issue #29 / HS-029).
//
// Each export records a compact observation of the homepage ranking: the
// rank and score of the top TrackedRanks stories, one observation per
// BucketInterval (a rerun inside the same bucket replaces it, so repeated
// exports are idempotent). Rows older than Retention are pruned on every
// write, so the history stays bounded; full pages are never stored.
//
// A story gets a rising, falling or stable trend only when it was ranked in
// at least MinObservations earlier buckets within Lookback, and only when
// the newest earlier observation is at most MaxStaleness old: after missing
// or delayed runs the site shows no trend rather than one measured against
// an outdated ranking.

// Trend is a story's movement in the homepage ranking.
type Trend string

// Trend values exported to homepage.json.
const (
	TrendRising  Trend = "rising"
	TrendFalling Trend = "falling"
	TrendStable  Trend = "stable"
)

// Valid reports whether t is one of the exported trend values.
func (t Trend) Valid() bool {
	return t == TrendRising || t == TrendFalling || t == TrendStable
}

// Trend policy defaults (documented in docs/scoring.md#ranking-trends).
const (
	DefaultTrendBucketInterval  = time.Hour
	DefaultTrendLookback        = 24 * time.Hour
	DefaultTrendMinObservations = 3
	DefaultTrendMaxStaleness    = 6 * time.Hour
	DefaultTrendRankThreshold   = 3
	DefaultTrendTrackedRanks    = 50
	DefaultTrendRetention       = 7 * 24 * time.Hour
)

// TrendPolicy holds the ranking-history and trend knobs (conf/scoring.yaml,
// section trends).
type TrendPolicy struct {
	// BucketInterval is the observation granularity: at most one stored
	// ranking per bucket.
	BucketInterval time.Duration
	// Lookback is how far back earlier observations are compared.
	Lookback time.Duration
	// MinObservations is how many earlier buckets must have ranked a story
	// before it gets a trend.
	MinObservations int
	// MaxStaleness is the maximum age of the newest earlier observation;
	// beyond it (missing or delayed runs) no story gets a trend.
	MaxStaleness time.Duration
	// RankThreshold is how many positions a story must move to be rising
	// or falling; smaller moves are stable.
	RankThreshold int
	// TrackedRanks is how many top-ranked stories each observation keeps.
	TrackedRanks int
	// Retention bounds the stored history.
	Retention time.Duration
}

// DefaultTrendPolicy returns the built-in trend policy.
func DefaultTrendPolicy() TrendPolicy {
	return TrendPolicy{
		BucketInterval:  DefaultTrendBucketInterval,
		Lookback:        DefaultTrendLookback,
		MinObservations: DefaultTrendMinObservations,
		MaxStaleness:    DefaultTrendMaxStaleness,
		RankThreshold:   DefaultTrendRankThreshold,
		TrackedRanks:    DefaultTrendTrackedRanks,
		Retention:       DefaultTrendRetention,
	}
}

// Validate checks the policy is usable.
func (p TrendPolicy) Validate() error {
	switch {
	case p.BucketInterval <= 0:
		return fmt.Errorf("trends bucket_interval must be positive")
	case p.Lookback < p.BucketInterval:
		return fmt.Errorf("trends lookback %s must be at least bucket_interval %s", p.Lookback, p.BucketInterval)
	case p.MinObservations < 1:
		return fmt.Errorf("trends min_observations must be at least 1")
	case time.Duration(p.MinObservations)*p.BucketInterval > p.Lookback:
		return fmt.Errorf("trends lookback %s cannot hold min_observations %d buckets of %s",
			p.Lookback, p.MinObservations, p.BucketInterval)
	case p.MaxStaleness < p.BucketInterval:
		return fmt.Errorf("trends max_staleness %s must be at least bucket_interval %s", p.MaxStaleness, p.BucketInterval)
	case p.RankThreshold < 1:
		return fmt.Errorf("trends rank_threshold must be at least 1")
	case p.TrackedRanks < 1:
		return fmt.Errorf("trends tracked_ranks must be at least 1")
	case p.Retention < p.Lookback:
		return fmt.Errorf("trends retention %s must be at least lookback %s", p.Retention, p.Lookback)
	}
	return nil
}

// Bucket returns the start of the observation bucket holding t (UTC).
func (p TrendPolicy) Bucket(t time.Time) time.Time {
	return t.UTC().Truncate(p.BucketInterval)
}

// RankEntry is one story's position in an observation.
type RankEntry struct {
	StoryID string
	Rank    int // 1-based
	Score   float64
}

// RankObservation is the compact ranking recorded for one bucket.
type RankObservation struct {
	ObservedAt time.Time // bucket start, UTC
	Entries    []RankEntry
}

// RankHistoryStore persists ranking observations (issue #29).
//
// SaveRankObservation replaces the observation of obs.ObservedAt (so a rerun
// in the same bucket is idempotent) and deletes observations older than
// pruneBefore, in one transaction. LoadRankObservations returns the
// observations with from <= ObservedAt < to, oldest first.
type RankHistoryStore interface {
	SaveRankObservation(ctx context.Context, obs RankObservation, pruneBefore time.Time) error
	LoadRankObservations(ctx context.Context, from, to time.Time) ([]RankObservation, error)
}

// ScopedRankHistoryStore narrows the history read to the stories whose trend is
// required (issue #427). LoadRankObservationsFor returns every bucket in
// [from, to) that holds any observation, including buckets that rank none of
// storyIDs (with no entries): trend staleness is computed from the real bucket
// set, not from the buckets that mention a requested story. An empty storyIDs
// reads all entries.
type ScopedRankHistoryStore interface {
	RankHistoryStore
	LoadRankObservationsFor(ctx context.Context, from, to time.Time, storyIDs []string) ([]RankObservation, error)
}

// RankStories returns the homepage ranking of stories with the same ties as
// Rank: score descending, then newer first publication, then ID.
func RankStories(stories []SnapshotStory) []RankEntry {
	sorted := make([]SnapshotStory, len(stories))
	copy(sorted, stories)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.FirstPublishedAt != b.FirstPublishedAt { // RFC3339 UTC: lexical order is time order
			return a.FirstPublishedAt > b.FirstPublishedAt
		}
		return a.ID < b.ID
	})
	entries := make([]RankEntry, len(sorted))
	for i, st := range sorted {
		entries[i] = RankEntry{StoryID: st.ID, Rank: i + 1, Score: st.Score}
	}
	return entries
}

// Observation returns the compact observation of stories at now: the top
// TrackedRanks entries of the ranking, stamped with now's bucket.
func (p TrendPolicy) Observation(stories []SnapshotStory, now time.Time) RankObservation {
	entries := RankStories(stories)
	if len(entries) > p.TrackedRanks {
		entries = entries[:p.TrackedRanks]
	}
	return RankObservation{ObservedAt: p.Bucket(now), Entries: entries}
}

// TrackedStoryIDs returns the IDs whose trend can be computed: the stories
// ranked in the top TrackedRanks, since Trends never badges a lower one
// (issue #427). The history read is scoped to them.
func (p TrendPolicy) TrackedStoryIDs(entries []RankEntry) []string {
	if len(entries) > p.TrackedRanks {
		entries = entries[:p.TrackedRanks]
	}
	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		ids = append(ids, e.StoryID)
	}
	return ids
}

// HistoryWindow returns the [from, to) range of earlier observations
// compared at now: Lookback before now's bucket, excluding that bucket.
func (p TrendPolicy) HistoryWindow(now time.Time) (time.Time, time.Time) {
	to := p.Bucket(now)
	return to.Add(-p.Lookback), to
}

// StoryTrend is a story's computed trend.
type StoryTrend struct {
	Trend Trend
	// Delta is the number of positions gained (positive) or lost
	// (negative) against the median of the earlier ranks.
	Delta int
	// Observations is the number of earlier buckets that ranked the story.
	Observations int
}

// Trends computes each current story's trend against the earlier
// observations in history. Observations outside HistoryWindow(now) are
// ignored. Stories with fewer than MinObservations earlier ranks get no
// trend, and when the newest earlier observation is older than MaxStaleness
// no story gets one.
func (p TrendPolicy) Trends(current []RankEntry, history []RankObservation, now time.Time) map[string]StoryTrend {
	from, to := p.HistoryWindow(now)
	var newest time.Time
	ranks := map[string][]int{}
	seen := map[time.Time]bool{}
	for _, obs := range history {
		at := obs.ObservedAt.UTC()
		if at.Before(from) || !at.Before(to) || seen[at] {
			continue
		}
		seen[at] = true
		if at.After(newest) {
			newest = at
		}
		for _, e := range obs.Entries {
			if e.Rank > 0 && e.Rank <= p.TrackedRanks {
				ranks[e.StoryID] = append(ranks[e.StoryID], e.Rank)
			}
		}
	}
	out := map[string]StoryTrend{}
	if newest.IsZero() || to.Sub(newest) > p.MaxStaleness {
		return out
	}
	for _, e := range current {
		if e.Rank > p.TrackedRanks {
			continue
		}
		prior := ranks[e.StoryID]
		if len(prior) < p.MinObservations {
			continue
		}
		delta := int(math.Round(medianRank(prior) - float64(e.Rank)))
		t := TrendStable
		switch {
		case delta >= p.RankThreshold:
			t = TrendRising
		case delta <= -p.RankThreshold:
			t = TrendFalling
		}
		out[e.StoryID] = StoryTrend{Trend: t, Delta: delta, Observations: len(prior)}
	}
	return out
}

// ApplyTrends sets the trend fields of stories from trends (by story ID);
// stories without a trend have them cleared. It never mutates the input.
func ApplyTrends(stories []SnapshotStory, trends map[string]StoryTrend) []SnapshotStory {
	out := make([]SnapshotStory, len(stories))
	copy(out, stories)
	for i := range out {
		tr, ok := trends[out[i].ID]
		if !ok {
			out[i].Trend, out[i].TrendDelta, out[i].TrendObservations = "", 0, 0
			continue
		}
		out[i].Trend, out[i].TrendDelta, out[i].TrendObservations = tr.Trend, tr.Delta, tr.Observations
	}
	return out
}

func medianRank(ranks []int) float64 {
	s := append([]int(nil), ranks...)
	sort.Ints(s)
	n := len(s)
	if n%2 == 1 {
		return float64(s[n/2])
	}
	return float64(s[n/2-1]+s[n/2]) / 2
}
