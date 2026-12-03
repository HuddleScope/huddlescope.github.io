package domain

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

var trendNow = time.Date(2026, 12, 3, 12, 30, 0, 0, time.UTC)

func rankObs(hoursAgo int, ids ...string) RankObservation {
	p := DefaultTrendPolicy()
	obs := RankObservation{ObservedAt: p.Bucket(trendNow).Add(-time.Duration(hoursAgo) * time.Hour)}
	for i, id := range ids {
		obs.Entries = append(obs.Entries, RankEntry{StoryID: id, Rank: i + 1})
	}
	return obs
}

func ranking(ids ...string) []RankEntry {
	out := make([]RankEntry, len(ids))
	for i, id := range ids {
		out[i] = RankEntry{StoryID: id, Rank: i + 1}
	}
	return out
}

// TestRankStories (#29): score descending, then newer first publication,
// then ID; 1-based ranks.
func TestRankStories(t *testing.T) {
	got := RankStories([]SnapshotStory{
		{ID: "c", Score: 10, FirstPublishedAt: "2026-12-01T10:00:00Z"},
		{ID: "b", Score: 50},
		{ID: "a", Score: 10, FirstPublishedAt: "2026-12-01T10:00:00Z"},
		{ID: "d", Score: 10, FirstPublishedAt: "2026-12-02T10:00:00Z"},
	})
	want := []RankEntry{{StoryID: "b", Rank: 1, Score: 50}, {StoryID: "d", Rank: 2, Score: 10},
		{StoryID: "a", Rank: 3, Score: 10}, {StoryID: "c", Rank: 4, Score: 10}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("RankStories = %+v; want %+v", got, want)
	}
}

// TestTrendPolicy_Observation (#29): the observation is stamped with the
// bucket start and keeps only the tracked ranks.
func TestTrendPolicy_Observation(t *testing.T) {
	p := DefaultTrendPolicy()
	p.TrackedRanks = 2
	obs := p.Observation([]SnapshotStory{{ID: "a", Score: 1}, {ID: "b", Score: 3}, {ID: "c", Score: 2}}, trendNow)
	if !obs.ObservedAt.Equal(time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("ObservedAt = %s; want the hour bucket", obs.ObservedAt)
	}
	if len(obs.Entries) != 2 || obs.Entries[0].StoryID != "b" || obs.Entries[1].StoryID != "c" {
		t.Errorf("Entries = %+v; want b, c", obs.Entries)
	}
}

// TestTrends (#29): rising, falling and stable against the median of the
// earlier ranks, only with enough earlier observations.
func TestTrends(t *testing.T) {
	p := DefaultTrendPolicy()
	history := []RankObservation{
		rankObs(3, "a", "b", "c", "d", "e", "f"),
		rankObs(2, "a", "b", "c", "d", "e", "f"),
		rankObs(1, "a", "b", "c", "d", "e", "f", "new"),
	}
	// f climbs from 6 to 1, a drops from 1 to 5, b holds near 2.
	got := p.Trends(ranking("f", "b", "c", "d", "a", "e", "new"), history, trendNow)
	want := map[string]StoryTrend{
		"f": {Trend: TrendRising, Delta: 5, Observations: 3},
		"b": {Trend: TrendStable, Delta: 0, Observations: 3},
		"c": {Trend: TrendStable, Delta: 0, Observations: 3},
		"d": {Trend: TrendStable, Delta: 0, Observations: 3},
		"a": {Trend: TrendFalling, Delta: -4, Observations: 3},
		"e": {Trend: TrendStable, Delta: -1, Observations: 3},
		// "new" was ranked once: not enough history, no trend.
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Trends = %+v\nwant %+v", got, want)
	}
}

// TestTrends_MedianResistsOneOutlier (#29): one odd earlier ranking does
// not make a steady story look like it moved.
func TestTrends_MedianResistsOneOutlier(t *testing.T) {
	p := DefaultTrendPolicy()
	history := []RankObservation{
		rankObs(3, "x", "a"),
		rankObs(2, "x", "y", "z", "w", "v", "u", "t", "a"), // a at 8 once
		rankObs(1, "x", "a"),
	}
	got := p.Trends(ranking("x", "a"), history, trendNow)
	if got["a"].Trend != TrendStable {
		t.Errorf("a = %+v; want stable", got["a"])
	}
}

// TestTrends_NoTrendWithoutEnoughOrRecentHistory (#29): the failure paths
// that must show no badge rather than a misleading one.
func TestTrends_NoTrendWithoutEnoughOrRecentHistory(t *testing.T) {
	p := DefaultTrendPolicy()
	current := ranking("b", "a")
	full := []RankObservation{rankObs(3, "a", "b"), rankObs(2, "a", "b"), rankObs(1, "a", "b")}

	cases := map[string][]RankObservation{
		"no history":         nil,
		"too few":            full[:2],
		"delayed runs":       {rankObs(9, "a", "b"), rankObs(8, "a", "b"), rankObs(7, "a", "b")},
		"outside lookback":   {rankObs(26, "a", "b"), rankObs(25, "a", "b"), rankObs(1, "a", "b")},
		"current bucket":     {rankObs(0, "a", "b"), rankObs(0, "a", "b"), rankObs(1, "a", "b")},
		"same bucket counts": {full[2], full[2], full[2]},
	}
	for name, history := range cases {
		if got := p.Trends(current, history, trendNow); len(got) != 0 {
			t.Errorf("%s: Trends = %+v; want none", name, got)
		}
	}

	// Missing runs in the middle are fine: three observations spread over
	// the lookback still count, as long as the newest one is recent.
	gappy := []RankObservation{rankObs(20, "a", "b"), rankObs(10, "a", "b"), rankObs(5, "a", "b")}
	if got := p.Trends(current, gappy, trendNow); len(got) != 2 {
		t.Errorf("gappy history: Trends = %+v; want both stories", got)
	}
}

