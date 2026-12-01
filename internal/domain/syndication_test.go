package domain

import (
	"testing"
	"time"
)

// TestCluster_MixedSportSyndicationCountsOnce (#175, FEEDS-08): an NFL story
// admitted from a mixed-sport publisher is one story however many feeds carry
// it: the publisher's own copy, a syndicated copy on another source under the
// same headline, and a copy of the same canonical URL with tracking
// parameters all cluster into one group.
func TestCluster_MixedSportSyndicationCountsOnce(t *testing.T) {
	at := time.Date(2026, 12, 1, 15, 4, 0, 0, time.UTC)
	seen := at.Format(time.RFC3339)
	title := "Giants Bench Daniel Jones For Tommy DeVito Ahead Of Week 13"
	entries := []FeedEntry{
		{Title: title, Source: "sportsillustrated", PublishedAt: at, URL: "https://www.si.com/nfl/giants/news/giants-bench-jones", Teams: []string{"giants"}},
		// The same piece syndicated by another feed, same minute.
		{Title: title, Source: "yahoo-sports-nfl", PublishedAt: at, URL: "https://sports.yahoo.com/articles/giants-bench-jones-150400.html", Teams: []string{"giants"}},
		// Another feed linking the publisher's canonical URL with tracking.
		{Title: "Giants turn to Tommy DeVito", Source: "bleacherreport", PublishedAt: at.Add(10 * time.Minute), URL: "https://www.si.com/nfl/giants/news/giants-bench-jones?utm_source=br&utm_medium=rss", Teams: []string{"giants"}},
	}
	articles := make([]Article, 0, len(entries))
	for i, e := range entries {
		articles = append(articles, NewArticle(e, string(rune('a'+i)), seen))
	}

	groups := NewClusterer().Cluster(articles)

	if len(groups) != 1 {
		t.Fatalf("syndicated copies form %d stories; want 1", len(groups))
	}
	if n := len(groups[0].Articles); n != 3 {
		t.Fatalf("story holds %d articles; want all 3 copies", n)
	}
}
