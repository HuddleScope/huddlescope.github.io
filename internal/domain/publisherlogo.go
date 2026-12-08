package domain

import (
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Publisher logos (issue #407 / UX-06).
//
// A publisher logo is the image a feed declares for itself at feed level:
// the RSS <channel><image><url> or the Atom <feed><logo> / <feed><icon>.
// HuddleScope never searches for, generates or substitutes a logo: no item
// image, enclosure, article Open Graph image, favicon service or web image
// search is ever used in its place, and a source without one simply has no
// logo. A logo is publisher identity, never an article photograph, so it is
// kept apart from article images (issue #320) in both directions.
//
// A logo the feed exposes is not permission to show it. Like article images,
// logos are governed by a per-source policy (`logo:` in conf/sources), and
// only an allowed policy records any logo metadata. See
// docs/publisher-logos.md.

// LogoProvenance records which feed-level element a logo came from.
type LogoProvenance string

// Logo provenances.
const (
	LogoFromAtomLogo LogoProvenance = "atom_logo"         // Atom <feed><logo>
	LogoFromRSSImage LogoProvenance = "rss_channel_image" // RSS <channel><image><url>
	LogoFromAtomIcon LogoProvenance = "atom_icon"         // Atom <feed><icon>
)

// precedence orders provenances: an explicit logo (Atom logo, RSS channel
// image) before an icon. Unknown provenances sort last.
func (p LogoProvenance) precedence() int {
	switch p {
	case LogoFromAtomLogo, LogoFromRSSImage:
		return 0
	case LogoFromAtomIcon:
		return 1
	}
	return 2
}

// Valid reports whether p is a known provenance.
func (p LogoProvenance) Valid() bool { return p.precedence() < 2 }

// PublisherLogo is the bounded, persisted metadata of a source's logo. It
// carries a reference only, never image bytes.
type PublisherLogo struct {
	URL        string         `json:"url"`              // absolute https URL of the logo
	Provenance LogoProvenance `json:"provenance"`       // feed element it came from
	Width      int            `json:"width,omitempty"`  // declared width, 0 when unknown
	Height     int            `json:"height,omitempty"` // declared height, 0 when unknown
	// ObservedAt is when a complete feed refresh last reported this logo.
	ObservedAt time.Time `json:"observedAt"`
}

// LogoCandidate is a raw feed-level logo reference as the feed declares it.
type LogoCandidate struct {
	URL        string // raw value, possibly relative
	Provenance LogoProvenance
	Width      string // raw declared width (RSS only)
	Height     string // raw declared height (RSS only)
}

// LogoDelivery is how an allowed logo may reach the published site.
type LogoDelivery string

const (
	// LogoDeliveryNone is the default: the logo is recorded as metadata
	// only and never shown.
	LogoDeliveryNone LogoDelivery = "none"
	// LogoDeliveryRemote embeds the publisher's own logo URL (hotlinking).
	// Readers' browsers then request it from the publisher, which sees
	// their IP address and user agent. Opt-in, only for publishers whose
	// terms permit embedding their logo.
	LogoDeliveryRemote LogoDelivery = "remote"
)

// ParseLogoDelivery parses a delivery mode; empty is none.
func ParseLogoDelivery(s string) (LogoDelivery, error) {
	switch LogoDelivery(strings.TrimSpace(s)) {
	case "", LogoDeliveryNone:
		return LogoDeliveryNone, nil
	case LogoDeliveryRemote:
		return LogoDeliveryRemote, nil
	}
	return "", fmt.Errorf("logo.delivery must be none or remote, got %q", s)
}

// LogoPolicy is a source's publisher-logo policy (`logo:` in conf/sources),
// separate from its article image policy. The zero value is the default:
// status unknown, no logo metadata recorded, nothing shown.
type LogoPolicy struct {
	// Status is unknown (default), denied (the publisher forbids or opted
	// out of reuse of its logo) or allowed.
	Status ImagePolicyStatus
	// Evidence records where the publisher permits use of its logo (terms
	// URL, brand guidelines, written agreement). Required when allowed.
	Evidence string
	// AllowedHosts lists the hosts the logo may be served from (exact host
	// or ".suffix"). Required when allowed; any other host is rejected.
	AllowedHosts []string
	// Delivery is how the logo may be shown (default none).
	Delivery LogoDelivery
}

// EffectiveStatus returns the status, defaulting to unknown.
func (p LogoPolicy) EffectiveStatus() ImagePolicyStatus {
	if p.Status == "" {
		return ImagePolicyUnknown
	}
	return p.Status
}

// Allowed reports whether logo metadata of the source may be recorded.
func (p LogoPolicy) Allowed() bool { return p.EffectiveStatus() == ImagePolicyAllowed }

// EffectiveDelivery returns the delivery mode; a policy that is not
// allowed never delivers anything.
func (p LogoPolicy) EffectiveDelivery() LogoDelivery {
	if !p.Allowed() || p.Delivery == "" {
		return LogoDeliveryNone
	}
	return p.Delivery
}

// Validate checks the policy: an allowed policy documents its evidence and
// logo hosts; a delivery other than none requires an allowed policy.
func (p LogoPolicy) Validate() error {
	status, err := ParseImagePolicyStatus(string(p.Status))
	if err != nil {
		return fmt.Errorf("logo.status must be unknown, denied or allowed, got %q", p.Status)
	}
	var errs []error
	for _, h := range p.AllowedHosts {
		if err := validateHostPattern(h); err != nil {
			errs = append(errs, fmt.Errorf("logo.allowed_hosts: %w", err))
		}
	}
	delivery, derr := ParseLogoDelivery(string(p.Delivery))
	if derr != nil {
		errs = append(errs, derr)
	}
	if status == ImagePolicyAllowed {
		if strings.TrimSpace(p.Evidence) == "" {
			errs = append(errs, errors.New("logo.status allowed requires evidence that the publisher permits use of its logo"))
		}
		if len(p.AllowedHosts) == 0 {
			errs = append(errs, errors.New("logo.status allowed requires allowed_hosts"))
		}
	} else if derr == nil && delivery != LogoDeliveryNone {
		errs = append(errs, fmt.Errorf("logo.delivery %s requires status allowed (got %s)", delivery, status))
	}
	return errors.Join(errs...)
}

// Admit applies the policy to a checked logo. The returned string is an
// ImageReject* code when the logo may not be recorded.
func (p LogoPolicy) Admit(l PublisherLogo) string {
	switch p.EffectiveStatus() {
	case ImagePolicyAllowed:
	case ImagePolicyDenied:
		return ImageRejectPolicyDenied
	default:
		return ImageRejectPolicyUnknown
	}
	u, err := url.Parse(l.URL)
	if err != nil || !HostMatches(u.Hostname(), p.AllowedHosts) {
		return ImageRejectHostNotAllowed
	}
	return ""
}

// Display returns the logo when the policy lets the published site show it
// (allowed, still admitted, delivery remote), else nil. Missing logos never
// block anything: callers render the source without one.
func (p LogoPolicy) Display(l *PublisherLogo) *PublisherLogo {
	if l == nil || p.EffectiveDelivery() != LogoDeliveryRemote || p.Admit(*l) != "" {
		return nil
	}
	out := *l
	return &out
}

// CheckLogoCandidate applies the policy-independent safety checks: the URL
// is resolved against base (the final feed URL) when relative and must be an
// absolute https URL with a DNS host, no credentials and no non-default port
// (see NormalizeImageURL); declared dimensions are bounded. The returned
// string is an ImageReject* code when the candidate is rejected.
func CheckLogoCandidate(c LogoCandidate, base string) (PublisherLogo, string) {
	if !c.Provenance.Valid() {
		return PublisherLogo{}, ImageRejectNotPermittedKind
	}
	norm, err := NormalizeImageURL(c.URL, base)
	if err != nil {
		return PublisherLogo{}, err.Error()
	}
	if base != "" && CanonicalURLEntry(norm) == CanonicalURLEntry(base) {
		return PublisherLogo{}, ImageRejectNotImage // the feed itself, not an image
	}
	return PublisherLogo{
		URL:        norm,
		Provenance: c.Provenance,
		Width:      ParseImageDimension(c.Width),
		Height:     ParseImageDimension(c.Height),
	}, ""
}

// LogoReport describes the logo selection of one feed fetch.
type LogoReport struct {
	// Candidates counts the feed-level logo references found.
	Candidates int `json:"candidates"`
	// Selected is the admitted logo, nil when none.
	Selected *PublisherLogo `json:"selected,omitempty"`
	// Rejected counts rejected candidates by ImageReject* code.
	Rejected map[string]int `json:"rejected,omitempty"`
}

// SelectPublisherLogo picks the logo to record from a feed's candidates with
// a deterministic precedence: explicit logos before icons, then feed order.
// The first candidate that passes the safety checks and the policy wins, so
// an unusable logo (e.g. plain http) falls back to a usable icon. base is
// the final feed URL; at stamps ObservedAt.
func SelectPublisherLogo(cands []LogoCandidate, base string, p LogoPolicy, at time.Time) LogoReport {
	ordered := append([]LogoCandidate(nil), cands...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].Provenance.precedence() < ordered[j].Provenance.precedence()
	})
	rep := LogoReport{}
	reject := func(code string) {
		if rep.Rejected == nil {
			rep.Rejected = map[string]int{}
		}
		rep.Rejected[code]++
	}
	for _, c := range ordered {
		if strings.TrimSpace(c.URL) == "" {
			continue
		}
		rep.Candidates++
		if rep.Selected != nil {
			continue
		}
		logo, code := CheckLogoCandidate(c, base)
		if code == "" {
			code = p.Admit(logo)
		}
		if code != "" {
			reject(code)
			continue
		}
		logo.ObservedAt = at.UTC()
		rep.Selected = &logo
	}
	return rep
}

// ReconcileSourceLogos removes logo metadata the configuration no longer
// permits: logos of sources that are no longer configured (retired) and of
// sources whose policy was revoked or no longer admits the stored URL.
// Disabled sources keep allowed metadata without being polled. The input map
// is not modified.
func ReconcileSourceLogos(states map[string]SourceHealthState, sources []FeedSource) map[string]SourceHealthState {
	if states == nil {
		return nil
	}
	policies := make(map[string]LogoPolicy, len(sources))
	for _, s := range sources {
		policies[s.ID] = s.Logo
	}
	out := make(map[string]SourceHealthState, len(states))
	for id, st := range states {
		if st.Logo != nil {
			p, ok := policies[id]
			if !ok || p.Admit(*st.Logo) != "" {
				st.Logo = nil
			}
		}
		out[id] = st
	}
	return out
}
