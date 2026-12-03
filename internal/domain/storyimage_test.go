package domain

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func allowedImagePolicy() ImagePolicy {
	return ImagePolicy{
		Status:          ImagePolicyAllowed,
		Evidence:        "https://publisher.example.com/terms",
		Attribution:     "Photo: Publisher",
		AllowedHosts:    []string{".example.com"},
		Transformations: []string{ImageTransformResize},
	}
}

func testImage(sourceID, articleURL, imageURL string, w, h int, prov ImageProvenance) ImageCandidate {
	return ImageCandidate{
		URL: imageURL, ArticleURL: articleURL, SourceID: sourceID,
		Width: w, Height: h, Provenance: prov, Credit: "Jane Doe / Agency",
		Attribution: "Photo: Publisher",
	}
}

func lookupFor(policies map[string]ImagePolicy) ImagePolicyLookup {
	return func(id string) (ImagePolicy, bool) {
		p, ok := policies[NormalizeSourceID(id)]
		return p, ok
	}
}

func TestSanitizeStoredImages(t *testing.T) {
	good := testImage("pub", "https://pub.example.com/a", "https://img.example.com/a.jpg", 800, 450, ImageFromMediaContent)
	in := []ImageCandidate{
		good,
		good, // duplicate URL
		testImage("pub", "https://pub.example.com/a", "http://img.example.com/b.jpg", 800, 450, ImageFromMediaContent), // http
		testImage("pub", "https://pub.example.com/a", "https://img.example.com/c.jpg", 10, 10, ImageFromMediaContent),  // pixel
		testImage("pub", "https://pub.example.com/a", "https://img.example.com/d.jpg", 0, 0, "made_up"),                // provenance
		testImage("pub", "https://pub.example.com/a", "https://img.example.com/e.jpg", 0, 0, ImageFromMediaThumbnail),
		testImage("pub", "https://pub.example.com/a", "https://img.example.com/f.jpg", 0, 0, ImageFromMediaThumbnail),
		testImage("pub", "https://pub.example.com/a", "https://img.example.com/g.jpg", 0, 0, ImageFromMediaThumbnail),
		testImage("pub", "https://pub.example.com/a", "https://img.example.com/h.jpg", 0, 0, ImageFromMediaThumbnail),
	}
	in[5].Transformations = []string{"resize", "upscale", "resize"}
	got := SanitizeStoredImages(in)
	if len(got) != MaxImagesPerEntry {
		t.Fatalf("kept %d images, want %d: %+v", len(got), MaxImagesPerEntry, got)
	}
	wantURLs := []string{"a", "e", "f", "g"}
	for i, w := range wantURLs {
		if !strings.HasSuffix(got[i].URL, "/"+w+".jpg") {
			t.Errorf("image %d = %s, want %s.jpg", i, got[i].URL, w)
		}
	}
	if len(got[1].Transformations) != 1 || got[1].Transformations[0] != "resize" {
		t.Errorf("transformations = %v, want [resize]", got[1].Transformations)
	}
	if SanitizeStoredImages(nil) != nil || SanitizeStoredImages([]ImageCandidate{in[2]}) != nil {
		t.Error("no valid image must be nil (absence, not a placeholder)")
	}
}

func TestMergeStoredImages(t *testing.T) {
	stored := []ImageCandidate{testImage("pub", "https://pub.example.com/a", "https://img.example.com/a.jpg", 800, 450, ImageFromMediaContent)}
	fresh := []ImageCandidate{testImage("pub", "https://pub.example.com/a", "https://img.example.com/new.jpg", 800, 450, ImageFromMediaContent)}

	if got := MergeStoredImages(stored, Story{Images: fresh}); !ImagesEqual(got, fresh) {
		t.Errorf("incoming images must replace stored, got %+v", got)
	}
	if got := MergeStoredImages(stored, Story{}); !ImagesEqual(got, stored) {
		t.Errorf("transient miss must keep stored images, got %+v", got)
	}
	if got := MergeStoredImages(stored, Story{ImagesAuthoritative: true}); got != nil {
		t.Errorf("authoritative empty copy (revoked policy) must clear images, got %+v", got)
	}
	if got := MergeStoredImages(nil, Story{}); got != nil {
		t.Errorf("no images anywhere must stay nil, got %+v", got)
	}
}

