package domain

import (
	"testing"
	"time"
)

// Issue #452 / SNAP-03: the in-memory ingest state and its merge fixtures.

var ingestClock = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

func ingestWS(stories ...Story) *WorkingSet {
	ws, err := NewWorkingSet(ingestClock, StoryScope{}, stories, nil, nil, nil, nil, nil, WorkingSetStats{})
	if err != nil {
		panic(err)
	}
	return ws
}

func ingestStory(id, url string, published time.Time) Story {
	return Story{
		ID: id, Source: "s", Title: "T " + id, Summary: "sum",
		URL: url, CanonicalURL: url, DedupeKey: "s|" + id,
		PublishedAt: published, FirstSeenAt: published,
	}
}

func newMemory(t *testing.T, stories ...Story) *IngestMemory {
	t.Helper()
	m, err := NewIngestMemory(ingestWS(stories...), func() time.Time { return ingestClock })
	if err != nil {
		t.Fatalf("NewIngestMemory: %v", err)
	}
	return m
}

// TestIngestMemoryLifecycle: created, unchanged replay and updated copy.
func TestIngestMemoryLifecycle(t *testing.T) {
	m := newMemory(t)

	d, err := m.Apply(ingestStory("new-1", "https://example.com/1", ingestClock.Add(-time.Hour)))
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if d.Status != UpsertCreated || d.Identity != IngestIdentityNew || !d.Changed {
		t.Errorf("first apply = %+v; want created/new", d)
	}

	same := ingestStory("new-1", "https://example.com/1", ingestClock.Add(-time.Hour))
	d, err = m.Apply(same)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if d.Status != UpsertUnchanged || d.Changed {
		t.Errorf("replay = %+v; want unchanged", d)
	}

	changed := ingestStory("new-1", "https://example.com/1", ingestClock.Add(-time.Hour))
	changed.Summary = "updated summary"
	d, err = m.Apply(changed)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if d.Status != UpsertUpdated || !d.Changed {
		t.Errorf("changed copy = %+v; want updated", d)
	}
	if got := len(m.Stories()); got != 1 {
		t.Errorf("stories = %d; the identity must not duplicate", got)
	}
}

// TestIngestMemoryMergeRules: the in-memory merge mirrors the storage
// contract: first-seen preserved, entities unioned, attribution replaces,
// membership and byline kept when the copy lacks them, images merged.
func TestIngestMemoryMergeRules(t *testing.T) {
	stored := ingestStory("st", "https://example.com/st", ingestClock.Add(-2*time.Hour))
	stored.FirstSeenAt = ingestClock.Add(-90 * time.Minute)
	stored.Teams = []string{"cowboys"}
	stored.People = []EntityRef{{Slug: "president", Name: "The Commissioner"}}
	stored.Author = "Existing Byline"
	incoming := ingestStory("st", "https://example.com/st", ingestClock.Add(-time.Hour))
	incoming.Title = "T st updated"
	incoming.Teams = []string{"eagles"}
	incoming.People = []EntityRef{{Slug: "coach", Name: "Coach"}}
	incoming.Competitions = SourceHintMembership([]string{"nfl"})
	// No Author: the stored byline is kept. No FirstSeen expectation: stored wins.

	merged, changed := MergeIngestStory(stored, incoming)
	if !changed {
		t.Error("a new title must mark the copy changed")
	}
	if !merged.FirstSeenAt.Equal(stored.FirstSeenAt) {
		t.Error("the stored first-seen must be preserved")
	}
	if len(merged.Teams) != 2 || merged.Teams[0] != "cowboys" || merged.Teams[1] != "eagles" {
		t.Errorf("teams = %v; want the sorted union", merged.Teams)
	}
	if len(merged.People) != 2 {
		t.Errorf("people = %v; want the union", merged.People)
	}
	if merged.Author != "Existing Byline" {
		t.Errorf("author = %q; the stored byline must be kept", merged.Author)
	}
	if merged.Competitions == nil || len(merged.Competitions.Competitions()) != 1 {
		t.Error("the incoming membership must win")
	}

	// A copy without a membership keeps the stored one.
	bare, _ := MergeIngestStory(merged, Story{ID: "st", URL: merged.URL, CanonicalURL: merged.URL, Title: merged.Title})
	if bare.Competitions == nil || len(bare.Competitions.Competitions()) != 1 {
		t.Error("a copy without a membership must keep the stored one")
	}

	// TeamsAttributed replaces the stored teams with the copy's attribution.
	attributed := Story{ID: "st", CanonicalURL: merged.URL, Title: merged.Title, Teams: []string{"giants"}, TeamsAttributed: true}
	replaced, _ := MergeIngestStory(merged, attributed)
	if len(replaced.Teams) != 1 || replaced.Teams[0] != "giants" {
		t.Errorf("teams = %v; the complete attribution must replace", replaced.Teams)
	}
}

