package rss

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestHTTPFetcher_Byline (issue #340): the item's author name reaches the
// feed entry as evidence input; e-mail addresses never do.
func TestHTTPFetcher_Byline(t *testing.T) {
	const feed = `<?xml version="1.0"?>
<rss version="2.0" xmlns:dc="http://purl.org/dc/elements/1.1/">
<channel><title>t</title><link>https://example.com</link><description>d</description>
<item><title>Shough injury update</title><link>https://example.com/a</link>
<pubDate>Mon, 01 Dec 2026 10:00:00 GMT</pubDate><dc:creator>Jonathan Jones</dc:creator></item>
<item><title>Saints update</title><link>https://example.com/b</link>
<pubDate>Mon, 01 Dec 2026 09:00:00 GMT</pubDate><author>jdoe@example.com (Jane Doe)</author></item>
<item><title>No byline</title><link>https://example.com/c</link>
<pubDate>Mon, 01 Dec 2026 08:00:00 GMT</pubDate></item>
</channel></rss>`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(feed))
	}))
	defer server.Close()

	entries, err := NewHTTPFetcher(domain.FeedSource{ID: "test", URL: server.URL}).Fetch(context.Background(), "test")
	if err != nil {
		t.Fatalf("Fetch() error = %v", err)
	}
	want := map[string]string{"Shough injury update": "Jonathan Jones", "Saints update": "Jane Doe", "No byline": ""}
	for _, e := range entries {
		if e.Author != want[e.Title] {
			t.Errorf("%q author = %q, want %q", e.Title, e.Author, want[e.Title])
		}
	}
}
