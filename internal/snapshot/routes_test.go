package snapshot

import (
	"strings"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #345: story page references are checked against the archive's pages.
func TestStoryRouteWarnings(t *testing.T) {
	two := []domain.PublisherRef{{ID: "a", URL: "https://a.example/1"}, {ID: "b", URL: "https://b.example/1"}}
	one := []domain.PublisherRef{{ID: "a", URL: "https://a.example/1"}}
	members := []member{{path: storiesPrefix + "chiefs-win.md"}, {path: homepageMember}}

	legacy := domain.Snapshot{Stories: []domain.SnapshotStory{{ID: "old", Publishers: two}}}
	if w := storyRouteWarnings(legacy, members); len(w) != 0 {
		t.Errorf("a legacy snapshot without storyPath must not warn: %v", w)
	}

	snap := domain.Snapshot{Stories: []domain.SnapshotStory{
		{ID: "ok", Publishers: two, StoryPath: "/stories/chiefs-win/"},
		{ID: "gone", Publishers: two, StoryPath: "/stories/gone/"},
		{ID: "unrouted", Publishers: two},
		{ID: "single", Publishers: one},
	}}
	w := strings.Join(storyRouteWarnings(snap, members), "\n")
	for _, want := range []string{"story gone: story page /stories/gone/ is not in the archive", "story unrouted: 2 publishers but no story page reference"} {
		if !strings.Contains(w, want) {
			t.Errorf("warnings %q lack %q", w, want)
		}
	}
	for _, bad := range []string{"story ok", "story single"} {
		if strings.Contains(w, bad) {
			t.Errorf("unexpected warning for %s: %q", bad, w)
		}
	}
}
