// Package rss provides adapters for fetching RSS feeds.
package rss

import (
	"context"
	cryptoRand "crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mmcdole/gofeed"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// FeedResult represents the result of a feed fetch operation.
type FeedResult struct {
	Entries      []domain.FeedEntry
	Unchanged    bool // true on 304 Not Modified (no new entries)
	ETag         string
	LastModified string
	SourceID     string
	ItemCount    int
	// SkippedUntitled counts feed items dropped because they had no usable
	// title (#270); such items cannot be rendered or validated downstream.
	SkippedUntitled int
	// Malformed counts items that were dropped or kept degraded: no title,
	// no link/GUID, or no parseable date (issue #27).
	Malformed int
	// Truncated counts items dropped by the source's max_entries cap (issue
	// #175): the oldest items beyond the cap are not processed.
	Truncated int
	// Images reports the article image metadata found and admitted by the
	// source's image policy (issue #320).
	Images domain.ImageCoverage
	// LogoChecked is set when the feed was parsed for a source whose logo
	// policy is allowed (issue #407); Logo then holds the selected
	// feed-level publisher logo, or nil when the feed declares none usable.
	LogoChecked bool
	Logo        *domain.PublisherLogo
}

// RetryPolicy defines the retry behavior for failed requests.
type RetryPolicy struct {
	Attempts  int
	BaseDelay time.Duration
	MaxDelay  time.Duration
	Jitter    func(base time.Duration) time.Duration
}

// DefaultRetryPolicy is the default retry configuration.
var DefaultRetryPolicy = RetryPolicy{
	Attempts:  3,
	BaseDelay: 500 * time.Millisecond,
	MaxDelay:  30 * time.Second,
	Jitter:    func(base time.Duration) time.Duration { return time.Duration(int64(float64(base) * randomFloat64())) },
}

// charsetEncodings maps common IANA charset names to encodings.
// Based on https://encoding.spec.whatwg.org/#names-and-labels
var charsetEncodings = map[string]encoding.Encoding{
	"ascii":        charmap.ISO8859_1,
	"iso-8859-1":   charmap.ISO8859_1,
	"iso8859-1":    charmap.ISO8859_1,
	"latin1":       charmap.ISO8859_1,
	"latin-1":      charmap.ISO8859_1,
	"utf-8":        encoding.Nop,
	"utf8":         encoding.Nop,
	"windows-1252": charmap.Windows1252,
	"cp1252":       charmap.Windows1252,
	"iso-2022-jp":  japanese.ISO2022JP,
	"iso2022-jp":   japanese.ISO2022JP,
	"shift_jis":    japanese.ShiftJIS,
	"sjis":         japanese.ShiftJIS,
	"euc-jp":       japanese.EUCJP,
	"euc-kr":       korean.EUCKR,
	"gbk":          simplifiedchinese.GBK,
	"gb2312":       simplifiedchinese.GB18030,
	"big5":         traditionalchinese.Big5,
	"big5-hkcs":    traditionalchinese.Big5,
}

// randomFloat64 returns a random float64 in [0, 1) using crypto/rand.
func randomFloat64() float64 {
	var b [8]byte
	if _, err := cryptoRand.Read(b[:]); err != nil {
		// crypto/rand only fails when the system entropy source is broken;
		// a neutral mid-range value keeps jitter working without a weak
		// generator.
		return 0.5
	}
	// Convert 8 bytes to float64 in [0, 1)
	return float64(binary.BigEndian.Uint64(b[:])) / (1 << 64)
}

// closeResponseBody closes a response body whose payload was not (fully)
// consumed. A close error on these paths carries no useful signal beyond
// the error the caller already returns, so it is discarded explicitly.
func closeResponseBody(resp *http.Response) {
	_ = resp.Body.Close()
}

// HostRateLimiter enforces a minimum interval between requests to the same
// host and, once a host answered with a Retry-After, refuses every request
// to it until that instant (issue #329). One limiter is shared by all the
// fetchers of a run, so the host-level limits are coordinated across sources.
type HostRateLimiter struct {
	mu       sync.Mutex
	interval time.Duration
	next     map[string]time.Time // earliest start of the next request
	blocked  map[string]time.Time // host cooldowns from Retry-After
	now      func() time.Time
}

// NewHostRateLimiter creates a new rate limiter with the given minimum interval between requests.
func NewHostRateLimiter(interval time.Duration) *HostRateLimiter {
	return &HostRateLimiter{
		interval: interval,
		next:     make(map[string]time.Time),
		blocked:  make(map[string]time.Time),
		now:      time.Now,
	}
}

// Wait blocks until the minimum interval has elapsed since the previous
// request to host was scheduled, then reserves the next slot. It returns a
// *domain.FeedAccessError with reason cooldown, without waiting, while the
// host is blocked by a Retry-After.
func (l *HostRateLimiter) Wait(ctx context.Context, host string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	key := strings.ToLower(host)

	l.mu.Lock()
	now := l.now()
	if until, ok := l.blocked[key]; ok {
		if now.Before(until) {
			l.mu.Unlock()
			return &domain.FeedAccessError{
				Reason:  domain.ReasonCooldown,
				RetryAt: until,
				Err:     fmt.Errorf("host %s is cooling down after a Retry-After", host),
			}
		}
		delete(l.blocked, key)
	}
	slot := now
	if next, ok := l.next[key]; ok && next.After(now) {
		slot = next
	}
	l.next[key] = slot.Add(l.interval)
	l.mu.Unlock()

	// Sleep while not holding the lock (allows other hosts to proceed)
	if waitFor := slot.Sub(now); waitFor > 0 {
		timer := time.NewTimer(waitFor)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	return nil
}

// Block refuses requests to host until the given instant. A later Block can
// extend a cooldown but never shorten it.
func (l *HostRateLimiter) Block(host string, until time.Time) {
	key := strings.ToLower(host)
	l.mu.Lock()
	defer l.mu.Unlock()
	if cur, ok := l.blocked[key]; !ok || until.After(cur) {
		l.blocked[key] = until
	}
}

// BlockedUntil returns the active cooldown of host, if any.
func (l *HostRateLimiter) BlockedUntil(host string) (time.Time, bool) {
	key := strings.ToLower(host)
	l.mu.Lock()
	defer l.mu.Unlock()
	until, ok := l.blocked[key]
	if !ok || !l.now().Before(until) {
		return time.Time{}, false
	}
	return until, true
}

// ETagCache stores ETag and Last-Modified headers per URL.
type ETagCache struct {
	mu      sync.RWMutex
	entries map[string]*etagEntry
}

type etagEntry struct {
	ETag         string
	LastModified string
}

// NewETagCache creates a new ETag cache.
func NewETagCache() *ETagCache {
	return &ETagCache{
		entries: make(map[string]*etagEntry),
	}
}

// Get returns the cached ETag and Last-Modified for a URL, if any.
func (c *ETagCache) Get(url string) (etag, lastModified string, ok bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	e, ok := c.entries[url]
	if !ok {
		return "", "", false
	}
	return e.ETag, e.LastModified, ok
}

// Set stores the ETag and Last-Modified headers from an HTTP response.
func (c *ETagCache) Set(url string, etag, lastModified string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[url] = &etagEntry{ETag: etag, LastModified: lastModified}
}

// Clear removes cached validators for a URL.
func (c *ETagCache) Clear(url string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, url)
}

// HTTPFetcher implements domain.FeedFetcher with robust fetching.
type HTTPFetcher struct {
	source         domain.FeedSource
	client         *http.Client
	parser         *gofeed.Parser
	httpDefaults   domain.HTTPProfile // configured global request defaults
	defaultTimeout time.Duration
	retryPolicy    RetryPolicy
	limiter        *HostRateLimiter
	etagCache      *ETagCache
	maxBytes       int64
	now            func() time.Time
	lastStatus     int                     // HTTP status of the last fetch attempt
	lastDiag       domain.FetchDiagnostics // diagnostics of the last fetch (issue #27)
	pages          *PageImageResolver      // opt-in article-page image lookups (issue #320)
	mu             sync.Mutex              // protects lastStatus and lastDiag
}

// Option configures an HTTPFetcher.
type Option func(*HTTPFetcher)

// WithClient sets the HTTP client.
func WithClient(c *http.Client) Option {
	return func(f *HTTPFetcher) {
		f.client = c
	}
}

// WithUserAgent sets the global default User-Agent; a source's own
// http.user_agent still takes precedence (issue #328).
func WithUserAgent(ua string) Option {
	return func(f *HTTPFetcher) {
		f.httpDefaults.UserAgent = ua
	}
}

// WithHTTPDefaults sets the global default request profile; a source's own
// http settings take precedence field by field (issue #328).
func WithHTTPDefaults(p domain.HTTPProfile) Option {
	return func(f *HTTPFetcher) {
		f.httpDefaults = p
	}
}

// WithDefaultTimeout sets the default timeout (used when source.Timeout is 0).
func WithDefaultTimeout(d time.Duration) Option {
	return func(f *HTTPFetcher) {
		f.defaultTimeout = d
	}
}

// WithRetryPolicy sets the retry behavior.
func WithRetryPolicy(p RetryPolicy) Option {
	return func(f *HTTPFetcher) {
		f.retryPolicy = p
	}
}

// WithRateLimiter sets the per-host rate limiter.
func WithRateLimiter(l *HostRateLimiter) Option {
	return func(f *HTTPFetcher) {
		f.limiter = l
	}
}

// WithETagCache sets the ETag cache for conditional GET.
func WithETagCache(c *ETagCache) Option {
	return func(f *HTTPFetcher) {
		f.etagCache = c
	}
}

// WithClock sets the clock used to resolve Retry-After values.
func WithClock(now func() time.Time) Option {
	return func(f *HTTPFetcher) {
		f.now = now
	}
}

// WithMaxBodyBytes sets the maximum response body size.
func WithMaxBodyBytes(n int64) Option {
	return func(f *HTTPFetcher) {
		f.maxBytes = n
	}
}

// WithPageImageResolver sets the resolver used for opt-in article-page image
// metadata (issue #320). It is only used for sources whose image policy
// enables page_metadata; by default one is created on demand.
func WithPageImageResolver(r *PageImageResolver) Option {
	return func(f *HTTPFetcher) {
		f.pages = r
	}
}

// NewHTTPFetcher creates a new HTTP fetcher for a feed source.
func NewHTTPFetcher(src domain.FeedSource, opts ...Option) *HTTPFetcher {
	f := &HTTPFetcher{
		source:         src,
		client:         &http.Client{},
		parser:         gofeed.NewParser(),
		defaultTimeout: DefaultFeedTimeout,
		retryPolicy:    DefaultRetryPolicy,
		maxBytes:       DefaultMaxBodyBytes,
		now:            time.Now,
	}
	for _, opt := range opts {
		opt(f)
	}
	return f
}

// Fetch implements domain.FeedFetcher.
func (f *HTTPFetcher) Fetch(ctx context.Context, sourceID string) ([]domain.FeedEntry, error) {
	result, err := f.FetchFeed(ctx)
	if err != nil {
		return nil, err
	}
	return result.Entries, nil
}

// FetchFeed fetches a feed and returns the full result.
func (f *HTTPFetcher) FetchFeed(ctx context.Context) (*FeedResult, error) {
	f.setDiagnostics(domain.FetchDiagnostics{})
	result, err := f.fetchFeed(ctx)
	if err == nil && result != nil {
		f.setDiagnostics(domain.FetchDiagnostics{NotModified: result.Unchanged, Malformed: result.Malformed,
			LogoChecked: result.LogoChecked, Logo: result.Logo})
	}
	return result, err
}

func (f *HTTPFetcher) setDiagnostics(d domain.FetchDiagnostics) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastDiag = d
}

