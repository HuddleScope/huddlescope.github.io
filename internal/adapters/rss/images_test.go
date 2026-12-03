package rss

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// allowedImagePolicy is a documented test policy for the fixture hosts.
func allowedImagePolicy() domain.ImagePolicy {
	return domain.ImagePolicy{
		Status:       domain.ImagePolicyAllowed,
		Evidence:     "https://news.example.com/terms#syndication",
		Attribution:  "Photo: credit / Example News",
		AllowedHosts: []string{"img.example.com", ".news.example.com"},
	}
}

// serveFixture serves a testdata file and counts the requests it receives.
func serveFixture(t *testing.T, name, contentType string) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func fetchFixture(t *testing.T, name, contentType string, policy domain.ImagePolicy) (*FeedResult, map[string]domain.FeedEntry, *atomic.Int64) {
	t.Helper()
	srv, hits := serveFixture(t, name, contentType)
	f := NewHTTPFetcher(domain.FeedSource{ID: "img-src", URL: srv.URL, Images: policy})
	res, err := f.FetchFeed(context.Background())
	if err != nil {
		t.Fatalf("FetchFeed() error = %v", err)
	}
	byTitle := map[string]domain.FeedEntry{}
	for _, e := range res.Entries {
		byTitle[e.Title] = e
	}
	return res, byTitle, hits
}

func imageURLs(e domain.FeedEntry) []string {
	var out []string
	for _, c := range e.Images {
		out = append(out, c.URL)
	}
	return out
}

// TestImages_UnknownPolicy (issue #320): by default no image is eligible,
// every article is still ingested, and no extra request is made.
func TestImages_UnknownPolicy(t *testing.T) {
	res, byTitle, hits := fetchFixture(t, "rss_images.xml", "application/rss+xml", domain.ImagePolicy{})
	if len(res.Entries) != 11 {
		t.Fatalf("entries = %d, want all 11 items ingested", len(res.Entries))
	}
	for title, e := range byTitle {
		if len(e.Images) != 0 {
			t.Errorf("%q: images = %v under an unknown policy, want none", title, imageURLs(e))
		}
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("requests = %d, want only the feed request", got)
	}
	cov := res.Images
	if cov.Candidates == 0 || cov.Eligible != 0 {
		t.Errorf("coverage = %+v, want candidates found and none eligible", cov)
	}
	if cov.Rejected[domain.ImageRejectPolicyUnknown] != cov.Candidates {
		t.Errorf("policy_unknown rejections = %d, want %d", cov.Rejected[domain.ImageRejectPolicyUnknown], cov.Candidates)
	}
}

// TestImages_DeniedPolicy: a denied policy admits nothing.
func TestImages_DeniedPolicy(t *testing.T) {
	res, byTitle, _ := fetchFixture(t, "rss_images.xml", "application/rss+xml",
		domain.ImagePolicy{Status: domain.ImagePolicyDenied, Evidence: "publisher opted out"})
	for title, e := range byTitle {
		if len(e.Images) != 0 {
			t.Errorf("%q: images = %v under a denied policy", title, imageURLs(e))
		}
	}
	if res.Images.Rejected[domain.ImageRejectPolicyDenied] == 0 {
		t.Errorf("coverage = %+v, want policy_denied rejections", res.Images)
	}
}

