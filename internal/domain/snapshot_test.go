package domain

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestBuildSnapshot_Empty(t *testing.T) {
	registry := NewTeamRegistry()
	scorer := NewScorer()
	resolver := NewStaticSourceResolver(map[string]string{"test": "Test"})

	snap, err := BuildSnapshot(
		[]Story{},
		[]StoryGroup{},
		scorer,
		time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC),
		resolver,
		registry,
		10,
	)
	if err != nil {
		t.Fatalf("BuildSnapshot(empty) failed: %v", err)
	}

	if snap.Version != SnapshotVersion {
		t.Errorf("Version = %q; want %q", snap.Version, SnapshotVersion)
	}
	if len(snap.Stories) != 0 {
		t.Errorf("Stories length = %d; want 0", len(snap.Stories))
	}
	if len(snap.Latest) != 0 {
		t.Errorf("Latest length = %d; want 0", len(snap.Latest))
	}
	if len(snap.Teams) != 0 {
		t.Errorf("Teams length = %d; want 0", len(snap.Teams))
	}
}

func TestBuildSnapshot_Determinism(t *testing.T) {
	registry := NewTeamRegistry()
	scorer := NewScorer()
	resolver := NewStaticSourceResolver(map[string]string{"test": "Test"})

	articles := []Article{
		{ID: "a1", SourceID: "test", Title: "Story A", Summary: "Summary A", URL: "http://example.com/a", PublishedAt: "2024-01-01T10:00:00Z"},
		{ID: "a2", SourceID: "test", Title: "Story B", Summary: "Summary B", URL: "http://example.com/b", PublishedAt: "2024-01-02T10:00:00Z"},
	}

	groups := []StoryGroup{
		{ID: "g1", Headline: "Story A", Articles: articles, FirstPublishedAt: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC), LastPublishedAt: time.Date(2024, 1, 2, 10, 0, 0, 0, time.UTC)},
	}

	stories := []Story{
		{ID: "g1", Title: "Story A", Source: "test", Summary: "Summary A", URL: "http://example.com/a", PublishedAt: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC)},
	}

	// Build twice and compare bytes
	now := time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC)
	snap1, err1 := BuildSnapshot(stories, groups, scorer, now, resolver, registry, 10)
	if err1 != nil {
		t.Fatalf("first build failed: %v", err1)
	}
	b1, err := snap1.Render()
	if err != nil {
		t.Fatalf("first render failed: %v", err)
	}

	// Second build
	snap2, err2 := BuildSnapshot(stories, groups, scorer, now, resolver, registry, 10)
	if err2 != nil {
		t.Fatalf("second build failed: %v", err2)
	}
	b2, err := snap2.Render()
	if err != nil {
		t.Fatalf("second render failed: %v", err)
	}

	// Content should be identical (ignore generatedAt which differs)
	if string(b1) != string(b2) {
		t.Errorf("Content differs between builds")
		t.Logf("First:\n%s", string(b1))
		t.Logf("Second:\n%s", string(b2))
	}
}

func TestBuildSnapshot_SortOrder(t *testing.T) {
	registry := NewTeamRegistry()
	scorer := NewScorer()
	resolver := NewStaticSourceResolver(map[string]string{
		"espn": "ESPN",
		"nfl":  "NFL.com",
	})

	articles := []Article{
		{ID: "a1", SourceID: "nfl", Title: "NFL Story", Summary: "NFL summary", URL: "http://nfl.com/a", PublishedAt: "2024-01-01T10:00:00Z"},
		{ID: "a2", SourceID: "espn", Title: "ESPN Story", Summary: "ESPN summary", URL: "http://espn.com/a", PublishedAt: "2024-01-01T11:00:00Z"},
	}

	groups := []StoryGroup{
		{ID: "g1", Headline: "NFL Story", Articles: articles, FirstPublishedAt: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC), LastPublishedAt: time.Date(2024, 1, 1, 11, 0, 0, 0, time.UTC)},
	}

	stories := []Story{
		{ID: "g1", Title: "NFL Story", Source: "nfl", Summary: "NFL summary", URL: "http://nfl.com/a", PublishedAt: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC)},
	}

	now := time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC)
	snap, err := BuildSnapshot(stories, groups, scorer, now, resolver, registry, 10)
	if err != nil {
		t.Fatalf("BuildSnapshot failed: %v", err)
	}

	// Publishers should be sorted by ID
	if len(snap.Stories) == 0 {
		t.Fatal("no stories")
	}
	if len(snap.Stories[0].Publishers) != 2 {
		t.Fatalf("expected 2 publishers, got %d", len(snap.Stories[0].Publishers))
	}
	if snap.Stories[0].Publishers[0].ID != "espn" {
		t.Errorf("publishers not sorted by ID: first is %s", snap.Stories[0].Publishers[0].ID)
	}
	if snap.Stories[0].Publishers[1].ID != "nfl" {
		t.Errorf("publishers not sorted by ID: second is %s", snap.Stories[0].Publishers[1].ID)
	}
}

func TestBuildSnapshot_Latest(t *testing.T) {
	registry := NewTeamRegistry()
	scorer := NewScorer()
	resolver := NewStaticSourceResolver(map[string]string{"test": "Test"})

	stories := []Story{
		{ID: "s1", Title: "Old Story", Source: "test", Summary: "Old", URL: "http://example.com/old", PublishedAt: time.Date(2023, 1, 1, 10, 0, 0, 0, time.UTC)},
		{ID: "s2", Title: "Recent Story", Source: "test", Summary: "Recent", URL: "http://example.com/recent", PublishedAt: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC)},
		{ID: "s3", Title: "Newest Story", Source: "test", Summary: "Newest", URL: "http://example.com/newest", PublishedAt: time.Date(2024, 6, 1, 10, 0, 0, 0, time.UTC)},
		{ID: "s4", Title: "No URL", Source: "test", Summary: "No URL", URL: "", PublishedAt: time.Date(2024, 2, 1, 10, 0, 0, 0, time.UTC)},
	}

	now := time.Date(2024, 12, 1, 12, 0, 0, 0, time.UTC)
	snap, err := BuildSnapshot(stories, nil, scorer, now, resolver, registry, 3)
	if err != nil {
		t.Fatalf("BuildSnapshot failed: %v", err)
	}

	if len(snap.Latest) != 3 {
		t.Errorf("Latest count = %d; want 3", len(snap.Latest))
	}

	// Should be sorted by publishedAt desc; s4 (no URL) should be skipped
	if len(snap.Latest) > 0 && snap.Latest[0].Title != "Newest Story" {
		t.Errorf("First latest = %s; want Newest Story", snap.Latest[0].Title)
	}
	if len(snap.Latest) > 1 && snap.Latest[1].Title != "Recent Story" {
		t.Errorf("Second latest = %s; want Recent Story", snap.Latest[1].Title)
	}
}

func TestBuildSnapshot_Teams(t *testing.T) {
	scorer := NewScorer()
	resolver := NewStaticSourceResolver(map[string]string{"test": "Test"})
	registry := NewTeamRegistry(Team{
		Slug:         "giants",
		Name:         "New York Giants",
		ShortName:    "Giants",
		Abbreviation: "NYG",
		Aliases:      []string{"Big Blue", "Giant"},
	})

	stories := []Story{
		{ID: "s1", Title: "Giants win", Source: "test", Summary: "Giants won", URL: "http://example.com", PublishedAt: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC)},
	}

	now := time.Date(2024, 12, 1, 12, 0, 0, 0, time.UTC)
	snap, err := BuildSnapshot(stories, nil, scorer, now, resolver, registry, 10)
	if err != nil {
		t.Fatalf("BuildSnapshot failed: %v", err)
	}

	if len(snap.Teams) != 1 {
		t.Fatalf("Teams count = %d; want 1", len(snap.Teams))
	}
	if snap.Teams[0].Slug != "giants" {
		t.Errorf("Team slug = %s; want giants", snap.Teams[0].Slug)
	}
}

func TestSnapshot_Validate_Success(t *testing.T) {
	snap := Snapshot{
		Version: SnapshotVersion,
		Stories: []SnapshotStory{
			{
				ID:               "s1",
				Title:            "Title",
				Summary:          "Summary",
				FirstPublishedAt: "2024-01-01T00:00:00Z",
				LastPublishedAt:  "2024-01-02T00:00:00Z",
				Score:            80.5,
				EvidenceLevel:    EvidenceConfirmed,
				Publishers: []PublisherRef{
					{ID: "src1", Name: "Source 1", URL: "http://example.com/1"},
				},
			},
		},
		Latest: []SnapshotArticle{
			{SourceID: "src1", SourceName: "Source 1", Title: "Latest", URL: "http://example.com/latest", PublishedAt: "2024-01-03T00:00:00Z"},
		},
		Teams: []SnapshotTeam{
			{Slug: "giants", Name: "New York Giants", ShortName: "Giants", Abbreviation: "NYG"},
		},
	}

	if err := snap.Validate(); err != nil {
		t.Fatalf("Validate() returned error: %v", err)
	}
}

