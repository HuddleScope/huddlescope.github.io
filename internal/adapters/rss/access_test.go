package rss

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #329 (RSS-ACCESS-04): respectful retry and rate-limit handling. All
// servers are local httptest fixtures; nothing reaches the network.

var accessNow = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

// countingServer serves h and counts the requests it receives.
func countingServer(t *testing.T, h http.HandlerFunc) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func fastRetries() RetryPolicy {
	return RetryPolicy{Attempts: 3, BaseDelay: time.Millisecond, MaxDelay: 5 * time.Millisecond}
}

func newAccessFetcher(url string, limiter *HostRateLimiter) *HTTPFetcher {
	opts := []Option{WithRetryPolicy(fastRetries()), WithClock(func() time.Time { return accessNow })}
	if limiter != nil {
		opts = append(opts, WithRateLimiter(limiter))
	}
	return NewHTTPFetcher(domain.FeedSource{ID: "src", URL: url}, opts...)
}

func TestParseRetryAfter(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  time.Time
		ok    bool
	}{
		{"seconds", "120", accessNow.Add(2 * time.Minute), true},
		{"seconds with spaces", " 30 ", accessNow.Add(30 * time.Second), true},
		{"HTTP date", accessNow.Add(time.Hour).Format(http.TimeFormat), accessNow.Add(time.Hour), true},
		{"RFC 850 date", accessNow.Add(time.Hour).Format(time.RFC850), accessNow.Add(time.Hour), true},
		{"capped seconds", "99999999999", accessNow.Add(domain.MaxRetryAfter), true},
		{"capped date", accessNow.AddDate(1, 0, 0).Format(http.TimeFormat), accessNow.Add(domain.MaxRetryAfter), true},
		{"past date", accessNow.Add(-time.Hour).Format(http.TimeFormat), time.Time{}, false},
		{"zero", "0", time.Time{}, false},
		{"negative", "-5", time.Time{}, false},
		{"garbage", "soon", time.Time{}, false},
		{"empty", "", time.Time{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ParseRetryAfter(tt.value, accessNow)
			assert.Equal(t, tt.ok, ok)
			assert.True(t, tt.want.Equal(got), "got %s, want %s", got, tt.want)
		})
	}
}

// TestFetcher_RetryAfterFormats: a 429 is sent once, never retried, and its
// Retry-After (seconds or HTTP date) is reported on the classified error.
func TestFetcher_RetryAfterFormats(t *testing.T) {
	for name, value := range map[string]string{
		"seconds":   "90",
		"HTTP date": accessNow.Add(90 * time.Second).Format(http.TimeFormat),
	} {
		t.Run(name, func(t *testing.T) {
			srv, n := countingServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", value)
				w.WriteHeader(http.StatusTooManyRequests)
			})
			_, err := newAccessFetcher(srv.URL, nil).Fetch(context.Background(), "src")
			ae, ok := domain.AsFeedAccessError(err)
			require.True(t, ok, "error %v is not classified", err)
			assert.Equal(t, domain.ReasonRateLimited, ae.Reason)
			assert.Equal(t, http.StatusTooManyRequests, ae.HTTPStatus)
			assert.True(t, accessNow.Add(90*time.Second).Equal(ae.RetryAt), "RetryAt = %s", ae.RetryAt)
			assert.EqualValues(t, 1, n.Load(), "a 429 must not be retried")
		})
	}
}

func TestFetcher_429WithoutRetryAfterIsNotRetried(t *testing.T) {
	srv, n := countingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	})
	_, err := newAccessFetcher(srv.URL, nil).Fetch(context.Background(), "src")
	ae, ok := domain.AsFeedAccessError(err)
	require.True(t, ok)
	assert.Equal(t, domain.ReasonRateLimited, ae.Reason)
	assert.True(t, ae.RetryAt.IsZero())
	assert.EqualValues(t, 1, n.Load())
}

