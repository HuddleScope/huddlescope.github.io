package domain

import (
	"testing"
	"time"
)

// Issue #446: the shared publication timestamp policy — future-date
// classification, scoring protection and publication-time caps. The
// regression fixtures reproduce the reported December 8/9, 2026 incident
// (an NFL "last article" 7h50m ahead of the snapshot generation).

// The reported snapshot generation time and future-dated article.
var (
	incidentNow      = time.Date(2026, 12, 8, 17, 40, 0, 0, time.UTC)
	incidentArticle  = time.Date(2026, 12, 9, 1, 30, 0, 0, time.UTC)
	incidentInterval = incidentArticle.Sub(incidentNow) // 7h50m
)

func TestIsFutureDated(t *testing.T) {
	tests := []struct {
		name        string
		publishedAt time.Time
		now         time.Time
		skew        time.Duration
		want        bool
	}{
		{"missing date is never future", time.Time{}, incidentNow, PublicationSkew, false},
		{"past", incidentNow.Add(-time.Hour), incidentNow, PublicationSkew, false},
		{"exactly the skew is allowed", incidentNow.Add(PublicationSkew), incidentNow, PublicationSkew, false},
		{"one second past the skew is future", incidentNow.Add(PublicationSkew + time.Second), incidentNow, PublicationSkew, true},
		{"the reported incident", incidentArticle, incidentNow, PublicationSkew, true},
		{"non-positive skew uses the default", incidentArticle, incidentNow, 0, true},
		{"a configured tolerance widens it", incidentNow.Add(8 * time.Minute), incidentNow, 10 * time.Minute, false},
		// Valid timezone offsets resolve to the true instant: the same
		// wall clock written +09:00 is a past article, and a DST boundary
		// offset is evaluated as its UTC instant.
		{"+09:00 offset of the incident is past", time.Date(2026, 12, 9, 1, 30, 0, 0, time.FixedZone("+09", 9*3600)), incidentNow, PublicationSkew, false},
		{"US DST offset", time.Date(2026, 3, 8, 2, 30, 0, 0, time.FixedZone("CST", -5*3600)), time.Date(2026, 3, 8, 9, 0, 0, 0, time.UTC), PublicationSkew, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsFutureDated(tt.publishedAt, tt.now, tt.skew); got != tt.want {
				t.Errorf("IsFutureDated(%v, %v, %v) = %v, want %v", tt.publishedAt, tt.now, tt.skew, got, tt.want)
			}
		})
	}
	if incidentInterval != 7*time.Hour+50*time.Minute {
		t.Fatalf("incident interval = %v, want 7h50m", incidentInterval)
	}
}

// No future-dated article receives a ranking benefit: substantially
// future-dated freshness is neutral, while clock skew within tolerance is
// still a fresh story.
func TestFreshnessNeverRewardsFutureArticles(t *testing.T) {
	scorer := NewScorer().WithTime(incidentNow)

	if got := scorer.computeFreshnessScore(incidentArticle); got != 50.0 {
		t.Errorf("future-dated freshness = %v, want neutral 50", got)
	}
	if got := scorer.computeFreshnessScore(incidentNow.Add(3 * time.Minute)); got != 100.0 {
		t.Errorf("within-skew freshness = %v, want 100 (just published)", got)
	}
	if got := scorer.computeFreshnessScore(time.Time{}); got != 50.0 {
		t.Errorf("undated freshness = %v, want neutral 50", got)
	}
	if got := scorer.computeFreshnessScore(incidentNow.Add(-time.Hour)); got <= 50.0 {
		t.Errorf("one-hour-old freshness = %v, want a real freshness reward (> 50)", got)
	}
}

// Momentum never counts a substantially future-dated report, while reports
// within the skew tolerance still do.
func TestMomentumExcludesFutureArticles(t *testing.T) {
	window := 24 * time.Hour
	past := []Article{
		{ID: "a1", SourceID: "src-a", PublishedAt: incidentNow.Add(-2 * time.Hour).Format("2006-01-02T15:04:05Z")},
		{ID: "a2", SourceID: "src-b", PublishedAt: incidentNow.Add(-3 * time.Hour).Format("2006-01-02T15:04:05Z")},
	}
	future := append([]Article{{ID: "a3", SourceID: "src-c", PublishedAt: incidentArticle.Format("2006-01-02T15:04:05Z")}}, past...)
	within := append([]Article{{ID: "a4", SourceID: "src-d", PublishedAt: incidentNow.Add(2 * time.Minute).Format("2006-01-02T15:04:05Z")}}, past...)

	group := StoryGroup{ID: "g", Articles: future}
	breakdown := ExtractSourceBreakdown(group, incidentNow, window)
	if breakdown.MomentumReports != 2 {
		t.Errorf("momentum with a future-dated report = %d, want 2", breakdown.MomentumReports)
	}
	if breakdown.UniqueSources != 2 {
		t.Errorf("diversity with a future-dated report = %d, want 2", breakdown.UniqueSources)
	}

	group = StoryGroup{ID: "g", Articles: within}
	breakdown = ExtractSourceBreakdown(group, incidentNow, window)
	if breakdown.MomentumReports != 3 {
		t.Errorf("momentum with a within-skew report = %d, want 3", breakdown.MomentumReports)
	}
}