func TestSnapshot_Validate_Version(t *testing.T) {
	snap := Snapshot{
		Version: "invalid",
		Stories: []SnapshotStory{{ID: "s1", Title: "T", Summary: "S", FirstPublishedAt: "2024-01-01T00:00:00Z", LastPublishedAt: "2024-01-02T00:00:00Z", Score: 80, EvidenceLevel: EvidenceConfirmed, Publishers: []PublisherRef{{ID: "src1", Name: "S1", URL: "http://ex.com"}}}},
		Latest:  []SnapshotArticle{{SourceID: "src1", SourceName: "S1", Title: "L", URL: "http://ex.com", PublishedAt: "2024-01-03T00:00:00Z"}},
		Teams:   []SnapshotTeam{{Slug: "giants", Name: "Giants", ShortName: "Giants", Abbreviation: "NYG"}},
	}

	err := snap.Validate()
	if err == nil {
		t.Fatal("Validate() should fail on bad version")
	}
	if !strings.Contains(err.Error(), "invalid version") {
		t.Errorf("Error message should mention 'invalid version': %v", err)
	}
}

func TestSnapshot_Validate_SecretLeak(t *testing.T) {
	tests := []struct {
		name    string
		summary string
		wantErr bool
	}{
		{"no secret", "Standard summary text", false},
		{"prose quote", "I've just got to continue to get better. That's not a secret", false},
		{"title prose", "U.S. Secretary of Education honors students for improved attendance", false},
		{"token receiver", "Coaches use him as a token: receiver on third down", false},
		{"password assignment", "Summary with password=abcd1234abcd1234 in text", true},
		{"api_key assignment", "Summary with api_key: 123456789012345678 in text", true},
		{"bearer leak", "Request sent Authorization Bearer ghp_123456789012345678", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snap := Snapshot{
				Version: SnapshotVersion,
				Stories: []SnapshotStory{{ID: "s1", Title: "Title", Summary: tt.summary, FirstPublishedAt: "2024-01-01T00:00:00Z", LastPublishedAt: "2024-01-02T00:00:00Z", Score: 80, EvidenceLevel: EvidenceConfirmed, Publishers: []PublisherRef{{ID: "src1", Name: "S1", URL: "http://ex.com"}}}},
				Latest:  []SnapshotArticle{{SourceID: "src1", SourceName: "S1", Title: "L", URL: "http://ex.com", PublishedAt: "2024-01-03T00:00:00Z"}},
				Teams:   []SnapshotTeam{{Slug: "giants", Name: "Giants", ShortName: "Giants", Abbreviation: "NYG"}},
			}

			err := snap.Validate()
			if tt.wantErr && err == nil {
				t.Errorf("Validate() should have found secret leak")
			}
			if !tt.wantErr && err != nil {
				t.Errorf("Validate() unexpectedly returned error: %v", err)
			}
		})
	}
}

func TestSnapshot_Validate_BodyTooLong(t *testing.T) {
	// Summary > 1024 chars is flagged as likely containing body content
	longSummary := strings.Repeat("word ", 210) // ~1050 chars, over 1024 threshold

	snap := Snapshot{
		Version: SnapshotVersion,
		Stories: []SnapshotStory{
			{
				ID:               "s1",
				Title:            "Title",
				Summary:          longSummary,
				FirstPublishedAt: "2024-01-01T00:00:00Z",
				LastPublishedAt:  "2024-01-02T00:00:00Z",
				Score:            80.5,
				EvidenceLevel:    EvidenceConfirmed,
				Publishers: []PublisherRef{
					{ID: "src1", Name: "Source 1", URL: "http://example.com/1"},
				},
			},
		},
		Latest: []SnapshotArticle{
			{SourceID: "src1", SourceName: "Source 1", Title: "Latest", URL: "http://example.com/latest", PublishedAt: "2024-01-03T00:00:00Z"},
		},
		Teams: []SnapshotTeam{
			{Slug: "giants", Name: "New York Giants", ShortName: "Giants", Abbreviation: "NYG"},
		},
	}

	err := snap.Validate()
	if err == nil {
		t.Fatal("Validate() should fail on long summary (body content)")
	}
	if !strings.Contains(err.Error(), "summary too long") {
		t.Errorf("Error should mention 'summary too long': %v", err)
	}
}