// TestImages_AllowedPolicy_RSS covers Media RSS, enclosures, non-image
// media, descriptions, tracking pixels, malformed URLs, channel images,
// sharing restrictions and hosts outside the policy.
func TestImages_AllowedPolicy_RSS(t *testing.T) {
	res, byTitle, _ := fetchFixture(t, "rss_images.xml", "application/rss+xml", allowedImagePolicy())

	want := map[string][]string{
		"Media content with credit":  {"https://img.example.com/a.jpg", "https://img.example.com/a-thumb.jpg"},
		"Image and audio enclosures": {"https://img.example.com/b.jpg"},
		"Video only":                 nil,
		"Image in description":       nil, // description images are not permitted by this policy
		"Tracking pixel":             nil,
		"Malformed image URLs":       nil,
		"No image at all":            nil,
		"Channel logo reused":        nil,
		"Sharing restricted":         nil,
		"Third-party host":           nil,
		"Media group":                {"https://img.example.com/g-large.jpg"},
	}
	for title, urls := range want {
		e, ok := byTitle[title]
		if !ok {
			t.Fatalf("entry %q missing: articles without eligible images must still be ingested", title)
		}
		if got := imageURLs(e); !reflect.DeepEqual(got, urls) {
			t.Errorf("%q images = %v, want %v", title, got, urls)
		}
	}

	a := byTitle["Media content with credit"].Images[0]
	if a.Provenance != domain.ImageFromMediaContent || a.Width != 1200 || a.Height != 675 {
		t.Errorf("media:content candidate = %+v", a)
	}
	if a.Credit != "Jane Photographer / Agency" || a.License != "© 2026 Example Media" {
		t.Errorf("credit/licence = %q / %q", a.Credit, a.License)
	}
	if a.ArticleURL != "https://news.example.com/media-content" || a.SourceID != "img-src" {
		t.Errorf("article/source = %q / %q", a.ArticleURL, a.SourceID)
	}
	if a.Attribution != "Photo: credit / Example News" {
		t.Errorf("attribution = %q, want the policy's", a.Attribution)
	}
	if p := byTitle["Media content with credit"].Images[1].Provenance; p != domain.ImageFromMediaThumbnail {
		t.Errorf("thumbnail provenance = %s", p)
	}
	if p := byTitle["Image and audio enclosures"].Images[0].Provenance; p != domain.ImageFromRSSEnclosure {
		t.Errorf("enclosure provenance = %s", p)
	}
	if c := byTitle["Media group"].Images[0].Credit; c != "Group Credit" {
		t.Errorf("group credit = %q", c)
	}

	rej := res.Images.Rejected
	for reason, min := range map[string]int{
		domain.ImageRejectNotImage:         4, // mp3, video content, video enclosure, group video
		domain.ImageRejectTooSmall:         1,
		domain.ImageRejectUnsafeScheme:     2, // javascript:, http:
		domain.ImageRejectInvalidURL:       2, // malformed, IP literal
		domain.ImageRejectChannelImage:     1,
		domain.ImageRejectPublisherOptOut:  1,
		domain.ImageRejectHostNotAllowed:   1,
		domain.ImageRejectNotPermittedKind: 1,
	} {
		if rej[reason] < min {
			t.Errorf("rejected[%s] = %d, want >= %d (all: %v)", reason, rej[reason], min, rej)
		}
	}
	if res.Images.Items != 11 || res.Images.ItemsWithEligible != 3 {
		t.Errorf("coverage = %+v, want 11 items, 3 with eligible images", res.Images)
	}
}

// TestImages_DescriptionImagesOptIn: an explicitly placed description
// image is eligible only when the policy permits it, resolved against the
// article URL.
func TestImages_DescriptionImagesOptIn(t *testing.T) {
	p := allowedImagePolicy()
	p.DescriptionImages = true
	_, byTitle, _ := fetchFixture(t, "rss_images.xml", "application/rss+xml", p)
	got := byTitle["Image in description"].Images
	if len(got) != 1 || got[0].URL != "https://news.example.com/photos/c.jpg" ||
		got[0].Provenance != domain.ImageFromDescription || got[0].Width != 800 {
		t.Fatalf("description images = %+v", got)
	}
	if imgs := byTitle["Tracking pixel"].Images; len(imgs) != 0 {
		t.Errorf("tracking pixel admitted: %+v", imgs)
	}
}

// TestImages_Atom covers Atom image enclosures and ignores the feed logo
// and video enclosures.
func TestImages_Atom(t *testing.T) {
	res, byTitle, _ := fetchFixture(t, "atom_images.xml", "application/atom+xml", allowedImagePolicy())
	got := byTitle["Atom image enclosure"].Images
	if len(got) != 1 || got[0].URL != "https://img.example.com/atom-1.png" ||
		got[0].Provenance != domain.ImageFromAtomEnclosure || got[0].MIMEType != "image/png" {
		t.Fatalf("atom images = %+v", got)
	}
	for _, title := range []string{"Atom video enclosure", "Atom without image"} {
		if imgs := byTitle[title].Images; len(imgs) != 0 {
			t.Errorf("%q images = %+v, want none", title, imgs)
		}
	}
	if res.Images.Rejected[domain.ImageRejectNotImage] != 1 {
		t.Errorf("rejected = %v, want the video enclosure", res.Images.Rejected)
	}
}

