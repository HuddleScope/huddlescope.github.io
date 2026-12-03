package snapshot

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/hugo"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// The reader parses what the Hugo publisher writes (issue #343).
func TestReadStoryPages_RoundTrip(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	page := domain.StoryDetailPage{
		Slug: "saints-qb-tyler-shough", Path: "/stories/saints-qb-tyler-shough/", PageKey: "k1",
		Headline: "Saints QB Tyler Shough out indefinitely", Teams: []string{"new-orleans-saints"},
		FirstPublishedAt: at, LastPublishedAt: at, FirstSeenAt: at,
		Articles: []domain.PublisherArticle{{SourceName: "CBS Sports", URL: "https://www.cbssports.com/nfl/news/shough/", Title: "Shough", PublishedAt: at}},
		Evidence: &domain.GroupEvidence{State: domain.EvidenceReported},
	}
	md, err := hugo.RenderMarkdown(page, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "saints-qb-tyler-shough.md"), md, 0o600); err != nil {
		t.Fatal(err)
	}
	// Hand-written pages are not generated story pages.
	if err := os.WriteFile(filepath.Join(dir, "_index.md"), []byte("+++\ntitle = \"Stories\"\n+++\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pages, err := ReadStoryPages(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.StoryPageView{{Path: "saints-qb-tyler-shough.md", URLs: []string{"https://www.cbssports.com/nfl/news/shough/"},
		Teams: []string{"new-orleans-saints"}, Evidence: "reported"}}
	if !reflect.DeepEqual(pages, want) {
		t.Errorf("pages = %+v, want %+v", pages, want)
	}
}

func TestReadStoryPages_MalformedFails(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bad.md"), []byte("---\ngenerator: huddlescope\nteams: [\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadStoryPages(dir); err == nil {
		t.Error("malformed front matter must fail the audit")
	}
}