// LastFetchDiagnostics implements domain.FetchDiagnoser: 304 and malformed
// item counts of the last successful fetch (zero after a failed one).
func (f *HTTPFetcher) LastFetchDiagnostics() domain.FetchDiagnostics {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastDiag
}

// fetchFeed performs the request with bounded retries (issue #329 audit):
//
//   - only transient failures are retried: 5xx without a Retry-After and
//     connection errors, at most retryPolicy.Attempts times in total, with
//     exponential backoff and jitter;
//   - a 429, or any answer carrying a usable Retry-After, ends the fetch at
//     once; the Retry-After instant is reported (and blocks the host in the
//     shared limiter) so the source is not requested again before it;
//   - explicit denials (401, 402, 403, 407, challenge pages) are never
//     retried, with this or any other identity;
//   - every attempt waits for the per-host limiter and has its own timeout.
//
// Failures are returned as *domain.FeedAccessError carrying a reason code.
func (f *HTTPFetcher) fetchFeed(ctx context.Context) (*FeedResult, error) {
	// Source policy (shared with the validator, issue #326)
	u, err := validateFeedURL(f.source.URL)
	if err != nil {
		return nil, &domain.FeedAccessError{Reason: domain.ReasonInvalidURL, Err: err}
	}
	timeout := resolveTimeout(f.source, f.defaultTimeout)
	client := withFeedRedirectPolicy(f.client, nil)
	profile := RequestProfile(f.source, f.httpDefaults)
	cacheKey := conditionalKey(f.source.URL, profile)
	attempts := f.retryPolicy.Attempts
	if attempts < 1 {
		attempts = 1
	}

	var resp *http.Response
	for attempt := 1; ; attempt++ {
		if f.limiter != nil {
			if err := f.limiter.Wait(ctx, u.Host); err != nil {
				if _, ok := domain.AsFeedAccessError(err); ok {
					return nil, err
				}
				return nil, &domain.FeedAccessError{Reason: domain.ReasonTimeout, Err: fmt.Errorf("rate limit wait failed: %w", err)}
			}
		}

		// Each attempt has its own deadline. The context of the successful
		// attempt must outlive the loop (its body is read below), so all of
		// them, at most `attempts`, are released when the fetch returns.
		attemptCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		req, err := newFeedRequest(attemptCtx, f.source.URL, profile, f.etagCache)
		if err != nil {
			return nil, &domain.FeedAccessError{Reason: domain.ReasonInvalidURL, Err: err}
		}

		resp, err = client.Do(req)
		if err != nil {
			reason := classifyTransportError(err)
			if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				return nil, &domain.FeedAccessError{Reason: domain.ReasonTimeout,
					Err: fmt.Errorf("request cancelled or timed out after %d attempts: %w", attempt, err)}
			}
			if reason != domain.ReasonConnectionFail || attempt >= attempts {
				return nil, &domain.FeedAccessError{Reason: reason,
					Err: fmt.Errorf("request failed after %d attempts: %w", attempt, err)}
			}
			if err := f.sleepBackoff(ctx, attempt); err != nil {
				return nil, err
			}
			continue
		}

		f.mu.Lock()
		f.lastStatus = resp.StatusCode
		f.mu.Unlock()

		if resp.StatusCode == http.StatusNotModified {
			// 304 Not Modified is a success case - content hasn't changed
			closeResponseBody(resp)
			return &FeedResult{SourceID: f.source.ID, Unchanged: true}, nil
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			break
		}

		// Error status: sniff a bounded prefix to detect challenge pages.
		sniff, _ := readBounded(resp.Body, sniffLimit)
		closeResponseBody(resp)
		ferr := f.statusError(u.Host, resp, sniff, attempt)
		if ferr.Reason == domain.ReasonUnavailable && ferr.RetryAt.IsZero() && attempt < attempts {
			if err := f.sleepBackoff(ctx, attempt); err != nil {
				return nil, err
			}
			continue
		}
		return nil, ferr
	}

	// Process response
	result := &FeedResult{SourceID: f.source.ID}

	// Read the decoded stream with a hard cap, then close (issue #326)
	body, err := readBounded(resp.Body, f.maxBytes)
	if err != nil {
		closeResponseBody(resp)
		if errors.Is(err, errBodyTooLarge) {
			return nil, &domain.FeedAccessError{Reason: domain.ReasonTooLarge, HTTPStatus: resp.StatusCode,
				Err: fmt.Errorf("response body exceeds maximum size of %d bytes", f.maxBytes)}
		}
		return nil, &domain.FeedAccessError{Reason: domain.ReasonReadError, HTTPStatus: resp.StatusCode,
			Err: fmt.Errorf("failed to read response: %w", err)}
	}
	if err := resp.Body.Close(); err != nil {
		return nil, &domain.FeedAccessError{Reason: domain.ReasonReadError, HTTPStatus: resp.StatusCode,
			Err: fmt.Errorf("failed to close response body: %w", err)}
	}

	// Update cache with validators if present
	if f.etagCache != nil {
		etag := resp.Header.Get("ETag")
		lastModified := resp.Header.Get("Last-Modified")
		if etag != "" || lastModified != "" {
			f.etagCache.Set(cacheKey, etag, lastModified)
		} else if len(body) > 0 {
			// 200 without validators → clear cached validators
			f.etagCache.Clear(cacheKey)
		}
	}

	// Parse feed (charset check + parser shared with the validator)
	contentType := resp.Header.Get("Content-Type")
	feed, err := parseFeedBody(f.parser, body, contentType)
	if err != nil {
		reason := domain.ReasonMalformed
		switch {
		case errors.Is(err, errCharsetDecode):
			return nil, &domain.FeedAccessError{Reason: reason, HTTPStatus: resp.StatusCode, Err: err}
		case looksLikeHTML(contentType, body) && isChallengePage(body):
			reason = domain.ReasonChallenge
		case looksLikeHTML(contentType, body):
			reason = domain.ReasonHTMLPage
		}
		return nil, &domain.FeedAccessError{Reason: reason, HTTPStatus: resp.StatusCode,
			Err: fmt.Errorf("failed to parse feed: %w", err)}
	}

	// Map items to domain.FeedEntry
	images := newImageExtractor(feed, f.source.ID, f.source.Images)
	for _, item := range feed.Items {
		// Skip items without a usable title (e.g. yahoo-sports-nfl video
		// items, #270): a stored untitled row invalidates the snapshot.
		if strings.TrimSpace(item.Title) == "" {
			result.SkippedUntitled++
			result.Malformed++
			continue
		}
		if (strings.TrimSpace(item.Link) == "" && strings.TrimSpace(item.GUID) == "") ||
			(item.PublishedParsed == nil && item.UpdatedParsed == nil) {
			result.Malformed++
		}
		entry := domain.FeedEntry{
			Title:       strings.TrimSpace(item.Title),
			Source:      f.source.ID,
			PublishedAt: parseTime(item.PublishedParsed, item.UpdatedParsed),
			Summary:     strings.TrimSpace(item.Description),
			URL:         item.Link,
			GUID:        item.GUID,
			Categories:  item.Categories,
			Author:      itemByline(item),
		}
		if entry.URL == "" && item.GUID != "" {
			entry.URL = item.GUID
		}
		if entry.Summary == "" && item.Content != "" {
			entry.Summary = strings.TrimSpace(item.Content)
		}
		entry.Images = images.forItem(item, entry.URL)
		result.Entries = append(result.Entries, entry)
	}

	// Issue #407: the feed-level publisher logo, only for a source whose
	// logo policy allows recording it. Relative references resolve against
	// the URL that answered after redirects. Never fails the fetch.
	if f.source.Logo.Allowed() {
		finalURL := f.source.URL
		if resp.Request != nil && resp.Request.URL != nil {
			finalURL = resp.Request.URL.String()
		}
		result.LogoChecked = true
		result.Logo = feedLogoReport(body, finalURL, f.source.Logo, f.now()).Selected
	}

	result.Entries, result.Truncated = capEntries(result.Entries, f.source.MaxEntries)
	result.ItemCount = len(result.Entries)
	f.enrichFromPages(ctx, result.Entries, &images.coverage)
	result.Images = images.coverage

	return result, nil
}

