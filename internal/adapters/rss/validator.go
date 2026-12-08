// Package rss provides adapters for RSS/Atom feed operations.
package rss

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/mmcdole/gofeed"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Verdict represents the health status of a source
type Verdict string

const (
	VerdictHealthy    Verdict = "healthy"
	VerdictNotChecked Verdict = "not_checked"
	VerdictFailed     Verdict = "failed"
	VerdictDisabled   Verdict = "disabled"
)

// Outcome is the diagnosis behind a verdict (issue #326): it tells a blocked
// feed from a broken, retired or merely quiet one. It is the shared feed
// access reason code (issue #329), so the validator, the ingestion fetcher
// and the persisted source health use the same vocabulary.
type Outcome = domain.FeedReason

const (
	OutcomeValid          = domain.ReasonValid
	OutcomeEmpty          = domain.ReasonEmpty
	OutcomeNotModified    = domain.ReasonNotModified
	OutcomeHTMLPage       = domain.ReasonHTMLPage
	OutcomeChallenge      = domain.ReasonChallenge
	OutcomeRateLimited    = domain.ReasonRateLimited
	OutcomeForbidden      = domain.ReasonForbidden
	OutcomeAuthRequired   = domain.ReasonAuthRequired
	OutcomePaymentNeeded  = domain.ReasonPaymentNeeded
	OutcomeRetired        = domain.ReasonRetired
	OutcomeUnavailable    = domain.ReasonUnavailable
	OutcomeHTTPError      = domain.ReasonHTTPError
	OutcomeMalformed      = domain.ReasonMalformed
	OutcomeTooLarge       = domain.ReasonTooLarge
	OutcomeReadError      = domain.ReasonReadError
	OutcomeDNSError       = domain.ReasonDNSError
	OutcomeTLSError       = domain.ReasonTLSError
	OutcomeTimeout        = domain.ReasonTimeout
	OutcomeRedirectError  = domain.ReasonRedirectError
	OutcomeConnectionFail = domain.ReasonConnectionFail
	OutcomeInvalidURL     = domain.ReasonInvalidURL
	OutcomeCooldown       = domain.ReasonCooldown
)

// Freshness describes how recent a valid feed's newest item is.
type Freshness string

const (
	FreshnessFresh   Freshness = "fresh"   // newest item within FreshWindow
	FreshnessQuiet   Freshness = "quiet"   // older than FreshWindow, within StaleAfter
	FreshnessStale   Freshness = "stale"   // older than StaleAfter
	FreshnessUnknown Freshness = "unknown" // no item carries a usable date
)

// SourceCheck represents the result of validating a single RSS source
type SourceCheck struct {
	ID          string
	HTTPStatus  int
	ContentType string
	Parseable   bool
	ItemCount   int
	// NewestEntryAge is the age of the most recent published/updated item
	// timestamp; zero when Freshness is unknown.
	NewestEntryAge time.Duration
	NewestEntry    time.Time
	Freshness      Freshness
	// BodySize is the number of (decoded) body bytes actually read.
	BodySize int64
	// FinalURL is the URL that answered after redirects; Redirects counts
	// the hops and PermanentRedirect is set when any hop was 301/308.
	FinalURL          string
	Redirects         int
	PermanentRedirect bool
	// Profile is the request profile (User-Agent, Accept) that was sent,
	// the same one ingestion sends for the source (issue #328).
	Profile domain.HTTPProfile
	// ProfileID names where the profile came from: "source" (the source's
	// own http block), "global" (configured defaults) or "builtin".
	ProfileID string
	// RetryAt is the instant a Retry-After header (seconds or HTTP date)
	// asks the client to wait for; zero when absent or unusable.
	RetryAt time.Time
	// Latency is the time from sending the request to the end of the body.
	Latency time.Duration
	// Images is the article image coverage of the feed under the source's
	// image policy (issue #320). No article page is requested by a check.
	Images domain.ImageCoverage
	// Logo is the feed-level publisher logo selection under the source's
	// logo policy (issue #407). A check never records it.
	Logo    domain.LogoReport
	Outcome Outcome
	Error   string
	Verdict Verdict
}