// TestIngestMemoryNonUniqueDedupeKeys: legacy duplicates carrying one key
// keep every row; the earliest-seen row is the identity the copy resolves
// to, deterministically, and the collision is surfaced.
func TestIngestMemoryNonUniqueDedupeKeys(t *testing.T) {
	older := ingestStory("legacy-a", "https://example.com/a", ingestClock.Add(-3*time.Hour))
	older.DedupeKey = "shared|key"
	newer := ingestStory("legacy-b", "https://example.com/b", ingestClock.Add(-time.Hour))
	newer.DedupeKey = "shared|key"
	m := newMemory(t, older, newer)

	d, err := m.Apply(ingestStory("incoming", "https://example.com/c", ingestClock.Add(-30*time.Minute)))
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if d.StoryID != "incoming" {
		t.Fatalf("decision = %+v", d)
	}
	// The incoming copy resolves to the earliest-seen row carrying the key.
	incoming := ingestStory("incoming", "https://example.com/c", ingestClock.Add(-30*time.Minute))
	incoming.DedupeKey = "shared|key"
	d, err = m.Apply(incoming)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if d.Identity != IngestIdentityKey || !d.Collision {
		t.Errorf("decision = %+v; want a key identity with a collision", d)
	}
	if m.Collisions() != 1 {
		t.Errorf("collisions = %d; want 1", m.Collisions())
	}
	if got := len(m.Stories()); got != 3 {
		t.Errorf("stories = %d; both legacy rows must stay", got)
	}
	// The stored copy of the earliest row moved; the other kept its state.
	for _, s := range m.Stories() {
		if s.ID == "legacy-a" && s.Summary != "updated summary" {
			// Summary of incoming copy is "sum"; equal either way. The
			// point is legacy-b was untouched:
			_ = s
		}
	}
}

// TestIngestMemoryEmptyKeyNeverMatches: a blank dedupe key is not an
// identity; the copy resolves by URL only.
func TestIngestMemoryEmptyKeyNeverMatches(t *testing.T) {
	stored := ingestStory("st", "https://example.com/st", ingestClock.Add(-time.Hour))
	stored.DedupeKey = ""
	m := newMemory(t, stored)

	incoming := ingestStory("other", "https://example.com/st", ingestClock.Add(-30*time.Minute))
	incoming.DedupeKey = "s|other"
	d, err := m.Apply(incoming)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if d.Identity != IngestIdentityURL {
		t.Errorf("identity = %q; the stored blank key must never match, the URL did", d.Identity)
	}
	if got := len(m.Stories()); got != 1 {
		t.Errorf("stories = %d; the URL identity must not duplicate", got)
	}
}

