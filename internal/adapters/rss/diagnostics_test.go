package rss

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #27: the fetcher reports 304 answers and malformed items.

const malformedFeed = `<?xml version="1.0"?>
<rss version="2.0"><channel><title>t</title>
<item><title>Good item</title><link>https://example.com/1</link><pubDate>Mon, 16 Nov 2026 10:00:00 GMT</pubDate></item>
<item><title></title><link>https://example.com/2</link><pubDate>Mon, 16 Nov 2026 10:00:00 GMT</pubDate></item>
<item><title>No link</title><pubDate>Mon, 16 Nov 2026 10:00:00 GMT</pubDate></item>
<item><title>No date</title><link>https://example.com/4</link></item>
</channel></rss>`

func TestHTTPFetcher_Diagnostics(t *testing.T) {
	var notModified bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/fail":
			w.WriteHeader(http.StatusNotFound)
		case notModified && r.Header.Get("If-None-Match") == `"v1"`:
			w.WriteHeader(http.StatusNotModified)
		default:
			w.Header().Set("ETag", `"v1"`)
			_, _ = w.Write([]byte(malformedFeed))
		}
	}))
	defer server.Close()

	var _ domain.FetchDiagnoser = (*HTTPFetcher)(nil)
	cache := NewETagCache()
	f := NewHTTPFetcher(domain.FeedSource{ID: "s", URL: server.URL + "/feed"}, WithETagCache(cache),
		WithRetryPolicy(RetryPolicy{Attempts: 1}))

	res, err := f.FetchFeed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Malformed != 3 || res.SkippedUntitled != 1 || res.ItemCount != 3 {
		t.Fatalf("malformed=%d untitled=%d items=%d, want 3/1/3", res.Malformed, res.SkippedUntitled, res.ItemCount)
	}
	if d := f.LastFetchDiagnostics(); d.Malformed != 3 || d.NotModified {
		t.Fatalf("diagnostics after 200: %+v", d)
	}

	notModified = true
	if _, err := f.Fetch(context.Background(), "s"); err != nil {
		t.Fatal(err)
	}
	if d := f.LastFetchDiagnostics(); !d.NotModified || d.Malformed != 0 {
		t.Fatalf("diagnostics after 304: %+v", d)
	}

	failing := NewHTTPFetcher(domain.FeedSource{ID: "f", URL: server.URL + "/fail"}, WithRetryPolicy(RetryPolicy{Attempts: 1}))
	failing.lastDiag = domain.FetchDiagnostics{NotModified: true, Malformed: 9}
	if _, err := failing.FetchFeed(context.Background()); err == nil {
		t.Fatal("expected a 404 error")
	}
	if d := failing.LastFetchDiagnostics(); d != (domain.FetchDiagnostics{}) {
		t.Fatalf("a failed fetch must reset diagnostics, got %+v", d)
	}
}
