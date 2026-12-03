package domain

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// Editorial content types (issue #131, UI-02). Official team feeds and
// national outlets publish routine formats (open threads and chats,
// mailbags, sportsbook promo codes, shop promotions, podcast and photo
// posts, viewing guides, daily digests) next to real football news. With the
// same freshness and coverage they used to score like news and could take
// the lead slot. A content type is a named format recognised from the
// headline and the URL path, with a score multiplier: below 1 demotes the
// format, above 1 prefers breaking football news (roster moves, injuries,
// personnel decisions).
//
// The rules are data: they live in the content_types section of
// conf/scoring.yaml, never in code, and no rule may name a team or a source,
// so every team's and every outlet's posts are judged alike. The classifier
// reads only the article metadata, with no clock, network or randomness, so
// identical input yields identical output.

// ContentTypeRule is one configured content type (conf/scoring.yaml).
type ContentTypeRule struct {
	// Name is the stable code exported in snapshots ([a-z][a-z0-9_]*).
	Name string
	// Multiplier scales the story's score, in (0, MaxContentMultiplier]:
	// below 1 demotes the format, above 1 prefers it.
	Multiplier float64
	// TitlePhrases are whole-word phrases matched in the normalized
	// headline ("promo code" matches "Use FanDuel promo code ...", never
	// "promote").
	TitlePhrases []string
	// URLSegments are whole path segments of the article URL ("podcasts"
	// matches https://example.com/podcasts/episode-12).
	URLSegments []string
}

// MaxContentMultiplier bounds a content type boost: a preferred format can
// lift a story, never let it leapfrog any amount of coverage.
const MaxContentMultiplier = 1.5

var contentTypeName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// ContentMatch is the content type of an article or a story. The zero value
// (Type "") is ordinary content with multiplier 1.
type ContentMatch struct {
	Type       string
	Multiplier float64
	// Cue is the phrase or URL segment ("url:/podcasts/") that matched.
	Cue string
}

// multiplier returns the match's multiplier, 1 for ordinary content.
func (m ContentMatch) multiplier() float64 {
	if m.Type == "" {
		return 1
	}
	return m.Multiplier
}

type contentType struct {
	name     string
	mult     float64
	phrases  [][]string
	segments []string
}

// ContentClassifier recognises configured content types. A nil classifier
// classifies everything as ordinary content.
type ContentClassifier struct {
	types []contentType // sorted by name
}

// NewContentClassifier validates and compiles the rules. A cue may belong to
// one type only, so a headline never depends on rule order. No rules yields
// a nil classifier.
func NewContentClassifier(rules []ContentTypeRule) (*ContentClassifier, error) {
	if len(rules) == 0 {
		return nil, nil
	}
	c := &ContentClassifier{}
	names := map[string]bool{}
	owner := map[string]string{}
	for _, r := range rules {
		if !contentTypeName.MatchString(r.Name) {
			return nil, fmt.Errorf("content type %q: name must match %s", r.Name, contentTypeName)
		}
		if names[r.Name] {
			return nil, fmt.Errorf("content type %q is defined twice", r.Name)
		}
		names[r.Name] = true
		if !(r.Multiplier > 0 && r.Multiplier <= MaxContentMultiplier) {
			return nil, fmt.Errorf("content type %q: multiplier must be in (0,%g]", r.Name, MaxContentMultiplier)
		}
		if len(r.TitlePhrases) == 0 && len(r.URLSegments) == 0 {
			return nil, fmt.Errorf("content type %q needs title_phrases or url_segments", r.Name)
		}
		ct := contentType{name: r.Name, mult: r.Multiplier}
		claim := func(cue string) error {
			if o, ok := owner[cue]; ok {
				return fmt.Errorf("content type %q: cue %q already belongs to %q", r.Name, cue, o)
			}
			owner[cue] = r.Name
			return nil
		}
		for _, p := range r.TitlePhrases {
			n := NormalizeRelevanceText(p)
			if n == "" {
				return nil, fmt.Errorf("content type %q: empty title phrase %q", r.Name, p)
			}
			if err := claim(n); err != nil {
				return nil, err
			}
			ct.phrases = append(ct.phrases, strings.Fields(n))
		}
		for _, s := range r.URLSegments {
			n := strings.ToLower(strings.TrimSpace(s))
			if n == "" || strings.Contains(n, "/") || n != s {
				return nil, fmt.Errorf("content type %q: url segment %q must be one lower-case path segment", r.Name, s)
			}
			if err := claim("url:" + n); err != nil {
				return nil, err
			}
			ct.segments = append(ct.segments, n)
		}
		sortPhrases(ct.phrases)
		sort.Strings(ct.segments)
		c.types = append(c.types, ct)
	}
	sort.Slice(c.types, func(i, j int) bool { return c.types[i].name < c.types[j].name })
	return c, nil
}

