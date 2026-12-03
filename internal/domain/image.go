package domain

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

// Article images (issue #320 / BRAND-08).
//
// HuddleScope only ever uses an image the publisher itself attached to the
// article: an item-level Media RSS element, an image enclosure, an image
// explicitly placed in the item description or, for opt-in sources only, the
// og:image / twitter:image of the exact article page. It never searches for,
// generates or substitutes images. A public URL or an Open Graph tag is not
// permission: an image is only eligible when the source's documented image
// policy (`images:` in conf/sources.yaml) allows it. See docs/image-policy.md.
//
// The model is league-neutral: nothing here depends on the NFL.

// ImageProvenance records where an image candidate was found.
type ImageProvenance string

// Image candidate provenances, in order of preference.
const (
	ImageFromMediaContent   ImageProvenance = "media_content"   // <media:content medium="image">
	ImageFromMediaThumbnail ImageProvenance = "media_thumbnail" // <media:thumbnail>
	ImageFromRSSEnclosure   ImageProvenance = "rss_enclosure"   // RSS <enclosure type="image/...">
	ImageFromAtomEnclosure  ImageProvenance = "atom_enclosure"  // Atom <link rel="enclosure" type="image/...">
	ImageFromDescription    ImageProvenance = "description_img" // <img> in the item description (opt-in)
	ImageFromOpenGraph      ImageProvenance = "og_image"        // og:image of the article page (opt-in)
	ImageFromTwitterCard    ImageProvenance = "twitter_image"   // twitter:image of the article page (opt-in)
)

// FromPage reports whether the provenance is article-page metadata.
func (p ImageProvenance) FromPage() bool {
	return p == ImageFromOpenGraph || p == ImageFromTwitterCard
}

// Bounds of image candidate metadata.
const (
	// MaxImageURLLen bounds a candidate URL.
	MaxImageURLLen = 2048
	// MaxImageTextLen bounds credit and licence text.
	MaxImageTextLen = 200
	// MaxImageDimension bounds a declared width or height; larger values are
	// treated as absent (malformed metadata).
	MaxImageDimension = 20000
	// MinImageEdge is the smallest declared width or height kept. Smaller
	// declared sizes are tracking pixels, spacers or icons, never article
	// photographs.
	MinImageEdge = 50
	// MaxImagesPerEntry bounds the candidates kept per feed entry.
	MaxImagesPerEntry = 4
)

// ImageCandidate is an image explicitly associated with one article. It
// carries references and bounded metadata only, never image bytes. The JSON
// form is how an admitted image is persisted with its story (issue #321).
type ImageCandidate struct {
	URL        string          `json:"url"`                  // absolute https URL of the image
	ArticleURL string          `json:"articleUrl,omitempty"` // the article the image belongs to
	SourceID   string          `json:"sourceId,omitempty"`   // publisher/source ID from conf/sources.yaml
	Credit     string          `json:"credit,omitempty"`     // photographer or agency credit, when provided
	License    string          `json:"license,omitempty"`    // licence or copyright notice, when provided
	Width      int             `json:"width,omitempty"`      // declared width in pixels, 0 when unknown
	Height     int             `json:"height,omitempty"`     // declared height in pixels, 0 when unknown
	MIMEType   string          `json:"mimeType,omitempty"`   // declared media type, when provided
	Provenance ImageProvenance `json:"provenance,omitempty"` // where the candidate was found
	// Attribution and Transformations are copied from the source's image
	// policy when the candidate is admitted: how the image must be credited
	// and which transformations the publisher permits.
	Attribution     string   `json:"attribution,omitempty"`
	Transformations []string `json:"transformations,omitempty"`
}

// ImagePolicyStatus is a source's documented image permission.
type ImagePolicyStatus string

const (
	// ImagePolicyUnknown is the default: permission was not established, so
	// no image of the source is used.
	ImagePolicyUnknown ImagePolicyStatus = "unknown"
	// ImagePolicyDenied records that the publisher forbids or opted out of
	// reuse of its images.
	ImagePolicyDenied ImagePolicyStatus = "denied"
	// ImagePolicyAllowed records documented permission to embed or reproduce
	// the publisher's article images under the policy's conditions.
	ImagePolicyAllowed ImagePolicyStatus = "allowed"
)

