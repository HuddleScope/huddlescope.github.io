package domain

import (
	"testing"
	"time"
)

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
