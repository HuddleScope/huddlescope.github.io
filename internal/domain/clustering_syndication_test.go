package domain

import (
	"testing"
	"time"
)

// An aggregator republishing a team-blog article keeps the title and the
// publication instant but replaces the summary, so the entities extracted
// from each copy differ. The copies are one story: they must cluster
// together instead of forming two groups with the same group ID (the
// publish-site failure "league section lists story twice").
func TestClusterer_SyndicatedCopyJoinsDespiteDisjointEntities(t *testing.T) {
	c := NewClusterer()
	at := time.Date(2026, 12, 2, 16, 57, 55, 0, time.UTC)
	original := FeedEntry{
		Title:       "Miami Dolphins land top quarterback in first mock draft",
		Source:      "team-blog",
		PublishedAt: at,
		Summary:     "The Miami Dolphins are having a rough season, to put it lightly.",
		URL:         "https://team-blog.example/dolphins-mock",
		Teams:       []string{"dolphins", "tua-tagovailoa"},
	}
	copyEntry := FeedEntry{
		Title:       "Miami Dolphins land top quarterback in first mock draft",
		Source:      "aggregator",
		PublishedAt: at,
		Summary:     "Will the draft bring a star quarterback?",
		URL:         "https://aggregator.example/nfl/dolphins-mock-123",
		Teams:       []string{"draft-prospect"},
	}
	articles := []Article{
		NewArticle(original, "a1", at.Format(time.RFC3339)),
		NewArticle(copyEntry, "a2", at.Format(time.RFC3339)),
	}

	groups, decisions := c.ClusterWithDecisions(articles)
	if len(groups) != 1 {
		t.Fatalf("syndicated copy produced %d groups; want 1", len(groups))
	}
	if len(decisions) != 1 || decisions[0].Reason != "syndicated" {
		t.Fatalf("decisions = %+v; want one \"syndicated\" join", decisions)
	}
}

// The syndicated fast path needs the same instant: the same headline an hour
// later with disjoint entities is left to the regular gates.
func TestClusterer_SameTitleDifferentTimeIsNotSyndicated(t *testing.T) {
	c := NewClusterer()
	at := time.Date(2026, 12, 2, 16, 0, 0, 0, time.UTC)
	a := FeedEntry{Title: "Chiefs make 2 roster moves", Source: "s1", PublishedAt: at,
		Summary: "Kansas City signed a receiver.", URL: "https://s1.example/a", Teams: []string{"chiefs"}}
	b := FeedEntry{Title: "Chiefs make 2 roster moves", Source: "s2", PublishedAt: at.Add(time.Hour),
		Summary: "Detroit waived a lineman.", URL: "https://s2.example/b", Teams: []string{"lions"}}
	ex := c.ExplainJoin(NewArticle(b, "b", at.Format(time.RFC3339)), NewArticle(a, "a", at.Format(time.RFC3339)))
	if ex.Reason == "syndicated" {
		t.Fatalf("ExplainJoin = %+v; the syndicated path needs the same instant", ex)
	}
}

func TestEnsureUniqueGroupIDs(t *testing.T) {
	groups := []StoryGroup{
		{ID: "dup", Articles: []Article{{ID: "t|blog|x"}}},
		{ID: "other", Articles: []Article{{ID: "o"}}},
		{ID: "dup", Articles: []Article{{ID: "t|aggregator|x"}}},
		{ID: "dup", Articles: []Article{{ID: "t|third|x"}}},
	}
	EnsureUniqueGroupIDs(groups)
	if groups[0].ID != "dup" || groups[1].ID != "other" {
		t.Fatalf("non-colliding and first colliding IDs must be kept: %q %q", groups[0].ID, groups[1].ID)
	}
	seen := map[string]bool{}
	for _, g := range groups {
		if seen[g.ID] {
			t.Fatalf("ID %q is still shared: %+v", g.ID, groups)
		}
		seen[g.ID] = true
	}

	// Deterministic: the same partition yields the same IDs.
	again := []StoryGroup{
		{ID: "dup", Articles: []Article{{ID: "t|blog|x"}}},
		{ID: "other", Articles: []Article{{ID: "o"}}},
		{ID: "dup", Articles: []Article{{ID: "t|aggregator|x"}}},
		{ID: "dup", Articles: []Article{{ID: "t|third|x"}}},
	}
	EnsureUniqueGroupIDs(again)
	for i := range groups {
		if groups[i].ID != again[i].ID {
			t.Fatalf("group %d ID %q then %q; want deterministic", i, groups[i].ID, again[i].ID)
		}
	}
}
