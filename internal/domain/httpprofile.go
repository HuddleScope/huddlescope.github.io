package domain

import (
	"errors"
	"fmt"
	"mime"
	"strings"
)

// Built-in feed request profile (issue #328). HuddleScope identifies itself
// honestly, with a project URL publishers can follow, and negotiates
// RSS/Atom/XML content.
const (
	// DefaultFeedUserAgent is the built-in User-Agent of every feed request.
	DefaultFeedUserAgent = "HuddleScope/0.1 (+https://huddlescope.github.io)"
	// DefaultFeedAccept is the built-in Accept header of every feed request.
	DefaultFeedAccept = "application/rss+xml, application/atom+xml, application/xml;q=0.9, text/xml;q=0.8, */*;q=0.5"
	// MaxHTTPHeaderValueLen bounds a configured header value.
	MaxHTTPHeaderValueLen = 512
)

// HTTPProfile is the set of request headers a feed source may configure
// (issue #328). It is deliberately closed: only the User-Agent and Accept
// headers can be set, never cookies, authorization or arbitrary headers.
// An empty field inherits the next level: source settings > configured
// global defaults > built-in defaults (see ResolveHTTPProfile).
type HTTPProfile struct {
	UserAgent string
	Accept    string
}

// IsZero reports whether the profile sets nothing.
func (p HTTPProfile) IsZero() bool {
	return p.UserAgent == "" && p.Accept == ""
}

// Validate checks every set field. Empty fields are valid (they inherit).
func (p HTTPProfile) Validate() error {
	var errs []error
	if p.UserAgent != "" {
		if err := ValidateUserAgent(p.UserAgent); err != nil {
			errs = append(errs, err)
		}
	}
	if p.Accept != "" {
		if err := ValidateAccept(p.Accept); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// ResolveHTTPProfile returns the effective profile of a request: each field
// comes from the first level that sets it, in the order given, and falls
// back to the built-in default.
func ResolveHTTPProfile(levels ...HTTPProfile) HTTPProfile {
	out := HTTPProfile{UserAgent: DefaultFeedUserAgent, Accept: DefaultFeedAccept}
	for i := len(levels) - 1; i >= 0; i-- {
		if levels[i].UserAgent != "" {
			out.UserAgent = levels[i].UserAgent
		}
		if levels[i].Accept != "" {
			out.Accept = levels[i].Accept
		}
	}
	return out
}

// ValidateUserAgent checks a configured User-Agent: a bounded, printable
// header value that does not impersonate a browser.
func ValidateUserAgent(v string) error {
	if err := validateHeaderValue("user_agent", v); err != nil {
		return err
	}
	// Every mainstream browser User-Agent starts with "Mozilla/": a feed
	// crawler must keep its own identity (issue #328).
	if strings.HasPrefix(strings.ToLower(v), "mozilla/") {
		return fmt.Errorf("user_agent %q looks like a browser; use a descriptive crawler identity", v)
	}
	return nil
}

// ValidateAccept checks a configured Accept header: a bounded, printable
// list of media ranges such as "application/rss+xml, */*;q=0.5".
func ValidateAccept(v string) error {
	if err := validateHeaderValue("accept", v); err != nil {
		return err
	}
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		mt, _, err := mime.ParseMediaType(part)
		if err != nil || !strings.Contains(mt, "/") {
			return fmt.Errorf("accept: %q is not a media range", part)
		}
	}
	return nil
}

// validateHeaderValue rejects empty, oversized, padded and non-printable
// values; control characters (CR/LF in particular) could inject headers.
func validateHeaderValue(name, v string) error {
	if strings.TrimSpace(v) == "" {
		return fmt.Errorf("%s must not be blank", name)
	}
	if len(v) > MaxHTTPHeaderValueLen {
		return fmt.Errorf("%s too long (%d chars); max %d", name, len(v), MaxHTTPHeaderValueLen)
	}
	if strings.TrimSpace(v) != v {
		return fmt.Errorf("%s must not have leading or trailing whitespace", name)
	}
	for i := 0; i < len(v); i++ {
		if c := v[i]; c < 0x20 || c > 0x7e {
			return fmt.Errorf("%s contains a control or non-ASCII character at byte %d", name, i)
		}
	}
	return nil
}
