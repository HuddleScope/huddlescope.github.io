package domain

import (
	"html"
	"net/url"
	"strings"
	"unicode"
)

// HeadlineConfig tunes how export-time headlines are cleaned (issue #148).
// It is loaded from the headlines section of conf/entities.yaml; nothing here
// is a vocabulary baked into code.
type HeadlineConfig struct {
	// Acronyms keep their configured spelling whenever a headline is re-cased
	// (e.g. "NFL", "QB", "TD"). Matching is case-insensitive.
	Acronyms []string
	// SmallWords stay lowercase inside a re-cased headline unless they start
	// it or follow a colon (e.g. "a", "of", "the").
	SmallWords []string
}

// HeadlineCaser cleans headlines for display: it decodes HTML entities left by
// feeds ("NFL&#39;s" -> "NFL's"), collapses whitespace and, only when a
// headline is entirely lowercase or entirely uppercase, rewrites it in title
// case. Mixed-case headlines keep their published casing exactly, so the
// wording and meaning of a headline are never changed. A nil *HeadlineCaser
// still decodes entities and collapses whitespace.
type HeadlineCaser struct {
	acronyms   map[string]string
	smallWords map[string]bool
}

// minRecaseLetters is the minimum number of letters a headline needs before
// its casing is considered unreliable; very short titles ("NFL", "QB")
// are left alone.
const minRecaseLetters = 8

// NewHeadlineCaser builds a caser from the configured acronyms and small
// words. Team abbreviations are deliberately not added: several are common
// English words ("TEN", "WAS", "NO", "CAR"), and team names themselves come
// out right in title case.
func NewHeadlineCaser(cfg HeadlineConfig) *HeadlineCaser {
	c := &HeadlineCaser{acronyms: map[string]string{}, smallWords: map[string]bool{}}
	add := func(word string) {
		if w := strings.TrimSpace(word); w != "" {
			c.acronyms[strings.ToLower(w)] = w
		}
	}
	for _, a := range cfg.Acronyms {
		add(a)
	}
	for _, w := range cfg.SmallWords {
		if w = strings.ToLower(strings.TrimSpace(w)); w != "" {
			c.smallWords[w] = true
		}
	}
	return c
}

// Clean returns the display form of a headline (see HeadlineCaser).
func (c *HeadlineCaser) Clean(title string) string {
	s := DisplayNormalizeTitle(html.UnescapeString(title))
	if c == nil || !uniformCase(s) {
		return s
	}
	return c.recase(s)
}

// uniformCase reports whether s has enough letters and all of them share one
// case (all lowercase or all uppercase).
func uniformCase(s string) bool {
	letters, upper, lower := 0, 0, 0
	for _, r := range s {
		if !unicode.IsLetter(r) {
			continue
		}
		letters++
		switch {
		case unicode.IsUpper(r):
			upper++
		case unicode.IsLower(r):
			lower++
		}
	}
	return letters >= minRecaseLetters && (upper == 0 || lower == 0)
}

// recase rewrites a uniformly cased headline in title case.
func (c *HeadlineCaser) recase(s string) string {
	words := strings.Fields(s)
	sentenceStart := true
	for i, w := range words {
		words[i] = c.recaseToken(w, sentenceStart)
		sentenceStart = strings.HasSuffix(w, ":") || strings.HasSuffix(w, "?") ||
			strings.HasSuffix(w, "!") || w == "-" || w == "—" || w == "–"
	}
	return strings.Join(words, " ")
}

// recaseToken re-cases one whitespace-separated token, keeping surrounding
// punctuation and treating hyphen/slash-joined parts separately.
func (c *HeadlineCaser) recaseToken(tok string, first bool) string {
	var b strings.Builder
	part := []rune{}
	flush := func() {
		if len(part) > 0 {
			b.WriteString(c.recaseWord(string(part), first))
			first = false
			part = part[:0]
		}
	}
	for _, r := range tok {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '\'' || r == '’' || r == '.' || r == '&' {
			part = append(part, r)
			continue
		}
		flush()
		b.WriteRune(r)
	}
	flush()
	return b.String()
}

// recaseWord re-cases a single word: configured acronyms keep their
// spelling, small words stay lowercase mid-title, everything else gets an
// initial capital (digits first, as in "49ers", are left untouched).
func (c *HeadlineCaser) recaseWord(word string, first bool) string {
	lower := strings.ToLower(word)
	core := strings.TrimRight(lower, ".")
	if a, ok := c.acronyms[core]; ok {
		return a + lower[len(core):]
	}
	// Possessives and contractions of acronyms: "nfl's" -> "NFL's".
	for _, apos := range []string{"'", "’"} {
		if i := strings.Index(core, apos); i > 0 {
			if a, ok := c.acronyms[core[:i]]; ok {
				return a + lower[i:]
			}
		}
	}
	if !first && c.smallWords[core] {
		return lower
	}
	runes := []rune(lower)
	for i, r := range runes {
		if r == '\'' || r == '’' {
			continue // leading quote: capitalise the letter after it
		}
		if unicode.IsLetter(r) {
			runes[i] = unicode.ToUpper(r)
		}
		break
	}
	// Initials: "j.j." -> "J.J.".
	for i := 1; i < len(runes); i++ {
		if runes[i-1] == '.' && unicode.IsLetter(runes[i]) {
			runes[i] = unicode.ToUpper(runes[i])
		}
	}
	return string(runes)
}

// PublisherDisplayName returns the reader-facing publisher label for an
// article (issue #148): the publication name from the source registry
// (conf/sources.yaml) when the source is configured, otherwise the article's
// host name ("raiders.com"), so an internal feed slug such as "official-lv"
// is never shown. The slug is only returned when nothing better exists.
func PublisherDisplayName(resolver SourceNameResolver, sourceID, articleURL string) string {
	name := ""
	if resolver != nil {
		name = strings.TrimSpace(resolver.Resolve(sourceID))
	}
	if name != "" && NormalizeSourceID(name) != NormalizeSourceID(sourceID) {
		return name
	}
	if host := articleHost(articleURL); host != "" {
		return host
	}
	if name != "" {
		return name
	}
	return sourceID
}

// articleHost returns the lowercase host of rawURL without a "www." prefix.
func articleHost(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}