// TestImages_RepeatedPlaceholder: an image attached to most items is a
// generic placeholder, not an article photograph.
func TestImages_RepeatedPlaceholder(t *testing.T) {
	const feed = `<?xml version="1.0"?>
<rss version="2.0" xmlns:media="http://search.yahoo.com/mrss/"><channel><title>t</title><link>https://news.example.com</link><description>d</description>
<item><title>One</title><link>https://news.example.com/1</link><media:thumbnail url="https://img.example.com/default.jpg"/></item>
<item><title>Two</title><link>https://news.example.com/2</link><media:thumbnail url="https://img.example.com/default.jpg"/></item>
<item><title>Three</title><link>https://news.example.com/3</link><media:thumbnail url="https://img.example.com/default.jpg"/></item>
<item><title>Four</title><link>https://news.example.com/4</link><media:thumbnail url="https://img.example.com/four.jpg"/></item>
</channel></rss>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(feed))
	}))
	defer srv.Close()
	res, err := NewHTTPFetcher(domain.FeedSource{ID: "s", URL: srv.URL, Images: allowedImagePolicy()}).FetchFeed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range res.Entries {
		want := 0
		if e.Title == "Four" {
			want = 1
		}
		if len(e.Images) != want {
			t.Errorf("%q images = %v, want %d", e.Title, imageURLs(e), want)
		}
	}
	if res.Images.Rejected[domain.ImageRejectRepeated] != 3 {
		t.Errorf("rejected = %v, want 3 repeated", res.Images.Rejected)
	}
}

// TestImages_MaxPerEntry bounds the candidates kept per entry.
func TestImages_MaxPerEntry(t *testing.T) {
	feed := `<?xml version="1.0"?><rss version="2.0" xmlns:media="http://search.yahoo.com/mrss/"><channel><title>t</title><link>https://news.example.com</link><description>d</description><item><title>Many</title><link>https://news.example.com/m</link>`
	for _, n := range []string{"1", "2", "3", "4", "5", "6"} {
		feed += `<media:content medium="image" url="https://img.example.com/` + n + `.jpg"/>`
	}
	feed += `</item></channel></rss>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(feed))
	}))
	defer srv.Close()
	res, err := NewHTTPFetcher(domain.FeedSource{ID: "s", URL: srv.URL, Images: allowedImagePolicy()}).FetchFeed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n := len(res.Entries[0].Images); n != domain.MaxImagesPerEntry {
		t.Errorf("images = %d, want %d", n, domain.MaxImagesPerEntry)
	}
}

// TestValidator_ImageCoverage: `ingest sources check` reports coverage
// with the same extraction as ingestion, without any page request.
func TestValidator_ImageCoverage(t *testing.T) {
	srv, hits := serveFixture(t, "rss_images.xml", "application/rss+xml")
	v := NewValidator(nil, SourceCheckOptions{})
	res, _ := v.Check(context.Background(), domain.FeedSource{ID: "img-src", URL: srv.URL, Images: allowedImagePolicy()})
	if res.Outcome != OutcomeValid {
		t.Fatalf("outcome = %s (%s)", res.Outcome, res.Error)
	}
	if res.Images.Items != 11 || res.Images.ItemsWithEligible != 3 || res.Images.ItemsWithCandidates == 0 {
		t.Errorf("coverage = %+v", res.Images)
	}
	if res.Images.ByProvenance[domain.ImageFromMediaContent] == 0 {
		t.Errorf("by provenance = %v", res.Images.ByProvenance)
	}
	if hits.Load() != 1 {
		t.Errorf("requests = %d, want 1", hits.Load())
	}
}