func TestSnapshot_Validate_EmptyRequired(t *testing.T) {
	tests := []struct {
		name     string
		modify   func(*Snapshot)
		field    string
		initSnap func() Snapshot
	}{
		{"empty stories", func(s *Snapshot) { s.Stories = nil }, "stories", func() Snapshot {
			return Snapshot{
				Version: SnapshotVersion,
				Stories: []SnapshotStory{{ID: "s1", Title: "T", Summary: "S", FirstPublishedAt: "2024-01-01T00:00:00Z", LastPublishedAt: "2024-01-02T00:00:00Z", Score: 80, EvidenceLevel: EvidenceConfirmed, Publishers: []PublisherRef{{ID: "src1", Name: "S1", URL: "http://ex.com"}}}},
				Latest:  []SnapshotArticle{{SourceID: "src1", SourceName: "S1", Title: "L", URL: "http://ex.com", PublishedAt: "2024-01-03T00:00:00Z"}},
				Teams:   []SnapshotTeam{{Slug: "giants", Name: "Giants", ShortName: "Giants", Abbreviation: "NYG"}},
			}
		}},
		{"empty latest", func(s *Snapshot) { s.Latest = nil }, "latest", func() Snapshot {
			return Snapshot{
				Version: SnapshotVersion,
				Stories: []SnapshotStory{{ID: "s1", Title: "T", Summary: "S", FirstPublishedAt: "2024-01-01T00:00:00Z", LastPublishedAt: "2024-01-02T00:00:00Z", Score: 80, EvidenceLevel: EvidenceConfirmed, Publishers: []PublisherRef{{ID: "src1", Name: "S1", URL: "http://ex.com"}}}},
				Latest:  []SnapshotArticle{{SourceID: "src1", SourceName: "S1", Title: "L", URL: "http://ex.com", PublishedAt: "2024-01-03T00:00:00Z"}},
				Teams:   []SnapshotTeam{{Slug: "giants", Name: "Giants", ShortName: "Giants", Abbreviation: "NYG"}},
			}
		}},
		{"empty teams", func(s *Snapshot) { s.Teams = nil }, "teams", func() Snapshot {
			return Snapshot{
				Version: SnapshotVersion,
				Stories: []SnapshotStory{{ID: "s1", Title: "T", Summary: "S", FirstPublishedAt: "2024-01-01T00:00:00Z", LastPublishedAt: "2024-01-02T00:00:00Z", Score: 80, EvidenceLevel: EvidenceConfirmed, Publishers: []PublisherRef{{ID: "src1", Name: "S1", URL: "http://ex.com"}}}},
				Latest:  []SnapshotArticle{{SourceID: "src1", SourceName: "S1", Title: "L", URL: "http://ex.com", PublishedAt: "2024-01-03T00:00:00Z"}},
				Teams:   []SnapshotTeam{{Slug: "giants", Name: "Giants", ShortName: "Giants", Abbreviation: "NYG"}},
			}
		}},
		{"empty story ID", func(s *Snapshot) { s.Stories[0].ID = "" }, "story ID", func() Snapshot {
			return Snapshot{
				Version: SnapshotVersion,
				Stories: []SnapshotStory{{ID: "s1", Title: "T", Summary: "S", FirstPublishedAt: "2024-01-01T00:00:00Z", LastPublishedAt: "2024-01-02T00:00:00Z", Score: 80, EvidenceLevel: EvidenceConfirmed, Publishers: []PublisherRef{{ID: "src1", Name: "S1", URL: "http://ex.com"}}}},
				Latest:  []SnapshotArticle{{SourceID: "src1", SourceName: "S1", Title: "L", URL: "http://ex.com", PublishedAt: "2024-01-03T00:00:00Z"}},
				Teams:   []SnapshotTeam{{Slug: "giants", Name: "Giants", ShortName: "Giants", Abbreviation: "NYG"}},
			}
		}},
		{"empty story title", func(s *Snapshot) { s.Stories[0].Title = "" }, "story title", func() Snapshot {
			return Snapshot{
				Version: SnapshotVersion,
				Stories: []SnapshotStory{{ID: "s1", Title: "T", Summary: "S", FirstPublishedAt: "2024-01-01T00:00:00Z", LastPublishedAt: "2024-01-02T00:00:00Z", Score: 80, EvidenceLevel: EvidenceConfirmed, Publishers: []PublisherRef{{ID: "src1", Name: "S1", URL: "http://ex.com"}}}},
				Latest:  []SnapshotArticle{{SourceID: "src1", SourceName: "S1", Title: "L", URL: "http://ex.com", PublishedAt: "2024-01-03T00:00:00Z"}},
				Teams:   []SnapshotTeam{{Slug: "giants", Name: "Giants", ShortName: "Giants", Abbreviation: "NYG"}},
			}
		}},
		{"empty story summary", func(s *Snapshot) { s.Stories[0].Summary = "" }, "story summary", func() Snapshot {
			return Snapshot{
				Version: SnapshotVersion,
				Stories: []SnapshotStory{{ID: "s1", Title: "T", Summary: "S", FirstPublishedAt: "2024-01-01T00:00:00Z", LastPublishedAt: "2024-01-02T00:00:00Z", Score: 80, EvidenceLevel: EvidenceConfirmed, Publishers: []PublisherRef{{ID: "src1", Name: "S1", URL: "http://ex.com"}}}},
				Latest:  []SnapshotArticle{{SourceID: "src1", SourceName: "S1", Title: "L", URL: "http://ex.com", PublishedAt: "2024-01-03T00:00:00Z"}},
				Teams:   []SnapshotTeam{{Slug: "giants", Name: "Giants", ShortName: "Giants", Abbreviation: "NYG"}},
			}
		}},
		{"empty publisher ID", func(s *Snapshot) { s.Stories[0].Publishers[0].ID = "" }, "publisher ID", func() Snapshot {
			return Snapshot{
				Version: SnapshotVersion,
				Stories: []SnapshotStory{{ID: "s1", Title: "T", Summary: "S", FirstPublishedAt: "2024-01-01T00:00:00Z", LastPublishedAt: "2024-01-02T00:00:00Z", Score: 80, EvidenceLevel: EvidenceConfirmed, Publishers: []PublisherRef{{ID: "src1", Name: "S1", URL: "http://ex.com"}}}},
				Latest:  []SnapshotArticle{{SourceID: "src1", SourceName: "S1", Title: "L", URL: "http://ex.com", PublishedAt: "2024-01-03T00:00:00Z"}},
				Teams:   []SnapshotTeam{{Slug: "giants", Name: "Giants", ShortName: "Giants", Abbreviation: "NYG"}},
			}
		}},
		{"empty publisher URL", func(s *Snapshot) { s.Stories[0].Publishers[0].URL = "" }, "publisher URL", func() Snapshot {
			return Snapshot{
				Version: SnapshotVersion,
				Stories: []SnapshotStory{{ID: "s1", Title: "T", Summary: "S", FirstPublishedAt: "2024-01-01T00:00:00Z", LastPublishedAt: "2024-01-02T00:00:00Z", Score: 80, EvidenceLevel: EvidenceConfirmed, Publishers: []PublisherRef{{ID: "src1", Name: "S1", URL: "http://ex.com"}}}},
				Latest:  []SnapshotArticle{{SourceID: "src1", SourceName: "S1", Title: "L", URL: "http://ex.com", PublishedAt: "2024-01-03T00:00:00Z"}},
				Teams:   []SnapshotTeam{{Slug: "giants", Name: "Giants", ShortName: "Giants", Abbreviation: "NYG"}},
			}
		}},
		{"empty latest URL", func(s *Snapshot) { s.Latest[0].URL = "" }, "latest URL", func() Snapshot {
			return Snapshot{
				Version: SnapshotVersion,
				Stories: []SnapshotStory{{ID: "s1", Title: "T", Summary: "S", FirstPublishedAt: "2024-01-01T00:00:00Z", LastPublishedAt: "2024-01-02T00:00:00Z", Score: 80, EvidenceLevel: EvidenceConfirmed, Publishers: []PublisherRef{{ID: "src1", Name: "S1", URL: "http://ex.com"}}}},
				Latest:  []SnapshotArticle{{SourceID: "src1", SourceName: "S1", Title: "L", URL: "http://ex.com", PublishedAt: "2024-01-03T00:00:00Z"}},
				Teams:   []SnapshotTeam{{Slug: "giants", Name: "Giants", ShortName: "Giants", Abbreviation: "NYG"}},
			}
		}},
		{"empty team slug", func(s *Snapshot) { s.Teams[0].Slug = "" }, "team slug", func() Snapshot {
			return Snapshot{
				Version: SnapshotVersion,
				Stories: []SnapshotStory{{ID: "s1", Title: "T", Summary: "S", FirstPublishedAt: "2024-01-01T00:00:00Z", LastPublishedAt: "2024-01-02T00:00:00Z", Score: 80, EvidenceLevel: EvidenceConfirmed, Publishers: []PublisherRef{{ID: "src1", Name: "S1", URL: "http://ex.com"}}}},
				Latest:  []SnapshotArticle{{SourceID: "src1", SourceName: "S1", Title: "L", URL: "http://ex.com", PublishedAt: "2024-01-03T00:00:00Z"}},
				Teams:   []SnapshotTeam{{Slug: "giants", Name: "Giants", ShortName: "Giants", Abbreviation: "NYG"}},
			}
		}},
		{"empty team name", func(s *Snapshot) { s.Teams[0].Name = "" }, "team name", func() Snapshot {
			return Snapshot{
				Version: SnapshotVersion,
				Stories: []SnapshotStory{{ID: "s1", Title: "T", Summary: "S", FirstPublishedAt: "2024-01-01T00:00:00Z", LastPublishedAt: "2024-01-02T00:00:00Z", Score: 80, EvidenceLevel: EvidenceConfirmed, Publishers: []PublisherRef{{ID: "src1", Name: "S1", URL: "http://ex.com"}}}},
				Latest:  []SnapshotArticle{{SourceID: "src1", SourceName: "S1", Title: "L", URL: "http://ex.com", PublishedAt: "2024-01-03T00:00:00Z"}},
				Teams:   []SnapshotTeam{{Slug: "giants", Name: "Giants", ShortName: "Giants", Abbreviation: "NYG"}},
			}
		}},
		{"empty team short", func(s *Snapshot) { s.Teams[0].ShortName = "" }, "team short_name", func() Snapshot {
			return Snapshot{
				Version: SnapshotVersion,
				Stories: []SnapshotStory{{ID: "s1", Title: "T", Summary: "S", FirstPublishedAt: "2024-01-01T00:00:00Z", LastPublishedAt: "2024-01-02T00:00:00Z", Score: 80, EvidenceLevel: EvidenceConfirmed, Publishers: []PublisherRef{{ID: "src1", Name: "S1", URL: "http://ex.com"}}}},
				Latest:  []SnapshotArticle{{SourceID: "src1", SourceName: "S1", Title: "L", URL: "http://ex.com", PublishedAt: "2024-01-03T00:00:00Z"}},
				Teams:   []SnapshotTeam{{Slug: "giants", Name: "Giants", ShortName: "Giants", Abbreviation: "NYG"}},
			}
		}},
		{"empty team abbr", func(s *Snapshot) { s.Teams[0].Abbreviation = "" }, "team abbreviation", func() Snapshot {
			return Snapshot{
				Version: SnapshotVersion,
				Stories: []SnapshotStory{{ID: "s1", Title: "T", Summary: "S", FirstPublishedAt: "2024-01-01T00:00:00Z", LastPublishedAt: "2024-01-02T00:00:00Z", Score: 80, EvidenceLevel: EvidenceConfirmed, Publishers: []PublisherRef{{ID: "src1", Name: "S1", URL: "http://ex.com"}}}},
				Latest:  []SnapshotArticle{{SourceID: "src1", SourceName: "S1", Title: "L", URL: "http://ex.com", PublishedAt: "2024-01-03T00:00:00Z"}},
				Teams:   []SnapshotTeam{{Slug: "giants", Name: "Giants", ShortName: "Giants", Abbreviation: "NYG"}},
			}
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snap := tt.initSnap()
			tt.modify(&snap)
			err := snap.Validate()
			if err == nil {
				t.Errorf("Validate() should fail on %s", tt.field)
			}
		})
	}
}

func TestContentEqual(t *testing.T) {
	scorer := NewScorer().WithTime(time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC))
	resolver := NewStaticSourceResolver(map[string]string{"test": "Test"})
	registry := NewTeamRegistry()

	articles := []Article{
		{ID: "a1", SourceID: "test", Title: "Story A", Summary: "Summary A", URL: "http://example.com/a", PublishedAt: "2024-01-01T10:00:00Z"},
	}
	groups := []StoryGroup{
		{ID: "g1", Headline: "Story A", Articles: articles, FirstPublishedAt: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC), LastPublishedAt: time.Date(2024, 1, 2, 10, 0, 0, 0, time.UTC)},
	}
	stories := []Story{
		{ID: "g1", Title: "Story A", Source: "test", Summary: "Summary A", URL: "http://example.com/a", PublishedAt: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC)},
	}

	// Build two snapshots with same now but different generatedAt (only generatedAt differs)
	now := time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC)

	snap1, err1 := BuildSnapshot(stories, groups, scorer, now, resolver, registry, 10)
	if err1 != nil {
		t.Fatalf("first build failed: %v", err1)
	}
	snap2, err2 := BuildSnapshot(stories, groups, scorer, now, resolver, registry, 10)
	if err2 != nil {
		t.Fatalf("second build failed: %v", err2)
	}

	// Content should be equal despite different generatedAt
	b1, _ := snap1.Render()
	b2, _ := snap2.Render()
	t.Log("snap1:", string(b1))
	t.Log("snap2:", string(b2))
	if !snap1.ContentEqual(snap2) {
		t.Error("ContentEqual() should return true when only generatedAt differs")
	}

	// Different content should return false
	snap2.Stories[0].Title = "Different Title"
	if snap1.ContentEqual(snap2) {
		t.Error("ContentEqual() should return false when content differs")
	}
}

