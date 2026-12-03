package sqlite

import (
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestUpsert_KeepsStoredByline (issue #340): the feed byline is evidence
// input; a later fetch that omits it must not erase it, and a new byline
// replaces it.
func TestUpsert_KeepsStoredByline(t *testing.T) {
	repo, err := NewRepository("")
	if err != nil {
		t.Fatalf("NewRepository() error = %v", err)
	}
	defer func() { _ = repo.Close() }()

	story := domain.Story{
		ID: "byline-1", Title: "Shough injury update", Source: "cbs", PublishedAt: now(),
		Summary: "Shough reportedly hurt his ankle.", URL: "https://example.com/1",
		GUID: "guid-b1", DedupeKey: "cbs|guid-b1", Author: "Jonathan Jones",
	}
	get := func() string {
		t.Helper()
		stories, err := repo.List()
		if err != nil {
			t.Fatalf("List() error = %v", err)
		}
		for _, s := range stories {
			if s.ID == story.ID {
				return s.Author
			}
		}
		t.Fatalf("story %s not found", story.ID)
		return ""
	}

	if _, err := repo.Upsert(story); err != nil {
		t.Fatalf("Upsert() error = %v", err)
	}
	if got := get(); got != "Jonathan Jones" {
		t.Fatalf("author after insert = %q", got)
	}

	without := story
	without.Author = ""
	if _, err := repo.Upsert(without); err != nil {
		t.Fatalf("Upsert() error = %v", err)
	}
	if got := get(); got != "Jonathan Jones" {
		t.Fatalf("author after byline-less fetch = %q, want kept", got)
	}

	changed := story
	changed.Author = "Pete Prisco"
	if _, err := repo.Upsert(changed); err != nil {
		t.Fatalf("Upsert() error = %v", err)
	}
	if got := get(); got != "Pete Prisco" {
		t.Fatalf("author after new byline = %q", got)
	}
}
