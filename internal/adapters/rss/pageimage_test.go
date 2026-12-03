package rss

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// newLocalPageResolver returns a resolver whose connections all reach srv
// (a local TLS server whose certificate is valid for example.com). Only the
// dialer and the trusted roots differ from production.
func newLocalPageResolver(t *testing.T, srv *httptest.Server) *PageImageResolver {
	t.Helper()
	r := NewPageImageResolver("")
	addr := srv.Listener.Addr().String()
	r.dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}
	r.transport = srv.Client().Transport.(*http.Transport).Clone()
	return r
}

var exampleHosts = []string{"example.com"}

func pageServer(t *testing.T, h http.HandlerFunc) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var hits atomic.Int64
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func htmlPage(head string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<!doctype html><html><head>" + head + "</head><body><meta property=\"og:image\" content=\"https://img.example.com/body.jpg\"></body></html>"))
	}
}

func TestPageImageResolver_OpenGraphAndTwitter(t *testing.T) {
	srv, _ := pageServer(t, htmlPage(`
<meta property="og:image" content="/media/og.jpg">
<meta property="og:image:width" content="1200">
<meta property="og:image:height" content="630">
<meta property="og:image:type" content="image/jpeg">
<meta name="twitter:image" content="https://img.example.com/tw.jpg">`))
	got, err := newLocalPageResolver(t, srv).Resolve(context.Background(), "https://example.com/news/a", exampleHosts)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("candidates = %+v, want og and twitter", got)
	}
	og := got[0]
	if og.URL != "https://example.com/media/og.jpg" || og.Provenance != domain.ImageFromOpenGraph ||
		og.Width != 1200 || og.Height != 630 || og.MIMEType != "image/jpeg" || og.ArticleURL != "https://example.com/news/a" {
		t.Errorf("og candidate = %+v", og)
	}
	if got[1].URL != "https://img.example.com/tw.jpg" || got[1].Provenance != domain.ImageFromTwitterCard {
		t.Errorf("twitter candidate = %+v", got[1])
	}
}

func TestPageImageResolver_HeadOnly(t *testing.T) {
	srv, _ := pageServer(t, htmlPage(`<title>No image</title>`))
	got, err := newLocalPageResolver(t, srv).Resolve(context.Background(), "https://example.com/a", exampleHosts)
	if err != nil || len(got) != 0 {
		t.Fatalf("Resolve() = %+v, %v; want no candidate from the body", got, err)
	}
}

func TestPageImageResolver_OptOuts(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"robots meta": htmlPage(`<meta name="robots" content="index, noimageindex"><meta property="og:image" content="https://img.example.com/x.jpg">`),
		"x-robots-tag": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Robots-Tag", "noai")
			htmlPage(`<meta property="og:image" content="https://img.example.com/x.jpg">`)(w, r)
		},
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) {
			srv, _ := pageServer(t, h)
			_, err := newLocalPageResolver(t, srv).Resolve(context.Background(), "https://example.com/a", exampleHosts)
			if !errors.Is(err, errPageOptOut) {
				t.Fatalf("err = %v, want opt-out", err)
			}
		})
	}
}

func TestPageImageResolver_Refusals(t *testing.T) {
	cases := map[string]struct {
		handler http.HandlerFunc
		url     string
		hits    int64
	}{
		"not html": {func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		}, "https://example.com/a", 1},
		"error status": {func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "gone", http.StatusGone)
		}, "https://example.com/a", 1},
		"redirect to another host": {func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://evil.example.org/a", http.StatusFound)
		}, "https://example.com/a", 1},
		"redirect to http": {func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://example.com/a", http.StatusFound)
		}, "https://example.com/a", 1},
		"host not allowed":  {htmlPage(""), "https://other.example.net/a", 0},
		"plain http":        {htmlPage(""), "http://example.com/a", 0},
		"credentials":       {htmlPage(""), "https://user:pw@example.com/a", 0},
		"non-default port":  {htmlPage(""), "https://example.com:8443/a", 0},
		"malformed article": {htmlPage(""), "https://exa mple.com/a", 0},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, hits := pageServer(t, tc.handler)
			got, err := newLocalPageResolver(t, srv).Resolve(context.Background(), tc.url, exampleHosts)
			if err == nil {
				t.Fatalf("Resolve() = %+v, want an error", got)
			}
			if hits.Load() != tc.hits {
				t.Errorf("requests = %d, want %d", hits.Load(), tc.hits)
			}
		})
	}
}