// Permitted image transformations.
const (
	ImageTransformResize = "resize"
	ImageTransformCrop   = "crop"
	ImageTransformFormat = "format" // re-encoding to another image format
)

var validImageTransforms = map[string]bool{
	ImageTransformResize: true,
	ImageTransformCrop:   true,
	ImageTransformFormat: true,
}

// Bounds of optional article-page metadata lookups.
const (
	// DefaultPageMetadataLimit is the default number of article pages one
	// fetch of an opted-in source may request.
	DefaultPageMetadataLimit = 10
	// MaxPageMetadataLimit bounds page_metadata_limit.
	MaxPageMetadataLimit = 25
)

// ImagePolicy is a source's image policy (`images:` in conf/sources.yaml).
// The zero value is the default: status unknown, no image eligible, no
// extra request.
type ImagePolicy struct {
	Status ImagePolicyStatus
	// Evidence records where the publisher permits (or forbids) use of its
	// images: a terms URL, a licence, a written agreement reference.
	// Required when Status is allowed.
	Evidence string
	// Attribution is the credit the publisher requires (e.g. "Photo:
	// photographer / publisher"). Required when Status is allowed.
	Attribution string
	// AllowedHosts lists the hosts images may be served from: an exact host
	// ("images.example.com") or a domain suffix (".example.com"). Required
	// when Status is allowed; any other host is rejected.
	AllowedHosts []string
	// Transformations lists the permitted transformations (resize, crop,
	// format). Empty means the image may only be embedded unchanged.
	Transformations []string
	// DescriptionImages also accepts an <img> placed in the item
	// description. Requires Status allowed.
	DescriptionImages bool
	// PageMetadata opts the source into reading og:image / twitter:image
	// from the exact article page for entries whose feed item carries no
	// eligible image. Requires Status allowed and ArticleHosts. Off by
	// default: no extra request is ever made otherwise.
	PageMetadata bool
	// ArticleHosts lists the hosts whose article pages may be requested
	// (same syntax as AllowedHosts). Required with PageMetadata.
	ArticleHosts []string
	// PageMetadataLimit bounds article-page requests per fetch (default
	// DefaultPageMetadataLimit, max MaxPageMetadataLimit).
	PageMetadataLimit int
	// Delivery is how an admitted image may reach the published site (issue
	// #322). The default (none) publishes no photograph at all: an allowed
	// image stays metadata until the publisher's terms are recorded as
	// permitting either embedding (remote) or copying (copy).
	Delivery ImageDelivery
	// Cache permits reusing prepared copies between publication runs.
	// Requires Delivery copy.
	Cache bool
}

// ImageDelivery is how a source's images may be delivered on the published
// site (issue #322).
type ImageDelivery string

const (
	// ImageDeliveryNone is the default: no photograph is published, neither
	// embedded nor copied.
	ImageDeliveryNone ImageDelivery = "none"
	// ImageDeliveryRemote embeds the publisher's own image URL directly
	// (hotlinking). Readers' browsers then request the image from the
	// publisher, which sees their IP address and user agent; it is opt-in
	// and only for publishers that permit embedding.
	ImageDeliveryRemote ImageDelivery = "remote"
	// ImageDeliveryCopy downloads the image during publication, resizes it
	// into responsive variants and serves them from the site itself.
	// Requires the resize transformation.
	ImageDeliveryCopy ImageDelivery = "copy"
)

// ParseImageDelivery parses a delivery mode; empty is none.
func ParseImageDelivery(s string) (ImageDelivery, error) {
	switch ImageDelivery(strings.TrimSpace(s)) {
	case "", ImageDeliveryNone:
		return ImageDeliveryNone, nil
	case ImageDeliveryRemote:
		return ImageDeliveryRemote, nil
	case ImageDeliveryCopy:
		return ImageDeliveryCopy, nil
	}
	return "", fmt.Errorf("images.delivery must be none, remote or copy, got %q", s)
}

// EffectiveDelivery returns the delivery mode, defaulting to none. A policy
// that is not allowed never delivers anything.
func (p ImagePolicy) EffectiveDelivery() ImageDelivery {
	if !p.Allowed() || p.Delivery == "" {
		return ImageDeliveryNone
	}
	return p.Delivery
}

// PermitsTransform reports whether the policy lists transformation t.
func (p ImagePolicy) PermitsTransform(t string) bool {
	for _, x := range p.Transformations {
		if x == t {
			return true
		}
	}
	return false
}