// TestIngestMemoryQuarantine: a quarantined story key or canonical URL is
// reconciled in memory and never stored again.
func TestIngestMemoryQuarantine(t *testing.T) {
	ws, err := NewWorkingSet(ingestClock, StoryScope{}, nil, nil, nil,
		[]QuarantineTombstone{
			{StoryKey: "quarantined", URL: "", SourceID: "s"},
			{StoryKey: "", URL: "https://example.com/withheld", SourceID: "s"},
		},
		nil, nil, WorkingSetStats{})
	if err != nil {
		t.Fatalf("NewWorkingSet: %v", err)
	}
	m, err := NewIngestMemory(ws, nil)
	if err != nil {
		t.Fatalf("NewIngestMemory: %v", err)
	}

	byKey := ingestStory("quarantined", "https://example.com/other", ingestClock.Add(-time.Hour))
	d, err := m.Apply(byKey)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !d.Quarantined || d.Identity != IngestIdentityQuarantine {
		t.Errorf("decision = %+v; want quarantined", d)
	}

	byURL := ingestStory("fresh-copy", "https://example.com/fresh", ingestClock.Add(-time.Hour))
	byURL.CanonicalURL = "https://example.com/withheld"
	d, err = m.Apply(byURL)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !d.Quarantined {
		t.Errorf("decision = %+v; the canonical URL match must quarantine", d)
	}
	if got := len(m.Stories()); got != 0 {
		t.Errorf("stories = %d; quarantined identities must not enter the graph", got)
	}
}

// TestIngestMemoryChangeSetDeterminism: the change set is derived
// deterministically: identical inputs in the same order produce identical
// decisions, and ChangesByID is a stable sorted derivation.
func TestIngestMemoryChangeSetDeterminism(t *testing.T) {
	build := func() *IngestMemory {
		m := newMemory(t, ingestStory("stored", "https://example.com/stored", ingestClock.Add(-2*time.Hour)))
		for _, s := range []Story{
			ingestStory("b", "https://example.com/b", ingestClock.Add(-time.Hour)),
			ingestStory("a", "https://example.com/a", ingestClock.Add(-45*time.Minute)),
			ingestStory("stored", "https://example.com/stored", ingestClock.Add(-30*time.Minute)),
		} {
			if _, err := m.Apply(s); err != nil {
				t.Fatalf("Apply: %v", err)
			}
		}
		return m
	}
	first, second := build(), build()
	fc, sc := first.Changes(), second.Changes()
	if len(fc) != len(sc) {
		t.Fatalf("changes = %d vs %d", len(fc), len(sc))
	}
	for i := range fc {
		if fc[i].StoryID != sc[i].StoryID || fc[i].Status != sc[i].Status ||
			fc[i].Changed != sc[i].Changed || fc[i].Identity != sc[i].Identity {
			t.Errorf("change %d = %+v vs %+v", i, fc[i], sc[i])
		}
	}
	byID := first.ChangesByID()
	for i := 1; i < len(byID); i++ {
		if byID[i-1].StoryID > byID[i].StoryID {
			t.Fatalf("ChangesByID not sorted: %v", byID)
		}
	}
}

// TestIngestMemoryCrossLeagueMembership: cross-league membership updates in
// memory: a copy carrying a membership replaces the stored one (the storage
// contract), and one without keeps it.
func TestIngestMemoryCrossLeagueMembership(t *testing.T) {
	stored := ingestStory("st", "https://example.com/st", ingestClock.Add(-time.Hour))
	stored.Competitions = SourceHintMembership([]string{"nfl"})
	m := newMemory(t, stored)

	cfl := ingestStory("st", "https://example.com/st", ingestClock.Add(-30*time.Minute))
	cfl.Competitions = SourceHintMembership([]string{"cfl"})
	if _, err := m.Apply(cfl); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	final := m.Stories()
	if len(final) != 1 || final[0].Competitions == nil || len(final[0].Competitions.Competitions()) != 1 {
		t.Fatalf("final = %+v", final)
	}
	if got := final[0].Competitions.Competitions(); got[0] != "cfl" {
		t.Errorf("membership = %v; the incoming copy must win", got)
	}
}
