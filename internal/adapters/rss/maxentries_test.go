package rss

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestHTTPFetcher_MaxEntriesKeepsNewest (#175): a source with max_entries
// keeps only its newest items, whatever order the feed lists them in, and
// reports how many it dropped. Undated items go last.
func TestHTTPFetcher_MaxEntriesKeepsNewest(t *testing.T) {
	// Oldest first, with one undated item in the middle.
	items := []string{
		`<item><title>Day 1</title><link>https://m.example/1</link><pubDate>Sun, 01 Nov 2026 10:00:00 GMT</pubDate></item>`,
		`<item><title>Undated</title><link>https://m.example/u</link></item>`,
		`<item><title>Day 2</title><link>https://m.example/2</link><pubDate>Mon, 02 Nov 2026 10:00:00 GMT</pubDate></item>`,
		`<item><title>Day 3</title><link>https://m.example/3</link><pubDate>Tue, 03 Nov 2026 10:00:00 GMT</pubDate></item>`,
	}
	body := fmt.Sprintf(`<?xml version="1.0"?><rss version="2.0"><channel><title>Mixed</title>%s</channel></rss>`, strings.Join(items, ""))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()

	titles := func(es []domain.FeedEntry) string {
		out := make([]string, 0, len(es))
		for _, e := range es {
			out = append(out, e.Title)
		}
		return strings.Join(out, ",")
	}

	capped := NewHTTPFetcher(domain.FeedSource{ID: "mixed", URL: server.URL, MaxEntries: 2})
	res, err := capped.FetchFeed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := titles(res.Entries); got != "Day 3,Day 2" || res.Truncated != 2 || res.ItemCount != 2 {
		t.Errorf("capped = %q truncated=%d items=%d; want \"Day 3,Day 2\", 2, 2", got, res.Truncated, res.ItemCount)
	}

	capped = NewHTTPFetcher(domain.FeedSource{ID: "mixed", URL: server.URL, MaxEntries: 3})
	if res, err = capped.FetchFeed(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := titles(res.Entries); got != "Day 3,Day 2,Day 1" {
		t.Errorf("undated items must be dropped first: %q", got)
	}

	// No cap, or a cap at or above the item count: every item, feed order.
	for _, max := range []int{0, 4, 10} {
		f := NewHTTPFetcher(domain.FeedSource{ID: "mixed", URL: server.URL, MaxEntries: max})
		res, err := f.FetchFeed(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if got := titles(res.Entries); got != "Day 1,Undated,Day 2,Day 3" || res.Truncated != 0 {
			t.Errorf("max_entries=%d: %q truncated=%d; want every item in feed order", max, got, res.Truncated)
		}
	}
}
