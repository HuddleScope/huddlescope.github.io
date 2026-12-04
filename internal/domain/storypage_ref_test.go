package domain

import (
	"strings"
	"testing"
	"time"
)

// Issue #345: the homepage links multi-publisher stories to the page the
// story page publisher actually writes. These tests pin the shared identity.

func refArticle(id, source, title, url, published string) Article {
	return Article{ID: id, SourceID: source, Title: title, URL: url, PublishedAt: published}
}

func TestStoryPageRefOf_MatchesBuiltPage(t *testing.T) {
	g := StoryGroup{ID: "9f2c4e1a7b3d5f60", Articles: []Article{
		refArticle("a2", "nfl-com", "Chiefs re-sign star edge rusher", "https://nfl.example.org/b", "2026-11-19T07:00:00Z"),
		refArticle("a1", "espn-nfl", "Chiefs re-sign star edge rusher", "https://espn.example.org/a", "2026-11-19T06:00:00Z"),
	}}
	ref, ok := StoryPageRefOf(g)
	if !ok {
		t.Fatal("a group with article URLs must have a page")
	}
	page, err := BuildStoryDetailPage(g, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if ref.Slug != page.Slug || ref.Path != page.Path || ref.PageKey != page.PageKey {
		t.Errorf("ref %+v differs from the published page (%s %s %s)", ref, page.Slug, page.Path, page.PageKey)
	}
	if string(ref.Path) == "/stories/"+g.ID+"/" {
		t.Error("the page path must come from the representative headline, not the group ID")
	}
	if ref.Path != "/stories/chiefs-re-sign-star-edge-rusher/" {
		t.Errorf("path = %q", ref.Path)
	}
}

// Adding a later article changes the group ID but not the page.
func TestStoryPageRefOf_StableWhenArticlesAreAdded(t *testing.T) {
	first := refArticle("a1", "espn-nfl", "Bears hire new offensive coordinator", "https://espn.example.org/a", "2026-11-19T06:00:00Z")
	before, _ := StoryPageRefOf(StoryGroup{ID: "g1", Articles: []Article{first}})
	after, _ := StoryPageRefOf(StoryGroup{ID: "g2", Articles: []Article{first,
		refArticle("a2", "cbs-nfl", "Bears name a new OC after search", "https://cbs.example.org/b", "2026-11-19T09:00:00Z")}})
	if before != after {
		t.Errorf("page identity changed when an article was added: %+v -> %+v", before, after)
	}
}

func TestStoryPageRefOf_NoPage(t *testing.T) {
	if _, ok := StoryPageRefOf(StoryGroup{ID: "empty"}); ok {
		t.Error("an empty group publishes no page")
	}
	g := StoryGroup{ID: "nourl", Articles: []Article{refArticle("a", "espn-nfl", "Headline", " ", "2026-11-19T06:00:00Z")}}
	if _, ok := StoryPageRefOf(g); ok {
		t.Error("a group without article URLs publishes no page")
	}
	if _, err := BuildStoryDetailPage(g, nil, time.Now()); err == nil {
		t.Error("BuildStoryDetailPage must agree that the group has no page")
	}
}

// Pages are written in group order to stories/<slug>.md: on a slug
// collision the later group owns the file, the earlier gets no reference.
func TestStoryPageRefs_SlugCollisionFollowsPublishOrder(t *testing.T) {
	a := StoryGroup{ID: "ga", Articles: []Article{refArticle("a", "espn-nfl", "Injury report", "https://espn.example.org/a", "2026-11-19T06:00:00Z")}}
	b := StoryGroup{ID: "gb", Articles: []Article{refArticle("b", "cbs-nfl", "Injury report", "https://cbs.example.org/b", "2026-11-19T07:00:00Z")}}
	c := StoryGroup{ID: "gc", Articles: []Article{refArticle("c", "cbs-nfl", "Trade deadline", "https://cbs.example.org/c", "2026-11-19T07:00:00Z")}}
	none := StoryGroup{ID: "gn"}
	refs := StoryPageRefs([]StoryGroup{a, b, none, c})
	if _, ok := refs["ga"]; ok {
		t.Error("the overwritten group must have no reference")
	}
	if refs["gb"].Path != "/stories/injury-report/" || refs["gc"].Path != "/stories/trade-deadline/" {
		t.Errorf("refs = %+v", refs)
	}
	if _, ok := refs["gn"]; ok {
		t.Error("a group without a page must have no reference")
	}
}

func TestValidStoryPath(t *testing.T) {
	for p, want := range map[string]bool{
		"/stories/chiefs-win/":                       true,
		"/stories/2024-draft/":                       true,
		"/stories/a/":                                true,
		"/stories/":                                  false,
		"/stories//":                                 false,
		"/stories/chiefs-win":                        false,
		"stories/chiefs-win/":                        false,
		"/stories/Chiefs/":                           false,
		"/stories/-chiefs/":                          false,
		"/stories/chiefs-/":                          false,
		"/stories/chiefs--win/":                      false,
		"/stories/../etc/":                           false,
		"/stories/a/b/":                              false,
		"https://evil.example/stories/x/":            false,
		"/stories/" + strings.Repeat("a", 201) + "/": false,
	} {
		if got := ValidStoryPath(p); got != want {
			t.Errorf("ValidStoryPath(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestSnapshotStory_DistinctPublishers(t *testing.T) {
	cases := []struct {
		name string
		pubs []PublisherRef
		want int
	}{
		{"none", nil, 0},
		{"one", []PublisherRef{{ID: "espn-nfl", URL: "https://a.example/1"}}, 1},
		{"duplicate entries of one publisher", []PublisherRef{{ID: "espn-nfl", URL: "https://a.example/1"}, {ID: "ESPN_NFL", URL: "https://a.example/2"}}, 1},
		{"two", []PublisherRef{{ID: "espn-nfl", URL: "https://a.example/1"}, {ID: "nfl-com", URL: "http://b.example/1"}}, 2},
		{"unsafe URL ignored", []PublisherRef{{ID: "espn-nfl", URL: "javascript:alert(1)"}, {ID: "nfl-com", URL: "https://b.example/1"}}, 1},
		{"five", []PublisherRef{{ID: "a", URL: "https://x/1"}, {ID: "b", URL: "https://x/2"}, {ID: "c", URL: "https://x/3"}, {ID: "d", URL: "https://x/4"}, {ID: "e", URL: "https://x/5"}}, 5},
	}
	for _, c := range cases {
		if got := (SnapshotStory{Publishers: c.pubs}).DistinctPublishers(); got != c.want {
			t.Errorf("%s: DistinctPublishers = %d, want %d", c.name, got, c.want)
		}
	}
}

func TestSnapshotStoryValidate_StoryPath(t *testing.T) {
	st := SnapshotStory{ID: "s", Title: "T", Summary: "S", StoryPath: "/stories/t/"}
	if err := st.Validate(); err != nil {
		t.Errorf("valid story path rejected: %v", err)
	}
	st.StoryPath = "javascript:alert(1)"
	if err := st.Validate(); err == nil || !strings.Contains(err.Error(), "story path") {
		t.Errorf("invalid story path accepted: %v", err)
	}
	st.StoryPath = ""
	if err := st.Validate(); err != nil {
		t.Errorf("a story without a path (older snapshots) must stay valid: %v", err)
	}
}

func TestBuildSnapshot_SetsStoryPathFromTheSameGroups(t *testing.T) {
	now := time.Date(2026, 11, 19, 8, 0, 0, 0, time.UTC)
	stories := []Story{
		{ID: "a1", Source: "espn-nfl", Title: "Chiefs re-sign star edge rusher", URL: "https://espn.example.org/a", PublishedAt: now.Add(-2 * time.Hour)},
		{ID: "a2", Source: "nfl-com", Title: "Chiefs re-sign star edge rusher", URL: "https://nfl.example.org/b", PublishedAt: now.Add(-time.Hour)},
	}
	groups := []StoryGroup{{ID: "9f2c4e1a7b3d5f60", Headline: "Chiefs re-sign star edge rusher",
		FirstPublishedAt: now.Add(-2 * time.Hour), LastPublishedAt: now.Add(-time.Hour), Articles: []Article{
			refArticle("a1", "espn-nfl", "Chiefs re-sign star edge rusher", "https://espn.example.org/a", now.Add(-2*time.Hour).Format(time.RFC3339)),
			refArticle("a2", "nfl-com", "Chiefs re-sign star edge rusher", "https://nfl.example.org/b", now.Add(-time.Hour).Format(time.RFC3339)),
		}}}
	snap, err := BuildSnapshot(stories, groups, NewScorer(), now, nil, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Stories) != 1 {
		t.Fatalf("stories = %d", len(snap.Stories))
	}
	if got := snap.Stories[0].StoryPath; got != "/stories/chiefs-re-sign-star-edge-rusher/" {
		t.Errorf("storyPath = %q", got)
	}
	if snap.Stories[0].ID == strings.Trim(strings.TrimPrefix(snap.Stories[0].StoryPath, "/stories/"), "/") {
		t.Error("fixture must have a group ID that differs from the page slug")
	}
}