func TestEligibleArticleImages(t *testing.T) {
	article := "https://pub.example.com/story-1"
	img := testImage("pub", article, "https://img.example.com/1.jpg", 800, 450, ImageFromMediaContent)
	allowed := allowedImagePolicy()

	got := EligibleArticleImages([]ImageCandidate{img}, "pub", article, lookupFor(map[string]ImagePolicy{"pub": allowed}))
	if len(got) != 1 || got[0].Attribution != allowed.Attribution || len(got[0].Transformations) != 1 {
		t.Fatalf("allowed image not kept with current policy metadata: %+v", got)
	}

	cases := []struct {
		name     string
		policies map[string]ImagePolicy
		source   string
		url      string
	}{
		{"source not configured", map[string]ImagePolicy{}, "pub", article},
		{"permission revoked", map[string]ImagePolicy{"pub": {Status: ImagePolicyDenied}}, "pub", article},
		{"policy back to unknown", map[string]ImagePolicy{"pub": {}}, "pub", article},
		{"host no longer allowed", map[string]ImagePolicy{"pub": func() ImagePolicy {
			p := allowedImagePolicy()
			p.AllowedHosts = []string{"cdn.other.com"}
			return p
		}()}, "pub", article},
		{"image of another source", map[string]ImagePolicy{"other": allowed, "pub": allowed}, "other", article},
		{"image of another article", map[string]ImagePolicy{"pub": allowed}, "pub", "https://pub.example.com/unrelated"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := EligibleArticleImages([]ImageCandidate{img}, tc.source, tc.url, lookupFor(tc.policies)); got != nil {
				t.Errorf("image must not be eligible: %+v", got)
			}
		})
	}
	if got := EligibleArticleImages([]ImageCandidate{img}, "pub", article, nil); got != nil {
		t.Errorf("no policy lookup: no image eligible, got %+v", got)
	}
}

func imageArticle(id, source, title, published string, images ...ImageCandidate) Article {
	return Article{
		ID: id, SourceID: source, Title: title, URL: "https://" + source + ".example.com/" + id,
		PublishedAt: published, Images: images,
	}
}

func TestSelectStoryImage_DeterministicUnderReordering(t *testing.T) {
	headline := "chiefs sign veteran guard"
	a1 := imageArticle("a1", "pub1", headline, "2026-12-01T10:00:00Z",
		testImage("pub1", "", "https://img.example.com/a1.jpg", 1200, 675, ImageFromMediaContent))
	a2 := imageArticle("a2", "pub2", "other wording", "2026-12-01T11:00:00Z",
		testImage("pub2", "", "https://img.example.com/a2.jpg", 2000, 1000, ImageFromMediaContent))
	a3 := imageArticle("a3", "pub3", "third report", "2026-12-01T12:00:00Z")

	orders := [][]Article{{a1, a2, a3}, {a3, a2, a1}, {a2, a3, a1}}
	var first string
	for i, arts := range orders {
		c, a, ok := SelectStoryImage(StoryGroup{Headline: headline, Articles: arts}, nil)
		if !ok {
			t.Fatal("no image selected")
		}
		if i == 0 {
			first = c.URL
			if a.ID != "a1" {
				t.Errorf("headline article's image must be preferred, got article %s", a.ID)
			}
		} else if c.URL != first {
			t.Errorf("order %d selected %s, want %s", i, c.URL, first)
		}
	}
}

func TestSelectStoryImage_Ranking(t *testing.T) {
	const ts = "2026-12-01T10:00:00Z"
	img := func(src, name string, w, h int, p ImageProvenance) ImageCandidate {
		return testImage(src, "", "https://img.example.com/"+name+".jpg", w, h, p)
	}
	tests := []struct {
		name     string
		headline string
		articles []Article
		priority map[string]int
		want     string
	}{
		{
			name:     "suitable image beats headline thumbnail",
			headline: "head",
			articles: []Article{
				imageArticle("a1", "pub1", "head", ts, img("pub1", "thumb", 140, 80, ImageFromMediaThumbnail)),
				imageArticle("a2", "pub2", "other", ts, img("pub2", "big", 1200, 675, ImageFromMediaContent)),
			},
			want: "big",
		},
		{
			name: "provenance: feed media before page metadata",
			articles: []Article{
				imageArticle("a1", "pub1", "x", ts, img("pub1", "og", 2000, 1000, ImageFromOpenGraph)),
				imageArticle("a2", "pub2", "y", ts, img("pub2", "media", 800, 450, ImageFromMediaContent)),
			},
			want: "media",
		},
		{
			name: "larger declared area",
			articles: []Article{
				imageArticle("a1", "pub1", "x", ts, img("pub1", "small", 640, 360, ImageFromMediaContent)),
				imageArticle("a2", "pub2", "y", ts, img("pub2", "large", 1280, 720, ImageFromMediaContent)),
			},
			want: "large",
		},
		{
			name: "configured source priority",
			articles: []Article{
				imageArticle("a1", "pub1", "x", ts, img("pub1", "p1", 800, 450, ImageFromMediaContent)),
				imageArticle("a2", "pub2", "y", ts, img("pub2", "p2", 800, 450, ImageFromMediaContent)),
			},
			priority: map[string]int{"pub1": 20, "pub2": 5},
			want:     "p2",
		},
		{
			name: "article ID tie-break",
			articles: []Article{
				imageArticle("b", "pub1", "x", ts, img("pub1", "b", 800, 450, ImageFromMediaContent)),
				imageArticle("a", "pub1", "y", ts, img("pub1", "a", 800, 450, ImageFromMediaContent)),
			},
			want: "a",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var prio func(string) int
			if tc.priority != nil {
				prio = func(id string) int { return tc.priority[id] }
			}
			c, _, ok := SelectStoryImage(StoryGroup{Headline: tc.headline, Articles: tc.articles}, prio)
			if !ok || !strings.HasSuffix(c.URL, "/"+tc.want+".jpg") {
				t.Errorf("selected %q (ok=%v), want %s", c.URL, ok, tc.want)
			}
		})
	}
}

