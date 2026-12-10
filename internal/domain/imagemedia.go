package domain

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Prepared article images (issue #322 / BRAND-10).
//
// A representative story image (issue #321) reaches the published site in
// one of two ways, chosen by the source's image policy:
//
//   - local: during publication the image is downloaded once, checked,
//     resized into a few responsive variants and written as content-addressed
//     files that ship inside the site-snapshot artifact and the Pages
//     artifact. Only for sources whose policy permits copying and resizing
//     (images.delivery copy).
//   - remote: the publisher's own URL is embedded unchanged (opt-in,
//     images.delivery remote).
//
// Any other image is omitted. A failed download, an invalid or oversized
// file, or an exhausted media budget omits that image only: the story is
// published exactly as it would be without one.

// Delivery values of an exported StoryImage.
const (
	StoryImageLocal  = "local"
	StoryImageRemote = "remote"
)

// Bounds of prepared variants, checked wherever a snapshot is validated.
const (
	// MaxImageVariants bounds the variants of one image.
	MaxImageVariants = 4
	// MaxVariantBytes is the hard ceiling of one variant file, whatever the
	// configured targets.
	MaxVariantBytes = 1 << 20
	// MediaDirName is the directory, relative to the site root and to the
	// snapshot archive, holding prepared variants.
	MediaDirName = "media"
)

// variantPathRe matches a content-addressed variant path: media/ followed by
// 32 lowercase hex digits of the file's SHA-256 and a raster extension.
var variantPathRe = regexp.MustCompile(`^media/[0-9a-f]{32}\.(jpg|png)$`)

// variantMIME maps a variant extension to its media type.
var variantMIME = map[string]string{"jpg": "image/jpeg", "png": "image/png"}

// ImageVariant is one prepared responsive copy of an image.
type ImageVariant struct {
	// Path is the site-relative path, media/<sha256 prefix>.<ext>. The name
	// is derived from the file content, so identical output always gets
	// the same path.
	Path     string `json:"path"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	Bytes    int64  `json:"bytes"`
	MIMEType string `json:"mimeType"`
}

// ValidVariantPath reports whether p is a content-addressed variant path.
func ValidVariantPath(p string) bool { return variantPathRe.MatchString(p) }

// VariantMIMEType returns the media type implied by a variant path.
func VariantMIMEType(p string) string {
	i := strings.LastIndexByte(p, '.')
	if i < 0 {
		return ""
	}
	return variantMIME[p[i+1:]]
}

// validateDelivery checks the delivery-specific fields of an exported image.
func (img StoryImage) validateDelivery() error {
	switch img.Delivery {
	case "", StoryImageRemote:
		if len(img.Variants) > 0 {
			return fmt.Errorf("image with delivery %q must not carry variants", img.Delivery)
		}
		return nil
	case StoryImageLocal:
	default:
		return fmt.Errorf("image has unknown delivery %q", img.Delivery)
	}
	if len(img.Variants) == 0 || len(img.Variants) > MaxImageVariants {
		return fmt.Errorf("local image must carry 1 to %d variants, got %d", MaxImageVariants, len(img.Variants))
	}
	prev := 0
	seen := map[string]bool{}
	for _, v := range img.Variants {
		switch {
		case !ValidVariantPath(v.Path):
			return fmt.Errorf("image variant path %q is not a content-addressed media path", v.Path)
		case seen[v.Path]:
			return fmt.Errorf("image variant path %q is repeated", v.Path)
		case v.MIMEType != VariantMIMEType(v.Path):
			return fmt.Errorf("image variant %s has media type %q", v.Path, v.MIMEType)
		case v.Width < MinImageEdge || v.Height < MinImageEdge || v.Width > MaxImageDimension || v.Height > MaxImageDimension:
			return fmt.Errorf("image variant %s has invalid dimensions %dx%d", v.Path, v.Width, v.Height)
		case v.Width <= prev:
			return fmt.Errorf("image variants must be ordered by increasing width")
		case v.Bytes <= 0 || v.Bytes > MaxVariantBytes:
			return fmt.Errorf("image variant %s has invalid size %d", v.Path, v.Bytes)
		}
		seen[v.Path] = true
		prev = v.Width
	}
	return nil
}

// VariantPaths returns every variant path a snapshot references, in story
// order, without duplicates.
func (s Snapshot) VariantPaths() []string {
	var out []string
	seen := map[string]bool{}
	for _, st := range s.Stories {
		if st.Image == nil {
			continue
		}
		for _, v := range st.Image.Variants {
			if !seen[v.Path] {
				seen[v.Path] = true
				out = append(out, v.Path)
			}
		}
	}
	return out
}

// ImagePrepareRequest asks for one image to be prepared under its source's
// current policy.
type ImagePrepareRequest struct {
	Image  StoryImage
	Policy ImagePolicy
}

// ImagePreparer downloads and resizes images permitted to be copied (issue
// #322). Prepare returns one result per request, in order: the image with
// delivery local and its variants, or nil when the image must be omitted.
// It never fails the publication: every problem omits the image only.
// Results are memoized per image URL for the life of the preparer, so the
// homepage and the story pages of one export get the same variants.
type ImagePreparer interface {
	Prepare(ctx context.Context, reqs []ImagePrepareRequest) []*StoryImage
	Report() MediaReport
}

// ImageVariantStore reads prepared variant bytes by their content-addressed
// path (issue #457 / SNAP-08). The media cache implements it; the JSON
// snapshot writer uses it to bundle the prepared variants into the immutable
// artifact, so publication never re-fetches or re-prepares an image.
type ImageVariantStore interface {
	ReadVariants(paths []string) (map[string][]byte, error)
}

// Reasons a copied image is omitted. Stable codes used in the media report.
const (
	MediaOmitDownload    = "download_failed"
	MediaOmitRedirect    = "redirect_refused"
	MediaOmitAddress     = "address_refused"
	MediaOmitHTTPStatus  = "http_status"
	MediaOmitContentType = "unsupported_type"
	MediaOmitTooLarge    = "too_large"
	MediaOmitPixels      = "too_many_pixels"
	MediaOmitTooSmall    = "too_small"
	MediaOmitDecode      = "invalid_image"
	MediaOmitFormat      = "format_not_permitted"
	MediaOmitTarget      = "over_size_target"
	MediaOmitBudget      = "budget_exhausted"
	MediaOmitImageLimit  = "image_limit"
	MediaOmitTimeout     = "timeout"
	MediaOmitWrite       = "write_failed"
)

// MediaReport summarizes the media work of one export: what was prepared,
// what was omitted and why, the bandwidth used and the time spent.
type MediaReport struct {
	Enabled         bool           `json:"enabled"`
	Requested       int            `json:"requested"`
	Prepared        int            `json:"prepared"`
	CacheHits       int            `json:"cache_hits"`
	Omitted         map[string]int `json:"omitted,omitempty"`
	Downloads       int            `json:"downloads"`
	DownloadedBytes int64          `json:"downloaded_bytes"`
	Variants        int            `json:"variants"`
	GeneratedBytes  int64          `json:"generated_bytes"`
	BudgetBytes     int64          `json:"budget_bytes"`
	DurationMS      int64          `json:"duration_ms"`
}

// MediaPolicy tunes image preparation (conf/media.yaml, issue #322).
type MediaPolicy struct {
	// Widths are the responsive variant widths, increasing. An image is
	// never upscaled: widths at or above the source width are skipped and
	// the source width itself is used once instead.
	Widths []int
	// ThumbnailMaxWidth separates card thumbnails (width <= it) from the
	// hero variants above it.
	ThumbnailMaxWidth int
	// ThumbnailMaxBytes and HeroMaxBytes are the per-variant size targets.
	// A variant that cannot be encoded within its target is dropped.
	ThumbnailMaxBytes int64
	HeroMaxBytes      int64
	// JPEGQualities are tried in order until a variant fits its target.
	JPEGQualities []int
	// MaxDownloadBytes bounds one downloaded file.
	MaxDownloadBytes int64
	// MaxEdge and MaxPixels bound the decoded image before any pixel is
	// decoded (decompression bombs).
	MaxEdge   int
	MaxPixels int64
	// MaxImages bounds the images prepared per export.
	MaxImages int
	// BudgetBytes bounds the total size of all variants of one export.
	BudgetBytes int64
	// Timeout bounds one image (DNS, connect, redirects, download);
	// TotalTimeout bounds all media work of one export.
	Timeout      time.Duration
	TotalTimeout time.Duration
	// Concurrency bounds simultaneous downloads.
	Concurrency int
	// MaxRedirects bounds the redirects of one download.
	MaxRedirects int
	// CacheMaxAge bounds how long a cached copy is reused.
	CacheMaxAge time.Duration
}

// DefaultMediaPolicy returns the built-in media tuning.
func DefaultMediaPolicy() MediaPolicy {
	return MediaPolicy{
		Widths:            []int{320, 640, 960},
		ThumbnailMaxWidth: 640,
		ThumbnailMaxBytes: 120 << 10,
		HeroMaxBytes:      250 << 10,
		JPEGQualities:     []int{82, 74, 66, 58, 50},
		MaxDownloadBytes:  8 << 20,
		MaxEdge:           8000,
		MaxPixels:         40_000_000,
		MaxImages:         60,
		BudgetBytes:       16 << 20,
		Timeout:           15 * time.Second,
		TotalTimeout:      3 * time.Minute,
		Concurrency:       4,
		MaxRedirects:      3,
		CacheMaxAge:       7 * 24 * time.Hour,
	}
}

// Validate checks the media policy.
func (p MediaPolicy) Validate() error {
	if len(p.Widths) == 0 || len(p.Widths) > MaxImageVariants-1 {
		return fmt.Errorf("media.widths must list 1 to %d widths", MaxImageVariants-1)
	}
	prev := 0
	for _, w := range p.Widths {
		if w <= prev || w < MinImageEdge || w > 4096 {
			return fmt.Errorf("media.widths must increase, each between %d and 4096 px", MinImageEdge)
		}
		prev = w
	}
	if len(p.JPEGQualities) == 0 {
		return fmt.Errorf("media.jpeg_qualities must not be empty")
	}
	for _, q := range p.JPEGQualities {
		if q < 30 || q > 95 {
			return fmt.Errorf("media.jpeg_qualities must be between 30 and 95, got %d", q)
		}
	}
	switch {
	case p.ThumbnailMaxWidth < MinImageEdge:
		return fmt.Errorf("media.thumbnail_max_width must be at least %d", MinImageEdge)
	case p.ThumbnailMaxBytes <= 0 || p.ThumbnailMaxBytes > MaxVariantBytes:
		return fmt.Errorf("media.thumbnail_max_bytes must be between 1 and %d", MaxVariantBytes)
	case p.HeroMaxBytes <= 0 || p.HeroMaxBytes > MaxVariantBytes:
		return fmt.Errorf("media.hero_max_bytes must be between 1 and %d", MaxVariantBytes)
	case p.MaxDownloadBytes <= 0 || p.MaxDownloadBytes > 64<<20:
		return fmt.Errorf("media.max_download_bytes must be between 1 and %d", 64<<20)
	case p.MaxEdge < MinImageEdge || p.MaxEdge > MaxImageDimension:
		return fmt.Errorf("media.max_edge must be between %d and %d", MinImageEdge, MaxImageDimension)
	case p.MaxPixels <= 0 || p.MaxPixels > 100_000_000:
		return fmt.Errorf("media.max_pixels must be between 1 and 100000000")
	case p.MaxImages <= 0 || p.MaxImages > 500:
		return fmt.Errorf("media.max_images must be between 1 and 500")
	case p.BudgetBytes <= 0 || p.BudgetBytes > 48<<20:
		return fmt.Errorf("media.budget_bytes must be between 1 and %d", 48<<20)
	case p.Timeout <= 0 || p.Timeout > time.Minute:
		return fmt.Errorf("media.timeout must be between 0 and 1m")
	case p.TotalTimeout < p.Timeout || p.TotalTimeout > 15*time.Minute:
		return fmt.Errorf("media.total_timeout must be between media.timeout and 15m")
	case p.Concurrency <= 0 || p.Concurrency > 16:
		return fmt.Errorf("media.concurrency must be between 1 and 16")
	case p.MaxRedirects < 0 || p.MaxRedirects > 5:
		return fmt.Errorf("media.max_redirects must be between 0 and 5")
	case p.CacheMaxAge < 0:
		return fmt.Errorf("media.cache_max_age must not be negative")
	}
	return nil
}

// TargetBytes returns the size target of a variant of width w.
func (p MediaPolicy) TargetBytes(w int) int64 {
	if w <= p.ThumbnailMaxWidth {
		return p.ThumbnailMaxBytes
	}
	return p.HeroMaxBytes
}

// ImageDeliveryViolation is a published image that its source's current
// policy no longer permits.
type ImageDeliveryViolation struct {
	StoryID  string
	SourceID string
	Delivery string
}

// ImageDeliveryViolations lists the snapshot images that the current source
// policies do not permit (issue #322): a local copy needs delivery copy, an
// embedded image delivery remote. It is how an older artifact is checked
// before it is restored, so revoking a permission also covers recovery.
// Images without a delivery (snapshots older than #322) are never shown and
// are not violations.
func ImageDeliveryViolations(s Snapshot, lookup ImagePolicyLookup) []ImageDeliveryViolation {
	var out []ImageDeliveryViolation
	for _, st := range s.Stories {
		img := st.Image
		if img == nil || img.Delivery == "" {
			continue
		}
		want := ImageDeliveryRemote
		if img.Delivery == StoryImageLocal {
			want = ImageDeliveryCopy
		}
		p, ok := lookup(img.SourceID)
		if ok && p.EffectiveDelivery() == want {
			continue
		}
		out = append(out, ImageDeliveryViolation{StoryID: st.ID, SourceID: img.SourceID, Delivery: img.Delivery})
	}
	return out
}
