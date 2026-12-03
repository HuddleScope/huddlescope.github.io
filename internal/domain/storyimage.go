package domain

import (
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
)

// Story images (issue #321 / BRAND-09).
//
// The images BRAND-08 admits for a feed entry are stored with that entry's
// story row as bounded metadata (URL, credit, licence, declared size,
// provenance, policy attribution), never as image bytes. At export every
// stored image is checked again against the current policy of the source it
// came from, so a revoked permission or a removed host takes effect without a
// backfill. One representative image per story group is then selected
// deterministically from the group's own articles.
//
// Images never influence admission, clustering or scoring: they are attached
// after those decisions and read by nothing that makes them. A story without
// an eligible image is published exactly as before, without a placeholder.

// Thresholds for a "suitable" representative image. A smaller declared size
// (a feed thumbnail) is only used when no suitable image exists; an unknown
// size counts as suitable.
const (
	MinStoryImageWidth  = 320
	MinStoryImageHeight = 160
)

// imageProvenanceRank orders provenances from most to least preferred:
// images the publisher attached in the feed itself before article-page
// metadata.
var imageProvenanceRank = map[ImageProvenance]int{
	ImageFromMediaContent:   0,
	ImageFromRSSEnclosure:   1,
	ImageFromAtomEnclosure:  2,
	ImageFromMediaThumbnail: 3,
	ImageFromDescription:    4,
	ImageFromOpenGraph:      5,
	ImageFromTwitterCard:    6,
}

// KnownImageProvenance reports whether p is one of the defined provenances.
func KnownImageProvenance(p ImageProvenance) bool {
	_, ok := imageProvenanceRank[p]
	return ok
}