// TestSnapshotStorySummary (#122): the summary fallback must always produce
// non-empty output for rows persisted with empty summaries, and must be
// deterministic.
func TestSnapshotStorySummary(t *testing.T) {
	tests := []struct {
		name  string
		group StoryGroup
		want  string
	}{
		{
			"first article summary wins",
			StoryGroup{Headline: "Headline", Articles: []Article{
				{Title: "A", Summary: "First summary"},
				{Title: "B", Summary: "Second summary"},
			}},
			"First summary",
		},
		{
			"empty first article falls back to first non-empty",
			StoryGroup{Headline: "Headline", Articles: []Article{
				{Title: "A", Summary: ""},
				{Title: "B", Summary: "Second summary"},
			}},
			"Second summary",
		},
		{
			"whitespace-only summaries fall back to headline",
			StoryGroup{Headline: "Headline", Articles: []Article{
				{Title: "A", Summary: "   "},
				{Title: "B", Summary: ""},
			}},
			"Headline",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := snapshotStorySummary(tt.group); got != tt.want {
				t.Errorf("snapshotStorySummary() = %q; want %q", got, tt.want)
			}
		})
	}
}

// TestBuildSnapshot_EmptySummaryRow (#122): a repository row persisted with an
// empty summary (the production failure from run 44089554701) must build and
// validate without failing the export; the headline stands in as summary.
func TestBuildSnapshot_EmptySummaryRow(t *testing.T) {
	registry := NewTeamRegistry()
	scorer := NewScorer()
	resolver := NewStaticSourceResolver(map[string]string{"official-min": "Minnesota Vikings official"})

	articles := []Article{
		{ID: "0a46e1fa099c319a", SourceID: "official-min", Title: "young players factor in vikings win", Summary: "", URL: "https://www.vikings.com/news/young-players-factor-packers-win-dallas-turner-week-10", PublishedAt: "2026-11-16T22:18:58Z"},
		{ID: "ok-story", SourceID: "official-chi", Title: "bears hoping to hit the ground running", Summary: "The Bears were back at practice Monday.", URL: "https://www.chicagobears.com/news/bears-hoping-to-hit-the-ground-running-after-bye-week", PublishedAt: "2026-11-16T23:30:45Z"},
	}

	groups := []StoryGroup{
		{ID: "0a46e1fa099c319a", Headline: "young players factor in vikings win", Articles: []Article{articles[0]}, FirstPublishedAt: time.Date(2026, 11, 16, 22, 18, 58, 0, time.UTC), LastPublishedAt: time.Date(2026, 11, 16, 22, 18, 58, 0, time.UTC)},
		{ID: "ok-story", Headline: "bears hoping to hit the ground running", Articles: []Article{articles[1]}, FirstPublishedAt: time.Date(2026, 11, 16, 23, 30, 45, 0, time.UTC), LastPublishedAt: time.Date(2026, 11, 16, 23, 30, 45, 0, time.UTC)},
	}

	stories := []Story{
		{ID: "0a46e1fa099c319a", Title: "young players factor in vikings win", Source: "official-min", Summary: "", URL: articles[0].URL, PublishedAt: time.Date(2026, 11, 16, 22, 18, 58, 0, time.UTC)},
		{ID: "ok-story", Title: "bears hoping to hit the ground running", Source: "official-chi", Summary: "The Bears were back at practice Monday.", URL: articles[1].URL, PublishedAt: time.Date(2026, 11, 16, 23, 30, 45, 0, time.UTC)},
	}

	now := time.Date(2026, 11, 17, 13, 0, 0, 0, time.UTC)
	snap, err := BuildSnapshot(stories, groups, scorer, now, resolver, registry, 10)
	if err != nil {
		t.Fatalf("BuildSnapshot failed: %v", err)
	}
	if err := snap.Validate(); err != nil {
		t.Fatalf("snapshot with empty-summary row must validate: %v", err)
	}

	for _, story := range snap.Stories {
		if story.ID == "0a46e1fa099c319a" {
			if story.Summary != "young players factor in vikings win" {
				t.Errorf("poisoned row summary = %q; want headline fallback", story.Summary)
			}
		}
		if story.ID == "ok-story" {
			if story.Summary != "The Bears were back at practice Monday." {
				t.Errorf("healthy row summary = %q; want unchanged", story.Summary)
			}
		}
		if strings.TrimSpace(story.Summary) == "" {
			t.Errorf("story %s has empty summary after fallback", story.ID)
		}
	}
}

// TestBuildSnapshot_MixedSummaryGroup (#122): a cluster whose first article
// stored an empty summary uses the first non-empty article summary.
func TestBuildSnapshot_MixedSummaryGroup(t *testing.T) {
	registry := NewTeamRegistry()
	scorer := NewScorer()
	resolver := NewStaticSourceResolver(map[string]string{"official-min": "Minnesota Vikings official"})

	articles := []Article{
		{ID: "empty-first", SourceID: "official-min", Title: "first headline", Summary: "", URL: "https://www.vikings.com/news/first", PublishedAt: "2026-11-16T22:00:00Z"},
		{ID: "filled-second", SourceID: "official-min", Title: "second headline", Summary: "Useful second summary.", URL: "https://www.vikings.com/news/second", PublishedAt: "2026-11-16T23:00:00Z"},
	}

	groups := []StoryGroup{
		{ID: "g1", Headline: "first headline", Articles: articles, FirstPublishedAt: time.Date(2026, 11, 16, 22, 0, 0, 0, time.UTC), LastPublishedAt: time.Date(2026, 11, 16, 23, 0, 0, 0, time.UTC)},
	}

	stories := []Story{
		{ID: "empty-first", Title: "first headline", Source: "official-min", Summary: "", URL: articles[0].URL, PublishedAt: time.Date(2026, 11, 16, 22, 0, 0, 0, time.UTC)},
		{ID: "filled-second", Title: "second headline", Source: "official-min", Summary: "Useful second summary.", URL: articles[1].URL, PublishedAt: time.Date(2026, 11, 16, 23, 0, 0, 0, time.UTC)},
	}

	now := time.Date(2026, 11, 17, 13, 0, 0, 0, time.UTC)
	snap, err := BuildSnapshot(stories, groups, scorer, now, resolver, registry, 10)
	if err != nil {
		t.Fatalf("BuildSnapshot failed: %v", err)
	}
	if err := snap.Validate(); err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if len(snap.Stories) != 1 {
		t.Fatalf("expected 1 story, got %d", len(snap.Stories))
	}
	if got := snap.Stories[0].Summary; got != "Useful second summary." {
		t.Errorf("mixed-group summary = %q; want first non-empty article summary", got)
	}
}

func TestSnapshot_JSONEvidenceLevelIsString(t *testing.T) {
	// This test ensures that the JSON output from Snapshot has
	// evidenceLevel as a human-readable string ("confirmed"/"unverified"/"unknown")
	// rather than an integer (0/1/2). Hugo templates depend on string values
	// for CSS class generation (story-evidence-confirmed).
	now := time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC)

	snap := Snapshot{
		Version:     SnapshotVersion,
		GeneratedAt: now.Format(time.RFC3339),
		Stories: []SnapshotStory{
			{
				ID:               "story-confirmed",
				Title:            "Officially confirmed trade",
				Summary:          "The trade was confirmed",
				FirstPublishedAt: now.Add(-2 * time.Hour).Format(time.RFC3339),
				LastPublishedAt:  now.Add(-1 * time.Hour).Format(time.RFC3339),
				Score:            80,
				EvidenceLevel:    EvidenceConfirmed,
				Publishers:       []PublisherRef{{ID: "src1", Name: "Source 1", URL: "http://example.com"}},
			},
			{
				ID:               "story-unverified",
				Title:            "Rumor of a trade",
				Summary:          "Rumor says a trade is near",
				FirstPublishedAt: now.Add(-24 * time.Hour).Format(time.RFC3339),
				LastPublishedAt:  now.Add(-24 * time.Hour).Format(time.RFC3339),
				Score:            60,
				EvidenceLevel:    EvidenceUnverified,
				Publishers:       []PublisherRef{{ID: "src1", Name: "Source 1", URL: "http://example.com"}},
			},
			{
				ID:               "story-unknown",
				Title:            "Team news",
				Summary:          "The team plays today",
				FirstPublishedAt: now.Add(-48 * time.Hour).Format(time.RFC3339),
				LastPublishedAt:  now.Add(-48 * time.Hour).Format(time.RFC3339),
				Score:            50,
				EvidenceLevel:    EvidenceUnknown,
				Publishers:       []PublisherRef{{ID: "src2", Name: "Source 2", URL: "http://example2.com"}},
			},
		},
		Latest: []SnapshotArticle{},
		Teams:  []SnapshotTeam{},
	}

	// Marshal to JSON
	data, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("Marshal snapshot failed: %v", err)
	}

	// Unmarshal as a generic map to check evidenceLevel is a string
	var raw map[string]interface{}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("Unmarshal raw failed: %v", err)
	}

	storiesRaw, ok := raw["stories"].([]interface{})
	if !ok {
		t.Fatal("stories field not found or not an array")
	}

	expectedLevels := []string{"confirmed", "unverified", "unknown"}
	for i, storyI := range storiesRaw {
		story, ok := storyI.(map[string]interface{})
		if !ok {
			t.Fatalf("story[%d] is not an object", i)
		}
		ev, ok := story["evidenceLevel"]
		if !ok {
			t.Fatalf("story[%d] missing evidenceLevel", i)
		}
		// evidenceLevel must be a string, not a number
		if _, isNumber := ev.(float64); isNumber {
			t.Errorf("story[%d] evidenceLevel = %v (float64); expected string", i, ev)
		}
		if str, isString := ev.(string); !isString {
			t.Errorf("story[%d] evidenceLevel = %v (type %T); expected string", i, ev, ev)
		} else {
			// Verify the string matches the expected value
			if i >= len(expectedLevels) {
				t.Errorf("story[%d] evidenceLevel = %q; unexpected index", i, str)
			} else if str != expectedLevels[i] {
				t.Errorf("story[%d] evidenceLevel = %q; want %q", i, str, expectedLevels[i])
			}
		}
	}
}