// capPublicationTime caps a future instant at the generation time and
// leaves a missing date missing.
func TestCapPublicationTime(t *testing.T) {
	if got := capPublicationTime(incidentArticle, incidentNow); !got.Equal(incidentNow) {
		t.Errorf("cap(future) = %v, want %v", got, incidentNow)
	}
	if got := capPublicationTime(incidentNow.Add(-time.Hour), incidentNow); !got.Equal(incidentNow.Add(-time.Hour)) {
		t.Errorf("cap(past) = %v, want unchanged", got)
	}
	if got := capPublicationTime(time.Time{}, incidentNow); !got.IsZero() {
		t.Errorf("cap(missing) = %v, want missing", got)
	}
}

// The reported incident at the snapshot level: with the generation clock at
// 2026-12-08T17:40Z, no public article timestamp may exceed generatedAt —
// the future-dated article never appears in Latest, and a clustered story
// timestamp is capped at the generation time.
func TestBuildSnapshotNeverExceedsGeneratedAt(t *testing.T) {
	scorer := NewScorer()
	resolver := NewStaticSourceResolver(map[string]string{"test": "Test"})

	stories := []Story{
		{ID: "s-valid", Title: "Valid Story", Source: "test", Summary: "Valid", URL: "http://example.com/valid", PublishedAt: incidentNow.Add(-30 * time.Minute)},
		{ID: "s-future", Title: "Future Story", Source: "test", Summary: "Future", URL: "http://example.com/future", PublishedAt: incidentArticle},
	}
	snap, err := BuildSnapshot(stories, nil, scorer, incidentNow, resolver, NewTeamRegistry(), 10)
	if err != nil {
		t.Fatalf("BuildSnapshot: %v", err)
	}
	if len(snap.Latest) != 1 || snap.Latest[0].Title != "Valid Story" {
		t.Fatalf("Latest = %+v, want only the valid story", snap.Latest)
	}
	if snap.Latest[0].PublishedAt > snap.GeneratedAt {
		t.Errorf("Latest %s exceeds generatedAt %s", snap.Latest[0].PublishedAt, snap.GeneratedAt)
	}

	// A clustered story whose articles carry the future instant: the
	// public timestamps are capped at generatedAt and stay consistent.
	articles := []Article{
		{ID: "s-valid", Title: "Valid Story", SourceID: "test", Summary: "Valid", URL: "http://example.com/valid", PublishedAt: incidentNow.Add(-30 * time.Minute).Format("2006-01-02T15:04:05Z")},
		{ID: "s-future", Title: "Future Story", SourceID: "test", Summary: "Future", URL: "http://example.com/future", PublishedAt: incidentArticle.Format("2006-01-02T15:04:05Z")},
	}
	group := StoryGroup{
		ID:               "g-future",
		Headline:         "Future dated cluster",
		Articles:         articles,
		FirstPublishedAt: incidentNow.Add(-time.Hour),
		LastPublishedAt:  incidentArticle,
	}
	snap, err = BuildSnapshot(stories, []StoryGroup{group}, scorer, incidentNow, resolver, NewTeamRegistry(), 10)
	if err != nil {
		t.Fatalf("BuildSnapshot with cluster: %v", err)
	}
	st := snap.Stories[0]
	if st.LastPublishedAt != incidentNow.Format(time.RFC3339) {
		t.Errorf("LastPublishedAt = %q, want %q", st.LastPublishedAt, incidentNow.Format(time.RFC3339))
	}
	if st.FirstPublishedAt > st.LastPublishedAt {
		t.Errorf("first %q after last %q", st.FirstPublishedAt, st.LastPublishedAt)
	}

	// Both timestamps future (a wholly future-dated cluster): capped to
	// the same generatedAt instant — consistent, never future.
	group.FirstPublishedAt = incidentArticle.Add(-time.Hour)
	group.LastPublishedAt = incidentArticle
	snap, err = BuildSnapshot(stories, []StoryGroup{group}, scorer, incidentNow, resolver, NewTeamRegistry(), 10)
	if err != nil {
		t.Fatalf("BuildSnapshot fully future: %v", err)
	}
	st = snap.Stories[0]
	if st.FirstPublishedAt != incidentNow.Format(time.RFC3339) || st.LastPublishedAt != st.FirstPublishedAt {
		t.Errorf("fully future cluster = first %q last %q, want both %q",
			st.FirstPublishedAt, st.LastPublishedAt, incidentNow.Format(time.RFC3339))
	}
}

// BuildCompetitions: LastPublishedAt never exceeds the generation time,
// even when a league section still carries a future-dated article.
func TestBuildCompetitionsLastPublishedAtCapped(t *testing.T) {
	r := siteRegistry(t)
	s := competitionSnapshot(t, r)

	future := SnapshotArticle{
		SourceID:    "outlet-future",
		SourceName:  "Future Outlet",
		Title:       "Future dated article",
		URL:         "https://example.com/future",
		PublishedAt: incidentArticle.Format(time.RFC3339),
	}
	for i := range s.Leagues {
		if s.Leagues[i].ID == "nfl" {
			s.Leagues[i].Latest = append(s.Leagues[i].Latest, future)
		}
	}

	comps := BuildCompetitions(r, s, leagueNow)
	for _, c := range comps {
		if c.ID != "nfl" || c.LastPublishedAt == "" {
			continue
		}
		if c.LastPublishedAt > leagueNow.Format(time.RFC3339) {
			t.Errorf("nfl LastPublishedAt = %q, must not exceed generatedAt %q",
				c.LastPublishedAt, leagueNow.Format(time.RFC3339))
		}
	}
}
