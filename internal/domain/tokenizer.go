package domain

import (
	"strings"
	"unicode"
)

// TitleTokenizer tokenizes titles and summaries for clustering (issue #268).
// Unlike TokenizeTitle, its stopword list comes from configuration
// (conf/clustering.yaml) and it can apply a light, deterministic stemmer so
// inflections of the same word ("suspends", "suspended") compare equal.
type TitleTokenizer struct {
	stopwords map[string]bool
	stem      bool
}

// NewTitleTokenizer builds a tokenizer from a stopword list and a stemming
// switch. Stopwords are matched case-insensitively against the unstemmed
// token.
func NewTitleTokenizer(stopwords []string, stem bool) *TitleTokenizer {
	set := make(map[string]bool, len(stopwords))
	for _, w := range stopwords {
		if w = strings.ToLower(strings.TrimSpace(w)); w != "" {
			set[w] = true
		}
	}
	return &TitleTokenizer{stopwords: set, stem: stem}
}

// Tokenize lowercases text, splits it on anything that is not a letter or a
// digit, drops stopwords and, when enabled, stems each token. Apostrophes
// (straight or curly) join instead of splitting, so possessives stay one
// token ("rams'" -> "rams", "nacua's" -> "nacuas") and are then stemmed like
// any plural.
func (t *TitleTokenizer) Tokenize(text string) []string {
	if text == "" {
		return []string{}
	}
	var tokens []string
	var cur []rune
	flush := func() {
		if len(cur) == 0 {
			return
		}
		tok := string(cur)
		cur = cur[:0]
		if t.stopwords[tok] {
			return
		}
		if t.stem {
			tok = lightStem(tok)
		}
		if tok != "" {
			tokens = append(tokens, tok)
		}
	}
	for _, r := range strings.ToLower(text) {
		switch {
		case unicode.IsLetter(r) || unicode.IsNumber(r):
			cur = append(cur, r)
		case r == '\'' || r == '’' || r == '‘':
			// join: possessives and contractions stay one token
		default:
			flush()
		}
	}
	flush()
	return tokens
}

// lightStem strips common English inflections. It is intentionally tiny and
// rule-based (no dictionary) so it is deterministic and cheap; it only needs
// to map inflections of one word to the same key, not to produce real words.
//
//	injuries -> injury, passes -> pass, chiefs -> chief, suspended -> suspend,
//	suspending -> suspend, release/releases/released -> releas
func lightStem(w string) string {
	if len([]rune(w)) <= 3 {
		return w
	}
	switch {
	case strings.HasSuffix(w, "ies") && len(w) > 4:
		w = w[:len(w)-3] + "y"
	case strings.HasSuffix(w, "sses"), strings.HasSuffix(w, "shes"), strings.HasSuffix(w, "ches"), strings.HasSuffix(w, "xes"):
		w = w[:len(w)-2]
	case strings.HasSuffix(w, "ss"), strings.HasSuffix(w, "us"), strings.HasSuffix(w, "is"):
		// class, status, analysis: not plurals
	case strings.HasSuffix(w, "s"):
		w = w[:len(w)-1]
	}
	switch {
	case strings.HasSuffix(w, "ing") && len(w) > 5:
		w = w[:len(w)-3]
	case strings.HasSuffix(w, "ed") && len(w) > 4:
		w = w[:len(w)-2]
	}
	if strings.HasSuffix(w, "e") && len(w) > 4 {
		w = w[:len(w)-1]
	}
	return w
}
