package hugo

import (
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"gopkg.in/yaml.v3"
)

func imagePage() domain.StoryDetailPage {
	return domain.StoryDetailPage{
		Slug: "chiefs-sign-guard", Path: "/stories/chiefs-sign-guard/", StoryID: "g1", PageKey: "k1",
		Headline:         "Chiefs sign guard",
		FirstPublishedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		LastPublishedAt:  time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
		FirstSeenAt:      time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC),
		Articles: []domain.PublisherArticle{{
			SourceID: "pub-a", SourceName: "Pub A", Title: "Chiefs sign guard",
			URL: "https://pub-a.example.com/1", PublishedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		}},
	}
}

// TestRenderMarkdown_StoryImage (issue #321): the representative image and
// its provenance are front matter; a page without one is unchanged.
func TestRenderMarkdown_StoryImage(t *testing.T) {
	plain, err := RenderMarkdown(imagePage(), "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), "image:") {
		t.Fatalf("page without image must not render an image block:\n%s", plain)
	}

	page := imagePage()
	page.Image = &domain.StoryImage{
		URL: "https://img.pub-b.example.com/x.jpg", Width: 1200, Height: 675,
		Credit: `Jane "JD" Doe / AP`, License: "© AP", Attribution: "Photo: Pub B",
		Transformations: []string{"resize"}, SourceID: "pub-b", SourceName: "Pub B",
		ArticleURL: "https://pub-b.example.com/2", Provenance: domain.ImageFromMediaContent,
	}
	out, err := RenderMarkdown(page, "")
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	end := strings.Index(text[4:], "\n---\n")
	var fm struct {
		Image struct {
			URL             string   `yaml:"url"`
			Width           int      `yaml:"width"`
			Height          int      `yaml:"height"`
			Credit          string   `yaml:"credit"`
			License         string   `yaml:"license"`
			Attribution     string   `yaml:"attribution"`
			Transformations []string `yaml:"transformations"`
			SourceID        string   `yaml:"sourceId"`
			Source          string   `yaml:"source"`
			ArticleURL      string   `yaml:"articleURL"`
			Provenance      string   `yaml:"provenance"`
		} `yaml:"image"`
	}
	if err := yaml.Unmarshal([]byte(text[4:4+end]), &fm); err != nil {
		t.Fatalf("front matter does not parse: %v\n%s", err, text)
	}
	img := fm.Image
	if img.URL != page.Image.URL || img.Width != 1200 || img.Height != 675 || img.Credit != page.Image.Credit ||
		img.License != "© AP" || img.Attribution != "Photo: Pub B" || len(img.Transformations) != 1 ||
		img.SourceID != "pub-b" || img.Source != "Pub B" || img.ArticleURL != "https://pub-b.example.com/2" ||
		img.Provenance != "media_content" {
		t.Errorf("image front matter = %+v", img)
	}
	// Front matter only: never an image in the page body.
	if strings.Contains(text[4+end:], "img.pub-b.example.com") {
		t.Error("image URL must not appear in the page body")
	}
}

// TestRenderMarkdown_PreparedImage (issue #322): the delivery mode and the
// prepared variants are front matter, so story pages and homepage cards use
// the same files.
func TestRenderMarkdown_PreparedImage(t *testing.T) {
	page := imagePage()
	page.Image = &domain.StoryImage{
		URL: "https://img.pub-b.example.com/x.jpg", Width: 1600, Height: 900,
		Attribution: "Photo: Pub B", Transformations: []string{"resize"},
		SourceID: "pub-b", SourceName: "Pub B", ArticleURL: "https://pub-b.example.com/2",
		Provenance: domain.ImageFromMediaContent, Delivery: domain.StoryImageLocal,
		Variants: []domain.ImageVariant{
			{Path: "media/0123456789abcdef0123456789abcdef.jpg", Width: 320, Height: 180, Bytes: 9000, MIMEType: "image/jpeg"},
			{Path: "media/fedcba9876543210fedcba9876543210.jpg", Width: 640, Height: 360, Bytes: 30000, MIMEType: "image/jpeg"},
		},
	}
	out, err := RenderMarkdown(page, "")
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	end := strings.Index(text[4:], "\n---\n")
	var fm struct {
		Image struct {
			Delivery string                `yaml:"delivery"`
			Variants []domain.ImageVariant `yaml:"variants"`
		} `yaml:"image"`
	}
	if err := yaml.Unmarshal([]byte(text[4:4+end]), &fm); err != nil {
		t.Fatalf("front matter does not parse: %v\n%s", err, text)
	}
	if fm.Image.Delivery != "local" || len(fm.Image.Variants) != 2 {
		t.Fatalf("image front matter = %+v", fm.Image)
	}
	got := fm.Image.Variants[1]
	if got.Path != "media/fedcba9876543210fedcba9876543210.jpg" || got.Width != 640 || got.Height != 360 {
		t.Errorf("variant = %+v", got)
	}
}
