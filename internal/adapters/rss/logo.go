package rss

import (
	"bytes"
	"time"

	"github.com/mmcdole/gofeed"
	"github.com/mmcdole/gofeed/atom"
	"github.com/mmcdole/gofeed/rss"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Publisher logos (issue #407 / UX-06).
//
// Only feed-level identity elements are read: the RSS <channel><image> and
// the Atom <feed><logo> / <feed><icon>. gofeed's universal Feed.Image is not
// used on purpose: for RSS it falls back to the iTunes artwork, the first
// channel <media:content> and even the first <img> of the channel
// description, none of which is a declared publisher logo. Items,
// enclosures and article pages are never read here, and no request is made.

// feedLogoCandidates parses the already-fetched body with the format-specific
// parser and returns its feed-level logo references in document order. JSON
// feeds and unparseable bodies yield none.
func feedLogoCandidates(body []byte) []domain.LogoCandidate {
	switch gofeed.DetectFeedType(bytes.NewReader(body)) {
	case gofeed.FeedTypeRSS:
		f, err := (&rss.Parser{}).Parse(bytes.NewReader(body))
		if err != nil || f == nil || f.Image == nil {
			return nil
		}
		return []domain.LogoCandidate{{
			URL:        f.Image.URL,
			Provenance: domain.LogoFromRSSImage,
			Width:      f.Image.Width,
			Height:     f.Image.Height,
		}}
	case gofeed.FeedTypeAtom:
		f, err := (&atom.Parser{}).Parse(bytes.NewReader(body))
		if err != nil || f == nil {
			return nil
		}
		var out []domain.LogoCandidate
		if f.Logo != "" {
			out = append(out, domain.LogoCandidate{URL: f.Logo, Provenance: domain.LogoFromAtomLogo})
		}
		if f.Icon != "" {
			out = append(out, domain.LogoCandidate{URL: f.Icon, Provenance: domain.LogoFromAtomIcon})
		}
		return out
	}
	return nil
}

// feedLogoReport selects the publisher logo of a parsed feed under the
// source's logo policy. finalURL is the URL that answered after redirects,
// against which relative references are resolved.
func feedLogoReport(body []byte, finalURL string, policy domain.LogoPolicy, at time.Time) domain.LogoReport {
	return domain.SelectPublisherLogo(feedLogoCandidates(body), finalURL, policy, at)
}