// enrichFromPages reads og:image / twitter:image from the article pages of
// entries without an eligible feed image, only for a source whose image
// policy opts in (issue #320). It is bounded (page_metadata_limit requests,
// pageBudget overall, the shared per-host limiter) and never fails the
// fetch: a failed lookup leaves the entry without an image.
func (f *HTTPFetcher) enrichFromPages(ctx context.Context, entries []domain.FeedEntry, cov *domain.ImageCoverage) {
	policy := f.source.Images
	if !policy.PageLookups() {
		return
	}
	if f.pages == nil {
		f.pages = NewPageImageResolver(RequestProfile(f.source, f.httpDefaults).UserAgent)
	}
	ctx, cancel := context.WithTimeout(ctx, pageBudget)
	defer cancel()
	limit := policy.EffectivePageMetadataLimit()
	for i := range entries {
		if cov.PageRequests >= limit || ctx.Err() != nil {
			break
		}
		if len(entries[i].Images) > 0 {
			continue
		}
		u, err := validateFeedURL(entries[i].URL)
		if err != nil || checkPageURL(u, policy.ArticleHosts) != nil {
			continue
		}
		if f.limiter != nil {
			if err := f.limiter.Wait(ctx, u.Host); err != nil {
				break // the host is cooling down or the budget is spent
			}
		}
		cov.PageRequests++
		cands, err := f.pages.Resolve(ctx, entries[i].URL, policy.ArticleHosts)
		if errors.Is(err, errPageOptOut) {
			cov.Reject(domain.ImageRejectPublisherOptOut)
			continue
		}
		if err != nil {
			cov.PageFailures++
			continue
		}
		for _, c := range cands {
			c.SourceID = f.source.ID
			c, reason := domain.CheckImageCandidate(c)
			if reason != "" {
				cov.Reject(reason)
				continue
			}
			cov.Found(c.Provenance)
			c, reason = policy.Admit(c)
			if reason != "" {
				cov.Reject(reason)
				continue
			}
			if len(entries[i].Images) < domain.MaxImagesPerEntry {
				entries[i].Images = append(entries[i].Images, c)
				cov.Eligible++
			}
		}
		if len(entries[i].Images) > 0 {
			cov.ItemsWithEligible++
		}
	}
	if cov.PageFailures > 0 {
		log.Printf("[rss] %s: %d of %d article-page image lookups failed (non-fatal)", f.source.ID, cov.PageFailures, cov.PageRequests)
	}
}