// Deliverable reports whether an admitted image of this source can reach
// the published site: by embedding, or by copying when the publication run
// can prepare copies (canCopy).
func (p ImagePolicy) Deliverable(canCopy bool) bool {
	switch p.EffectiveDelivery() {
	case ImageDeliveryRemote:
		return true
	case ImageDeliveryCopy:
		return canCopy
	}
	return false
}

// EffectiveStatus returns the status, defaulting to unknown.
func (p ImagePolicy) EffectiveStatus() ImagePolicyStatus {
	if p.Status == "" {
		return ImagePolicyUnknown
	}
	return p.Status
}

// Allowed reports whether images of the source may be used at all.
func (p ImagePolicy) Allowed() bool {
	return p.EffectiveStatus() == ImagePolicyAllowed
}

// PageLookups reports whether the policy opts into article-page requests.
func (p ImagePolicy) PageLookups() bool {
	return p.Allowed() && p.PageMetadata && len(p.ArticleHosts) > 0
}

// EffectivePageMetadataLimit returns the per-fetch page request bound.
func (p ImagePolicy) EffectivePageMetadataLimit() int {
	switch {
	case p.PageMetadataLimit <= 0:
		return DefaultPageMetadataLimit
	case p.PageMetadataLimit > MaxPageMetadataLimit:
		return MaxPageMetadataLimit
	}
	return p.PageMetadataLimit
}

// ParseImagePolicyStatus parses a status; empty is unknown.
func ParseImagePolicyStatus(s string) (ImagePolicyStatus, error) {
	switch ImagePolicyStatus(strings.TrimSpace(s)) {
	case "", ImagePolicyUnknown:
		return ImagePolicyUnknown, nil
	case ImagePolicyDenied:
		return ImagePolicyDenied, nil
	case ImagePolicyAllowed:
		return ImagePolicyAllowed, nil
	}
	return "", fmt.Errorf("images.status must be unknown, denied or allowed, got %q", s)
}

// Validate checks the policy. An allowed policy must document its evidence,
// attribution and image hosts; opt-in extras require an allowed policy.
func (p ImagePolicy) Validate() error {
	var errs []error
	status, err := ParseImagePolicyStatus(string(p.Status))
	if err != nil {
		return err
	}
	for _, h := range p.AllowedHosts {
		if err := validateHostPattern(h); err != nil {
			errs = append(errs, fmt.Errorf("images.allowed_hosts: %w", err))
		}
	}
	for _, h := range p.ArticleHosts {
		if err := validateHostPattern(h); err != nil {
			errs = append(errs, fmt.Errorf("images.article_hosts: %w", err))
		}
	}
	for _, t := range p.Transformations {
		if !validImageTransforms[t] {
			errs = append(errs, fmt.Errorf("images.transformations: unsupported %q (allowed: resize, crop, format)", t))
		}
	}
	delivery, derr := ParseImageDelivery(string(p.Delivery))
	if derr != nil {
		errs = append(errs, derr)
	}
	if delivery == ImageDeliveryCopy && !p.PermitsTransform(ImageTransformResize) {
		errs = append(errs, errors.New("images.delivery copy requires the resize transformation"))
	}
	if p.Cache && delivery != ImageDeliveryCopy {
		errs = append(errs, errors.New("images.cache requires delivery copy"))
	}
	if p.PageMetadataLimit < 0 || p.PageMetadataLimit > MaxPageMetadataLimit {
		errs = append(errs, fmt.Errorf("images.page_metadata_limit must be between 0 and %d, got %d", MaxPageMetadataLimit, p.PageMetadataLimit))
	}
	if status == ImagePolicyAllowed {
		if strings.TrimSpace(p.Evidence) == "" {
			errs = append(errs, errors.New("images.status allowed requires evidence of permitted embedding or reproduction"))
		}
		if strings.TrimSpace(p.Attribution) == "" {
			errs = append(errs, errors.New("images.status allowed requires the attribution the publisher asks for"))
		}
		if len(p.AllowedHosts) == 0 {
			errs = append(errs, errors.New("images.status allowed requires allowed_hosts"))
		}
		if p.PageMetadata && len(p.ArticleHosts) == 0 {
			errs = append(errs, errors.New("images.page_metadata requires article_hosts"))
		}
	} else {
		if d := p.Delivery; d != "" && d != ImageDeliveryNone {
			errs = append(errs, fmt.Errorf("images.delivery %s requires status allowed (got %s)", d, status))
		}
		if p.DescriptionImages {
			errs = append(errs, fmt.Errorf("images.description_images requires status allowed (got %s)", status))
		}
		if p.PageMetadata {
			errs = append(errs, fmt.Errorf("images.page_metadata requires status allowed (got %s)", status))
		}
	}
	return errors.Join(errs...)
}

