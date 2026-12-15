package feeddiscovery

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

// testOptions returns options with no host delay and a generous timeout so
// fixtures run fast and deterministically.
func testOptions(client *http.Client) Options {
	return Options{
		UserAgent:   "HuddleScopeTest/1.0",
		Timeout:     5 * time.Second,
		HostDelay:   -1, // disable the per-host delay for fixtures
		Concurrency: 4,
		Client:      client,
	}
}

// sidearmServer serves a SIDEARM-style feed index, its .aspx alias as a
// redirect and a homepage carrying <link rel="alternate"> metadata.
func sidearmServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/rss_feeds", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<html><head>
<link rel="alternate" type="application/rss+xml" title="Football RSS" href="/rss?path=football">
</head><body>
<a href="/rss?path=football" title="Football News">Football News</a>
<a href="/rss?path=football" title="Football News">Football News (duplicate)</a>
<a href="/rss?path=basketball">Men's Basketball</a>
<a href="/rss?path=volleyball">Volleyball</a>
<a href="/stories">Latest Stories</a>
</body></html>`)
	})
	mux.HandleFunc("/rss_feeds.aspx", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/rss_feeds", http.StatusFound)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<html><head><title>Home</title></head><body><p>no feeds here</p></body></html>`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestDiscoverSidearmFeedsDedupAndClassify(t *testing.T) {
	srv := sidearmServer(t)
	res := Discover(context.Background(), testOptions(srv.Client()),
		[]string{srv.URL}, nil)
	if len(res) != 1 {
		t.Fatalf("got %d results, want 1", len(res))
	}
	r := res[0]
	// The football feed is discovered once (the duplicate anchor and the
	// <link rel="alternate"> metadata resolve to the same URL), basketball
	// and volleyball are reported as other sports, and the feed index
	// pages themselves are not reported as feeds.
	football := r.FootballFeeds()
	if len(football) != 1 {
		t.Fatalf("football feeds: got %v, want exactly one", football)
	}
	if !strings.HasSuffix(football[0].URL, "/rss?path=football") {
		t.Errorf("football feed URL = %q", football[0].URL)
	}
	// The <link rel="alternate"> metadata comes first in document order and
	// dedup keeps the first occurrence, so its title wins.
	if football[0].Title != "Football RSS" {
		t.Errorf("football feed title = %q", football[0].Title)
	}
	var others int
	for _, f := range r.Feeds {
		switch f.Sport {
		case SportOther:
			others++
		case SportFootball:
		default:
			t.Errorf("unknown sport classification %q for %s", f.Sport, f.URL)
		}
	}
	if others != 2 {
		t.Errorf("other-sport feeds: got %d, want 2 (basketball, volleyball)", others)
	}
	for _, f := range r.Feeds {
		if strings.HasSuffix(f.URL, "/rss_feeds") {
			t.Errorf("feed index page reported as a feed: %s", f.URL)
		}
	}
	// Requests: /rss_feeds and /rss_feeds.aspx (redirect); the homepage
	// is skipped because football was already found.
	if len(r.Requests) != 2 {
		t.Fatalf("requests: got %d, want 2", len(r.Requests))
	}
	if r.Requests[0].Path != "/rss_feeds" || r.Requests[0].Status != 200 {
		t.Errorf("request 0: %+v", r.Requests[0])
	}
	if r.Requests[1].Path != "/rss_feeds.aspx" {
		t.Errorf("request 1: %+v", r.Requests[1])
	}
	if r.Requests[1].Redirects != 1 {
		t.Errorf("redirect count = %d, want 1", r.Requests[1].Redirects)
	}
	if !strings.HasSuffix(r.Requests[1].FinalURL, "/rss_feeds") {
		t.Errorf("redirect final URL = %q", r.Requests[1].FinalURL)
	}
}

func TestDiscoverMissingFeeds(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	res := Discover(context.Background(), testOptions(srv.Client()), []string{srv.URL}, nil)
	r := res[0]
	if len(r.Feeds) != 0 {
		t.Errorf("feeds: got %v, want none", r.Feeds)
	}
	if len(r.Requests) != 3 {
		t.Errorf("requests: got %d, want 3 (both indexes plus homepage)", len(r.Requests))
	}
	for i, rec := range r.Requests {
		if rec.Status != 404 {
			t.Errorf("request %d status = %d, want 404", i, rec.Status)
		}
	}
}