// SourceCheckOptions contains optional configuration for validation. Zero
// values take the same defaults as ingestion.
type SourceCheckOptions struct {
	BodySizeLimit int64
	// UserAgent and Accept are the configured global request defaults; a
	// source's own http settings take precedence (issue #328). Empty values
	// use the built-in profile, exactly like the fetcher.
	UserAgent      string
	Accept         string
	DefaultTimeout time.Duration
	// ETagCache, when set, makes checks send conditional GET headers like
	// ingestion does; a 304 is then a healthy "not modified" answer.
	ETagCache *ETagCache
	// FreshWindow (default 24h) and StaleAfter (default 7 days) bound the
	// fresh/quiet/stale freshness classes.
	FreshWindow time.Duration
	StaleAfter  time.Duration
	// Now is the clock (default time.Now).
	Now func() time.Time
}

// Validator validates RSS sources
type Validator struct {
	client *http.Client
	parser *gofeed.Parser
	opts   SourceCheckOptions
}

// sniffLimit bounds how much of an error response is read for diagnosis.
const sniffLimit = 64 * 1024

// futureSkew tolerates publisher clock skew before a date counts as invalid.
const futureSkew = 24 * time.Hour

// NewValidator creates a new RSS validator with the given HTTP client
func NewValidator(client *http.Client, opts SourceCheckOptions) *Validator {
	if opts.BodySizeLimit <= 0 {
		opts.BodySizeLimit = DefaultMaxBodyBytes
	}
	if opts.DefaultTimeout <= 0 {
		opts.DefaultTimeout = DefaultFeedTimeout
	}
	if opts.FreshWindow <= 0 {
		opts.FreshWindow = 24 * time.Hour
	}
	if opts.StaleAfter <= 0 {
		opts.StaleAfter = 7 * 24 * time.Hour
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if client == nil {
		client = &http.Client{}
	}
	return &Validator{client: client, parser: gofeed.NewParser(), opts: opts}
}

// Check validates a single RSS source with one request (no retries) built
// exactly like an ingestion request. Problems with the source are reported
// in the result; the error is reserved for future use and is always nil.
func (v *Validator) Check(ctx context.Context, src domain.FeedSource) (SourceCheck, error) {
	start := time.Now()
	result := v.check(ctx, src)
	result.Latency = time.Since(start)
	return result, nil
}

func (v *Validator) check(ctx context.Context, src domain.FeedSource) SourceCheck {
	result := SourceCheck{ID: src.ID, Freshness: FreshnessUnknown}

	if _, err := validateFeedURL(src.URL); err != nil {
		return result.fail(OutcomeInvalidURL, err.Error())
	}

	ctx, cancel := context.WithTimeout(ctx, resolveTimeout(src, v.opts.DefaultTimeout))
	defer cancel()

	defaults := domain.HTTPProfile{UserAgent: v.opts.UserAgent, Accept: v.opts.Accept}
	result.Profile = RequestProfile(src, defaults)
	result.ProfileID = ProfileID(src, defaults)
	req, err := newFeedRequest(ctx, src.URL, result.Profile, v.opts.ETagCache)
	if err != nil {
		return result.fail(OutcomeInvalidURL, err.Error())
	}
	conditional := req.Header.Get("If-None-Match") != "" || req.Header.Get("If-Modified-Since") != ""

	client := withFeedRedirectPolicy(v.client, func(r *http.Request, via []*http.Request) {
		result.Redirects = len(via)
		if prev := r.Response; prev != nil &&
			(prev.StatusCode == http.StatusMovedPermanently || prev.StatusCode == http.StatusPermanentRedirect) {
			result.PermanentRedirect = true
		}
	})

	resp, err := client.Do(req)
	if err != nil {
		outcome := classifyTransportError(err)
		return result.fail(outcome, err.Error())
	}
	defer closeResponseBody(resp)

	result.HTTPStatus = resp.StatusCode
	result.FinalURL = resp.Request.URL.String()
	result.ContentType = resp.Header.Get("Content-Type")
	if at, ok := ParseRetryAfter(resp.Header.Get("Retry-After"), v.opts.Now()); ok {
		result.RetryAt = at
	}

	switch {
	case resp.StatusCode == http.StatusNotModified:
		if conditional {
			result.Outcome = OutcomeNotModified
			result.Verdict = VerdictHealthy
			return result
		}
		return result.fail(OutcomeHTTPError, "HTTP 304 to an unconditional request")
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		// Read a bounded prefix to tell challenge pages from plain errors.
		body, _ := readBounded(resp.Body, sniffLimit)
		result.BodySize = int64(len(body))
		return v.classifyStatus(result, resp.StatusCode, body)
	}

	// 2xx: read the whole decoded stream, capped regardless of Content-Length.
	body, err := readBounded(resp.Body, v.opts.BodySizeLimit)
	result.BodySize = int64(len(body))
	if err != nil {
		if errors.Is(err, errBodyTooLarge) {
			return result.fail(OutcomeTooLarge, err.Error())
		}
		return result.fail(OutcomeReadError, fmt.Sprintf("read error: %v", err))
	}

	feed, parseErr := parseFeedBody(v.parser, body, result.ContentType)
	if parseErr != nil {
		if looksLikeHTML(result.ContentType, body) {
			if isChallengePage(body) {
				return result.fail(OutcomeChallenge, "HTTP 200 anti-bot challenge page")
			}
			return result.fail(OutcomeHTMLPage, "HTTP 200 returned an HTML page, not a feed")
		}
		return result.fail(OutcomeMalformed, fmt.Sprintf("parse error: %v", parseErr))
	}
	result.Parseable = true

	result.ItemCount = len(feed.Items)
	if result.ItemCount == 0 {
		return result.fail(OutcomeEmpty, "empty feed")
	}
	result.Outcome = OutcomeValid
	result.Images = feedImageCoverage(feed, src)
	result.Logo = feedLogoReport(body, result.FinalURL, src.Logo, v.opts.Now())
	v.assessFreshness(&result, feed.Items)
	return result
}

// feedImageCoverage measures the article image metadata of a parsed feed
// exactly as ingestion extracts it, without any page request.
func feedImageCoverage(feed *gofeed.Feed, src domain.FeedSource) domain.ImageCoverage {
	x := newImageExtractor(feed, src.ID, src.Images)
	for _, item := range feed.Items {
		if item == nil || strings.TrimSpace(item.Title) == "" {
			continue
		}
		link := item.Link
		if link == "" {
			link = item.GUID
		}
		x.forItem(item, link)
	}
	return x.coverage
}

// assessFreshness grades a valid feed by its newest item timestamp. Quiet,
// stale and undated feeds are reachable and parseable: they are reported as
// not_checked, never as failed.
func (v *Validator) assessFreshness(result *SourceCheck, items []*gofeed.Item) {
	now := v.opts.Now()
	newest, ok := newestItemTime(items, now, futureSkew)
	if !ok {
		result.Freshness = FreshnessUnknown
		result.Verdict = VerdictNotChecked
		result.Error = "no item carries a usable date"
		return
	}
	result.NewestEntry = newest
	result.NewestEntryAge = now.Sub(newest)
	if result.NewestEntryAge < 0 {
		result.NewestEntryAge = 0
	}
	switch {
	case result.NewestEntryAge < v.opts.FreshWindow:
		result.Freshness = FreshnessFresh
		result.Verdict = VerdictHealthy
	case result.NewestEntryAge <= v.opts.StaleAfter:
		result.Freshness = FreshnessQuiet
		result.Verdict = VerdictNotChecked
	default:
		result.Freshness = FreshnessStale
		result.Verdict = VerdictNotChecked
		result.Error = fmt.Sprintf("stale feed: newest item %s ago", result.NewestEntryAge.Round(time.Hour))
	}
}

// classifyStatus diagnoses a non-2xx, non-304 response.
func (v *Validator) classifyStatus(result SourceCheck, status int, body []byte) SourceCheck {
	reason := classifyHTTPStatus(status, result.ContentType, body)
	return result.fail(reason, statusMessage(status, reason))
}

// classifyHTTPStatus maps a non-2xx, non-304 response to a reason code. A
// status is only a bot challenge when the body shows challenge markers. The
// fetcher and the validator share it (issues #326, #329).
func classifyHTTPStatus(status int, contentType string, body []byte) Outcome {
	if looksLikeHTML(contentType, body) && isChallengePage(body) {
		return OutcomeChallenge
	}
	switch {
	case status == http.StatusTooManyRequests:
		return OutcomeRateLimited
	case status == http.StatusForbidden:
		return OutcomeForbidden
	case status == http.StatusUnauthorized, status == http.StatusProxyAuthRequired:
		return OutcomeAuthRequired
	case status == http.StatusPaymentRequired:
		return OutcomePaymentNeeded
	case status == http.StatusNotFound, status == http.StatusGone:
		return OutcomeRetired
	case status >= 500 && status <= 599:
		return OutcomeUnavailable
	}
	return OutcomeHTTPError
}

// statusMessage is the human-readable error for a classified status.
func statusMessage(status int, reason Outcome) string {
	msg := fmt.Sprintf("HTTP %d", status)
	switch reason {
	case OutcomeChallenge:
		return msg + ": anti-bot challenge page"
	case OutcomeRateLimited:
		return msg + ": rate limited"
	case OutcomeForbidden:
		return msg + ": forbidden"
	case OutcomeAuthRequired:
		return msg + ": authentication required"
	case OutcomePaymentNeeded:
		return msg + ": payment required"
	case OutcomeRetired:
		return msg + ": feed URL retired"
	case OutcomeUnavailable:
		return msg + ": server unavailable"
	}
	return msg
}

func (r SourceCheck) fail(o Outcome, msg string) SourceCheck {
	r.Outcome = o
	r.Error = msg
	r.Verdict = VerdictFailed
	return r
}

// classifyTransportError maps a client.Do error to an outcome.
func classifyTransportError(err error) Outcome {
	var (
		dnsErr      *net.DNSError
		certErr     *tls.CertificateVerificationError
		unknownAuth x509.UnknownAuthorityError
		hostErr     x509.HostnameError
		invalidCert x509.CertificateInvalidError
		recordErr   tls.RecordHeaderError
		alertErr    tls.AlertError
		netErr      net.Error
	)
	switch {
	case errors.As(err, &dnsErr):
		return OutcomeDNSError
	case errors.As(err, &certErr), errors.As(err, &unknownAuth), errors.As(err, &hostErr),
		errors.As(err, &invalidCert), errors.As(err, &recordErr), errors.As(err, &alertErr):
		return OutcomeTLSError
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return OutcomeTimeout
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "redirect"):
		return OutcomeRedirectError
	case strings.Contains(msg, "tls:") || strings.Contains(msg, "x509:"):
		return OutcomeTLSError
	}
	return OutcomeConnectionFail
}