// TestPageImageResolver_NoCookiesOrCredentials: cookies set by the page are
// never sent back (no jar) and the request is honest and minimal.
func TestPageImageResolver_NoCookiesOrCredentials(t *testing.T) {
	var sawCookie, badHeader atomic.Bool
	srv, _ := pageServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" {
			sawCookie.Store(true)
		}
		if r.Header.Get("Authorization") != "" || r.Header.Get("User-Agent") != domain.DefaultFeedUserAgent {
			badHeader.Store(true)
		}
		if r.URL.Path == "/start" {
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "x"})
			http.Redirect(w, r, "/final", http.StatusFound)
			return
		}
		htmlPage(`<meta property="og:image" content="https://img.example.com/x.jpg">`)(w, r)
	})
	if _, err := newLocalPageResolver(t, srv).Resolve(context.Background(), "https://example.com/start", exampleHosts); err != nil {
		t.Fatal(err)
	}
	if sawCookie.Load() {
		t.Error("cookie sent back to the publisher")
	}
	if badHeader.Load() {
		t.Error("unexpected credentials or User-Agent")
	}
}

// TestPageImageResolver_RefusesInternalAddresses: the production dialer
// checks the resolved address, so a host resolving to loopback is refused.
func TestPageImageResolver_RefusesInternalAddresses(t *testing.T) {
	_, err := NewPageImageResolver("").Resolve(context.Background(), "https://localhost/a", []string{"localhost"})
	if !errors.Is(err, errNonPublicAddress) {
		t.Fatalf("err = %v, want a non-public address refusal", err)
	}
}

func TestCheckDialAddress(t *testing.T) {
	for addr, ok := range map[string]bool{
		"93.184.215.14:443":          true,
		"[2606:4700::6810:84e5]:443": true,
		"93.184.215.14:80":           false,
		"127.0.0.1:443":              false,
		"10.1.2.3:443":               false,
		"172.16.0.1:443":             false,
		"192.168.1.1:443":            false,
		"169.254.169.254:443":        false,
		"100.64.0.1:443":             false,
		"0.0.0.0:443":                false,
		"198.18.0.1:443":             false,
		"[::1]:443":                  false,
		"[fe80::1]:443":              false,
		"[fd00::1]:443":              false,
		"[::ffff:127.0.0.1]:443":     false,
		"[64:ff9b::a00:1]:443":       false,
		"[2001:db8::1]:443":          false,
		"not-an-address":             false,
	} {
		err := checkDialAddress("tcp", addr)
		if (err == nil) != ok {
			t.Errorf("checkDialAddress(%s) = %v, want ok=%t", addr, err, ok)
		}
	}
	if err := checkDialAddress("udp", "93.184.215.14:443"); err == nil {
		t.Error("udp accepted")
	}
	if IsPublicAddr(netip.Addr{}) {
		t.Error("invalid address is public")
	}
}

func TestRobotsOptOut(t *testing.T) {
	for v, want := range map[string]bool{
		"noimageindex":            true,
		"index, follow":           false,
		"none":                    true,
		"googlebot: noimageindex": true,
		"NoAI":                    true,
		"noimageai":               true,
		"":                        false,
	} {
		if got := robotsOptOut(v); got != want {
			t.Errorf("robotsOptOut(%q) = %t, want %t", v, got, want)
		}
	}
}

// pageFeed lists four articles on example.com without feed images.
const pageFeed = `<?xml version="1.0"?>
<rss version="2.0"><channel><title>t</title><link>https://example.com</link><description>d</description>
<item><title>A1</title><link>https://example.com/a1</link></item>
<item><title>A2</title><link>https://example.com/a2</link></item>
<item><title>A3</title><link>https://example.com/a3</link></item>
<item><title>A4</title><link>https://example.com/a4</link></item>
</channel></rss>`

func pagePolicy(limit int) domain.ImagePolicy {
	return domain.ImagePolicy{
		Status:            domain.ImagePolicyAllowed,
		Evidence:          "written permission, ref 2026-01",
		Attribution:       "Photo: Example",
		AllowedHosts:      []string{"img.example.com"},
		PageMetadata:      true,
		ArticleHosts:      exampleHosts,
		PageMetadataLimit: limit,
	}
}

