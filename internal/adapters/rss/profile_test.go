package rss

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #328: configurable request profiles shared by the fetcher and the
// validator. All servers are local httptest servers.

// TestRequestProfile_FetcherAndValidatorIdentical: built-in defaults, global
// defaults and per-source overrides resolve to the same headers in the
// fetcher and the validator, with source > global > built-in precedence.
func TestRequestProfile_FetcherAndValidatorIdentical(t *testing.T) {
	const (
		globalUA     = "HuddleScope-global/1.0 (+https://example.org/bot)"
		globalAccept = "application/atom+xml"
		sourceUA     = "HuddleScope-source/2.0 (+https://example.org/bot)"
		sourceAccept = "application/rss+xml"
	)
	cases := []struct {
		name     string
		global   domain.HTTPProfile
		source   domain.HTTPProfile
		wantUA   string
		wantAcpt string
	}{
		{"built-in", domain.HTTPProfile{}, domain.HTTPProfile{}, DefaultUserAgent, FeedAccept},
		{"global defaults", domain.HTTPProfile{UserAgent: globalUA, Accept: globalAccept}, domain.HTTPProfile{}, globalUA, globalAccept},
		{"source overrides all", domain.HTTPProfile{UserAgent: globalUA, Accept: globalAccept},
			domain.HTTPProfile{UserAgent: sourceUA, Accept: sourceAccept}, sourceUA, sourceAccept},
		{"source accept only", domain.HTTPProfile{UserAgent: globalUA}, domain.HTTPProfile{Accept: sourceAccept}, globalUA, sourceAccept},
		{"source agent over built-in accept", domain.HTTPProfile{}, domain.HTTPProfile{UserAgent: sourceUA}, sourceUA, FeedAccept},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &recordingServer{}
			s := serve(t, rec.wrap(write("application/rss+xml", http.StatusOK, rssFeed(checkNow))))
			src := domain.FeedSource{ID: "src", URL: s.URL, HTTP: tc.source}

			f := NewHTTPFetcher(src, WithClient(s.Client()), WithHTTPDefaults(tc.global),
				WithRetryPolicy(RetryPolicy{Attempts: 1}))
			_, err := f.FetchFeed(context.Background())
			require.NoError(t, err)

			res := check(t, s.Client(), src, SourceCheckOptions{UserAgent: tc.global.UserAgent, Accept: tc.global.Accept})
			assert.Equal(t, OutcomeValid, res.Outcome)

			want := domain.HTTPProfile{UserAgent: tc.wantUA, Accept: tc.wantAcpt}
			assert.Equal(t, want, RequestProfile(src, tc.global))
			assert.Equal(t, want, res.Profile, "validator reports the profile it sent")
			require.Len(t, rec.headers, 2)
			for i, who := range []string{"fetcher", "validator"} {
				assert.Equal(t, tc.wantUA, rec.headers[i].Get("User-Agent"), who)
				assert.Equal(t, tc.wantAcpt, rec.headers[i].Get("Accept"), who)
			}
		})
	}
}

// TestRequestProfile_DocumentedRequirement: a publisher that documents a
// required RSS Accept and crawler User-Agent rejects the default profile and
// serves the configured one, to both the fetcher and the validator.
func TestRequestProfile_DocumentedRequirement(t *testing.T) {
	const (
		requiredUA     = "HuddleScope/0.1 (+https://huddlescope.github.io; approved-crawler)"
		requiredAccept = "application/rss+xml"
	)
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != requiredAccept {
			w.WriteHeader(http.StatusNotAcceptable)
			return
		}
		if !strings.Contains(r.Header.Get("User-Agent"), "approved-crawler") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(rssFeed(checkNow)))
	})
	fetch := func(src domain.FeedSource) error {
		_, err := NewHTTPFetcher(src, WithClient(s.Client()), WithRetryPolicy(RetryPolicy{Attempts: 1})).
			FetchFeed(context.Background())
		return err
	}

	plain := domain.FeedSource{ID: "pub", URL: s.URL}
	assert.Error(t, fetch(plain), "default profile is refused")
	assert.Equal(t, VerdictFailed, check(t, s.Client(), plain, SourceCheckOptions{}).Verdict)

	configured := plain
	configured.HTTP = domain.HTTPProfile{UserAgent: requiredUA, Accept: requiredAccept}
	require.NoError(t, configured.Validate())
	assert.NoError(t, fetch(configured), "configured profile is served")
	res := check(t, s.Client(), configured, SourceCheckOptions{})
	assert.Equal(t, OutcomeValid, res.Outcome, res.Error)
	assert.Equal(t, 1, res.ItemCount)
}

// TestRequestProfile_ConditionalScopedToProfile: validators cached for one
// profile are not sent with another profile of the same URL, which may be
// served a different representation.
func TestRequestProfile_ConditionalScopedToProfile(t *testing.T) {
	rec := &recordingServer{}
	s := serve(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		_, _ = w.Write([]byte(rssFeed(checkNow)))
	}))
	cache := NewETagCache()
	run := func(p domain.HTTPProfile) *FeedResult {
		src := domain.FeedSource{ID: "s", URL: s.URL, HTTP: p}
		res, err := NewHTTPFetcher(src, WithClient(s.Client()), WithETagCache(cache),
			WithRetryPolicy(RetryPolicy{Attempts: 1})).FetchFeed(context.Background())
		require.NoError(t, err)
		return res
	}

	assert.False(t, run(domain.HTTPProfile{}).Unchanged)
	assert.True(t, run(domain.HTTPProfile{}).Unchanged, "same profile reuses its validators")
	other := domain.HTTPProfile{Accept: "application/atom+xml"}
	assert.False(t, run(other).Unchanged, "another profile must not reuse them")
	require.Len(t, rec.headers, 3)
	assert.Empty(t, rec.headers[2].Get("If-None-Match"))
}

// TestRequestProfile_CrossHostRedirectDropsValidators: conditional headers
// stay with the original host; the profile itself follows the redirect.
func TestRequestProfile_CrossHostRedirectDropsValidators(t *testing.T) {
	rec := &recordingServer{}
	target := serve(t, rec.wrap(write("application/rss+xml", http.StatusOK, rssFeed(checkNow))))
	// 127.0.0.1 vs localhost: same server, different host.
	targetURL := strings.Replace(target.URL, "127.0.0.1", "localhost", 1)
	origin := serve(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetURL, http.StatusFound)
	})

	profile := domain.HTTPProfile{UserAgent: "HuddleScope-test/1.0", Accept: "application/rss+xml"}
	cache := NewETagCache()
	cache.Set(conditionalKey(origin.URL, profile), `"v1"`, "Mon, 02 Nov 2026 10:00:00 GMT")

	res := check(t, origin.Client(), domain.FeedSource{ID: "s", URL: origin.URL, HTTP: profile},
		SourceCheckOptions{ETagCache: cache})
	assert.Equal(t, OutcomeValid, res.Outcome, res.Error)
	require.Len(t, rec.headers, 1)
	assert.Empty(t, rec.headers[0].Get("If-None-Match"))
	assert.Empty(t, rec.headers[0].Get("If-Modified-Since"))
	assert.Equal(t, profile.UserAgent, rec.headers[0].Get("User-Agent"))
	assert.Equal(t, profile.Accept, rec.headers[0].Get("Accept"))
}
