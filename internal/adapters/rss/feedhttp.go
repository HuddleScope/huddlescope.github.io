package rss

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mmcdole/gofeed"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Request settings shared by the ingestion fetcher and the validator (issue
// #326), so a validator verdict describes what ingestion would see.
const (
	// DefaultUserAgent is sent when no User-Agent is configured.
	DefaultUserAgent = domain.DefaultFeedUserAgent
	// FeedAccept is the Accept header sent when no Accept is configured.
	FeedAccept = domain.DefaultFeedAccept
	// DefaultFeedTimeout applies when a source sets no timeout.
	DefaultFeedTimeout = 30 * time.Second
	// DefaultMaxBodyBytes caps the decoded response body.
	DefaultMaxBodyBytes int64 = 10 * 1024 * 1024
	// maxRedirects matches net/http's default redirect limit.
	maxRedirects = 10
)

// errBodyTooLarge reports a response body over the configured cap.
var errBodyTooLarge = errors.New("response body too large")

// errCharsetDecode reports a body that does not decode with the charset its
// Content-Type declares.
var errCharsetDecode = errors.New("failed to decode response body")

// validateFeedURL enforces the source policy: an absolute http(s) URL.
func validateFeedURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid URL %q: %w", raw, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("URL must use http or https, got %s", u.Scheme)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("invalid URL %q: missing host", raw)
	}
	return u, nil
}

// resolveTimeout returns the source timeout, or def when it is unset.
func resolveTimeout(src domain.FeedSource, def time.Duration) time.Duration {
	if src.Timeout > 0 {
		return src.Timeout
	}
	if def > 0 {
		return def
	}
	return DefaultFeedTimeout
}

// RequestProfile returns the headers a request for src sends (issue #328):
// the source's own http settings, then defaults (the configured global
// defaults), then the built-in profile. The fetcher and the validator both
// resolve the profile here, so they always send the same request.
func RequestProfile(src domain.FeedSource, defaults domain.HTTPProfile) domain.HTTPProfile {
	return domain.ResolveHTTPProfile(src.HTTP, defaults)
}

// Request profile origins reported by ProfileID (issue #329).
const (
	ProfileSource  = "source"  // the source's own http block
	ProfileGlobal  = "global"  // configured global defaults
	ProfileBuiltin = "builtin" // built-in HuddleScope profile
)

// ProfileID names the most specific level that shapes src's request
// profile, so a diagnostic says which configuration it reproduced.
func ProfileID(src domain.FeedSource, defaults domain.HTTPProfile) string {
	switch {
	case !src.HTTP.IsZero():
		return ProfileSource
	case !defaults.IsZero():
		return ProfileGlobal
	}
	return ProfileBuiltin
}

// ParseRetryAfter parses a Retry-After header value: delay-seconds or an
// HTTP date (RFC 9110 section 10.2.3). It returns the instant to wait for,
// capped at domain.MaxRetryAfter past now. ok is false for an absent,
// malformed or already elapsed value.
func ParseRetryAfter(v string, now time.Time) (time.Time, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}, false
	}
	var at time.Time
	if secs, err := strconv.ParseInt(v, 10, 64); err == nil {
		if secs <= 0 {
			return time.Time{}, false
		}
		if secs > int64(domain.MaxRetryAfter/time.Second) {
			secs = int64(domain.MaxRetryAfter / time.Second)
		}
		at = now.Add(time.Duration(secs) * time.Second)
	} else {
		t, err := http.ParseTime(v)
		if err != nil {
			return time.Time{}, false
		}
		at = t
	}
	if !at.After(now) {
		return time.Time{}, false
	}
	if limit := now.Add(domain.MaxRetryAfter); at.After(limit) {
		at = limit
	}
	return at.UTC(), true
}

// conditionalKey scopes cached ETag/Last-Modified validators to the URL and
// the request profile: a different Accept or User-Agent may be served a
// different representation, whose validators must not be reused.
func conditionalKey(feedURL string, p domain.HTTPProfile) string {
	return feedURL + "\x00" + p.UserAgent + "\x00" + p.Accept
}