// TestTrends_TrackedRanksOnly (#29): stories below the tracked ranks never
// get a trend (their history is not recorded).
func TestTrends_TrackedRanksOnly(t *testing.T) {
	p := DefaultTrendPolicy()
	p.TrackedRanks = 1
	history := []RankObservation{rankObs(3, "a", "b"), rankObs(2, "a", "b"), rankObs(1, "a", "b")}
	got := p.Trends(ranking("a", "b"), history, trendNow)
	if _, ok := got["b"]; ok || len(got) != 1 {
		t.Errorf("Trends = %+v; want only a", got)
	}
}

// TestTrends_Deterministic (#29): the same inputs give the same trends.
func TestTrends_Deterministic(t *testing.T) {
	p := DefaultTrendPolicy()
	history := []RankObservation{rankObs(3, "a", "b", "c"), rankObs(2, "c", "b", "a"), rankObs(1, "b", "a", "c")}
	first := p.Trends(ranking("c", "a", "b"), history, trendNow)
	for i := 0; i < 20; i++ {
		if got := p.Trends(ranking("c", "a", "b"), history, trendNow); !reflect.DeepEqual(got, first) {
			t.Fatalf("run %d: %+v != %+v", i, got, first)
		}
	}
}

// TestApplyTrends (#29): trends are set by ID, stale ones are cleared and
// the input is never mutated.
func TestApplyTrends(t *testing.T) {
	in := []SnapshotStory{{ID: "a"}, {ID: "b", Trend: TrendRising, TrendDelta: 4, TrendObservations: 3}}
	out := ApplyTrends(in, map[string]StoryTrend{"a": {Trend: TrendFalling, Delta: -3, Observations: 5}})
	if out[0].Trend != TrendFalling || out[0].TrendDelta != -3 || out[0].TrendObservations != 5 {
		t.Errorf("a = %+v", out[0])
	}
	if out[1].Trend != "" || out[1].TrendDelta != 0 || out[1].TrendObservations != 0 {
		t.Errorf("b = %+v; want cleared", out[1])
	}
	if in[0].Trend != "" || in[1].Trend != TrendRising {
		t.Error("input mutated")
	}
}

// TestTrendPolicy_Validate (#29).
func TestTrendPolicy_Validate(t *testing.T) {
	if err := DefaultTrendPolicy().Validate(); err != nil {
		t.Fatalf("default: %v", err)
	}
	for name, mutate := range map[string]func(*TrendPolicy){
		"bucket":      func(p *TrendPolicy) { p.BucketInterval = 0 },
		"lookback":    func(p *TrendPolicy) { p.Lookback = 30 * time.Minute },
		"min obs":     func(p *TrendPolicy) { p.MinObservations = 0 },
		"min obs fit": func(p *TrendPolicy) { p.MinObservations = 25 },
		"staleness":   func(p *TrendPolicy) { p.MaxStaleness = time.Minute },
		"threshold":   func(p *TrendPolicy) { p.RankThreshold = 0 },
		"tracked":     func(p *TrendPolicy) { p.TrackedRanks = 0 },
		"retention":   func(p *TrendPolicy) { p.Retention = time.Hour },
	} {
		p := DefaultTrendPolicy()
		mutate(&p)
		if err := p.Validate(); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

// TestSnapshotStory_ValidateTrend (#29).
func TestSnapshotStory_ValidateTrend(t *testing.T) {
	base := SnapshotStory{ID: "s", Title: "T", Summary: "S"}
	ok := base
	ok.Trend, ok.TrendDelta, ok.TrendObservations = TrendRising, 4, 3
	if err := ok.Validate(); err != nil {
		t.Errorf("valid trend: %v", err)
	}
	for name, st := range map[string]SnapshotStory{
		"unknown trend":  {ID: "s", Title: "T", Summary: "S", Trend: "soaring"},
		"detail without": {ID: "s", Title: "T", Summary: "S", TrendDelta: 2},
		"negative obs":   {ID: "s", Title: "T", Summary: "S", Trend: TrendStable, TrendObservations: -1},
	} {
		if err := st.Validate(); err == nil || !strings.Contains(err.Error(), "trend") {
			t.Errorf("%s: err = %v; want a trend error", name, err)
		}
	}
}

// TestSnapshot_ContentEqualTrend (#29): a changed trend badge is a content
// change; the trend detail alone is not (like the score).
func TestSnapshot_ContentEqualTrend(t *testing.T) {
	mk := func(tr Trend, delta int) Snapshot {
		return Snapshot{Version: SnapshotVersion, Stories: []SnapshotStory{{ID: "s", Title: "T", Summary: "S", Trend: tr, TrendDelta: delta}},
			Latest: []SnapshotArticle{}, Teams: []SnapshotTeam{}}
	}
	if mk(TrendRising, 3).ContentEqual(mk("", 0)) {
		t.Error("new badge must be a change")
	}
	if !mk(TrendRising, 3).ContentEqual(mk(TrendRising, 5)) {
		t.Error("delta alone must not be a change")
	}
}

// TestSnapshot_NoTrendMarshalsAsBefore (#29): omitempty keeps stories
// without a trend byte-identical (content hash stability).
func TestSnapshot_NoTrendMarshalsAsBefore(t *testing.T) {
	s := Snapshot{Version: SnapshotVersion, Stories: []SnapshotStory{{ID: "s", Title: "T", Summary: "S"}}, Latest: []SnapshotArticle{}, Teams: []SnapshotTeam{}}
	b, err := s.Render()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "trend") {
		t.Errorf("snapshot without trends mentions them: %s", b)
	}
}