// capEntries keeps the max newest entries (issue #175): broad feeds such as
// Bleacher Report serve hundreds of items per fetch. Feeds do not always list
// items newest first, so entries are ordered by publication time (undated
// last, feed order on ties) before the cap. max <= 0 keeps every entry.
func capEntries(entries []domain.FeedEntry, max int) ([]domain.FeedEntry, int) {
	if max <= 0 || len(entries) <= max {
		return entries, 0
	}
	sort.SliceStable(entries, func(i, j int) bool {
		ti, tj := entries[i].PublishedAt, entries[j].PublishedAt
		if ti.IsZero() || tj.IsZero() {
			return !ti.IsZero() && tj.IsZero()
		}
		return ti.After(tj)
	})
	return entries[:max:max], len(entries) - max
}

// parseTime returns a time.Time from parsed time values, with fallback to zero.
func parseTime(published, updated *time.Time) time.Time {
	if published != nil {
		return *published
	}
	if updated != nil {
		return *updated
	}
	return time.Time{}
}

// statusError classifies a non-2xx, non-304 answer. A usable Retry-After
// on a 429 or 5xx blocks the host in the shared limiter, so no other source
// on it is requested before that instant in this run.
func (f *HTTPFetcher) statusError(host string, resp *http.Response, sniff []byte, attempt int) *domain.FeedAccessError {
	contentType := resp.Header.Get("Content-Type")
	reason := classifyHTTPStatus(resp.StatusCode, contentType, sniff)
	tries := ""
	if attempt > 1 {
		tries = fmt.Sprintf(" after %d attempts", attempt)
	}
	ferr := &domain.FeedAccessError{
		Reason:     reason,
		HTTPStatus: resp.StatusCode,
		Err: fmt.Errorf("request to %s failed%s with status %d (%s)",
			domain.RedactURL(f.source.URL), tries, resp.StatusCode, statusMessage(resp.StatusCode, reason)),
	}
	if reason == domain.ReasonRateLimited || reason == domain.ReasonUnavailable {
		if at, ok := ParseRetryAfter(resp.Header.Get("Retry-After"), f.now()); ok {
			ferr.RetryAt = at
			if f.limiter != nil {
				f.limiter.Block(host, at)
			}
		}
	}
	return ferr
}

