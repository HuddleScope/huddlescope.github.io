package domain

import (
	"testing"
	"time"
)

// Issue #451 / SNAP-02: the bounded working set and its deterministic keys.

var wsClock = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

func wsStoryAt(id string, published time.Time, leagues ...string) Story {
	s := Story{
		ID: id, Source: "s-" + id, Title: "Story " + id, Summary: "sum",
		URL: "https://example.com/" + id, CanonicalURL: "https://example.com/" + id,
		DedupeKey: "s-" + id + "|" + id, PublishedAt: published,
		Competitions: SourceHintMembership(leagues),
	}
	return s
}

// TestNewWorkingSetIndexes: the stable-ID maps find every loaded row, and
// the derived indexes answer the deterministic lookups.
func TestNewWorkingSetIndexes(t *testing.T) {
	stories := []Story{
		wsStoryAt("b", wsClock.Add(-2*time.Hour), "nfl"),
		wsStoryAt("a", wsClock.Add(-time.Hour), "nfl"),
		wsStoryAt("c", wsClock.Add(-90*time.Minute), "cfl"),
	}
	ws, err := NewWorkingSet(wsClock, StoryScope{}, stories,
		[]Article{{ID: "art-a", SourceID: "s-a"}}, nil, nil, nil, nil, WorkingSetStats{})
	if err != nil {
		t.Fatalf("NewWorkingSet: %v", err)
	}
	if ws.Story("b") == nil || ws.Article("art-a") == nil {
		t.Error("stable-ID lookups must find the loaded rows")
	}
	if ws.Story("missing") != nil || ws.Article("missing") != nil {
		t.Error("unknown IDs must return nil, not a zero value")
	}
	if got := ws.StoriesInCompetition("cfl"); len(got) != 1 || got[0].ID != "c" {
		t.Errorf("competition index = %v; want story c", got)
	}
	// Ordering: newest first, then story ID.
	if got := ws.StoriesInCompetition("nfl"); len(got) != 2 || got[0].ID != "a" || got[1].ID != "b" {
		t.Errorf("nfl order = %v; want a then b", storyOrder(got))
	}
	if ws.EstimatedBytes() <= 0 {
		t.Error("EstimatedBytes must be positive for a non-empty set")
	}
	if ws.Revision == "" {
		t.Error("the revision must be derived")
	}
}

func storyOrder(stories []Story) []string {
	out := make([]string, 0, len(stories))
	for _, s := range stories {
		out = append(out, s.ID)
	}
	return out
}

// TestNewWorkingSetDeterministicKeys: non-unique dedupe keys keep every row
// in a deterministic order (newest first, then ID); empty keys never match,
// so no accidental cross-source merge can happen.
func TestNewWorkingSetDeterministicKeys(t *testing.T) {
	older := wsStoryAt("older", wsClock.Add(-2*time.Hour), "nfl")
	older.DedupeKey = "shared|key"
	newer := wsStoryAt("newer", wsClock.Add(-time.Hour), "nfl")
	newer.DedupeKey = "shared|key"
	noKey := wsStoryAt("nokey", wsClock.Add(-30*time.Minute), "nfl")
	noKey.DedupeKey = ""

	ws, err := NewWorkingSet(wsClock, StoryScope{}, []Story{newer, older, noKey}, nil, nil, nil, nil, nil, WorkingSetStats{})
	if err != nil {
		t.Fatalf("NewWorkingSet: %v", err)
	}
	matches := ws.DedupeMatches("shared|key")
	if len(matches) != 2 || matches[0].ID != "newer" || matches[1].ID != "older" {
		t.Errorf("dedupe matches = %v; want [newer older]", storyOrder(matches))
	}
	if got := ws.DedupeMatches(""); len(got) != 0 {
		t.Errorf("empty dedupe key matched %d rows; it must never match", len(got))
	}
	if got := ws.DedupeMatches("  "); len(got) != 0 {
		t.Error("a whitespace dedupe key must never match")
	}
	if got := ws.URLMatches("https://example.com/older"); len(got) != 1 || got[0].ID != "older" {
		t.Errorf("URLMatches = %v; want older", storyOrder(got))
	}
	if got := ws.URLMatches(""); len(got) != 0 {
		t.Error("an empty URL must never match")
	}
}