func TestRepresentativeImage(t *testing.T) {
	resolver := NewStaticSourceResolver(map[string]string{"pub2": "Publisher Two"})
	headline := imageArticle("a1", "pub1", "head", "2026-12-01T10:00:00Z")
	withImage := imageArticle("a2", "pub2", "other", "2026-12-01T11:00:00Z",
		testImage("pub2", "", "https://img.example.com/a2.jpg", 1200, 675, ImageFromMediaContent))

	img := RepresentativeImage(StoryGroup{Headline: "head", Articles: []Article{headline, withImage}}, resolver, nil)
	if img == nil {
		t.Fatal("expected an image")
	}
	// Provenance of the image's own article, not the headline's.
	if img.SourceID != "pub2" || img.SourceName != "Publisher Two" || img.ArticleURL != withImage.URL {
		t.Errorf("image provenance = %+v, want pub2 / Publisher Two / %s", img, withImage.URL)
	}
	if img.Credit != "Jane Doe / Agency" || img.Attribution != "Photo: Publisher" {
		t.Errorf("credit/attribution not preserved: %+v", img)
	}

	if got := RepresentativeImage(StoryGroup{Headline: "head", Articles: []Article{headline}}, resolver, nil); got != nil {
		t.Errorf("group without images must have no image, got %+v", got)
	}

	// An invalid top choice (no attribution) falls through to the next one.
	bad := testImage("pub2", "", "https://img.example.com/bad.jpg", 4000, 3000, ImageFromMediaContent)
	bad.Attribution = ""
	withImage.Images = append([]ImageCandidate{bad}, withImage.Images...)
	got := RepresentativeImage(StoryGroup{Articles: []Article{withImage}}, resolver, nil)
	if got == nil || !strings.HasSuffix(got.URL, "/a2.jpg") {
		t.Errorf("expected fallback to the valid image, got %+v", got)
	}
}

func TestStoryImageValidate(t *testing.T) {
	valid := StoryImage{
		URL: "https://img.example.com/a.jpg", Attribution: "Photo: Pub", SourceID: "pub", SourceName: "Pub",
		ArticleURL: "https://pub.example.com/a", Provenance: ImageFromMediaContent, Width: 800, Height: 450,
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid image rejected: %v", err)
	}
	mutations := map[string]func(*StoryImage){
		"http url":       func(i *StoryImage) { i.URL = "http://img.example.com/a.jpg" },
		"no article":     func(i *StoryImage) { i.ArticleURL = "" },
		"article url":    func(i *StoryImage) { i.URL = "https://pub.example.com/a" },
		"no source":      func(i *StoryImage) { i.SourceName = "" },
		"no attribution": func(i *StoryImage) { i.Attribution = " " },
		"bad provenance": func(i *StoryImage) { i.Provenance = "search" },
		"bad transform":  func(i *StoryImage) { i.Transformations = []string{"upscale"} },
		"bad dimensions": func(i *StoryImage) { i.Width = -1 },
	}
	for name, mutate := range mutations {
		img := valid
		mutate(&img)
		if img.Validate() == nil {
			t.Errorf("%s: expected validation error", name)
		}
	}
}

