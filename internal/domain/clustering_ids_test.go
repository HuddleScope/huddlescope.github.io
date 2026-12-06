package domain

import (
	"testing"
	"time"
)

// A syndicated copy with the same headline and timestamp that clustering
// keeps in its own group (here: disjoint teams) must not share the
// original's story ID. Two groups with one ID made the publish workflow fail
// with `league section "nfl" lists story ... twice`.
func TestCluster_SyndicatedCopiesGetDistinctIDs(t *testing.T) {
	at := time.Date(2026, 12, 2, 16, 57, 55, 0, time.UTC).Format(time.RFC3339)
	title := NormalizeTitle("Miami Dolphins land top quarterback in first Dane Brugler mock")
	blog := Article{ID: "blog-1", SourceID: "thephinsider", Title: title, PublishedAt: at,
		URL: "https://thephinsider.example/a", Teams: []string{"los-angeles-chargers", "tennessee-titans"}}
	copyA := Article{ID: "yahoo-1", SourceID: "yahoo-sports-nfl", Title: title, PublishedAt: at,
		URL: "https://yahoo.example/a", Teams: []string{"miami-dolphins"}}
	other := Article{ID: "other-1", SourceID: "espn-nfl", Title: NormalizeTitle("Bears sign a kicker"),
		PublishedAt: at, URL: "https://espn.example/b"}

	c := leagueClusterer()
	first := c.Cluster([]Article{blog, copyA, other})
	second := c.Cluster([]Article{other, copyA, blog})
	if len(first) != 3 {
		t.Fatalf("got %d groups, want 3 (the copy is kept apart)", len(first))
	}
	ids := map[string]string{}
	for _, g := range first {
		if prev, dup := ids[g.ID]; dup {
			t.Fatalf("groups %s and %s share ID %s", prev, g.Articles[0].ID, g.ID)
		}
		ids[g.ID] = g.Articles[0].ID
	}
	// Deterministic whatever the input order.
	for _, g := range second {
		if ids[g.ID] != g.Articles[0].ID {
			t.Fatalf("ID %s names %s in one run and %s in the other", g.ID, ids[g.ID], g.Articles[0].ID)
		}
	}
	// Unique IDs are unchanged, and the first colliding group keeps the
	// base ID, so stored correction rules and history keep resolving.
	base := computeGroupID([]Article{blog})
	if ids[base] != "blog-1" {
		t.Fatalf("base ID %s names %q, want blog-1", base, ids[base])
	}
	if id := computeGroupID([]Article{other}); ids[id] != "other-1" {
		t.Fatalf("a non-colliding group changed ID")
	}
}

func TestApplyCorrections_KeepsIDsUnique(t *testing.T) {
	at := time.Date(2026, 12, 2, 16, 0, 0, 0, time.UTC).Format(time.RFC3339)
	a := Article{ID: "a", SourceID: "s1", Title: "same headline", PublishedAt: at}
	b := Article{ID: "b", SourceID: "s2", Title: "same headline", PublishedAt: at}
	// Splitting the syndicated copy out of a story leaves two groups with
	// the same headline and timestamp.
	g := NewStoryGroup(a)
	g.AddArticle(b)
	out, err := ApplyCorrections([]StoryGroup{g}, []CorrectionRule{{ID: "r1", Kind: CorrectionSplit, StoryID: g.ID, ArticleIDs: []string{"b"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 {
		t.Fatalf("got %d groups, want 2", len(out))
	}
	if out[0].ID == out[1].ID {
		t.Fatalf("both groups have ID %s", out[0].ID)
	}
}