// newFeedRequest builds the GET request for a feed: the profile's
// User-Agent and Accept and, when cache holds validators for the URL and
// profile, conditional GET headers. No other header is ever set.
func newFeedRequest(ctx context.Context, feedURL string, profile domain.HTTPProfile, cache *ETagCache) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	profile = domain.ResolveHTTPProfile(profile)
	req.Header.Set("User-Agent", profile.UserAgent)
	req.Header.Set("Accept", profile.Accept)
	if cache != nil {
		if etag, lastModified, ok := cache.Get(conditionalKey(feedURL, profile)); ok {
			if etag != "" {
				req.Header.Set("If-None-Match", etag)
			}
			if lastModified != "" {
				req.Header.Set("If-Modified-Since", lastModified)
			}
		}
	}
	return req, nil
}

// crossHostDropHeaders are removed from a redirected request whose host
// differs from the original one: conditional validators belong to the
// original URL, and credentials must never follow a redirect (the feed
// request sets none, so this is defence in depth).
var crossHostDropHeaders = []string{
	"If-None-Match", "If-Modified-Since",
	"Authorization", "Proxy-Authorization", "Cookie",
}

// withFeedRedirectPolicy returns a shallow copy of c whose redirects follow
// the source policy: at most maxRedirects hops, http(s) targets only, and
// no conditional or credential headers sent to another host. Any
// CheckRedirect already set on c still runs afterwards. onRedirect, when
// non-nil, observes every hop that is followed.
func withFeedRedirectPolicy(c *http.Client, onRedirect func(req *http.Request, via []*http.Request)) *http.Client {
	if c == nil {
		c = &http.Client{}
	}
	cp := *c
	inner := c.CheckRedirect
	cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return fmt.Errorf("stopped after %d redirects", maxRedirects)
		}
		if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
			return fmt.Errorf("redirect to unsupported scheme %q", req.URL.Scheme)
		}
		if len(via) > 0 && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
			for _, h := range crossHostDropHeaders {
				req.Header.Del(h)
			}
		}
		if inner != nil {
			if err := inner(req, via); err != nil {
				return err
			}
		}
		if onRedirect != nil {
			onRedirect(req, via)
		}
		return nil
	}
	return &cp
}

// readBounded reads at most max bytes of r. The cap applies to the stream
// actually read (after transport decompression), whatever Content-Length
// says, so chunked or mislabelled responses cannot exceed it. It returns
// errBodyTooLarge, with the bytes read so far, when the stream is longer.
func readBounded(r io.Reader, max int64) ([]byte, error) {
	if max <= 0 {
		max = DefaultMaxBodyBytes
	}
	var buf bytes.Buffer
	n, err := io.Copy(&buf, io.LimitReader(r, max+1))
	if err != nil {
		return buf.Bytes(), err
	}
	if n > max {
		return buf.Bytes()[:max], fmt.Errorf("%w: exceeds maximum size of %d bytes", errBodyTooLarge, max)
	}
	return buf.Bytes(), nil
}

// parseFeedBody parses an RSS/Atom/JSON feed body the way ingestion does. A
// charset declared in Content-Type must be decodable; the parser itself
// reads the raw bytes because it honours the document's own encoding
// declaration (decoding first would double-decode ISO-8859-1 feeds).
func parseFeedBody(p *gofeed.Parser, body []byte, contentType string) (*gofeed.Feed, error) {
	if charset := getCharsetFromHeader(contentType); charset != "" {
		if _, err := decodeWithCharset(body, charset); err != nil {
			return nil, fmt.Errorf("%w with charset %s: %w", errCharsetDecode, charset, err)
		}
	}
	if p == nil {
		p = gofeed.NewParser()
	}
	return p.Parse(bytes.NewReader(body))
}

// newestItemTime returns the latest published/updated timestamp among items
// (the parser understands RSS and Atom date formats). Timestamps more than
// futureSkew ahead of now are ignored as invalid. ok is false when no item
// carries a usable date.
func newestItemTime(items []*gofeed.Item, now time.Time, futureSkew time.Duration) (newest time.Time, ok bool) {
	limit := now.Add(futureSkew)
	consider := func(t *time.Time) {
		if t == nil || t.IsZero() || t.After(limit) {
			return
		}
		if !ok || t.After(newest) {
			newest, ok = *t, true
		}
	}
	for _, item := range items {
		if item == nil {
			continue
		}
		consider(item.PublishedParsed)
		consider(item.UpdatedParsed)
	}
	return newest, ok
}