// looksLikeHTML reports an HTML document by Content-Type or by its leading
// bytes (servers often label error pages as XML or text/plain).
func looksLikeHTML(contentType string, body []byte) bool {
	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "text/html") || strings.Contains(ct, "application/xhtml") {
		return true
	}
	head := bytes.ToLower(bytes.TrimSpace(body[:min(len(body), 512)]))
	return bytes.HasPrefix(head, []byte("<!doctype html")) || bytes.HasPrefix(head, []byte("<html"))
}

// challengeMarkers are body fragments left by common anti-bot interstitials
// (Cloudflare, Akamai, Imperva, PerimeterX, DataDome, generic CAPTCHAs).
var challengeMarkers = [][]byte{
	[]byte("cf-challenge"),
	[]byte("cf_chl_"),
	[]byte("challenge-platform"),
	[]byte("just a moment..."),
	[]byte("attention required!"),
	[]byte("_incapsula_resource"),
	[]byte("px-captcha"),
	[]byte("captcha-delivery.com"),
	[]byte("g-recaptcha"),
	[]byte("h-captcha"),
	[]byte("are you a robot"),
	[]byte("verify you are human"),
}

// isChallengePage reports whether an HTML body carries anti-bot markers.
func isChallengePage(body []byte) bool {
	lower := bytes.ToLower(body[:min(len(body), sniffLimit)])
	for _, m := range challengeMarkers {
		if bytes.Contains(lower, m) {
			return true
		}
	}
	return false
}
