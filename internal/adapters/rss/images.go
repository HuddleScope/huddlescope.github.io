package rss

import (
	"path"
	"strings"

	"github.com/mmcdole/gofeed"
	ext "github.com/mmcdole/gofeed/extensions"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Article image extraction (issue #320 / BRAND-08).
//
// Only item-level metadata is read: Media RSS (media:content,
// media:thumbnail, media:group), RSS and Atom image enclosures and,
// counted for coverage but only eligible when the policy says so, the first
// <img> of the item description. Channel images, video/audio media and
// images repeated across most items (logos, placeholders) are ignored.
// Every candidate is checked for safety (domain.CheckImageCandidate) and
// then against the source's image policy (domain.ImagePolicy.Admit): only
// admitted candidates reach the feed entry.

// Repeated-image heuristic: an image attached to at least repeatedMinItems
// items and to half or more of the feed's items is a generic channel image
// (logo, placeholder), not an article photograph.
const repeatedMinItems = 3

// imageExtractor extracts the eligible images of one parsed feed.
type imageExtractor struct {
	sourceID string
	policy   domain.ImagePolicy
	feedType string
	channel  map[string]bool // normalized channel-level image URLs
	repeated map[string]bool // normalized URLs attached to most items
	coverage domain.ImageCoverage
}

// newImageExtractor prepares the feed-wide checks (channel images, images
// repeated across items) for feed.
func newImageExtractor(feed *gofeed.Feed, sourceID string, policy domain.ImagePolicy) *imageExtractor {
	x := &imageExtractor{
		sourceID: sourceID,
		policy:   policy,
		feedType: feed.FeedType,
		channel:  map[string]bool{},
		repeated: map[string]bool{},
	}
	if feed.Image != nil {
		x.addChannel(feed.Image.URL, feed.Link)
	}
	if media, ok := feed.Extensions["media"]; ok {
		for _, name := range []string{"thumbnail", "content"} {
			for _, e := range media[name] {
				x.addChannel(e.Attrs["url"], feed.Link)
			}
		}
	}

	counts := map[string]int{}
	titled := 0
	for _, item := range feed.Items {
		if item == nil || strings.TrimSpace(item.Title) == "" {
			continue
		}
		titled++
		seen := map[string]bool{}
		raw, _ := rawItemImages(item, x.feedType, sourceID)
		for _, c := range raw {
			if u, err := domain.NormalizeImageURL(c.URL, c.ArticleURL); err == nil && !seen[u] {
				seen[u] = true
				counts[u]++
			}
		}
	}
	for u, n := range counts {
		if n >= repeatedMinItems && 2*n >= titled {
			x.repeated[u] = true
		}
	}
	return x
}

func (x *imageExtractor) addChannel(raw, base string) {
	if u, err := domain.NormalizeImageURL(raw, base); err == nil {
		x.channel[u] = true
	}
}

// forItem returns the eligible images of one item, at most
// domain.MaxImagesPerEntry, in preference order, and records coverage.
func (x *imageExtractor) forItem(item *gofeed.Item, articleURL string) []domain.ImageCandidate {
	x.coverage.Items++
	raw, optOut := rawItemImages(item, x.feedType, x.sourceID)
	if articleURL != "" {
		for i := range raw {
			raw[i].ArticleURL = articleURL
		}
	}
	if optOut {
		for range raw {
			x.coverage.Reject(domain.ImageRejectPublisherOptOut)
		}
		return nil
	}
	var (
		eligible []domain.ImageCandidate
		seen     = map[string]bool{}
		found    bool
	)
	for _, c := range raw {
		c, reason := x.check(c)
		if reason == "" && seen[c.URL] {
			continue
		}
		if reason != "" {
			x.coverage.Reject(reason)
			continue
		}
		seen[c.URL] = true
		found = true
		x.coverage.Found(c.Provenance)
		admitted, reason := x.policy.Admit(c)
		if reason != "" {
			x.coverage.Reject(reason)
			continue
		}
		if len(eligible) < domain.MaxImagesPerEntry {
			eligible = append(eligible, admitted)
			x.coverage.Eligible++
		}
	}
	if found {
		x.coverage.ItemsWithCandidates++
	}
	if len(eligible) > 0 {
		x.coverage.ItemsWithEligible++
	}
	return eligible
}

// check applies the safety checks and the feed-wide misleading-candidate
// checks to c.
func (x *imageExtractor) check(c domain.ImageCandidate) (domain.ImageCandidate, string) {
	c, reason := domain.CheckImageCandidate(c)
	if reason != "" {
		return c, reason
	}
	switch {
	case x.channel[c.URL]:
		return c, domain.ImageRejectChannelImage
	case x.repeated[c.URL]:
		return c, domain.ImageRejectRepeated
	}
	return c, ""
}

// rawItemImages lists the image references an item carries, in preference
// order, without any check. Non-image media are returned with their media
// type so they are counted as rejected. optOut is set when the item's Media
// RSS restricts sharing.
func rawItemImages(item *gofeed.Item, feedType, sourceID string) (out []domain.ImageCandidate, optOut bool) {
	articleURL := strings.TrimSpace(item.Link)
	if articleURL == "" {
		articleURL = strings.TrimSpace(item.GUID)
	}
	base := domain.ImageCandidate{ArticleURL: articleURL, SourceID: sourceID}

	media := item.Extensions["media"]
	itemCredit := firstExtValue(media, "credit")
	itemLicense := mediaLicense(media)
	if restrictsSharing(media["restriction"]) {
		optOut = true
	}

	var contents, thumbs []ext.Extension
	contents = append(contents, media["content"]...)
	thumbs = append(thumbs, media["thumbnail"]...)
	for _, g := range media["group"] {
		if restrictsSharing(g.Children["restriction"]) {
			optOut = true
		}
		credit, license := firstExtValue(g.Children, "credit"), mediaLicense(g.Children)
		for _, c := range g.Children["content"] {
			c = withDefaultChildren(c, credit, license)
			contents = append(contents, c)
		}
		for _, t := range g.Children["thumbnail"] {
			thumbs = append(thumbs, withDefaultChildren(t, credit, license))
		}
	}

	for _, e := range contents {
		if restrictsSharing(e.Children["restriction"]) {
			optOut = true
		}
		c := base
		c.URL = e.Attrs["url"]
		c.Provenance = domain.ImageFromMediaContent
		c.Width = domain.ParseImageDimension(e.Attrs["width"])
		c.Height = domain.ParseImageDimension(e.Attrs["height"])
		c.MIMEType = mediaType(e.Attrs["medium"], e.Attrs["type"], c.URL)
		c.Credit = orString(firstExtValue(e.Children, "credit"), itemCredit)
		c.License = orString(mediaLicense(e.Children), itemLicense)
		out = append(out, c)
	}
	for _, e := range thumbs {
		c := base
		c.URL = e.Attrs["url"]
		c.Provenance = domain.ImageFromMediaThumbnail
		c.Width = domain.ParseImageDimension(e.Attrs["width"])
		c.Height = domain.ParseImageDimension(e.Attrs["height"])
		c.Credit = orString(firstExtValue(e.Children, "credit"), itemCredit)
		c.License = orString(mediaLicense(e.Children), itemLicense)
		out = append(out, c)
	}

	encProvenance := domain.ImageFromRSSEnclosure
	if feedType == "atom" {
		encProvenance = domain.ImageFromAtomEnclosure
	}
	for _, enc := range item.Enclosures {
		if enc == nil {
			continue
		}
		c := base
		c.URL = enc.URL
		c.Provenance = encProvenance
		c.MIMEType = mediaType("", enc.Type, enc.URL)
		c.Credit, c.License = itemCredit, itemLicense
		out = append(out, c)
	}

	desc := item.Description
	if strings.TrimSpace(desc) == "" {
		desc = item.Content
	}
	if c, ok := firstDescriptionImage(desc); ok {
		c.ArticleURL, c.SourceID = base.ArticleURL, base.SourceID
		c.Credit, c.License = itemCredit, itemLicense
		out = append(out, c)
	}
	return out, optOut
}

// withDefaultChildren gives a grouped media element the group's credit and
// licence when it declares none of its own.
func withDefaultChildren(e ext.Extension, credit, license string) ext.Extension {
	children := map[string][]ext.Extension{}
	for k, v := range e.Children {
		children[k] = v
	}
	if firstExtValue(children, "credit") == "" && credit != "" {
		children["credit"] = []ext.Extension{{Name: "credit", Value: credit}}
	}
	if mediaLicense(children) == "" && license != "" {
		children["license"] = []ext.Extension{{Name: "license", Value: license}}
	}
	e.Children = children
	return e
}

// mediaType returns the declared media type of a media:content element: its
// type attribute; empty for medium="image" or, when nothing is declared, for
// a URL with an image file extension; otherwise a non-image marker, so
// video, audio and unknown media are rejected.
func mediaType(medium, typ, rawURL string) string {
	medium = strings.ToLower(strings.TrimSpace(medium))
	typ = strings.ToLower(strings.TrimSpace(typ))
	switch {
	case typ != "":
		return typ
	case medium == "image":
		return ""
	case medium != "":
		return medium + "/*" // video, audio, document, executable
	case looksLikeImageURL(rawURL):
		return ""
	}
	return "application/octet-stream"
}

// imageExtensions are the file extensions of web image formats, used only
// when a media element or enclosure declares no type.
var imageExtensions = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true, ".avif": true,
}

func looksLikeImageURL(raw string) bool {
	p := raw
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	return imageExtensions[strings.ToLower(path.Ext(p))]
}

// restrictsSharing reports a Media RSS restriction that forbids sharing:
// <media:restriction type="sharing" relationship="deny"/> or an "allow"
// relationship whose value is "none".
func restrictsSharing(rs []ext.Extension) bool {
	for _, r := range rs {
		if !strings.EqualFold(strings.TrimSpace(r.Attrs["type"]), "sharing") {
			continue
		}
		rel := strings.ToLower(strings.TrimSpace(r.Attrs["relationship"]))
		if rel == "deny" || (rel == "allow" && strings.EqualFold(strings.TrimSpace(r.Value), "none")) {
			return true
		}
	}
	return false
}

// mediaLicense returns media:license (text or href) or media:copyright.
func mediaLicense(m map[string][]ext.Extension) string {
	for _, l := range m["license"] {
		if v := strings.TrimSpace(l.Value); v != "" {
			return v
		}
		if v := strings.TrimSpace(l.Attrs["href"]); v != "" {
			return v
		}
	}
	return firstExtValue(m, "copyright")
}

func firstExtValue(m map[string][]ext.Extension, name string) string {
	for _, e := range m[name] {
		if v := strings.TrimSpace(e.Value); v != "" {
			return v
		}
	}
	return ""
}

func orString(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// maxDescriptionScan bounds the description markup scanned for an image.
const maxDescriptionScan = 64 * 1024

// firstDescriptionImage returns the first <img src> of an item description,
// with its declared width and height.
func firstDescriptionImage(desc string) (domain.ImageCandidate, bool) {
	if !strings.Contains(strings.ToLower(desc), "<img") {
		return domain.ImageCandidate{}, false
	}
	if len(desc) > maxDescriptionScan {
		desc = desc[:maxDescriptionScan]
	}
	z := html.NewTokenizer(strings.NewReader(desc))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return domain.ImageCandidate{}, false
		case html.StartTagToken, html.SelfClosingTagToken:
			tok := z.Token()
			if tok.DataAtom != atom.Img {
				continue
			}
			c := domain.ImageCandidate{Provenance: domain.ImageFromDescription}
			for _, a := range tok.Attr {
				switch strings.ToLower(a.Key) {
				case "src":
					c.URL = a.Val
				case "width":
					c.Width = domain.ParseImageDimension(a.Val)
				case "height":
					c.Height = domain.ParseImageDimension(a.Val)
				}
			}
			if strings.TrimSpace(c.URL) == "" {
				continue
			}
			return c, true
		}
	}
}