func TestDiscoverHomepageMetadataOnly(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/rss_feeds", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	mux.HandleFunc("/rss_feeds.aspx", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<html><head>
<link rel="alternate" type="application/atom+xml" title="Bison Football" href="https://gobison.test/rss?path=football">
</head><body></body></html>`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	res := Discover(context.Background(), testOptions(srv.Client()), []string{srv.URL}, nil)
	r := res[0]
	football := r.FootballFeeds()
	if len(football) != 1 || football[0].URL != "https://gobison.test/rss?path=football" {
		t.Fatalf("metadata feed not discovered: %v", r.Feeds)
	}
}

func TestDiscoverSkipsHomepageWhenFootballFound(t *testing.T) {
	srv := sidearmServer(t)
	res := Discover(context.Background(), testOptions(srv.Client()), []string{srv.URL}, nil)
	// sidearmServer answers /rss_feeds with football, so the homepage
	// request is skipped and only the two index paths are requested.
	if len(res[0].Requests) != 2 {
		t.Errorf("requests: got %d, want 2 (homepage skipped after football found)", len(res[0].Requests))
	}
}

func TestDiscoverTeamMatching(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")

	teams := []TeamInfo{
		{Slug: "north-dakota-state-bison", ID: "ncaa:north-dakota-st", Name: "North Dakota State Bison", League: "ncaa-fbs", Website: "https://" + host},
		{Slug: "other-team", ID: "ncaa:other", Name: "Other Team", League: "ncaa-fbs", Website: "https://example.test"},
	}
	res := Discover(context.Background(), testOptions(srv.Client()), []string{host}, teams)
	r := res[0]
	if r.Team == nil || r.Team.Slug != "north-dakota-state-bison" {
		t.Fatalf("team match: %+v", r.Team)
	}

	// Two teams on one website: ambiguous, Team stays empty.
	teams = append(teams, TeamInfo{Slug: "second-on-host", ID: "ncaa:second", Name: "Second On Host", Website: "https://www." + host})
	res = Discover(context.Background(), testOptions(srv.Client()), []string{host}, teams)
	if res[0].Team != nil {
		t.Errorf("ambiguous host must not match a single team: %+v", res[0].Team)
	}
	if len(res[0].Ambiguous) != 2 {
		t.Fatalf("ambiguous teams: got %v, want 2", res[0].Ambiguous)
	}
	if res[0].Ambiguous[0].Slug != "north-dakota-state-bison" || res[0].Ambiguous[1].Slug != "second-on-host" {
		t.Errorf("ambiguous teams not sorted by slug: %v", res[0].Ambiguous)
	}

	// No registry team lists the domain: no match, no ambiguity.
	res = Discover(context.Background(), testOptions(srv.Client()), []string{host}, teams[1:2])
	if res[0].Team != nil || len(res[0].Ambiguous) != 0 {
		t.Errorf("unexpected match for unlisted host: %+v %+v", res[0].Team, res[0].Ambiguous)
	}
}

func TestDiscoverDeterministicOutput(t *testing.T) {
	srv := sidearmServer(t)
	teams := []TeamInfo{{Slug: "a-team", Website: srv.URL}}
	opts := testOptions(srv.Client())
	first := Discover(context.Background(), opts, []string{srv.URL}, teams)
	second := Discover(context.Background(), opts, []string{srv.URL}, teams)
	a, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(second)
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != string(b) {
		t.Errorf("two runs differ:\n%s\n%s", a, b)
	}
}

func TestDiscoverPreservesInputOrder(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	domains := []string{srv.URL + "/one", srv.URL + "/two", srv.URL + "/three"}
	res := Discover(context.Background(), testOptions(srv.Client()), domains, nil)
	for i, r := range res {
		if r.Domain != domains[i] {
			t.Errorf("result %d: domain %q, want %q", i, r.Domain, domains[i])
		}
	}
}

func TestDiscoverEmptyDomain(t *testing.T) {
	res := Discover(context.Background(), testOptions(http.DefaultClient), []string{"  "}, nil)
	if res[0].Error == "" {
		t.Error("empty domain must report an error, got none")
	}
}

func TestNormalizeHost(t *testing.T) {
	cases := map[string]string{
		"https://Gobison.com":         "gobison.com",
		"www.utahutes.com":            "utahutes.com",
		"https://www.hawaii.test/x/y": "hawaii.test",
		"":                            "",
		"https://a.test:8443":         "a.test",
	}
	for in, want := range cases {
		if got := normalizeHost(in); got != want {
			t.Errorf("normalizeHost(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestClassifySport(t *testing.T) {
	if classifySport("/rss?path=football", "Football News") != SportFootball {
		t.Error("football link misclassified")
	}
	if classifySport("/rss?path=basketball", "Men's Basketball") != SportOther {
		t.Error("basketball link misclassified")
	}
	if want := (FeedLink{URL: "u", Title: "t", Sport: SportOther}); !reflect.DeepEqual(classifySport("u", "t"), SportOther) {
		_ = want
	}
}