// TestWorkingSetRevisionStability: the revision is deterministic for the
// same content and changes with any dataset change; two independently built
// sets with the same rows agree.
func TestWorkingSetRevisionStability(t *testing.T) {
	stories := []Story{wsStoryAt("a", wsClock.Add(-time.Hour), "nfl")}
	articles := []Article{{ID: "art-a", SourceID: "s-a"}}
	build := func() *WorkingSet {
		ws, err := NewWorkingSet(wsClock, StoryScope{}, stories, articles, nil, nil, nil, nil, WorkingSetStats{})
		if err != nil {
			t.Fatalf("NewWorkingSet: %v", err)
		}
		return ws
	}
	first, second := build(), build()
	if first.Revision != second.Revision {
		t.Error("the same content must derive the same revision")
	}
	changed, err := NewWorkingSet(wsClock, StoryScope{}, []Story{
		wsStoryAt("a", wsClock.Add(-time.Hour), "nfl"),
		wsStoryAt("b", wsClock.Add(-30*time.Minute), "nfl"),
	}, articles, nil, nil, nil, nil, WorkingSetStats{})
	if err != nil {
		t.Fatalf("NewWorkingSet: %v", err)
	}
	if changed.Revision == first.Revision {
		t.Error("a changed dataset must change the revision")
	}
}

// TestNewWorkingSetValidation: an internally inconsistent working set is
// never valid.
func TestNewWorkingSetValidation(t *testing.T) {
	if _, err := NewWorkingSet(wsClock, StoryScope{}, []Story{{ID: ""}}, nil, nil, nil, nil, nil, WorkingSetStats{}); err == nil {
		t.Error("a story without an ID must fail the load")
	}
	dup := wsStoryAt("dup", wsClock, "nfl")
	if _, err := NewWorkingSet(wsClock, StoryScope{}, []Story{dup, dup}, nil, nil, nil, nil, nil, WorkingSetStats{}); err == nil {
		t.Error("duplicate story IDs must fail the load")
	}
	dupArticle := Article{ID: "art", SourceID: "s"}
	if _, err := NewWorkingSet(wsClock, StoryScope{}, nil, []Article{dupArticle, dupArticle}, nil, nil, nil, nil, WorkingSetStats{}); err == nil {
		t.Error("duplicate article IDs must fail the load")
	}
	empty := Article{ID: "", SourceID: "s"}
	if _, err := NewWorkingSet(wsClock, StoryScope{}, nil, []Article{empty}, nil, nil, nil, nil, WorkingSetStats{}); err == nil {
		t.Error("an article without an ID must fail the load")
	}
}

// TestWorkingSetLimitsWithDefaults: zero bounds take the documented
// defaults; negative bounds are configuration errors.
func TestWorkingSetLimitsWithDefaults(t *testing.T) {
	limits, err := WorkingSetLimits{}.WithDefaults()
	if err != nil {
		t.Fatalf("WithDefaults: %v", err)
	}
	if limits.MaxStories != DefaultWorkingSetMaxStories || limits.MaxArticles != DefaultWorkingSetMaxArticles ||
		limits.MaxRules != DefaultWorkingSetMaxRules || limits.MaxTombstones != DefaultWorkingSetMaxTombstones ||
		limits.MaxBytes != DefaultWorkingSetMaxBytes {
		t.Errorf("defaults = %+v", limits)
	}
	partial, err := WorkingSetLimits{MaxStories: 10}.WithDefaults()
	if err != nil || partial.MaxStories != 10 || partial.MaxArticles != DefaultWorkingSetMaxArticles {
		t.Errorf("partial = %+v %v", partial, err)
	}
	if _, err := (WorkingSetLimits{MaxBytes: -1}).WithDefaults(); err == nil {
		t.Error("negative bounds must be rejected")
	}
}

// TestWorkingSetScopeAndEmpty: an empty window loads successfully with a
// usable revision — an empty working set is a load, not an error.
func TestWorkingSetScopeAndEmpty(t *testing.T) {
	ws, err := NewWorkingSet(wsClock, StoryScope{Competitions: []string{"nfl"}}, nil, nil, nil, nil, nil, nil, WorkingSetStats{})
	if err != nil {
		t.Fatalf("NewWorkingSet: %v", err)
	}
	if len(ws.Stories) != 0 || ws.Revision == "" {
		t.Errorf("empty set = %+v", ws)
	}
	if ws.Story("x") != nil {
		t.Error("lookups on an empty set must return nil")
	}
	if got := ws.StoriesInCompetition("nfl"); got == nil && len(got) != 0 {
		t.Errorf("empty competition index = %v", got)
	}
	// The as-of instant feeds the revision: a different clock produces a
	// different revision for the same rows.
	other, err := NewWorkingSet(wsClock.Add(time.Hour), StoryScope{Competitions: []string{"nfl"}}, nil, nil, nil, nil, nil, nil, WorkingSetStats{})
	if err != nil {
		t.Fatalf("NewWorkingSet: %v", err)
	}
	if other.Revision == ws.Revision {
		t.Error("the as-of instant must feed the revision")
	}
}