// sleepBackoff waits before retry attempt+1, or fails when ctx ends first.
func (f *HTTPFetcher) sleepBackoff(ctx context.Context, attempt int) error {
	timer := time.NewTimer(f.calculateBackoff(attempt))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return &domain.FeedAccessError{Reason: domain.ReasonTimeout,
			Err: fmt.Errorf("request cancelled during backoff: %w", ctx.Err())}
	case <-timer.C:
		return nil
	}
}

// calculateBackoff computes the delay for the given attempt number.
func (f *HTTPFetcher) calculateBackoff(attempt int) time.Duration {
	if f.retryPolicy.Jitter == nil {
		// Use no jitter if not configured
		return f.calculateSimpleBackoff(attempt)
	}
	delay := f.retryPolicy.BaseDelay * time.Duration(1<<(attempt-1)) // 2^(attempt-1)
	if delay > f.retryPolicy.MaxDelay {
		delay = f.retryPolicy.MaxDelay
	}
	return f.retryPolicy.Jitter(delay)
}

// calculateSimpleBackoff computes delay without jitter.
func (f *HTTPFetcher) calculateSimpleBackoff(attempt int) time.Duration {
	delay := f.retryPolicy.BaseDelay * time.Duration(1<<(attempt-1)) // 2^(attempt-1)
	if delay > f.retryPolicy.MaxDelay {
		delay = f.retryPolicy.MaxDelay
	}
	return delay
}