// validateHostPattern checks an allowed-host entry: a lowercase DNS name,
// optionally with a leading dot for a domain suffix. Schemes, paths, ports,
// wildcards and IP addresses are rejected.
func validateHostPattern(h string) error {
	name := strings.TrimPrefix(h, ".")
	switch {
	case name == "":
		return fmt.Errorf("empty host")
	case name != strings.ToLower(name):
		return fmt.Errorf("host %q must be lowercase", h)
	case net.ParseIP(name) != nil:
		return fmt.Errorf("host %q must be a DNS name, not an IP address", h)
	case !strings.Contains(name, "."):
		return fmt.Errorf("host %q must be a fully qualified domain name", h)
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return fmt.Errorf("invalid host %q", h)
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
				return fmt.Errorf("invalid host %q", h)
			}
		}
	}
	return nil
}

// HostMatches reports whether host matches one of the patterns: an exact
// host, or a ".suffix" pattern matching the domain and its subdomains.
func HostMatches(host string, patterns []string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" {
		return false
	}
	for _, p := range patterns {
		if strings.HasPrefix(p, ".") {
			if host == p[1:] || strings.HasSuffix(host, p) {
				return true
			}
			continue
		}
		if host == p {
			return true
		}
	}
	return false
}

// Reasons an image candidate is rejected. They are stable codes used in
// coverage reports.
const (
	ImageRejectInvalidURL       = "invalid_url"
	ImageRejectUnsafeScheme     = "unsafe_scheme"
	ImageRejectTooSmall         = "too_small"
	ImageRejectNotImage         = "not_image"
	ImageRejectArticleURL       = "article_url"
	ImageRejectChannelImage     = "channel_image"
	ImageRejectRepeated         = "repeated_across_items"
	ImageRejectPublisherOptOut  = "publisher_opt_out"
	ImageRejectPolicyUnknown    = "policy_unknown"
	ImageRejectPolicyDenied     = "policy_denied"
	ImageRejectHostNotAllowed   = "host_not_allowed"
	ImageRejectNotPermittedKind = "provenance_not_permitted"
)

// NormalizeImageURL validates a candidate URL and returns its normalized
// absolute form. A relative reference is resolved against base (the article
// URL) when base is set. Only absolute https URLs with a DNS host and no
// credentials are accepted; data:, javascript:, plain http (mixed content on
// the published site), IP-literal hosts and non-default ports are rejected.
// The error is one of the ImageReject* codes.
func NormalizeImageURL(raw, base string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > MaxImageURLLen {
		return "", errors.New(ImageRejectInvalidURL)
	}
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return "", errors.New(ImageRejectInvalidURL)
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New(ImageRejectInvalidURL)
	}
	if !u.IsAbs() {
		if base == "" {
			return "", errors.New(ImageRejectInvalidURL)
		}
		b, err := url.Parse(base)
		if err != nil || !b.IsAbs() {
			return "", errors.New(ImageRejectInvalidURL)
		}
		u = b.ResolveReference(u)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", errors.New(ImageRejectUnsafeScheme)
	}
	u.Scheme = "https"
	if u.User != nil || u.Opaque != "" {
		return "", errors.New(ImageRejectInvalidURL)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || net.ParseIP(host) != nil || !strings.Contains(host, ".") {
		return "", errors.New(ImageRejectInvalidURL)
	}
	if port := u.Port(); port != "" && port != "443" {
		return "", errors.New(ImageRejectInvalidURL)
	}
	u.Host = host
	u.Fragment = ""
	out := u.String()
	if len(out) > MaxImageURLLen {
		return "", errors.New(ImageRejectInvalidURL)
	}
	return out, nil
}

