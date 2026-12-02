package domain

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Feed access reason codes (issue #329, RSS-ACCESS-04). The ingestion
// fetcher, the selected-source diagnostic and the persisted source health
// share one vocabulary, so a quiet feed, a rate limit, an invalid URL and an
// explicit access denial stay distinguishable wherever they are reported.
type FeedReason string

const (
	ReasonValid          FeedReason = "valid_feed"       // parseable feed with items
	ReasonEmpty          FeedReason = "empty_feed"       // parseable feed, no items
	ReasonNotModified    FeedReason = "not_modified"     // 304 to a conditional GET
	ReasonHTMLPage       FeedReason = "html_page"        // HTML where a feed was expected
	ReasonChallenge      FeedReason = "bot_challenge"    // HTML anti-bot interstitial
	ReasonRateLimited    FeedReason = "rate_limited"     // 429
	ReasonForbidden      FeedReason = "forbidden"        // 403 without challenge markers
	ReasonAuthRequired   FeedReason = "auth_required"    // 401 / 407
	ReasonPaymentNeeded  FeedReason = "payment_required" // 402
	ReasonRetired        FeedReason = "retired"          // 404 / 410
	ReasonUnavailable    FeedReason = "unavailable"      // 5xx
	ReasonHTTPError      FeedReason = "http_error"       // any other unexpected status
	ReasonMalformed      FeedReason = "malformed_feed"   // body is neither a feed nor HTML
	ReasonTooLarge       FeedReason = "too_large"        // body over the size cap
	ReasonReadError      FeedReason = "read_error"       // body read failed mid-stream
	ReasonDNSError       FeedReason = "dns_error"        // host did not resolve
	ReasonTLSError       FeedReason = "tls_error"        // handshake/certificate failure
	ReasonTimeout        FeedReason = "timeout"          // request deadline exceeded
	ReasonRedirectError  FeedReason = "redirect_error"   // redirect loop or bad target
	ReasonConnectionFail FeedReason = "connection_error" // refused, reset, other transport
	ReasonInvalidURL     FeedReason = "invalid_url"      // source URL breaks the policy
	// ReasonCooldown: no request was sent because the source or its host is
	// cooling down after a Retry-After or a repeated failure.
	ReasonCooldown FeedReason = "cooldown"
)

// IsAccessDenial reports an explicit refusal by the publisher. Such answers
// are never retried, with the same or any other identity or location.
func (r FeedReason) IsAccessDenial() bool {
	switch r {
	case ReasonChallenge, ReasonForbidden, ReasonAuthRequired, ReasonPaymentNeeded:
		return true
	}
	return false
}

// MaxRetryAfter caps how far in the future a Retry-After may push a cooldown,
// so a bogus header cannot silence a source indefinitely.
const MaxRetryAfter = 7 * 24 * time.Hour

// FeedAccessError is a classified feed fetch failure: the reason code, the
// HTTP status (0 when no response arrived) and, when the publisher sent a
// usable Retry-After, the instant before which the source must not be
// requested again.
type FeedAccessError struct {
	Reason     FeedReason
	HTTPStatus int
	RetryAt    time.Time // zero when no Retry-After applies
	Err        error
}

func (e *FeedAccessError) Error() string {
	msg := string(e.Reason)
	if e.Err != nil {
		msg = e.Err.Error()
	}
	if !e.RetryAt.IsZero() {
		msg += fmt.Sprintf(" (retry after %s)", e.RetryAt.UTC().Format(time.RFC3339))
	}
	return msg
}

func (e *FeedAccessError) Unwrap() error { return e.Err }

// AsFeedAccessError returns the classified failure wrapped in err, if any.
func AsFeedAccessError(err error) (*FeedAccessError, bool) {
	var ae *FeedAccessError
	if errors.As(err, &ae) {
		return ae, true
	}
	return nil, false
}

// ReasonOf returns the reason code of a fetch error ("" when the error was
// not classified).
func ReasonOf(err error) FeedReason {
	if ae, ok := AsFeedAccessError(err); ok {
		return ae.Reason
	}
	return ""
}

// Query parameter names whose values are redacted before a URL is printed
// or stored, compared case-insensitively. Fragments match anywhere in the
// name (as in the feed-access audit rule: *key*, *token*, *secret*), so
// over-redaction is preferred to a leak; exact names are too short to match
// as fragments.
var (
	sensitiveQueryFragments = []string{
		"key", "token", "secret", "passw", "signature", "auth", "session", "credential",
	}
	sensitiveQueryNames = []string{"sig", "sid", "pwd", "code"}
)

func isSensitiveQueryKey(k string) bool {
	k = strings.ToLower(k)
	for _, f := range sensitiveQueryFragments {
		if strings.Contains(k, f) {
			return true
		}
	}
	for _, n := range sensitiveQueryNames {
		if k == n || strings.HasSuffix(k, "_"+n) || strings.HasSuffix(k, "-"+n) {
			return true
		}
	}
	return false
}

// RedactURL returns raw with user info removed and the values of sensitive
// query parameters replaced by REDACTED, capped like any displayed URL. A
// URL that does not parse is sanitized as text.
func RedactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return SanitizeURL(raw)
	}
	u.User = nil
	if u.RawQuery != "" {
		q := u.Query()
		changed := false
		for k, vs := range q {
			if isSensitiveQueryKey(k) {
				for i := range vs {
					vs[i] = "REDACTED"
				}
				changed = true
			}
		}
		if changed {
			u.RawQuery = q.Encode()
		}
	}
	out := u.String()
	if len(out) > 500 {
		out = out[:497] + "..."
	}
	return out
}