// TestBuildSnapshot_DisplayTitle (#201): the snapshot story title and the
// article title must carry the original display casing when DisplayTitle is set,
// while the normalized identity Title/Headline is preserved on the Article.
func TestBuildSnapshot_DisplayTitle(t *testing.T) {
	registry := NewTeamRegistry()
	scorer := NewScorer()
	resolver := NewStaticSourceResolver(map[string]string{"test": "Test"})

	articles := []Article{
		{
			ID:           "a1",
			SourceID:     "test",
			Title:        "chiefs sign rb james cook", // normalized identity
			DisplayTitle: "Chiefs sign RB James Cook", // original casing
			Summary:      "summary",
			URL:          "http://example.com/a",
			PublishedAt:  "2024-01-01T10:00:00Z",
		},
	}

	groups := []StoryGroup{
		{ID: "g1", Headline: "chiefs sign rb james cook", DisplayHeadline: "Chiefs sign RB James Cook", Articles: articles, FirstPublishedAt: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC), LastPublishedAt: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC)},
	}

	stories := []Story{
		{
			ID:           "g1",
			Title:        "chiefs sign rb james cook",
			DisplayTitle: "Chiefs sign RB James Cook",
			Source:       "test",
			Summary:      "summary",
			URL:          "http://example.com/a",
			PublishedAt:  time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC),
		},
	}

	snap, err := BuildSnapshot(stories, groups, scorer, time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC), resolver, registry, 10)
	if err != nil {
		t.Fatalf("BuildSnapshot: %v", err)
	}

	// Story title uses display casing.
	if len(snap.Stories) != 1 {
		t.Fatalf("Stories length = %d; want 1", len(snap.Stories))
	}
	if snap.Stories[0].Title != "Chiefs sign RB James Cook" {
		t.Errorf("Stories[0].Title = %q; want display casing", snap.Stories[0].Title)
	}
	// Latest article title uses display casing.
	if len(snap.Latest) != 1 {
		t.Fatalf("Latest length = %d; want 1", len(snap.Latest))
	}
	if snap.Latest[0].Title != "Chiefs sign RB James Cook" {
		t.Errorf("Latest[0].Title = %q; want display casing", snap.Latest[0].Title)
	}
	// Render must contain the display headline and not the all-lowercase variant
	// as the title.
	data, err := snap.Render()
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	// The article's normalized identity title should still be present (it is the
	// Article.Title), so the lowercased string may appear — but the Story.Title
	// (display) must be the original casing and must be present.
	if !strings.Contains(string(data), "Chiefs sign RB James Cook") {
		t.Errorf("Render() does not include display headline; got %s", string(data))
	}
}

// TestBuildSnapshot_DisplayTitleFallback (#201, AC-3): when DisplayTitle is not
// set (legacy row), the snapshot must fall back to the normalized Title/Headline
// and Validate must still pass.
func TestBuildSnapshot_DisplayTitleFallback(t *testing.T) {
	registry := NewTeamRegistry()
	scorer := NewScorer()
	resolver := NewStaticSourceResolver(map[string]string{"test": "Test"})

	articles := []Article{
		{ID: "a1", SourceID: "test", Title: "chiefs sign rb james cook", Summary: "summary", URL: "http://example.com/a", PublishedAt: "2024-01-01T10:00:00Z"},
	}
	groups := []StoryGroup{
		{ID: "g1", Headline: "chiefs sign rb james cook", Articles: articles, FirstPublishedAt: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC), LastPublishedAt: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC)},
	}
	stories := []Story{
		{ID: "g1", Title: "chiefs sign rb james cook", Source: "test", Summary: "summary", URL: "http://example.com/a", PublishedAt: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC)},
	}

	snap, err := BuildSnapshot(stories, groups, scorer, time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC), resolver, registry, 10)
	if err != nil {
		t.Fatalf("BuildSnapshot: %v", err)
	}
	if snap.Stories[0].Title != "chiefs sign rb james cook" {
		t.Errorf("Stories[0].Title = %q; want normalized fallback", snap.Stories[0].Title)
	}
	if snap.Latest[0].Title != "chiefs sign rb james cook" {
		t.Errorf("Latest[0].Title = %q; want normalized fallback", snap.Latest[0].Title)
	}
	if err := snap.Validate(); err != nil {
		t.Errorf("Validate() = %v; want nil", err)
	}
}

// TestBuildSnapshot_StructuredEntities (#263): snapshot stories carry the
// union of their articles' teams, people and tags. Teams are limited to the
// registry loaded from conf/teams.yaml, so stale or unknown slugs never reach
// the site.
func TestBuildSnapshot_StructuredEntities(t *testing.T) {
	registry := NewTeamRegistry(GetTestTeams()...)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	pub := now.Add(-time.Hour).Format(time.RFC3339)
	mahomes := EntityRef{Slug: "patrick-mahomes", Name: "Patrick Mahomes"}
	kelce := EntityRef{Slug: "travis-kelce", Name: "Travis Kelce"}
	injury := EntityRef{Slug: "injury-report", Name: "Injury report"}

	group := StoryGroup{
		ID: "g1", Headline: "chiefs beat cowboys", DisplayHeadline: "Chiefs beat Cowboys",
		FirstPublishedAt: now.Add(-time.Hour), LastPublishedAt: now.Add(-time.Hour),
		Articles: []Article{
			{ID: "a1", SourceID: "src-a", Title: "chiefs beat cowboys", Summary: "Recap.", URL: "https://example.org/1", PublishedAt: pub,
				Teams: []string{"chiefs", "cowboys"}, People: []EntityRef{mahomes}, Tags: []EntityRef{injury}},
			{ID: "a2", SourceID: "src-b", Title: "chiefs beat cowboys", Summary: "Recap.", URL: "https://example.org/2", PublishedAt: pub,
				Teams: []string{"chiefs", "renamed-team"}, People: []EntityRef{kelce, mahomes}},
		},
	}
	stories := []Story{{ID: "a1", Title: "chiefs beat cowboys", URL: "https://example.org/1", Source: "src-a", PublishedAt: now.Add(-time.Hour)}}

	snap, err := BuildSnapshot(stories, []StoryGroup{group}, NewScorer(), now, NewStaticSourceResolver(nil), registry, 10)
	if err != nil {
		t.Fatalf("BuildSnapshot: %v", err)
	}
	if snap.Version != SnapshotVersion || SnapshotVersion != "2" {
		t.Errorf("snapshot version = %q (const %q); want 2", snap.Version, SnapshotVersion)
	}
	if len(snap.Stories) != 1 {
		t.Fatalf("want 1 story, got %d", len(snap.Stories))
	}
	st := snap.Stories[0]
	if want := []string{"chiefs", "cowboys"}; !reflect.DeepEqual(st.Teams, want) {
		t.Errorf("Teams = %v; want %v (unknown slugs dropped)", st.Teams, want)
	}
	if want := []EntityRef{mahomes, kelce}; !reflect.DeepEqual(st.People, want) {
		t.Errorf("People = %+v; want %+v", st.People, want)
	}
	if want := []EntityRef{injury}; !reflect.DeepEqual(st.Tags, want) {
		t.Errorf("Tags = %+v; want %+v", st.Tags, want)
	}
	if err := snap.Validate(); err != nil {
		t.Fatalf("snapshot must validate: %v", err)
	}
}

// TestSnapshotValidate_AcceptsLegacyVersion (#263): v1 artifacts (no
// teams/people/tags) must still validate so a manual restore of an artifact
// produced before the upgrade keeps working.
func TestSnapshotValidate_AcceptsLegacyVersion(t *testing.T) {
	s := Snapshot{Version: "1", GeneratedAt: "2026-11-30T12:00:00Z", Stories: []SnapshotStory{}, Latest: []SnapshotArticle{}, Teams: []SnapshotTeam{}}
	if err := s.Validate(); err != nil {
		t.Errorf("v1 snapshot must validate: %v", err)
	}
	s.Version = "3"
	if err := s.Validate(); err == nil {
		t.Error("unknown snapshot version must fail validation")
	}
}