// ParseImageDimension parses a declared width or height. Missing, malformed
// and out-of-range values are 0 (unknown).
func ParseImageDimension(s string) int {
	s = strings.TrimSuffix(strings.TrimSpace(s), "px")
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 || n > MaxImageDimension {
		return 0
	}
	return n
}

// SanitizeImageText cleans a credit or licence value: markup stripped,
// whitespace collapsed, bounded length.
func SanitizeImageText(s string) string {
	s = strings.Join(strings.Fields(SanitizeHTML(s, MaxImageTextLen*2)), " ")
	if len(s) > MaxImageTextLen {
		cut := MaxImageTextLen
		for cut > 0 && !utf8RuneStart(s[cut]) {
			cut--
		}
		s = strings.TrimSpace(s[:cut])
	}
	return s
}

func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }

// CheckImageCandidate applies the policy-independent safety checks to a
// candidate and returns it normalized: the URL must be safe and distinct
// from the article URL, and declared dimensions must not reveal a tracking
// pixel or icon. The returned string is an ImageReject* code when rejected.
func CheckImageCandidate(c ImageCandidate) (ImageCandidate, string) {
	norm, err := NormalizeImageURL(c.URL, c.ArticleURL)
	if err != nil {
		return c, err.Error()
	}
	c.URL = norm
	if c.ArticleURL != "" && CanonicalURLEntry(norm) == CanonicalURLEntry(c.ArticleURL) {
		return c, ImageRejectArticleURL
	}
	if mt := strings.ToLower(strings.TrimSpace(c.MIMEType)); mt != "" && !strings.HasPrefix(mt, "image/") {
		return c, ImageRejectNotImage
	}
	if (c.Width > 0 && c.Width < MinImageEdge) || (c.Height > 0 && c.Height < MinImageEdge) {
		return c, ImageRejectTooSmall
	}
	c.Credit = SanitizeImageText(c.Credit)
	c.License = SanitizeImageText(c.License)
	return c, ""
}

// Admit applies the source's image policy to a safe candidate: the policy
// must be allowed, the provenance permitted and the image host listed. An
// admitted candidate carries the policy's attribution and transformations.
// The returned string is an ImageReject* code when rejected.
func (p ImagePolicy) Admit(c ImageCandidate) (ImageCandidate, string) {
	switch p.EffectiveStatus() {
	case ImagePolicyDenied:
		return c, ImageRejectPolicyDenied
	case ImagePolicyAllowed:
	default:
		return c, ImageRejectPolicyUnknown
	}
	switch {
	case c.Provenance == ImageFromDescription && !p.DescriptionImages,
		c.Provenance.FromPage() && !p.PageMetadata:
		return c, ImageRejectNotPermittedKind
	}
	u, err := url.Parse(c.URL)
	if err != nil || !HostMatches(u.Hostname(), p.AllowedHosts) {
		return c, ImageRejectHostNotAllowed
	}
	c.Attribution = strings.TrimSpace(p.Attribution)
	if len(p.Transformations) > 0 {
		c.Transformations = append([]string(nil), p.Transformations...)
	}
	return c, ""
}

// ImageCoverage counts image metadata found in one feed fetch. It is the
// evidence `ingest sources check` reports per source.
type ImageCoverage struct {
	// Items is the number of feed items examined.
	Items int
	// ItemsWithCandidates counts feed items carrying at least one safe
	// candidate in the feed itself (page lookups are counted separately).
	ItemsWithCandidates int
	// Candidates counts safe candidates before the policy is applied.
	Candidates int
	// ItemsWithEligible counts items left with at least one eligible image.
	ItemsWithEligible int
	// Eligible counts candidates admitted by the policy.
	Eligible int
	// ByProvenance counts safe candidates per provenance.
	ByProvenance map[ImageProvenance]int
	// Rejected counts rejected candidates per ImageReject* reason.
	Rejected map[string]int
	// PageRequests and PageFailures count opt-in article-page lookups.
	PageRequests int
	PageFailures int
}

// Reject records a rejected candidate.
func (c *ImageCoverage) Reject(reason string) {
	if c.Rejected == nil {
		c.Rejected = map[string]int{}
	}
	c.Rejected[reason]++
}

// Found records a safe candidate.
func (c *ImageCoverage) Found(p ImageProvenance) {
	if c.ByProvenance == nil {
		c.ByProvenance = map[ImageProvenance]int{}
	}
	c.ByProvenance[p]++
	c.Candidates++
}