// Types returns the configured type names in sorted order.
func (c *ContentClassifier) Types() []string {
	if c == nil {
		return nil
	}
	out := make([]string, len(c.types))
	for i, t := range c.types {
		out[i] = t.name
	}
	return out
}

// ClassifyArticle returns the article's content type from its headline and
// URL path. When several types match, a demotion wins over a boost (a
// mailbag asking about a signing is still a mailbag), the strongest
// demotion or boost wins among them, and ties go to the type name.
func (c *ContentClassifier) ClassifyArticle(a Article) ContentMatch {
	if c == nil {
		return ContentMatch{}
	}
	title := a.Title
	if strings.TrimSpace(title) == "" {
		title = a.DisplayTitle
	}
	tokens := strings.Fields(NormalizeRelevanceText(title))
	segments := urlSegments(a.URL)

	var best ContentMatch
	for _, t := range c.types {
		cue := ""
		if p := findPhrase(tokens, t.phrases); p != "" {
			cue = p
		} else if s := firstSegment(segments, t.segments); s != "" {
			cue = "url:/" + s + "/"
		}
		if cue == "" {
			continue
		}
		m := ContentMatch{Type: t.name, Multiplier: t.mult, Cue: cue}
		if best.Type == "" || contentPrecedes(m, best) {
			best = m
		}
	}
	return best
}

// contentPrecedes orders matched types of one article: demotions first
// (lowest multiplier first), then boosts (highest first), then by name.
func contentPrecedes(a, b ContentMatch) bool {
	ad, bd := a.Multiplier < 1, b.Multiplier < 1
	if ad != bd {
		return ad
	}
	if a.Multiplier != b.Multiplier {
		if ad {
			return a.Multiplier < b.Multiplier
		}
		return a.Multiplier > b.Multiplier
	}
	return a.Type < b.Type
}

// ResolveGroup returns a story's content type: the type of its most
// newsworthy article (highest multiplier, ordinary content counting 1). A
// story is demoted only when every article is a demoted format, so a promo
// post clustered with real news never drags the news down; it is boosted
// when any article is breaking news. Ties prefer ordinary content, then the
// type name, so the result does not depend on article order.
func (c *ContentClassifier) ResolveGroup(articles []Article) ContentMatch {
	if c == nil || len(articles) == 0 {
		return ContentMatch{}
	}
	var best ContentMatch
	for i, a := range articles {
		m := c.ClassifyArticle(a)
		if i == 0 {
			best = m
			continue
		}
		bm, mm := best.multiplier(), m.multiplier()
		switch {
		case mm > bm:
			best = m
		case mm == bm && m.Type < best.Type:
			best = m
		case mm == bm && m.Type == best.Type && m.Cue < best.Cue:
			best = m
		}
	}
	return best
}

// urlSegments returns the lower-case path segments of a URL.
func urlSegments(raw string) []string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Path == "" {
		return nil
	}
	var out []string
	for _, s := range strings.Split(strings.ToLower(u.Path), "/") {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func firstSegment(segments, want []string) string {
	for _, w := range want {
		for _, s := range segments {
			if s == w {
				return w
			}
		}
	}
	return ""
}