// TestSnapshotStoryValidate_EntityRefs (#263): people/tags need a slug and a name.
func TestSnapshotStoryValidate_EntityRefs(t *testing.T) {
	st := SnapshotStory{ID: "s", Title: "t", Summary: "s", People: []EntityRef{{Slug: "", Name: "Nobody"}}}
	if err := st.Validate(); err == nil {
		t.Error("a person without slug must fail validation")
	}
	st = SnapshotStory{ID: "s", Title: "t", Summary: "s", Tags: []EntityRef{{Slug: "x", Name: " "}}}
	if err := st.Validate(); err == nil {
		t.Error("a tag without name must fail validation")
	}
}

// TestSnapshotContentHash_V1ArtifactsUnchanged (#263): the snapshotId is the
// hash of the re-marshalled homepage document. A v1 homepage.json (no
// teams/people/tags) must re-marshal byte-for-byte as before, otherwise every
// projection published before the upgrade fails re-validation (#459 moved
// packaging and validation to the v1 artifact; the document hash is what
// `export audit` and the projection parity tests compare).
func TestSnapshotContentHash_V1ArtifactsUnchanged(t *testing.T) {
	v1 := `{"version":"1","generatedAt":"","stories":[{"id":"s1","title":"t","summary":"s",` +
		`"firstPublishedAt":"2026-11-30T09:00:00Z","lastPublishedAt":"2026-11-30T09:00:00Z","score":1,` +
		`"evidenceLevel":"confirmed","publishers":[{"id":"p","name":"P","url":"https://example.org/a"}]}],"latest":[],"teams":[]}`
	var s Snapshot
	if err := json.Unmarshal([]byte(v1), &s); err != nil {
		t.Fatalf("unmarshal v1: %v", err)
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(b) != v1 {
		t.Errorf("v1 snapshot must re-marshal unchanged (content hash stability)\n got: %s\nwant: %s", b, v1)
	}
}

// TestBuildSnapshot_LatestUsesPublicationNames (#281): the latest-updates
// list shows the resolved publication name, not the source ID.
func TestBuildSnapshot_LatestUsesPublicationNames(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	pub := now.Add(-time.Hour)
	stories := []Story{{ID: "s1", Title: "bills win", Source: "official-buf", Summary: "Recap.", URL: "https://example.org/1", PublishedAt: pub}}
	groups := []StoryGroup{{ID: "g1", Headline: "bills win", FirstPublishedAt: pub, LastPublishedAt: pub,
		Articles: []Article{{ID: "s1", SourceID: "official-buf", Title: "bills win", Summary: "Recap.", URL: "https://example.org/1", PublishedAt: pub.Format(time.RFC3339)}}}}
	resolver := NewStaticSourceResolver(map[string]string{"official-buf": "Buffalo Bills official"})

	snap, err := BuildSnapshot(stories, groups, NewScorer(), now, resolver, NewTeamRegistry(), 10)
	if err != nil {
		t.Fatalf("BuildSnapshot: %v", err)
	}
	if len(snap.Latest) != 1 || snap.Latest[0].SourceName != "Buffalo Bills official" {
		t.Errorf("Latest = %+v; want source_name Buffalo Bills official", snap.Latest)
	}
}

// TestSnapshotContentEqual_EntityFields (#265): a change in the people/tag
// indexes, the tag cloud or a team division is a content change, otherwise
// the data publisher skips the write and the site keeps a stale cloud.
func TestSnapshotContentEqual_EntityFields(t *testing.T) {
	base := Snapshot{Version: SnapshotVersion, Teams: []SnapshotTeam{{Slug: "buf", Name: "Buffalo Bills", ShortName: "Bills", Abbreviation: "BUF"}}}
	cases := map[string]func(s *Snapshot){
		"people": func(s *Snapshot) { s.People = []EntityRef{{Slug: "josh-allen", Name: "Josh Allen"}} },
		"tags":   func(s *Snapshot) { s.Tags = []EntityRef{{Slug: "injury", Name: "Injury"}} },
		"tagCloud": func(s *Snapshot) {
			s.TagCloud = []CloudTag{{Kind: "team", Slug: "buf", Name: "Bills", Stories: 3, Weight: 5}}
		},
		"division": func(s *Snapshot) {
			s.Teams = []SnapshotTeam{{Slug: "buf", Name: "Buffalo Bills", ShortName: "Bills", Abbreviation: "BUF", Division: "afc east"}}
		},
	}
	for name, mutate := range cases {
		changed := base
		mutate(&changed)
		if base.ContentEqual(changed) {
			t.Errorf("%s change must not be ContentEqual", name)
		}
	}
	if !base.ContentEqual(base) {
		t.Error("identical snapshots must be ContentEqual")
	}
}

// TestSnapshotStory_ValidateEvidence (issue #340): the evidence fields are
// validated; older exports carrying only evidenceLevel(CSS) stay valid.
func TestSnapshotStory_ValidateEvidence(t *testing.T) {
	base := SnapshotStory{ID: "s1", Title: "T", Summary: "S", EvidenceLevel: EvidenceReported, EvidenceLevelCSS: "reported",
		EvidenceReasons: []string{"byline"}, EvidenceRuleset: "1",
		EvidenceAttribution: []EvidenceAttribution{{Kind: AttributionByline, Name: "Jane Doe"}}}
	if err := base.Validate(); err != nil {
		t.Fatalf("valid story: %v", err)
	}
	legacy := SnapshotStory{ID: "s1", Title: "T", Summary: "S", EvidenceLevel: EvidenceUnverified, EvidenceLevelCSS: "unverified"}
	if err := legacy.Validate(); err != nil {
		t.Fatalf("legacy story: %v", err)
	}
	bad := []func(s *SnapshotStory){
		func(s *SnapshotStory) { s.EvidenceLevelCSS = "rumor" },
		func(s *SnapshotStory) { s.EvidenceLevelCSS = "confirmed" },
		func(s *SnapshotStory) { s.EvidenceReasons = []string{""} },
		func(s *SnapshotStory) { s.EvidenceReasons = []string{" byline"} },
		func(s *SnapshotStory) { s.EvidenceReasons = make([]string, 17) },
		func(s *SnapshotStory) {
			s.EvidenceAttribution = []EvidenceAttribution{{Kind: "publisher", Name: "CBS"}}
		},
		func(s *SnapshotStory) {
			s.EvidenceAttribution = []EvidenceAttribution{{Kind: AttributionNamed, Name: " "}}
		},
	}
	for i, mutate := range bad {
		s := base
		mutate(&s)
		if err := s.Validate(); err == nil {
			t.Errorf("case %d: want error", i)
		}
	}
	// A legacy JSON story decodes and validates.
	var decoded SnapshotStory
	if err := json.Unmarshal([]byte(`{"id":"s1","title":"T","summary":"S","evidenceLevel":"unverified","evidenceLevelCSS":"unverified","publishers":[]}`), &decoded); err != nil {
		t.Fatal(err)
	}
	if err := decoded.Validate(); err != nil || decoded.EvidenceLevel != EvidenceUnverified {
		t.Fatalf("legacy decode: %v %s", err, decoded.EvidenceLevel)
	}
}

// TestBuildSnapshot_ShoughEvidence (issue #340): the CBS Sports Tyler Shough
// injury update, attributed in its metadata, exports as "reported" with
// its reasons and ruleset, not as an unverified rumor.
func TestBuildSnapshot_ShoughEvidence(t *testing.T) {
	scorer := NewScorer().WithEvidence(loadEvidenceTestClassifier(t))
	resolver := NewStaticSourceResolver(map[string]string{"cbssports-nfl": "CBS Sports"})
	pub := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	art := Article{ID: "a1", SourceID: "cbssports-nfl",
		Title:        "tyler shough injury update saints qb spencer rattler",
		DisplayTitle: "Tyler Shough injury update: Saints QB expected to miss time, Spencer Rattler to start",
		Summary:      "Shough reportedly suffered a high ankle sprain, according to NFL Network's Ian Rapoport.",
		Author:       "Jonathan Jones",
		URL:          "https://www.cbssports.com/nfl/news/tyler-shough-injury-update-saints-qb-spencer-rattler/",
		PublishedAt:  pub.Format(time.RFC3339)}
	groups := []StoryGroup{{ID: "g1", Headline: art.Title, DisplayHeadline: art.DisplayTitle, Articles: []Article{art},
		FirstPublishedAt: pub, LastPublishedAt: pub}}
	stories := []Story{{ID: "a1", Title: art.Title, Source: art.SourceID, Summary: art.Summary, URL: art.URL, PublishedAt: pub}}

	snap, err := BuildSnapshot(stories, groups, scorer, pub.Add(time.Hour), resolver, NewTeamRegistry(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := snap.Validate(); err != nil {
		t.Fatalf("snapshot invalid: %v", err)
	}
	s := snap.Stories[0]
	if s.EvidenceLevel != EvidenceReported || s.EvidenceLevelCSS != "reported" {
		t.Fatalf("evidence = %s/%s, want reported", s.EvidenceLevel, s.EvidenceLevelCSS)
	}
	if s.EvidenceRuleset == "" || len(s.EvidenceReasons) == 0 || len(s.EvidenceAttribution) == 0 {
		t.Fatalf("evidence detail missing: %+v", s)
	}
	data, _ := json.Marshal(s)
	for _, want := range []string{`"evidenceLevel":"reported"`, `"evidenceReasons":[`, `"evidenceRuleset":"` + scorer.Evidence.Version() + `"`, `"evidenceAttribution":[`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("export missing %s: %s", want, data)
		}
	}
}

// TestBuildSnapshot_GroupEvidence (issue #341): the card's evidence is the
// story-level result: per-claim states and report/origin counts are
// exported, without article text.
func TestBuildSnapshot_GroupEvidence(t *testing.T) {
	scorer := NewScorer().WithEvidence(loadEvidenceTestClassifier(t))
	resolver := NewStaticSourceResolver(map[string]string{})
	pub := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	mk := func(id, src, title, author string, min int) Article {
		return Article{ID: id, SourceID: src, Title: NormalizeTitle(title), DisplayTitle: title, Author: author,
			URL: "https://" + src + ".com/" + id, PublishedAt: pub.Add(time.Duration(min) * time.Minute).Format(time.RFC3339)}
	}
	arts := []Article{
		mk("a1", "blog", "Trade rumors: Saints linked to Shough trade", "", 0),
		mk("a2", "nflcom", "Saints agree to Shough trade, per Ian Rapoport", "Ian Rapoport", 30),
		mk("a3", "espn", "Saints finalize Shough trade, Adam Schefter reported", "Adam Schefter", 40),
	}
	groups := []StoryGroup{{ID: "g1", Headline: arts[0].Title, DisplayHeadline: arts[0].DisplayTitle, Articles: arts,
		FirstPublishedAt: pub, LastPublishedAt: pub.Add(40 * time.Minute)}}
	stories := []Story{{ID: "a1", Title: arts[0].Title, Source: "blog", URL: arts[0].URL, PublishedAt: pub}}

	snap, err := BuildSnapshot(stories, groups, scorer, pub.Add(time.Hour), resolver, NewTeamRegistry(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := snap.Validate(); err != nil {
		t.Fatalf("snapshot invalid: %v", err)
	}
	s := snap.Stories[0]
	if s.EvidenceLevelCSS != "corroborated" || s.EvidenceReports != 3 || s.EvidenceOrigins != 3 {
		t.Fatalf("evidence = %s reports %d origins %d, want corroborated 3/3", s.EvidenceLevelCSS, s.EvidenceReports, s.EvidenceOrigins)
	}
	if len(s.EvidenceClaims) != 1 || s.EvidenceClaims[0].Claim != "trade" || s.EvidenceClaims[0].Origins != 2 {
		t.Fatalf("claims = %+v", s.EvidenceClaims)
	}
	data, _ := json.Marshal(s)
	if !strings.Contains(string(data), `"evidenceClaims":[{"claim":"trade","state":"corroborated","reports":3,"origins":2,`) {
		t.Errorf("export: %s", data)
	}
	// Only the lead article's headline is the story title; the other
	// articles' text never reaches the export.
	if strings.Contains(string(data), "finalize") || strings.Contains(string(data), "agree to") {
		t.Errorf("article text leaked into the evidence export: %s", data)
	}
}

func TestSnapshotStory_ValidateGroupEvidence(t *testing.T) {
	base := SnapshotStory{ID: "s1", Title: "T", Summary: "S", EvidenceLevel: EvidenceReported, EvidenceLevelCSS: "reported",
		EvidenceReports: 2, EvidenceOrigins: 1,
		EvidenceClaims: []ClaimEvidence{{Claim: "event", State: EvidenceReported, Reports: 2, Origins: 1, Reasons: []string{"single_origin"}}}}
	if err := base.Validate(); err != nil {
		t.Fatalf("valid story: %v", err)
	}
	bad := []func(s *SnapshotStory){
		func(s *SnapshotStory) { s.EvidenceOrigins = 3 },
		func(s *SnapshotStory) { s.EvidenceReports = -1 },
		func(s *SnapshotStory) { s.EvidenceClaims = []ClaimEvidence{{Claim: "Bad Kind"}} },
		func(s *SnapshotStory) {
			s.EvidenceClaims = []ClaimEvidence{{Claim: "injury"}, {Claim: "event"}}
		},
		func(s *SnapshotStory) { s.EvidenceClaims = []ClaimEvidence{{Claim: "injury", Reasons: []string{""}}} },
		func(s *SnapshotStory) { s.EvidenceClaims = make([]ClaimEvidence, maxEvidenceClaims+1) },
	}
	for i, mutate := range bad {
		s := base
		mutate(&s)
		if err := s.Validate(); err == nil {
			t.Errorf("case %d: want error", i)
		}
	}
}

// TestBuildSnapshot_StoryPagesProjection (issue #456 / SNAP-07): the
// snapshot projects every eligible story's detail page — identity,
// lifecycle, aliases and the metadata-only article listing — from the same
// committed state the story page builder publishes from. A group that loses
// a slug collision gets no page, exactly like the Markdown publishing
// contract (issue #345).
func TestBuildSnapshot_StoryPagesProjection(t *testing.T) {
	registry := NewTeamRegistry()
	scorer := NewScorer()
	resolver := NewStaticSourceResolver(map[string]string{"test": "Test"})
	now := time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC)
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	// g1 and g3 resolve to the same slug ("story-a"): the later group owns
	// the page and the earlier one gets no reference. One g1 article carries
	// no URL and is skipped from the page listing.
	arts := []Article{
		{ID: "a2", SourceID: "test", Title: "Story A update", URL: "http://example.com/a2", PublishedAt: "2024-01-01T10:30:00Z"},
		{ID: "a1", SourceID: "test", Title: "Story A", URL: "http://example.com/a1", PublishedAt: "2024-01-01T10:00:00Z"},
		{ID: "a3", SourceID: "test", Title: "Story A no URL", PublishedAt: "2024-01-01T10:40:00Z"},
	}
	archived := []Article{
		{ID: "b1", SourceID: "test", Title: "Old story", URL: "http://example.com/b1", PublishedAt: "2023-12-01T10:00:00Z"},
	}
	collision := []Article{
		{ID: "c1", SourceID: "test", Title: "Story A", URL: "http://example.com/c1", PublishedAt: "2024-01-02T10:00:00Z"},
	}
	groups := []StoryGroup{
		{ID: "g1", Headline: "Story A", Articles: arts,
			FirstPublishedAt: at("2024-01-01T10:00:00Z"), LastPublishedAt: at("2024-01-01T10:30:00Z")},
		{ID: "g2", Headline: "Old story", Status: StatusArchived,
			Aliases:  []StoryAlias{{Slug: "old-story-2023", Headline: "Old story", MergedAt: "2024-01-02T00:00:00Z"}},
			Articles: archived, FirstPublishedAt: at("2023-12-01T10:00:00Z"), LastPublishedAt: at("2023-12-01T10:00:00Z")},
		{ID: "g3", Headline: "Story A", Articles: collision,
			FirstPublishedAt: at("2024-01-02T10:00:00Z"), LastPublishedAt: at("2024-01-02T10:00:00Z")},
	}
	stories := []Story{
		{ID: "g1", Title: "Story A", Source: "test", URL: "http://example.com/a1", PublishedAt: at("2024-01-01T10:00:00Z")},
		{ID: "g2", Title: "Old story", Source: "test", URL: "http://example.com/b1", PublishedAt: at("2023-12-01T10:00:00Z")},
		{ID: "g3", Title: "Story A", Source: "test", URL: "http://example.com/c1", PublishedAt: at("2024-01-02T10:00:00Z")},
	}

	snap, err := BuildSnapshot(stories, groups, scorer, now, resolver, registry, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := snap.Validate(); err != nil {
		t.Fatalf("snapshot with story pages invalid: %v", err)
	}

	// Pages in story-ID order: g2 keeps its own slug, g3 owns the "story-a"
	// slug its earlier group lost. g1 gets no page.
	if len(snap.StoryPages) != 2 {
		t.Fatalf("story pages = %d, want 2: %+v", len(snap.StoryPages), snap.StoryPages)
	}
	p1, p2 := snap.StoryPages[0], snap.StoryPages[1]
	if p1.StoryID != "g2" || p1.Slug != "old-story" || p1.PageKey == "" {
		t.Errorf("page 1 = %+v", p1)
	}
	if p1.Status != string(StatusArchived) {
		t.Errorf("page 1 status = %q, want archived", p1.Status)
	}
	if len(p1.Aliases) != 1 || p1.Aliases[0] != "old-story-2023" {
		t.Errorf("page 1 aliases = %+v", p1.Aliases)
	}
	if p2.StoryID != "g3" || p2.Slug != "story-a" {
		t.Errorf("page 2 = %+v", p2)
	}
	if p2.FirstSeenAt != now.UTC().Format(time.RFC3339) {
		t.Errorf("first seen = %q, want %q", p2.FirstSeenAt, now.UTC().Format(time.RFC3339))
	}
	// The projection carries the presentation contract the adapter renders
	// from: the display headline, the canonical path, the capped publication
	// times and the evidence state of the story.
	if p1.Title != "Old story" || p1.Description != "Old story" {
		t.Errorf("page 1 title/description = %q/%q", p1.Title, p1.Description)
	}
	if p1.Canonical != "/stories/old-story/" || p2.Canonical != "/stories/story-a/" {
		t.Errorf("page canonical paths = %q/%q", p1.Canonical, p2.Canonical)
	}
	if p1.FirstPublishedAt != "2023-12-01T10:00:00Z" || p1.LastPublishedAt != "2023-12-01T10:00:00Z" {
		t.Errorf("page 1 publication times = %q/%q", p1.FirstPublishedAt, p1.LastPublishedAt)
	}
	if p2.Evidence == "" {
		t.Error("page 2 has no evidence state")
	}
	if len(p2.Articles) != 1 || p2.Articles[0].URL != "http://example.com/c1" {
		t.Errorf("page 2 articles = %+v", p2.Articles)
	}
	// The resolver name "Test" normalizes to the source ID, so the display
	// name falls back to the article host (PublisherDisplayName contract).
	if p2.Articles[0].SourceName != "example.com" {
		t.Errorf("article source name = %q, want %q", p2.Articles[0].SourceName, "example.com")
	}
	// The g1 group lost the slug collision: its card links to an original
	// article (empty story path) and it has no projected page.
	for _, story := range snap.Stories {
		if story.ID == "g1" && story.StoryPath != "" {
			t.Errorf("lost group has story path %q", story.StoryPath)
		}
	}
	// The projection never carries article body text: titles, URLs and
	// timestamps only.
	for _, pg := range snap.StoryPages {
		for _, art := range pg.Articles {
			if art.Title == "" || art.URL == "" || art.PublishedAt == "" {
				t.Errorf("page %s article incomplete: %+v", pg.StoryID, art)
			}
		}
	}

	// Re-exporting unchanged state at a later time keeps the projection
	// content-equal (FirstSeenAt is a build timestamp, not content).
	later := now.Add(6 * time.Hour)
	snap2, err := BuildSnapshot(stories, groups, scorer, later, resolver, registry, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.ContentEqual(snap2) {
		t.Error("re-export of unchanged state is not content-equal")
	}
	if snap2.StoryPages[0].FirstSeenAt == snap.StoryPages[0].FirstSeenAt {
		t.Error("first seen should track the build time")
	}

	// An identity change must break content equality.
	mutated := snap2
	mutated.StoryPages[0].Slug = "old-story-renamed"
	if snap.ContentEqual(mutated) {
		t.Error("a page identity change must not be content-equal")
	}
}

// TestBuildSnapshot_StoryPagesExcerpt (issue #512): the projection carries
// each article's short attributed excerpt — the sanitized feed description —
// and stays compatible with snapshots whose feeds carried no description
// (the excerpt key is omitted, the page renders without the section).
func TestBuildSnapshot_StoryPagesExcerpt(t *testing.T) {
	registry := NewTeamRegistry()
	scorer := NewScorer()
	resolver := NewStaticSourceResolver(map[string]string{"test": "Test"})
	now := time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC)
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	arts := []Article{
		{ID: "a1", SourceID: "test", Title: "Story A", Summary: "<p>Chiefs agreed a&nbsp;deal.</p>", URL: "http://example.com/a1", PublishedAt: "2024-01-01T10:00:00Z"},
		{ID: "a2", SourceID: "test", Title: "Story A update", URL: "http://example.com/a2", PublishedAt: "2024-01-01T11:00:00Z"},
	}
	groups := []StoryGroup{
		{ID: "g1", Headline: "Story A", Articles: arts,
			FirstPublishedAt: at("2024-01-01T10:00:00Z"), LastPublishedAt: at("2024-01-01T11:00:00Z")},
	}
	stories := []Story{
		{ID: "g1", Title: "Story A", Source: "test", URL: "http://example.com/a1", PublishedAt: at("2024-01-01T10:00:00Z")},
	}

	snap, err := BuildSnapshot(stories, groups, scorer, now, resolver, registry, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := snap.Validate(); err != nil {
		t.Fatalf("snapshot with excerpts invalid: %v", err)
	}
	if len(snap.StoryPages) != 1 || len(snap.StoryPages[0].Articles) != 2 {
		t.Fatalf("unexpected projection: %+v", snap.StoryPages)
	}
	// Chronological listing: the first article carries the sanitized
	// description, the second (no description) stays empty.
	first, second := snap.StoryPages[0].Articles[0], snap.StoryPages[0].Articles[1]
	if first.Excerpt != "Chiefs agreed a deal." {
		t.Errorf("first article excerpt = %q, want %q", first.Excerpt, "Chiefs agreed a deal.")
	}
	if second.Excerpt != "" {
		t.Errorf("missing description must stay empty, got %q", second.Excerpt)
	}
	// Missing-field compatibility: the empty excerpt marshals to no key.
	b, err := json.Marshal(snap.StoryPages[0].Articles)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(b), "\"excerpt\"") != 1 {
		t.Errorf("excerpt keys in projection JSON = %d, want 1: %s", strings.Count(string(b), "\"excerpt\""), b)
	}
}

func TestSnapshotValidate_StoryPages(t *testing.T) {
	base := Snapshot{
		Version:    SnapshotVersion,
		Stories:    []SnapshotStory{{ID: "s1", Title: "T", Summary: "S", EvidenceLevel: EvidenceReported, EvidenceLevelCSS: "reported"}},
		Latest:     []SnapshotArticle{},
		Teams:      []SnapshotTeam{},
		StoryPages: []SnapshotStoryPage{{StoryID: "s1", Slug: "t", PageKey: "k", Title: "T", Canonical: "/stories/t/"}},
	}
	if err := base.Validate(); err != nil {
		t.Fatalf("valid projection rejected: %v", err)
	}
	// A page whose story left the current window is legitimate when it is
	// archived or closed: the projection keeps the history of those stories
	// (issue #456 / SNAP-07).
	legacy := base
	legacy.StoryPages = []SnapshotStoryPage{{StoryID: "gone", Slug: "t", PageKey: "k", Title: "T", Canonical: "/stories/t/", Status: string(StatusArchived)}}
	if err := legacy.Validate(); err != nil {
		t.Errorf("archived page of a story outside the window rejected: %v", err)
	}
	bad := []func(s *Snapshot){
		func(s *Snapshot) { s.StoryPages[0].StoryID = "missing" },
		func(s *Snapshot) { s.StoryPages[0].Slug = "" },
		func(s *Snapshot) { s.StoryPages[0].PageKey = "" },
		func(s *Snapshot) { s.StoryPages[0].Status = "retired" },
		func(s *Snapshot) { s.StoryPages[0].Title = "" },
		func(s *Snapshot) { s.StoryPages[0].Canonical = "/teams/t/" },
		func(s *Snapshot) { s.StoryPages[0].Evidence = "probable" },
		func(s *Snapshot) { s.StoryPages[0].Teams = []string{""} },
		func(s *Snapshot) {
			s.StoryPages = append(s.StoryPages, SnapshotStoryPage{StoryID: "s1", Slug: "t", PageKey: "k2", Title: "T", Canonical: "/stories/t2/"})
		},
		func(s *Snapshot) {
			s.StoryPages[0].Articles = []SnapshotPublisherArticle{{SourceID: "x", Title: "T"}}
		},
		func(s *Snapshot) {
			// An over-long excerpt means body content leaked through the
			// build-time truncation (issue #512).
			s.StoryPages[0].Articles = []SnapshotPublisherArticle{{SourceID: "x", Title: "T", URL: "http://x/", Excerpt: strings.Repeat("e", maxExcerptRunes+21)}}
		},
	}
	for i, mutate := range bad {
		s := base
		mutate(&s)
		if err := s.Validate(); err == nil {
			t.Errorf("case %d: want error", i)
		}
	}
	// An excerpt at the build-time limit is legitimate. Fresh literal: the
	// mutation loop above shares the underlying page array with base.
	ok := Snapshot{
		Version:    SnapshotVersion,
		Stories:    []SnapshotStory{{ID: "s1", Title: "T", Summary: "S", EvidenceLevel: EvidenceReported, EvidenceLevelCSS: "reported"}},
		Latest:     []SnapshotArticle{},
		Teams:      []SnapshotTeam{},
		StoryPages: []SnapshotStoryPage{{StoryID: "s1", Slug: "t", PageKey: "k", Title: "T", Canonical: "/stories/t/", Articles: []SnapshotPublisherArticle{{SourceID: "x", Title: "T", URL: "http://x/", Excerpt: strings.Repeat("e", maxExcerptRunes)}}}},
	}
	if err := ok.Validate(); err != nil {
		t.Errorf("excerpt at the limit rejected: %v", err)
	}
}

// TestSnapshot_StoryPagesOmitempty (issue #456): a snapshot without the
// projection marshals byte-identically to the pre-upgrade format.
func TestSnapshot_StoryPagesOmitempty(t *testing.T) {
	s := Snapshot{Version: SnapshotVersion, Stories: []SnapshotStory{}, Latest: []SnapshotArticle{}, Teams: []SnapshotTeam{}}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "storyPages") {
		t.Errorf("empty projection marshals a storyPages key: %s", b)
	}
}