// TestFetcher_HostCooldownBlocksOtherSources: once a host answers with a
// Retry-After, no further request reaches it through the shared limiter,
// for this source or any other source on the same host.
func TestFetcher_HostCooldownBlocksOtherSources(t *testing.T) {
	srv, n := countingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "600")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	limiter := NewHostRateLimiter(0)
	limiter.now = func() time.Time { return accessNow }

	_, err := newAccessFetcher(srv.URL+"/a", limiter).Fetch(context.Background(), "a")
	require.Equal(t, domain.ReasonRateLimited, domain.ReasonOf(err))

	for _, path := range []string{"/a", "/b"} {
		_, err := newAccessFetcher(srv.URL+path, limiter).Fetch(context.Background(), "x")
		ae, ok := domain.AsFeedAccessError(err)
		require.True(t, ok)
		assert.Equal(t, domain.ReasonCooldown, ae.Reason)
		assert.True(t, accessNow.Add(10*time.Minute).Equal(ae.RetryAt))
	}
	assert.EqualValues(t, 1, n.Load(), "no request may reach a host during its cooldown")

	// The cooldown ends at the Retry-After instant.
	limiter.now = func() time.Time { return accessNow.Add(11 * time.Minute) }
	_, ok := limiter.BlockedUntil(srvHost(t, srv))
	assert.False(t, ok)
}

func srvHost(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	u, err := validateFeedURL(srv.URL)
	require.NoError(t, err)
	return u.Host
}

// TestFetcher_DenialsStopImmediately: 401, 402, 403 and challenge pages
// (even behind a 503) end the fetch after one request.
func TestFetcher_DenialsStopImmediately(t *testing.T) {
	tests := []struct {
		name   string
		status int
		ctype  string
		body   string
		reason domain.FeedReason
	}{
		{"401", 401, "", "", domain.ReasonAuthRequired},
		{"402", 402, "", "", domain.ReasonPaymentNeeded},
		{"403", 403, "text/plain", "Forbidden", domain.ReasonForbidden},
		{"403 challenge", 403, "text/html", challengeHTML, domain.ReasonChallenge},
		{"503 challenge", 503, "text/html", challengeHTML, domain.ReasonChallenge},
		{"200 challenge", 200, "text/html", challengeHTML, domain.ReasonChallenge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, n := countingServer(t, write(tt.ctype, tt.status, tt.body))
			_, err := newAccessFetcher(srv.URL, nil).Fetch(context.Background(), "src")
			assert.Equal(t, tt.reason, domain.ReasonOf(err), "err = %v", err)
			assert.True(t, tt.reason.IsAccessDenial())
			assert.EqualValues(t, 1, n.Load(), "denials must not be retried")
		})
	}
}

func TestFetcher_Transient5xxRetriedThenSucceeds(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(rssFeed(accessNow)))
	}))
	defer srv.Close()
	entries, err := newAccessFetcher(srv.URL, nil).Fetch(context.Background(), "src")
	require.NoError(t, err)
	assert.Len(t, entries, 1)
	assert.EqualValues(t, 3, n.Load())
}

func TestFetcher_Transient5xxExhaustsBoundedAttempts(t *testing.T) {
	srv, n := countingServer(t, write("", http.StatusServiceUnavailable, ""))
	_, err := newAccessFetcher(srv.URL, nil).Fetch(context.Background(), "src")
	ae, ok := domain.AsFeedAccessError(err)
	require.True(t, ok)
	assert.Equal(t, domain.ReasonUnavailable, ae.Reason)
	assert.Equal(t, 503, ae.HTTPStatus)
	assert.EqualValues(t, 3, n.Load())
}

