package hugo

import (
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestRenderMarkdown_Leagues (issue #313): a story page lists the leagues it
// concerns, primary first, so the league sections can list and label it; a
// page without leagues renders no `leagues` key.
func TestRenderMarkdown_Leagues(t *testing.T) {
	page := domain.StoryDetailPage{
		Slug:             "cfl-star-signs-with-lions",
		Path:             "/stories/cfl-star-signs-with-lions/",
		StoryID:          "story-1",
		Headline:         "CFL star signs with Lions",
		FirstPublishedAt: time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC),
		LastPublishedAt:  time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC),
		FirstSeenAt:      time.Date(2026, 9, 1, 9, 0, 0, 0, time.UTC),
		Leagues:          []string{"nfl", "cfl"},
		Articles: []domain.PublisherArticle{{SourceID: "wire", SourceName: "Wire", Title: "CFL star signs with Lions",
			URL: "https://wire.example/1", PublishedAt: time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)}},
	}
	out, err := RenderMarkdown(page, "https://huddlescope.github.io")
	if err != nil {
		t.Fatalf("RenderMarkdown: %v", err)
	}
	if !strings.Contains(string(out), "leagues:\n  - \"nfl\"\n  - \"cfl\"\n") {
		t.Errorf("front matter must list the leagues, primary first:\n%s", out)
	}
	page.Leagues = nil
	out, err = RenderMarkdown(page, "https://huddlescope.github.io")
	if err != nil {
		t.Fatalf("RenderMarkdown: %v", err)
	}
	if strings.Contains(string(out), "leagues:") {
		t.Errorf("a page without leagues must not render the key:\n%s", out)
	}
}