// LastHTTPStatus returns the HTTP status code from the last fetch attempt.
func (f *HTTPFetcher) LastHTTPStatus() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastStatus
}

// getCharsetFromHeader extracts charset from Content-Type header.
func getCharsetFromHeader(contentType string) string {
	parts := strings.Split(contentType, ";")
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(strings.ToLower(part), "charset=") {
			charset := strings.TrimPrefix(part, "charset=")
			return strings.Trim(strings.ToLower(charset), "\"")
		}
	}
	return ""
}

// decodeWithCharset decodes bytes from the given charset to UTF-8.
// Returns original bytes and nil for unsupported charsets (logs warning).
func decodeWithCharset(data []byte, charset string) ([]byte, error) {
	// Normalize charset name
	charset = strings.ToLower(strings.TrimSpace(charset))

	enc, ok := charsetEncodings[charset]
	if !ok {
		// Unsupported charset: log warning and pass through unchanged
		log.Printf("[rss] unsupported charset %q, passing bytes through unchanged", charset)
		return data, nil
	}

	// Use decoder to convert from source charset to UTF-8
	decoded, err := enc.NewDecoder().Bytes(data)
	if err != nil {
		return nil, fmt.Errorf("failed to decode with charset %s: %w", charset, err)
	}
	return decoded, nil
}

// itemByline returns the item's author names (RSS author, dc:creator, Atom
// author), joined by commas. E-mail addresses are never kept (issue #340).
func itemByline(item *gofeed.Item) string {
	var names []string
	seen := map[string]bool{}
	add := func(p *gofeed.Person) {
		if p == nil {
			return
		}
		if n := domain.SanitizeByline(p.Name); n != "" && !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	for _, p := range item.Authors {
		add(p)
	}
	add(item.Author)
	return domain.SanitizeByline(strings.Join(names, ", "))
}