// TestFetcher_5xxWithRetryAfterStops: a server that asks to come back later
// is not retried within the run, and the host is blocked.
func TestFetcher_5xxWithRetryAfterStops(t *testing.T) {
	srv, n := countingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "300")
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	limiter := NewHostRateLimiter(0)
	limiter.now = func() time.Time { return accessNow }
	_, err := newAccessFetcher(srv.URL, limiter).Fetch(context.Background(), "src")
	ae, ok := domain.AsFeedAccessError(err)
	require.True(t, ok)
	assert.Equal(t, domain.ReasonUnavailable, ae.Reason)
	assert.True(t, accessNow.Add(5*time.Minute).Equal(ae.RetryAt))
	assert.EqualValues(t, 1, n.Load())
	_, blocked := limiter.BlockedUntil(srvHost(t, srv))
	assert.True(t, blocked)
}

func TestFetcher_NotModified(t *testing.T) {
	srv, n := countingServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(rssFeed(accessNow)))
	})
	f := NewHTTPFetcher(domain.FeedSource{ID: "src", URL: srv.URL}, WithETagCache(NewETagCache()), WithRetryPolicy(fastRetries()))
	_, err := f.FetchFeed(context.Background())
	require.NoError(t, err)
	res, err := f.FetchFeed(context.Background())
	require.NoError(t, err)
	assert.True(t, res.Unchanged)
	assert.True(t, f.LastFetchDiagnostics().NotModified)
	assert.EqualValues(t, 2, n.Load())
}

// TestFetcher_ConnectionFailureBounded: a host that refuses connections
// yields a classified error after the bounded attempts, without panicking.
func TestFetcher_ConnectionFailureBounded(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	_, err := newAccessFetcher(url, nil).Fetch(context.Background(), "src")
	ae, ok := domain.AsFeedAccessError(err)
	require.True(t, ok, "err = %v", err)
	assert.Equal(t, domain.ReasonConnectionFail, ae.Reason)
	assert.Contains(t, ae.Error(), "after 3 attempts")
}

func TestFetcher_InvalidURL(t *testing.T) {
	_, err := newAccessFetcher("ftp://example.com/feed", nil).Fetch(context.Background(), "src")
	assert.Equal(t, domain.ReasonInvalidURL, domain.ReasonOf(err))
}

// TestHostRateLimiter_SpacesRequests: the first request to a host is
// scheduled too, so the second one waits for the interval.
func TestHostRateLimiter_SpacesRequests(t *testing.T) {
	l := NewHostRateLimiter(80 * time.Millisecond)
	require.NoError(t, l.Wait(context.Background(), "example.com"))
	start := time.Now()
	require.NoError(t, l.Wait(context.Background(), "EXAMPLE.com"))
	assert.GreaterOrEqual(t, time.Since(start), 60*time.Millisecond)
}

func TestHostRateLimiter_BlockNeverShortens(t *testing.T) {
	l := NewHostRateLimiter(0)
	l.now = func() time.Time { return accessNow }
	l.Block("example.com", accessNow.Add(time.Hour))
	l.Block("example.com", accessNow.Add(time.Minute))
	until, ok := l.BlockedUntil("example.com")
	require.True(t, ok)
	assert.True(t, accessNow.Add(time.Hour).Equal(until))
}

func TestValidator_ReportsRetryAfterProfileAndLatency(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	res := check(t, srv.Client(), domain.FeedSource{ID: "s", URL: srv.URL}, SourceCheckOptions{
		Now: func() time.Time { return accessNow },
	})
	assert.Equal(t, OutcomeRateLimited, res.Outcome)
	assert.True(t, accessNow.Add(time.Minute).Equal(res.RetryAt))
	assert.Equal(t, ProfileBuiltin, res.ProfileID)
	assert.Positive(t, res.Latency)

	res = check(t, srv.Client(), domain.FeedSource{ID: "s", URL: srv.URL}, SourceCheckOptions{UserAgent: "Bot/1"})
	assert.Equal(t, ProfileGlobal, res.ProfileID)
	res = check(t, srv.Client(), domain.FeedSource{ID: "s", URL: srv.URL, HTTP: domain.HTTPProfile{Accept: "application/rss+xml"}}, SourceCheckOptions{})
	assert.Equal(t, ProfileSource, res.ProfileID)
}