// TestFetcher_PageMetadata_BoundedAndNonFatal: page lookups only happen
// for opted-in sources, stop at the limit, and a failing page leaves its
// entry without an image while the fetch succeeds.
func TestFetcher_PageMetadata_BoundedAndNonFatal(t *testing.T) {
	pages, pageHits := pageServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/a2" {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		htmlPage(`<meta property="og:image" content="https://img.example.com`+r.URL.Path+`.jpg">`)(w, r)
	})
	feedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(pageFeed))
	}))
	defer feedSrv.Close()

	f := NewHTTPFetcher(domain.FeedSource{ID: "s", URL: feedSrv.URL, Images: pagePolicy(3)},
		WithPageImageResolver(newLocalPageResolver(t, pages)))
	res, err := f.FetchFeed(context.Background())
	if err != nil {
		t.Fatalf("FetchFeed() error = %v", err)
	}
	if len(res.Entries) != 4 {
		t.Fatalf("entries = %d, want 4", len(res.Entries))
	}
	if pageHits.Load() != 3 || res.Images.PageRequests != 3 || res.Images.PageFailures != 1 {
		t.Errorf("page hits = %d, coverage = %+v; want 3 requests, 1 failure", pageHits.Load(), res.Images)
	}
	want := map[string]string{"A1": "https://img.example.com/a1.jpg", "A2": "", "A3": "https://img.example.com/a3.jpg", "A4": ""}
	for _, e := range res.Entries {
		got := ""
		if len(e.Images) > 0 {
			got = e.Images[0].URL
			if e.Images[0].Provenance != domain.ImageFromOpenGraph || e.Images[0].SourceID != "s" {
				t.Errorf("%s candidate = %+v", e.Title, e.Images[0])
			}
		}
		if got != want[e.Title] {
			t.Errorf("%s image = %q, want %q", e.Title, got, want[e.Title])
		}
	}
}

// TestFetcher_PageMetadata_OffByDefault: without the opt-in, or with a
// policy that is not allowed, no article page is ever requested.
func TestFetcher_PageMetadata_OffByDefault(t *testing.T) {
	pages, pageHits := pageServer(t, htmlPage(`<meta property="og:image" content="https://img.example.com/x.jpg">`))
	feedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(pageFeed))
	}))
	defer feedSrv.Close()

	noOptIn := pagePolicy(0)
	noOptIn.PageMetadata = false
	for name, p := range map[string]domain.ImagePolicy{"unknown": {}, "allowed without opt-in": noOptIn} {
		f := NewHTTPFetcher(domain.FeedSource{ID: "s", URL: feedSrv.URL, Images: p},
			WithPageImageResolver(newLocalPageResolver(t, pages)))
		res, err := f.FetchFeed(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range res.Entries {
			if len(e.Images) != 0 {
				t.Errorf("%s: %s has images %v", name, e.Title, imageURLs(e))
			}
		}
	}
	if pageHits.Load() != 0 {
		t.Errorf("article pages requested %d times, want 0", pageHits.Load())
	}
}

// TestFetcher_PageMetadata_PreferFeedImages: entries with an eligible feed
// image are never looked up.
func TestFetcher_PageMetadata_PreferFeedImages(t *testing.T) {
	pages, pageHits := pageServer(t, htmlPage(`<meta property="og:image" content="https://img.example.com/og.jpg">`))
	feed := strings.Replace(pageFeed, `<rss version="2.0">`, `<rss version="2.0" xmlns:media="http://search.yahoo.com/mrss/">`, 1)
	feed = strings.Replace(feed, `<link>https://example.com/a1</link>`, `<link>https://example.com/a1</link><media:content medium="image" url="https://img.example.com/feed.jpg"/>`, 1)
	feedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(feed))
	}))
	defer feedSrv.Close()

	f := NewHTTPFetcher(domain.FeedSource{ID: "s", URL: feedSrv.URL, Images: pagePolicy(10)},
		WithPageImageResolver(newLocalPageResolver(t, pages)))
	res, err := f.FetchFeed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if pageHits.Load() != 3 {
		t.Errorf("page requests = %d, want 3 (A1 has a feed image)", pageHits.Load())
	}
	for _, e := range res.Entries {
		if e.Title == "A1" && (len(e.Images) != 1 || e.Images[0].URL != "https://img.example.com/feed.jpg") {
			t.Errorf("A1 images = %v, want only the feed image", imageURLs(e))
		}
	}
}