// SanitizeStoredImages bounds an article's image list for storage: every
// candidate passes the policy-independent safety checks again, text and
// transformations are bounded, duplicates (same URL) are dropped and at most
// MaxImagesPerEntry are kept, in their original preference order. Invalid
// entries are dropped, never replaced. A nil or empty result means "no
// image".
func SanitizeStoredImages(images []ImageCandidate) []ImageCandidate {
	if len(images) == 0 {
		return nil
	}
	out := make([]ImageCandidate, 0, len(images))
	seen := make(map[string]bool, len(images))
	for _, c := range images {
		if len(out) == MaxImagesPerEntry {
			break
		}
		c, reason := CheckImageCandidate(c)
		if reason != "" || seen[c.URL] || !KnownImageProvenance(c.Provenance) {
			continue
		}
		if c.Width > MaxImageDimension {
			c.Width = 0
		}
		if c.Height > MaxImageDimension {
			c.Height = 0
		}
		c.SourceID = NormalizeSourceID(c.SourceID)
		c.MIMEType = boundText(strings.ToLower(strings.TrimSpace(c.MIMEType)), 64)
		c.Attribution = SanitizeImageText(c.Attribution)
		c.Transformations = validTransformations(c.Transformations)
		seen[c.URL] = true
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func validTransformations(ts []string) []string {
	var out []string
	for _, t := range ts {
		if validImageTransforms[t] && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

func boundText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return ""
}

// ImagesEqual reports whether two stored image lists are identical. nil and
// empty are equal.
func ImagesEqual(a, b []ImageCandidate) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return reflect.DeepEqual(a, b)
}

// MergeStoredImages returns the images to store for a story given the stored
// ones and the incoming copy. Incoming images replace the stored ones. An
// incoming copy without images replaces them only when it is authoritative
// (ImagesAuthoritative: the source's policy no longer allows images, so
// stored metadata must go); otherwise the stored images are kept, so a
// transient miss (an article-page lookup that failed, a feed that briefly
// omitted its media element) does not erase valid metadata. Export re-checks
// every kept image against the current policy anyway.
func MergeStoredImages(stored []ImageCandidate, incoming Story) []ImageCandidate {
	if len(incoming.Images) > 0 || incoming.ImagesAuthoritative {
		return SanitizeStoredImages(incoming.Images)
	}
	return SanitizeStoredImages(stored)
}

// ImagePolicyLookup returns the current image policy of a source, and false
// when the source is not configured.
type ImagePolicyLookup func(sourceID string) (ImagePolicy, bool)

// EligibleArticleImages re-admits an article's stored images under the
// current source policies (issue #321). An image is kept only when
//   - it still passes the safety checks,
//   - it belongs to this article: same source and, when recorded, the same
//     canonical article URL, so an image can never move to another story,
//   - its source is configured and its policy still admits it (status
//     allowed, provenance permitted, host listed).
//
// Attribution and transformations are refreshed from the current policy.
func EligibleArticleImages(images []ImageCandidate, articleSourceID, articleURL string, lookup ImagePolicyLookup) []ImageCandidate {
	if len(images) == 0 || lookup == nil {
		return nil
	}
	src := NormalizeSourceID(articleSourceID)
	canonical := CanonicalURLEntry(articleURL)
	var out []ImageCandidate
	for _, c := range SanitizeStoredImages(images) {
		if c.SourceID != "" && c.SourceID != src {
			continue
		}
		if c.ArticleURL != "" && CanonicalURLEntry(c.ArticleURL) != canonical {
			continue
		}
		policy, ok := lookup(src)
		if !ok {
			continue
		}
		admitted, reason := policy.Admit(c)
		if reason != "" {
			continue
		}
		admitted.SourceID = src
		admitted.Transformations = validTransformations(policy.Transformations)
		out = append(out, admitted)
	}
	return out
}

// StoryImage is the representative image of a story as exported to the
// homepage data and story pages (issue #321). It keeps the provenance the
// site needs to credit the image and link to the article it came from, even
// when the story headline links to another publisher.
type StoryImage struct {
	URL    string `json:"url"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
	// Credit and License are the photographer/agency credit and licence the
	// feed declared, when it did.
	Credit  string `json:"credit,omitempty"`
	License string `json:"license,omitempty"`
	// Attribution is the credit the publisher's image policy requires.
	Attribution string `json:"attribution"`
	// Transformations the publisher permits (resize, crop, format). Empty:
	// embed unchanged.
	Transformations []string `json:"transformations,omitempty"`
	// SourceID, SourceName and ArticleURL identify the publisher and the
	// article the image belongs to.
	SourceID   string          `json:"sourceId"`
	SourceName string          `json:"sourceName"`
	ArticleURL string          `json:"articleUrl"`
	Provenance ImageProvenance `json:"provenance"`
	// Delivery is how the site may show the image (issue #322): "local"
	// (the responsive Variants copied into the site) or "remote" (the
	// publisher's URL, embedded with the publisher's permission). Empty only
	// in snapshots produced before #322; such an image is never shown.
	Delivery string `json:"delivery,omitempty"`
	// Variants are the prepared responsive copies, smallest first. Only
	// with delivery local.
	Variants []ImageVariant `json:"variants,omitempty"`
}

// Validate checks an exported image. An invalid image is dropped by the
// export, never published, and never blocks its story.
func (img StoryImage) Validate() error {
	norm, err := NormalizeImageURL(img.URL, "")
	if err != nil || norm != img.URL {
		return fmt.Errorf("image url %q is not a normalized https URL", img.URL)
	}
	if strings.TrimSpace(img.ArticleURL) == "" || len(img.ArticleURL) > MaxImageURLLen {
		return fmt.Errorf("image has no article URL")
	}
	if CanonicalURLEntry(img.URL) == CanonicalURLEntry(img.ArticleURL) {
		return fmt.Errorf("image url equals its article URL")
	}
	if strings.TrimSpace(img.SourceID) == "" || strings.TrimSpace(img.SourceName) == "" {
		return fmt.Errorf("image has no source")
	}
	if strings.TrimSpace(img.Attribution) == "" {
		return fmt.Errorf("image has no attribution")
	}
	for _, s := range []string{img.Credit, img.License, img.Attribution, img.SourceName} {
		if len(s) > MaxImageTextLen {
			return fmt.Errorf("image text exceeds %d bytes", MaxImageTextLen)
		}
	}
	if img.Width < 0 || img.Width > MaxImageDimension || img.Height < 0 || img.Height > MaxImageDimension {
		return fmt.Errorf("image has invalid dimensions %dx%d", img.Width, img.Height)
	}
	if !KnownImageProvenance(img.Provenance) {
		return fmt.Errorf("image has unknown provenance %q", img.Provenance)
	}
	for _, t := range img.Transformations {
		if !validImageTransforms[t] {
			return fmt.Errorf("image has unsupported transformation %q", t)
		}
	}
	return img.validateDelivery()
}

// imageChoice is one eligible image of a group with its ranking keys.
type imageChoice struct {
	image    ImageCandidate
	article  Article
	suitable bool
	headline bool
	rank     int
	area     int
	priority int
}

// SelectStoryImage selects at most one representative image for a story
// group from its own articles' (already eligible) images. The order is total,
// so the choice does not depend on article order:
//  1. suitable size (declared size at least MinStoryImageWidth x
//     MinStoryImageHeight, or unknown) before thumbnails;
//  2. an image of the headline article before the others;
//  3. provenance (feed media before enclosures, thumbnails, description
//     images and article-page metadata);
//  4. larger declared area;
//  5. configured source priority (lower first; priority may be nil);
//  6. article ID, then image URL.
//
// The second result is false when no article has an eligible image.
func SelectStoryImage(g StoryGroup, priority func(sourceID string) int) (ImageCandidate, Article, bool) {
	choices := rankedImages(g, priority)
	if len(choices) == 0 {
		return ImageCandidate{}, Article{}, false
	}
	return choices[0].image, choices[0].article, true
}

// rankedImages lists the group's images in SelectStoryImage order.
func rankedImages(g StoryGroup, priority func(sourceID string) int) []imageChoice {
	var choices []imageChoice
	for _, a := range g.Articles {
		headline := g.Headline != "" && a.Title == g.Headline
		for _, c := range a.Images {
			p := 0
			if priority != nil {
				p = priority(NormalizeSourceID(a.SourceID))
			}
			choices = append(choices, imageChoice{
				image:    c,
				article:  a,
				suitable: (c.Width == 0 || c.Width >= MinStoryImageWidth) && (c.Height == 0 || c.Height >= MinStoryImageHeight),
				headline: headline,
				rank:     imageProvenanceRank[c.Provenance],
				area:     c.Width * c.Height,
				priority: p,
			})
		}
	}
	sort.SliceStable(choices, func(i, j int) bool {
		a, b := choices[i], choices[j]
		switch {
		case a.suitable != b.suitable:
			return a.suitable
		case a.headline != b.headline:
			return a.headline
		case a.rank != b.rank:
			return a.rank < b.rank
		case a.area != b.area:
			return a.area > b.area
		case a.priority != b.priority:
			return a.priority < b.priority
		case a.article.ID != b.article.ID:
			return a.article.ID < b.article.ID
		}
		return a.image.URL < b.image.URL
	})
	return choices
}

// NewStoryImage builds the exported image from a selected candidate and the
// article it belongs to.
func NewStoryImage(c ImageCandidate, a Article, resolver SourceNameResolver) StoryImage {
	return StoryImage{
		URL:             c.URL,
		Width:           c.Width,
		Height:          c.Height,
		Credit:          c.Credit,
		License:         c.License,
		Attribution:     c.Attribution,
		Transformations: append([]string(nil), c.Transformations...),
		SourceID:        NormalizeSourceID(a.SourceID),
		SourceName:      PublisherDisplayName(resolver, a.SourceID, a.URL),
		ArticleURL:      a.URL,
		Provenance:      c.Provenance,
	}
}

// RepresentativeImage returns the exported image of a group: the first image
// in SelectStoryImage order that passes StoryImage.Validate. Nil means the
// story has no eligible image and is published without one.
func RepresentativeImage(g StoryGroup, resolver SourceNameResolver, priority func(sourceID string) int) *StoryImage {
	for _, ch := range rankedImages(g, priority) {
		img := NewStoryImage(ch.image, ch.article, resolver)
		if img.Validate() == nil {
			return &img
		}
	}
	return nil
}
