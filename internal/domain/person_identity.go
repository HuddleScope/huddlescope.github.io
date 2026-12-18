package domain

import (
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Person-name matching (issue #376): people are global identities, and the
// same person appears in text with accents ("Hénin"), initials ("A.J."),
// generational suffixes ("Jr.") or different punctuation ("Ja'Marr",
// "Ja-Marr"). Every registry alias and every mention matched against it goes
// through the same deterministic normalization below, so these variants
// resolve to one identity without a fuzzy matcher.

// personSuffixes are the generational suffixes a mention may carry or omit
// without changing identity. A suffix is only ever dropped as a fallback
// (a mention with no exact match), never folded away: "John Smith Jr" and
// "John Smith Sr" are different people, but each is the same person as the
// registry's "John Smith".
var personSuffixes = map[string]bool{"jr": true, "sr": true, "ii": true, "iii": true, "iv": true}

// normalizePersonName returns the matching key of a person name or alias:
// accents folded ("Hénin" -> "henin"), case folded, and every non-letter and
// non-digit rune removed ("A.J. Smith" and "AJ Smith" -> "ajsmith"). The key
// is used only for matching; display names are never rewritten.
func normalizePersonName(name string) string {
	return strings.Join(personNameWords(name), "")
}

// personNameWords returns the words of name: accents folded, case folded,
// and punctuation treated as a separator. It is the shared basis of
// normalizePersonName and of the suffix fallback.
func personNameWords(name string) []string {
	var words []string
	var cur strings.Builder
	for _, r := range foldPersonRunes(name) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
			continue
		}
		if cur.Len() > 0 {
			words = append(words, cur.String())
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		words = append(words, cur.String())
	}
	return words
}

// stripPersonSuffix returns the mention without a trailing generational
// suffix, folded like every matching key ("Patrick Mahomes Jr." ->
// "patrick mahomes", true). ok is false when the mention carries no suffix.
func stripPersonSuffix(name string) (string, bool) {
	words := personNameWords(name)
	if len(words) > 1 && personSuffixes[words[len(words)-1]] {
		return strings.Join(words[:len(words)-1], " "), true
	}
	return "", false
}

// foldedPersonText is text folded for mention matching (issue #376): the
// letters and digits with accents folded and case folded, every other rune
// dropped, and the mapping back to the original text. offs[k] is the byte
// offset in the original text of the rune that produced folded[k], and
// newWord[k] reports whether folded[k] starts a word (the dropped runes were
// word separators). A mention matches only from a word start to a word end,
// so "Mahomes" matches in "Patrick Mahomes touchdown" but never inside a
// longer word.
type foldedPersonText struct {
	folded  string
	offs    []int
	newWord []bool
}

// foldPersonText folds text for mention matching.
func foldPersonText(text string) foldedPersonText {
	var f foldedPersonText
	newWord := true
	for i, r := range text {
		if !isPersonWordRune(r) {
			newWord = true // separators are dropped but end words
			continue
		}
		for _, d := range foldRune(r) {
			if !unicode.IsLetter(d) && !unicode.IsDigit(d) {
				continue // the fold produced a non-word rune (e.g. ligature artifacts)
			}
			f.folded += string(d)
			f.offs = append(f.offs, i)
			f.newWord = append(f.newWord, newWord)
			newWord = false
		}
	}
	return f
}

// matchAt reports whether the folded substring [start, end) is a valid
// mention: it starts at a word start and ends at a word end (the next rune,
// if any, opens a new word).
func (f foldedPersonText) matchAt(start, end int) bool {
	if start < 0 || end > len(f.folded) || start >= end {
		return false
	}
	if start > 0 && !f.newWord[start] {
		return false // mid-word start
	}
	if end < len(f.folded) && !f.newWord[end] {
		return false // mid-word end
	}
	return true
}

// foldRuneCache memoizes foldRune; the extractor can run concurrently, so
// the cache is concurrency-safe and bounded.
var foldRuneCache sync.Map // rune -> string

// foldRune applies NFKD decomposition, drops combining marks (accents) and
// lowercases one rune. One source rune can yield several ("æ" -> "ae").
func foldRune(r rune) string {
	if f, ok := foldRuneCache.Load(r); ok {
		return f.(string)
	}
	var b strings.Builder
	for _, d := range norm.NFD.String(string(r)) {
		if unicode.In(d, unicode.Mn) {
			continue // a combining mark: the accent is gone
		}
		b.WriteRune(unicode.ToLower(d))
	}
	f := b.String()
	if f == "" {
		f = string(r)
	}
	foldRuneCache.Store(r, f)
	return f
}

// foldPersonRunes applies foldRune to every rune of s.
func foldPersonRunes(s string) string {
	var b strings.Builder
	for _, r := range s {
		b.WriteString(foldRune(r))
	}
	return b.String()
}

// isPersonWordRune reports whether r is a letter or digit (the same test
// the identity key keeps; a word rune is anything the fold preserves).
func isPersonWordRune(r rune) bool {
	if r < utf8.RuneSelf {
		return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}
