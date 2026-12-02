package rss

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #326: validator diagnoses and validator/fetcher alignment. All
// fixtures are local httptest servers; nothing reaches the network.

var checkNow = time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

func rssFeed(dates ...time.Time) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?><rss version="2.0"><channel><title>t</title>`)
	for i, d := range dates {
		fmt.Fprintf(&b, `<item><title>Item %d</title><link>https://example.com/%d</link>`, i, i)
		if !d.IsZero() {
			fmt.Fprintf(&b, `<pubDate>%s</pubDate>`, d.Format(time.RFC1123Z))
		}
		b.WriteString(`</item>`)
	}
	b.WriteString(`</channel></rss>`)
	return b.String()
}

func atomFeed(updated ...time.Time) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?><feed xmlns="http://www.w3.org/2005/Atom"><title>t</title><id>urn:t</id><updated>2026-01-01T00:00:00Z</updated>`)
	for i, d := range updated {
		fmt.Fprintf(&b, `<entry><title>Entry %d</title><id>urn:e%d</id><link href="https://example.com/a%d"/><updated>%s</updated></entry>`,
			i, i, i, d.Format(time.RFC3339))
	}
	b.WriteString(`</feed>`)
	return b.String()
}

func serve(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s
}

func write(contentType string, status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func check(t *testing.T, client *http.Client, src domain.FeedSource, opts SourceCheckOptions) SourceCheck {
	t.Helper()
	if opts.Now == nil {
		opts.Now = func() time.Time { return checkNow }
	}
	res, err := NewValidator(client, opts).Check(context.Background(), src)
	require.NoError(t, err)
	return res
}

const challengeHTML = `<!DOCTYPE html><html><head><title>Just a moment...</title></head>
<body><div id="cf-challenge-running"></div><script src="/cdn-cgi/challenge-platform/h/b/orchestrate"></script></body></html>`

func TestValidator_Outcomes(t *testing.T) {
	recent := checkNow.Add(-2 * time.Hour)
	tests := []struct {
		name      string
		handler   http.HandlerFunc
		outcome   Outcome
		verdict   Verdict
		status    int
		freshness Freshness
	}{
		{"valid RSS", write("application/rss+xml", 200, rssFeed(recent)), OutcomeValid, VerdictHealthy, 200, FreshnessFresh},
		{"valid Atom", write("application/atom+xml", 200, atomFeed(recent)), OutcomeValid, VerdictHealthy, 200, FreshnessFresh},
		{"empty feed", write("application/rss+xml", 200, rssFeed()), OutcomeEmpty, VerdictFailed, 200, FreshnessUnknown},
		{"200 HTML page", write("text/html", 200, "<html><body>Welcome</body></html>"), OutcomeHTMLPage, VerdictFailed, 200, FreshnessUnknown},
		{"200 HTML mislabelled as XML", write("application/xml", 200, "<!DOCTYPE html><html><body>Moved</body></html>"), OutcomeHTMLPage, VerdictFailed, 200, FreshnessUnknown},
		{"200 challenge page", write("text/html", 200, challengeHTML), OutcomeChallenge, VerdictFailed, 200, FreshnessUnknown},
		{"malformed XML", write("application/rss+xml", 200, `<?xml version="1.0"?><rss><channel><item><title>x</ti`), OutcomeMalformed, VerdictFailed, 200, FreshnessUnknown},
		{"403 plain", write("text/plain", 403, "Forbidden"), OutcomeForbidden, VerdictFailed, 403, FreshnessUnknown},
		{"403 challenge", write("text/html", 403, challengeHTML), OutcomeChallenge, VerdictFailed, 403, FreshnessUnknown},
		{"429", write("text/plain", 429, "slow down"), OutcomeRateLimited, VerdictFailed, 429, FreshnessUnknown},
		{"401", write("", 401, ""), OutcomeAuthRequired, VerdictFailed, 401, FreshnessUnknown},
		{"404", write("", 404, ""), OutcomeRetired, VerdictFailed, 404, FreshnessUnknown},
		{"410", write("", 410, ""), OutcomeRetired, VerdictFailed, 410, FreshnessUnknown},
		{"503", write("", 503, ""), OutcomeUnavailable, VerdictFailed, 503, FreshnessUnknown},
		{"402", write("", 402, ""), OutcomePaymentNeeded, VerdictFailed, 402, FreshnessUnknown},
		{"418", write("", 418, ""), OutcomeHTTPError, VerdictFailed, 418, FreshnessUnknown},
		{"unconditional 304", write("", 304, ""), OutcomeHTTPError, VerdictFailed, 304, FreshnessUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := serve(t, tt.handler)
			res := check(t, s.Client(), domain.FeedSource{ID: "src", URL: s.URL}, SourceCheckOptions{})
			assert.Equal(t, tt.outcome, res.Outcome, res.Error)
			assert.Equal(t, tt.verdict, res.Verdict)
			assert.Equal(t, tt.status, res.HTTPStatus)
			assert.Equal(t, tt.freshness, res.Freshness)
			assert.Equal(t, "src", res.ID)
		})
	}
}

// The old validator closed the body before reading it; a body larger than
// the transport buffer, streamed in chunks, must still be read in full.
func TestValidator_ReadsBodyBeforeClose(t *testing.T) {
	dates := make([]time.Time, 400)
	for i := range dates {
		dates[i] = checkNow.Add(-time.Duration(i) * time.Hour)
	}
	feed := rssFeed(dates...)
	s := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		for i := 0; i < len(feed); i += 4096 {
			_, _ = w.Write([]byte(feed[i:min(i+4096, len(feed))]))
			w.(http.Flusher).Flush()
		}
	})
	res := check(t, s.Client(), domain.FeedSource{URL: s.URL}, SourceCheckOptions{})
	assert.Equal(t, OutcomeValid, res.Outcome, res.Error)
	assert.True(t, res.Parseable)
	assert.Equal(t, 400, res.ItemCount)
	assert.Equal(t, int64(len(feed)), res.BodySize)
}

func TestValidator_BodySizeLimit(t *testing.T) {
	feed := rssFeed(checkNow, checkNow, checkNow, checkNow)
	t.Run("chunked without Content-Length", func(t *testing.T) {
		s := serve(t, func(w http.ResponseWriter, _ *http.Request) {
			for i := 0; i < len(feed); i += 64 {
				_, _ = w.Write([]byte(feed[i:min(i+64, len(feed))]))
				w.(http.Flusher).Flush()
			}
		})
		res := check(t, s.Client(), domain.FeedSource{URL: s.URL}, SourceCheckOptions{BodySizeLimit: 128})
		assert.Equal(t, OutcomeTooLarge, res.Outcome)
		assert.Equal(t, VerdictFailed, res.Verdict)
		assert.Equal(t, int64(128), res.BodySize)
	})
	t.Run("with Content-Length", func(t *testing.T) {
		s := serve(t, write("application/rss+xml", 200, feed))
		res := check(t, s.Client(), domain.FeedSource{URL: s.URL}, SourceCheckOptions{BodySizeLimit: 128})
		assert.Equal(t, OutcomeTooLarge, res.Outcome)
	})
	t.Run("exactly at the limit", func(t *testing.T) {
		s := serve(t, write("application/rss+xml", 200, feed))
		res := check(t, s.Client(), domain.FeedSource{URL: s.URL}, SourceCheckOptions{BodySizeLimit: int64(len(feed))})
		assert.Equal(t, OutcomeValid, res.Outcome, res.Error)
	})
}

func TestValidator_Freshness(t *testing.T) {
	old := checkNow.Add(-90 * 24 * time.Hour)
	tests := []struct {
		name      string
		body      string
		freshness Freshness
		verdict   Verdict
		age       time.Duration
	}{
		// Oldest item first: the verdict must follow the newest one.
		{"RSS recent and old items", rssFeed(old, checkNow.Add(-3*time.Hour), old), FreshnessFresh, VerdictHealthy, 3 * time.Hour},
		{"Atom updated dates", atomFeed(old, checkNow.Add(-30*time.Minute)), FreshnessFresh, VerdictHealthy, 30 * time.Minute},
		{"quiet feed", rssFeed(checkNow.Add(-3 * 24 * time.Hour)), FreshnessQuiet, VerdictNotChecked, 72 * time.Hour},
		{"stale feed", rssFeed(old), FreshnessStale, VerdictNotChecked, 90 * 24 * time.Hour},
		{"undated items", rssFeed(time.Time{}, time.Time{}), FreshnessUnknown, VerdictNotChecked, 0},
		{"far-future date ignored", rssFeed(checkNow.Add(30*24*time.Hour), checkNow.Add(-2*time.Hour)), FreshnessFresh, VerdictHealthy, 2 * time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := serve(t, write("application/xml", 200, tt.body))
			res := check(t, s.Client(), domain.FeedSource{URL: s.URL}, SourceCheckOptions{})
			assert.Equal(t, OutcomeValid, res.Outcome, res.Error)
			assert.Equal(t, tt.freshness, res.Freshness)
			assert.Equal(t, tt.verdict, res.Verdict)
			assert.Equal(t, tt.age, res.NewestEntryAge)
		})
	}
}

func TestValidator_ConditionalGET(t *testing.T) {
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		_, _ = w.Write([]byte(rssFeed(checkNow)))
	})
	cache := NewETagCache()
	cache.Set(conditionalKey(s.URL, domain.ResolveHTTPProfile()), `"v1"`, "")
	res := check(t, s.Client(), domain.FeedSource{URL: s.URL}, SourceCheckOptions{ETagCache: cache})
	assert.Equal(t, OutcomeNotModified, res.Outcome)
	assert.Equal(t, VerdictHealthy, res.Verdict)
	assert.Equal(t, http.StatusNotModified, res.HTTPStatus)
}

func TestValidator_Redirects(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/feed", write("application/rss+xml", 200, rssFeed(checkNow)))
	mux.HandleFunc("/moved", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/feed", http.StatusMovedPermanently)
	})
	mux.HandleFunc("/temp", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/feed", http.StatusFound)
	})
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/loop", http.StatusFound)
	})
	mux.HandleFunc("/ftp", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "ftp://example.com/feed", http.StatusFound)
	})
	s := serve(t, mux.ServeHTTP)

	res := check(t, s.Client(), domain.FeedSource{URL: s.URL + "/moved"}, SourceCheckOptions{})
	assert.Equal(t, OutcomeValid, res.Outcome)
	assert.True(t, res.PermanentRedirect)
	assert.Equal(t, 1, res.Redirects)
	assert.Equal(t, s.URL+"/feed", res.FinalURL)

	res = check(t, s.Client(), domain.FeedSource{URL: s.URL + "/temp"}, SourceCheckOptions{})
	assert.Equal(t, OutcomeValid, res.Outcome)
	assert.False(t, res.PermanentRedirect)

	res = check(t, s.Client(), domain.FeedSource{URL: s.URL + "/loop"}, SourceCheckOptions{})
	assert.Equal(t, OutcomeRedirectError, res.Outcome)
	assert.Equal(t, VerdictFailed, res.Verdict)

	res = check(t, s.Client(), domain.FeedSource{URL: s.URL + "/ftp"}, SourceCheckOptions{})
	assert.Equal(t, OutcomeRedirectError, res.Outcome)
}

func TestValidator_TransportErrors(t *testing.T) {
	t.Run("invalid URL", func(t *testing.T) {
		res := check(t, nil, domain.FeedSource{URL: "ftp://example.com/feed"}, SourceCheckOptions{})
		assert.Equal(t, OutcomeInvalidURL, res.Outcome)
	})
	t.Run("connection refused", func(t *testing.T) {
		s := httptest.NewServer(http.NotFoundHandler())
		url := s.URL
		s.Close()
		res := check(t, &http.Client{}, domain.FeedSource{URL: url}, SourceCheckOptions{})
		assert.Equal(t, OutcomeConnectionFail, res.Outcome, res.Error)
	})
	t.Run("DNS", func(t *testing.T) {
		client := &http.Client{Transport: &http.Transport{
			DialContext: func(context.Context, string, string) (net.Conn, error) {
				return nil, &net.DNSError{Err: "no such host", Name: "feed.example", IsNotFound: true}
			},
		}}
		res := check(t, client, domain.FeedSource{URL: "http://feed.example/rss"}, SourceCheckOptions{})
		assert.Equal(t, OutcomeDNSError, res.Outcome, res.Error)
	})
	t.Run("TLS", func(t *testing.T) {
		s := httptest.NewTLSServer(write("application/rss+xml", 200, rssFeed(checkNow)))
		defer s.Close()
		res := check(t, &http.Client{}, domain.FeedSource{URL: s.URL}, SourceCheckOptions{})
		assert.Equal(t, OutcomeTLSError, res.Outcome, res.Error)
	})
	t.Run("timeout", func(t *testing.T) {
		release := make(chan struct{})
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}))
		defer s.Close()
		defer close(release)
		res := check(t, s.Client(), domain.FeedSource{URL: s.URL, Timeout: 50 * time.Millisecond}, SourceCheckOptions{})
		assert.Equal(t, OutcomeTimeout, res.Outcome, res.Error)
	})
}

// recordingServer serves h and records the headers of every request.
type recordingServer struct {
	mu      sync.Mutex
	headers []http.Header
}

func (rs *recordingServer) wrap(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rs.mu.Lock()
		rs.headers = append(rs.headers, r.Header.Clone())
		rs.mu.Unlock()
		h(w, r)
	}
}

// Validator and fetcher must agree on identical fixtures and send identical
// request settings.
func TestValidatorFetcherAgreement(t *testing.T) {
	recent := checkNow.Add(-time.Hour)
	fixtures := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"rss", write("application/rss+xml", 200, rssFeed(recent))},
		{"atom", write("application/atom+xml", 200, atomFeed(recent))},
		{"old and new items", write("application/rss+xml", 200, rssFeed(recent.Add(-1000*time.Hour), recent))},
		{"html", write("text/html", 200, "<html><body>hi</body></html>")},
		{"challenge", write("text/html", 403, challengeHTML)},
		{"malformed", write("application/xml", 200, "<rss><channel><item>")},
		{"403", write("", 403, "")},
		{"404", write("", 404, "")},
		{"429", write("", 429, "")},
		{"503", write("", 503, "")},
		{"oversized", write("application/rss+xml", 200, rssFeed(recent, recent, recent, recent))},
		{"conditional 304", func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("If-None-Match") == `"v1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"v1"`)
			_, _ = w.Write([]byte(rssFeed(recent)))
		}},
	}
	const ua = "huddlescope-test/1.0"
	for _, fx := range fixtures {
		t.Run(fx.name, func(t *testing.T) {
			rec := &recordingServer{}
			s := serve(t, rec.wrap(fx.handler))
			var limit int64 = 1 << 20
			if fx.name == "oversized" {
				limit = 256
			}
			newCache := func() *ETagCache {
				c := NewETagCache()
				if fx.name == "conditional 304" {
					c.Set(conditionalKey(s.URL, domain.HTTPProfile{UserAgent: ua, Accept: FeedAccept}), `"v1"`, "")
				}
				return c
			}
			src := domain.FeedSource{ID: "src", URL: s.URL}

			f := NewHTTPFetcher(src, WithClient(s.Client()), WithUserAgent(ua), WithMaxBodyBytes(limit),
				WithETagCache(newCache()), WithRetryPolicy(RetryPolicy{Attempts: 1}))
			fres, ferr := f.FetchFeed(context.Background())

			vres := check(t, s.Client(), src, SourceCheckOptions{UserAgent: ua, BodySizeLimit: limit, ETagCache: newCache()})

			fetcherOK := ferr == nil
			validatorOK := vres.Verdict != VerdictFailed
			assert.Equal(t, fetcherOK, validatorOK, "fetcher err=%v, validator outcome=%s (%s)", ferr, vres.Outcome, vres.Error)
			if fetcherOK && validatorOK {
				assert.Equal(t, fres.Unchanged, vres.Outcome == OutcomeNotModified)
				if !fres.Unchanged {
					assert.Equal(t, fres.ItemCount, vres.ItemCount)
				}
			}

			require.Len(t, rec.headers, 2)
			for _, h := range []string{"User-Agent", "Accept", "If-None-Match", "If-Modified-Since"} {
				assert.Equal(t, rec.headers[0].Get(h), rec.headers[1].Get(h), h)
			}
			assert.Equal(t, ua, rec.headers[1].Get("User-Agent"))
			assert.Equal(t, FeedAccept, rec.headers[1].Get("Accept"))
		})
	}
}