func TestStoryJSON_ImagesRoundTripAndLegacyRows(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	s := Story{
		ID: "s1", Title: "t", Source: "pub", PublishedAt: now, FirstSeenAt: now, UpdatedAt: now,
		Images: []ImageCandidate{testImage("pub", "https://pub.example.com/a", "https://img.example.com/a.jpg", 800, 450, ImageFromMediaContent)},
	}
	b, err := s.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var back Story
	if err := back.UnmarshalJSON(b); err != nil {
		t.Fatal(err)
	}
	if !ImagesEqual(back.Images, SanitizeStoredImages(s.Images)) {
		t.Errorf("images round trip: got %+v", back.Images)
	}

	// A story without images marshals without the key (old rows unchanged).
	s.Images = nil
	b, _ = s.MarshalJSON()
	if strings.Contains(string(b), `"images"`) {
		t.Errorf("image-less story must not carry an images key: %s", b)
	}
	// A legacy payload (no images key) loads without images; a malformed
	// images entry is dropped, never fatal.
	var legacy Story
	if err := legacy.UnmarshalJSON(b); err != nil || legacy.Images != nil {
		t.Errorf("legacy row: images=%v err=%v", legacy.Images, err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	m["images"] = []map[string]any{{"url": "javascript:alert(1)", "provenance": "media_content"}}
	bad, _ := json.Marshal(m)
	if err := legacy.UnmarshalJSON(bad); err != nil || legacy.Images != nil {
		t.Errorf("malformed image metadata: images=%v err=%v", legacy.Images, err)
	}
}

func TestCanonicalizeAndMeaningfulChange_Images(t *testing.T) {
	entry := FeedEntry{
		Title: "Chiefs sign guard", Source: "pub", URL: "https://pub.example.com/a", GUID: "g",
		PublishedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		Images:      []ImageCandidate{testImage("pub", "https://pub.example.com/a", "https://img.example.com/a.jpg", 800, 450, ImageFromMediaContent)},
	}
	withImg := Story{}.Canonicalize(entry)
	if len(withImg.Images) != 1 {
		t.Fatalf("Canonicalize dropped images: %+v", withImg.Images)
	}
	entry.Images = nil
	without := Story{}.Canonicalize(entry)
	if !without.MeaningfulFieldsChanged(withImg) {
		t.Error("image-only change must be a meaningful change")
	}
	if withImg.MeaningfulFieldsChanged(withImg) {
		t.Error("identical images must not be a change")
	}
}

// TestSnapshot_ImageCompatibility (issue #321): snapshots without images keep
// their bytes and content hash, an image-only change is a content change,
// and an invalid image fails validation.
func TestSnapshot_ImageCompatibility(t *testing.T) {
	story := SnapshotStory{
		ID: "s1", Title: "Title", Summary: "Summary", FirstPublishedAt: "2026-12-01T10:00:00Z",
		LastPublishedAt: "2026-12-01T10:00:00Z", Score: 10,
		Publishers: []PublisherRef{{ID: "pub", Name: "Pub", URL: "https://pub.example.com/a"}},
	}
	old := Snapshot{Version: SnapshotVersion, Stories: []SnapshotStory{story}, Latest: []SnapshotArticle{}, Teams: []SnapshotTeam{}}
	b, _ := old.Render()
	if strings.Contains(string(b), `"image"`) {
		t.Fatalf("snapshot without images must not carry an image key:\n%s", b)
	}
	// A prior snapshot (rendered before images existed) loads, validates
	// and hashes identically.
	var loaded Snapshot
	if err := json.Unmarshal(b, &loaded); err != nil {
		t.Fatal(err)
	}
	if err := loaded.Validate(); err != nil || SnapshotContentHash(loaded) != SnapshotContentHash(old) {
		t.Fatalf("prior snapshot: err=%v hash changed=%v", err, SnapshotContentHash(loaded) != SnapshotContentHash(old))
	}

	withImage := old
	withImage.Stories = []SnapshotStory{story}
	withImage.Stories[0].Image = &StoryImage{
		URL: "https://img.example.com/a.jpg", Attribution: "Photo: Pub", SourceID: "pub", SourceName: "Pub",
		ArticleURL: "https://pub.example.com/a", Provenance: ImageFromMediaContent,
	}
	if err := withImage.Validate(); err != nil {
		t.Fatalf("snapshot with image invalid: %v", err)
	}
	if old.ContentEqual(withImage) || SnapshotContentHash(old) == SnapshotContentHash(withImage) {
		t.Error("an image-only change must be a content change")
	}
	withImage.Stories[0].Image.URL = "http://img.example.com/a.jpg"
	if withImage.Validate() == nil {
		t.Error("an invalid image must fail validation")
	}
}
