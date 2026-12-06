package domain

import (
	"fmt"
	"html"
	"net/url"
	"sort"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Issue #177 (FEEDS-10): deterministic NFL relevance gate for mixed-sport
// feeds. The classifier works only on feed metadata (title, short summary,
// feed categories and the URL path) and a versioned ruleset loaded from
// conf/nfl_relevance.yaml plus the team names of conf/teams.yaml. It never
// fetches article bodies and uses no model, network call, clock or randomness:
// identical input and ruleset always yield byte-identical results.

// RelevanceDecision is the outcome of the NFL relevance gate.
type RelevanceDecision string

const (
	// RelevanceAcceptNFL admits the entry into the NFL catalogue.
	RelevanceAcceptNFL RelevanceDecision = "accept_nfl"
	// RelevanceRejectNonNFL drops the entry as not NFL news.
	RelevanceRejectNonNFL RelevanceDecision = "reject_non_nfl"
	// RelevanceAmbiguous withholds the entry: the evidence is weak or
	// conflicting. Ambiguous entries are never published.
	RelevanceAmbiguous RelevanceDecision = "ambiguous"
)

// Stable reason codes. Evidence codes say what was found; outcome codes say
// why the decision was taken. They are part of the public diagnostics
// contract: never rename one, add a new code instead.
const (
	ReasonURLNFLSection     = "url_nfl_section"
	ReasonURLNonNFLSection  = "url_non_nfl_section"
	ReasonTagNFL            = "tag_nfl"
	ReasonTagNonNFL         = "tag_non_nfl"
	ReasonTextNFLTerm       = "text_nfl_term"
	ReasonTextNFLTeam       = "text_nfl_team"
	ReasonTextNonNFLTerm    = "text_non_nfl_term"
	ReasonWeakTeamName      = "weak_team_name"
	ReasonWeakFootballTerm  = "weak_football_term"
	ReasonURLSectionDecides = "url_section_decides"
	ReasonConflicting       = "conflicting_evidence"
	ReasonExplicitNFL       = "explicit_nfl_evidence"
	ReasonExplicitNonNFL    = "explicit_non_nfl_evidence"
	ReasonWeakOnly          = "weak_evidence_only"
	ReasonNoNFLEvidence     = "no_nfl_evidence"
	ReasonEmptyInput        = "empty_input"

	// Issue #335 (GATE-02, ruleset 3): primary subject versus incidental
	// context.
	ReasonTextOtherSportTeam   = "text_other_sport_team"
	ReasonCollegeContext       = "college_context"
	ReasonURLSlugNFL           = "url_slug_nfl"
	ReasonURLSlugNonNFL        = "url_slug_non_nfl"
	ReasonIncidentalNFLMention = "incidental_nfl_mention"
	ReasonIncidentalNonNFL     = "incidental_non_nfl_mention"
	ReasonPrimaryNonNFL        = "primary_non_nfl"
	ReasonConflictingPrimary   = "conflicting_primary_topic"
	ReasonIncidentalNFL        = "incidental_nfl_context"
	ReasonCorroboratedNFL      = "corroborated_nfl_evidence"
)

// maxRelevanceSlugTokens bounds how many URL slug tokens are read per entry:
// the slug is a secondary hint, never a substitute for the headline.
const maxRelevanceSlugTokens = 32

// DefaultRelevanceSummaryRunes bounds the summary text the classifier reads
// when the ruleset does not set summary_max_runes.
const DefaultRelevanceSummaryRunes = 500

// maxRelevanceTags bounds how many feed categories are read per entry.
const maxRelevanceTags = 32

// RelevanceRules is the versioned ruleset (conf/nfl_relevance.yaml). Every
// list is matched on whole normalized tokens, never on substrings.
type RelevanceRules struct {
	// Version identifies the ruleset; it is reported with every decision.
	Version string
	// SummaryMaxRunes bounds how much of the summary is read (0: default).
	SummaryMaxRunes int
	// NFLPathSegments are URL path segments that mark an NFL section
	// (e.g. "nfl" in https://www.si.com/nfl/...).
	NFLPathSegments []string
	// NonNFLPathSegments mark another sport's section.
	NonNFLPathSegments []string
	// NFLTerms are explicit NFL phrases (e.g. "nfl", "super bowl").
	NFLTerms []string
	// NonNFLTerms are explicit other-sport phrases (e.g. "nba draft").
	NonNFLTerms []string
	// FootballTerms are generic gridiron words that are NFL hints but also
	// occur in college football (weak evidence on their own).
	FootballTerms []string
	// OtherSportTeams are distinctive NBA/WNBA/MLB/NHL team names ("Lakers",
	// "Dodgers"): explicit evidence of another sport.
	OtherSportTeams []string
	// CollegeTerms are college programs and conferences ("Colorado State",
	// "Mountain West"). Read in the headline and feed categories only: they
	// mark a college primary subject, while a college mentioned in a summary
	// is background (a player's NCAA career).
	CollegeTerms []string
	// IncidentalPrefixes are words that turn an immediately following NFL
	// mention into background ("former", "ex": "former NFL coach").
	IncidentalPrefixes []string
}

// RelevanceInput is the feed metadata the classifier reads.
type RelevanceInput struct {
	Title   string
	Summary string
	URL     string
	Tags    []string
}

// RelevanceResult is the explainable decision for one entry.
type RelevanceResult struct {
	Decision       RelevanceDecision `json:"decision"`
	Reasons        []string          `json:"reasons"`
	Evidence       []string          `json:"evidence,omitempty"`
	RulesetVersion string            `json:"ruleset_version"`
}

// RelevanceCounts aggregates the gate decisions of one source in one run.
//
// The counters are admission outcomes (issue #334): Accepted entries were
// admitted, Rejected and Ambiguous ones withheld. Under the strict policy
// they equal the classifier decisions; a dedicated feed also admits entries
// the classifier alone would not accept (see AdmissionPolicy.Admit).
type RelevanceCounts struct {
	RulesetVersion string `json:"ruleset_version"`
	// Policy is the admission policy applied (empty in old records).
	Policy     string `json:"policy,omitempty"`
	Classified int    `json:"classified"`
	Accepted   int    `json:"accepted"`
	Rejected   int    `json:"rejected"`
	Ambiguous  int    `json:"ambiguous"`
}

// Add records one decision.
func (c *RelevanceCounts) Add(d RelevanceDecision) {
	c.Classified++
	switch d {
	case RelevanceAcceptNFL:
		c.Accepted++
	case RelevanceRejectNonNFL:
		c.Rejected++
	default:
		c.Ambiguous++
	}
}

// Withheld returns the entries kept out of the catalogue (rejected or
// ambiguous).
func (c RelevanceCounts) Withheld() int { return c.Rejected + c.Ambiguous }

// AllWithheld reports whether the gate classified entries and admitted none
// of them. A nil receiver (ungated source) is false.
func (c *RelevanceCounts) AllWithheld() bool {
	return c != nil && c.Classified > 0 && c.Accepted == 0
}

// Merge returns the sum of c (nil: zero) and o. The ruleset version is kept
// when both agree and becomes "mixed" otherwise.
func (c *RelevanceCounts) Merge(o RelevanceCounts) *RelevanceCounts {
	out := o
	if c != nil {
		out.Classified += c.Classified
		out.Accepted += c.Accepted
		out.Rejected += c.Rejected
		out.Ambiguous += c.Ambiguous
		if c.Policy != o.Policy {
			switch {
			case c.Policy == "":
			case o.Policy == "":
				out.Policy = c.Policy
			default:
				out.Policy = "mixed"
			}
		}
		if c.RulesetVersion != o.RulesetVersion {
			switch {
			case c.RulesetVersion == "":
			case o.RulesetVersion == "":
				out.RulesetVersion = c.RulesetVersion
			default:
				out.RulesetVersion = "mixed"
			}
		}
	}
	return &out
}

// relevanceTerm is one normalized phrase and the reason code it produces.
type relevanceTerm struct {
	phrase string // normalized, space-separated tokens
	reason string
}

// RelevanceClassifier applies a RelevanceRules ruleset. It is immutable
// after construction and safe for concurrent use.
type RelevanceClassifier struct {
	version       string
	summaryRunes  int
	nflPaths      map[string]bool
	nonNFLPaths   map[string]bool
	textTerms     []relevanceTerm // explicit NFL/non-NFL terms, full team names, other-sport teams
	collegeTerms  []relevanceTerm // college programs and conferences (headline and tags only)
	weakTerms     []relevanceTerm // team nicknames, aliases and football words
	abbreviations []string        // team abbreviations, matched case-sensitively
	incidental    [][]string      // normalized incidental prefixes, as tokens
	maskPhrases   []maskPhrase    // phrases an incidental prefix can introduce, longest first
	league        string          // the league of its teams, when they share one
}

// maskPhrase is a sport-identifying phrase an incidental prefix can turn into
// background ("former NFL coach", "former Heisman winner").
type maskPhrase struct {
	tokens []string
	nfl    bool
}

// NewRelevanceClassifier validates the ruleset and builds a classifier. Team
// full names become explicit NFL evidence; short names and aliases are only
// weak evidence ("Giants", "Jets" and "Cardinals" are also MLB/NHL teams) and
// abbreviations are weak evidence matched in upper case only.
func NewRelevanceClassifier(rules RelevanceRules, teams []Team) (*RelevanceClassifier, error) {
	if strings.TrimSpace(rules.Version) == "" {
		return nil, fmt.Errorf("nfl relevance ruleset: version is required")
	}
	if rules.SummaryMaxRunes < 0 {
		return nil, fmt.Errorf("nfl relevance ruleset: summary_max_runes must be >= 0")
	}
	if len(rules.NFLTerms) == 0 {
		return nil, fmt.Errorf("nfl relevance ruleset: nfl_terms must not be empty")
	}
	c := &RelevanceClassifier{
		version:      strings.TrimSpace(rules.Version),
		summaryRunes: rules.SummaryMaxRunes,
		nflPaths:     map[string]bool{},
		nonNFLPaths:  map[string]bool{},
	}
	if c.summaryRunes == 0 {
		c.summaryRunes = DefaultRelevanceSummaryRunes
	}
	for _, seg := range rules.NFLPathSegments {
		s := strings.ToLower(strings.TrimSpace(seg))
		if s == "" {
			return nil, fmt.Errorf("nfl relevance ruleset: empty nfl_path_segments entry")
		}
		c.nflPaths[s] = true
	}
	for _, seg := range rules.NonNFLPathSegments {
		s := strings.ToLower(strings.TrimSpace(seg))
		if s == "" {
			return nil, fmt.Errorf("nfl relevance ruleset: empty non_nfl_path_segments entry")
		}
		if c.nflPaths[s] {
			return nil, fmt.Errorf("nfl relevance ruleset: path segment %q is both NFL and non-NFL", s)
		}
		c.nonNFLPaths[s] = true
	}

	// Every phrase maps to exactly one reason; a phrase listed twice with
	// different meanings is a ruleset error, never resolved silently.
	owner := map[string]string{}
	add := func(list *[]relevanceTerm, raw, reason, field string) error {
		p := NormalizeRelevanceText(raw)
		if p == "" {
			return fmt.Errorf("nfl relevance ruleset: empty %s entry %q", field, raw)
		}
		if prev, ok := owner[p]; ok {
			if prev == reason {
				return nil
			}
			return fmt.Errorf("nfl relevance ruleset: term %q is both %s and %s", p, prev, reason)
		}
		owner[p] = reason
		*list = append(*list, relevanceTerm{phrase: p, reason: reason})
		return nil
	}
	for _, t := range rules.NFLTerms {
		if err := add(&c.textTerms, t, ReasonTextNFLTerm, "nfl_terms"); err != nil {
			return nil, err
		}
	}
	for _, t := range rules.NonNFLTerms {
		if err := add(&c.textTerms, t, ReasonTextNonNFLTerm, "non_nfl_terms"); err != nil {
			return nil, err
		}
	}
	for _, t := range rules.OtherSportTeams {
		if err := add(&c.textTerms, t, ReasonTextOtherSportTeam, "other_sport_teams"); err != nil {
			return nil, err
		}
	}
	for _, t := range rules.CollegeTerms {
		if err := add(&c.collegeTerms, t, ReasonCollegeContext, "college_terms"); err != nil {
			return nil, err
		}
	}
	// Full team names first so an alias equal to a full name stays explicit.
	for _, tm := range teams {
		if strings.TrimSpace(tm.Name) == "" {
			continue
		}
		if err := add(&c.textTerms, tm.Name, ReasonTextNFLTeam, "team name"); err != nil {
			return nil, err
		}
	}
	for _, tm := range teams {
		for _, alias := range append([]string{tm.ShortName}, tm.Aliases...) {
			if strings.TrimSpace(alias) == "" {
				continue
			}
			if p := NormalizeRelevanceText(alias); owner[p] == ReasonTextNFLTeam {
				continue
			}
			if err := add(&c.weakTerms, alias, ReasonWeakTeamName, "team alias"); err != nil {
				return nil, err
			}
		}
		if ab := strings.TrimSpace(tm.Abbreviation); ab != "" {
			c.abbreviations = append(c.abbreviations, strings.ToUpper(ab))
		}
	}
	for _, t := range rules.FootballTerms {
		if err := add(&c.weakTerms, t, ReasonWeakFootballTerm, "football_terms"); err != nil {
			return nil, err
		}
	}
	seenPrefix := map[string]bool{}
	for _, raw := range rules.IncidentalPrefixes {
		p := NormalizeRelevanceText(raw)
		if p == "" {
			return nil, fmt.Errorf("nfl relevance ruleset: empty incidental_prefixes entry %q", raw)
		}
		if owner[p] != "" {
			return nil, fmt.Errorf("nfl relevance ruleset: incidental prefix %q is also a %s term", p, owner[p])
		}
		if !seenPrefix[p] {
			seenPrefix[p] = true
			c.incidental = append(c.incidental, strings.Fields(p))
		}
	}
	sort.Slice(c.incidental, func(i, j int) bool {
		return strings.Join(c.incidental[i], " ") < strings.Join(c.incidental[j], " ")
	})
	for _, list := range [][]relevanceTerm{c.textTerms, c.collegeTerms, c.weakTerms} {
		for _, t := range list {
			switch t.reason {
			case ReasonTextNFLTerm, ReasonTextNFLTeam, ReasonWeakTeamName:
				c.maskPhrases = append(c.maskPhrases, maskPhrase{tokens: strings.Fields(t.phrase), nfl: true})
			case ReasonTextNonNFLTerm, ReasonTextOtherSportTeam, ReasonCollegeContext:
				c.maskPhrases = append(c.maskPhrases, maskPhrase{tokens: strings.Fields(t.phrase)})
			}
		}
	}
	sort.Slice(c.maskPhrases, func(i, j int) bool {
		a, b := c.maskPhrases[i].tokens, c.maskPhrases[j].tokens
		if len(a) != len(b) {
			return len(a) > len(b)
		}
		return strings.Join(a, " ") < strings.Join(b, " ")
	})
	sortTerms(c.textTerms)
	sortTerms(c.collegeTerms)
	sortTerms(c.weakTerms)
	sort.Strings(c.abbreviations)
	c.league = sharedLeague(teams)
	return c, nil
}

// sharedLeague returns the league every team with a league plays in, or ""
// when there is none or more than one (legacy single-league mode).
func sharedLeague(teams []Team) string {
	league := ""
	for _, t := range teams {
		switch {
		case t.League == "":
		case league == "":
			league = t.League
		case t.League != league:
			return ""
		}
	}
	return league
}

func sortTerms(ts []relevanceTerm) {
	sort.Slice(ts, func(i, j int) bool {
		if ts[i].phrase != ts[j].phrase {
			return ts[i].phrase < ts[j].phrase
		}
		return ts[i].reason < ts[j].reason
	})
}

// Version returns the ruleset version.
func (c *RelevanceClassifier) Version() string { return c.version }

// League returns the league the classifier decides for (the league of its
// teams, "nfl"), or "" in legacy single-league mode. An entry it admits
// belongs to that league, which resolves nicknames other competitions share
// ("Falcons", issue #315).
func (c *RelevanceClassifier) League() string { return c.league }

// admittedLeagues returns the story leagues of an entry the classifier
// admitted: its league, or none when unknown.
func (c *RelevanceClassifier) admittedLeagues() []string {
	if c == nil || c.league == "" {
		return nil
	}
	return []string{c.league}
}

// NormalizeRelevanceText turns free text into the canonical token string the
// classifier matches on: HTML tags and entities removed, Unicode compatibility
// decomposition with diacritics dropped, lower case, a possessive "'s" dropped
// ("State's" -> "state"), other apostrophes removed ("Bills'" -> "bills") and
// every other non-alphanumeric rune as a single space. The result is independent of host and locale.
func NormalizeRelevanceText(s string) string {
	return normalizeRelevance(s, true)
}

// normalizeRelevance is NormalizeRelevanceText with optional lower-casing.
// With lower=false the token boundaries are identical, so the two forms can
// be compared token by token (case-sensitive abbreviations, issue #336).
func normalizeRelevance(s string, lower bool) string {
	if s == "" {
		return ""
	}
	if strings.ContainsAny(s, "<&") {
		s = html.UnescapeString(SanitizeHTML(s, len(s)+1))
	}
	s = norm.NFKD.String(s)
	var b strings.Builder
	b.Grow(len(s))
	space := true
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case unicode.Is(unicode.Mn, r):
			continue
		case isApostrophe(r):
			// A possessive "'s" is dropped with its apostrophe, so
			// "Colorado State's" still matches "colorado state"
			// (ruleset 3, issue #335). Contractions keep their letters.
			if i+1 < len(runes) && (runes[i+1] == 's' || runes[i+1] == 'S') && !space &&
				(i+2 == len(runes) || !isWordRune(runes[i+2])) {
				i++
			}
			continue
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if lower {
				r = unicode.ToLower(r)
			}
			b.WriteRune(r)
			space = false
		default:
			if !space {
				b.WriteByte(' ')
				space = true
			}
		}
	}
	return strings.TrimSpace(b.String())
}

func isApostrophe(r rune) bool { return r == '\'' || r == '’' || r == '‘' || r == '`' }

// isWordRune reports whether r continues a word (a letter, a digit or a
// combining mark left by the NFKD decomposition).
func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r)
}

// hasRelevancePhrase reports whether the normalized phrase occurs in the
// normalized text on whole-token boundaries.
func hasRelevancePhrase(text, phrase string) bool {
	if text == "" || phrase == "" {
		return false
	}
	return strings.Contains(" "+text+" ", " "+phrase+" ")
}

// urlPathSegments returns the decoded, lower-cased, non-empty path segments
// of an absolute http(s) URL. The query and fragment are never read. Each
// segment is percent-decoded on its own, so an encoded slash ("%2F") never
// creates a segment boundary. An unparsable URL, a non-http(s) scheme, a URL
// without a host or a segment with invalid percent-encoding yields no
// segments at all: an untrusted URL contributes no evidence (fail closed).
func urlPathSegments(raw string) []string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return nil
	}
	if scheme := strings.ToLower(u.Scheme); scheme != "http" && scheme != "https" {
		return nil
	}
	var segs []string
	for _, s := range strings.Split(u.EscapedPath(), "/") {
		dec, err := url.PathUnescape(s)
		if err != nil {
			return nil
		}
		if dec = strings.ToLower(strings.TrimSpace(dec)); dec != "" {
			segs = append(segs, dec)
		}
	}
	return segs
}

// upperTokens returns the tokens of the original-case title that are written
// entirely in upper-case letters (candidate abbreviations such as "NYG").
func upperTokens(s string) map[string]bool {
	out := map[string]bool{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if strings.ToUpper(f) == f && strings.ToLower(f) != f {
			out[f] = true
		}
	}
	return out
}

func truncateRunes(s string, n int) string {
	if n <= 0 {
		return s
	}
	i := 0
	for pos := range s {
		if i == n {
			return s[:pos]
		}
		i++
	}
	return s
}

func truncateTokens(s string, n int) string {
	f := strings.Fields(s)
	if len(f) > n {
		f = f[:n]
	}
	return strings.Join(f, " ")
}

// incidentalToken replaces an incidental mention in the masked text. It is
// not alphanumeric, so normalized text never contains it and no term
// matches it.
const incidentalToken = "_"

// splitIncidental masks every sport-identifying mention introduced by an
// incidental prefix ("former NFL coach", "ex-Atlanta Falcons assistant",
// "former Heisman winner") and returns the masked text with the masked NFL
// and non-NFL phrases. The longest phrase after the prefix is masked, so the
// "falcons" alias inside "former atlanta falcons" is background too. A masked
// mention is context: it no longer names the subject of the article.
func (c *RelevanceClassifier) splitIncidental(text string) (masked string, nfl, nonNFL []string) {
	if len(c.incidental) == 0 || text == "" {
		return text, nil, nil
	}
	toks := strings.Fields(text)
	for i := 1; i < len(toks); i++ {
		if !c.prefixedIncidental(toks[:i]) {
			continue
		}
		for _, p := range c.maskPhrases {
			n := len(p.tokens)
			if i+n > len(toks) || !tokensEqual(toks[i:i+n], p.tokens) {
				continue
			}
			if p.nfl {
				nfl = append(nfl, strings.Join(p.tokens, " "))
			} else {
				nonNFL = append(nonNFL, strings.Join(p.tokens, " "))
			}
			for j := i; j < i+n; j++ {
				toks[j] = incidentalToken
			}
			i += n - 1
			break
		}
	}
	if len(nfl) == 0 && len(nonNFL) == 0 {
		return text, nil, nil
	}
	return strings.Join(toks, " "), nfl, nonNFL
}

// prefixedIncidental reports whether the tokens end with an incidental
// prefix.
func (c *RelevanceClassifier) prefixedIncidental(before []string) bool {
	for _, p := range c.incidental {
		if len(p) <= len(before) && tokensEqual(before[len(before)-len(p):], p) {
			return true
		}
	}
	return false
}

func tokensEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Classify decides whether an entry is NFL news (ruleset 3, issue #335;
// ruleset 4, issue #338).
//
// Evidence has three strengths. Primary evidence names the subject of the
// article: the headline and the feed categories. Secondary evidence is
// context: the summary, the URL section, the URL slug, and any NFL mention
// introduced by an incidental prefix ("former NFL coach"). Weak hints are
// team nicknames, abbreviations and generic football words. Rules, first
// match wins:
//
//  1. No metadata at all: ambiguous (empty_input).
//  2. NFL and non-NFL URL sections: ambiguous (conflicting_evidence).
//  3. A non-NFL URL section excludes the entry: reject (url_section_decides).
//  4. Primary NFL and primary non-NFL evidence: ambiguous
//     (conflicting_primary_topic).
//  5. Primary non-NFL evidence: reject. The outcome is primary_non_nfl when
//     secondary NFL context was overruled, explicit_non_nfl_evidence
//     otherwise. An NFL URL section never overrides the headline.
//  6. Primary NFL evidence: accept (explicit_nfl_evidence), except that a
//     college headline subject whose only primary NFL evidence is a feed
//     category is ambiguous (conflicting_primary_topic, ruleset 4): like a
//     URL section, a category is publisher routing.
//  7. A college headline subject: ambiguous (conflicting_primary_topic) with
//     an NFL nickname in the headline or explicit NFL wording in the
//     summary; otherwise reject (primary_non_nfl with NFL context,
//     explicit_non_nfl_evidence without).
//  8. Secondary NFL and secondary non-NFL evidence: ambiguous
//     (conflicting_evidence).
//  9. Secondary non-NFL evidence: reject (explicit_non_nfl_evidence).
//  10. The headline mentions the NFL only incidentally: ambiguous
//     (incidental_nfl_context).
//  11. Explicit NFL wording in the summary: accept (explicit_nfl_evidence).
//  12. An NFL URL section or explicit NFL slug corroborated by a team name:
//     accept (corroborated_nfl_evidence). A URL alone never accepts.
//  13. Incidental NFL mentions only: ambiguous (incidental_nfl_context).
//  14. Weak hints or a lone URL hint: ambiguous (weak_evidence_only).
//  15. Nothing NFL at all: reject (no_nfl_evidence).
func (c *RelevanceClassifier) Classify(in RelevanceInput) RelevanceResult {
	title := NormalizeRelevanceText(in.Title)
	summary := NormalizeRelevanceText(truncateRunes(in.Summary, c.summaryRunes))
	tags := make([]string, 0, len(in.Tags))
	for _, t := range in.Tags {
		if n := NormalizeRelevanceText(t); n != "" {
			tags = append(tags, n)
		}
	}
	sort.Strings(tags)
	if len(tags) > maxRelevanceTags {
		tags = tags[:maxRelevanceTags]
	}
	segs := urlPathSegments(in.URL)

	reasons := map[string]bool{}
	evidence := map[string]bool{}
	note := func(reason, field, term string) {
		reasons[reason] = true
		evidence[field+":"+term] = true
	}

	// URL: section segments are routing hints; the remaining segments form
	// the slug, a bounded secondary hint.
	var urlNFL, urlNon bool
	var slugParts []string
	for _, s := range segs {
		switch {
		case c.nflPaths[s]:
			urlNFL = true
			note(ReasonURLNFLSection, "url", s)
		case c.nonNFLPaths[s]:
			urlNon = true
			note(ReasonURLNonNFLSection, "url", s)
		default:
			slugParts = append(slugParts, s)
		}
	}
	slug := truncateTokens(NormalizeRelevanceText(strings.Join(slugParts, " ")), maxRelevanceSlugTokens)

	var (
		titleNFL, tagNFL, summaryNFL, slugNFL     bool // explicit NFL
		titleNon, tagNon, summaryNon, slugNon     bool // explicit other sport
		college, headlineTeam, teamName, football bool
		titleIncidental, incidental               bool
	)
	// NFL mentions introduced by an incidental prefix are background: they
	// are masked out of the text the NFL terms are matched on.
	title, titleNFLMasked, titleNonMasked := c.splitIncidental(title)
	summary, summaryNFLMasked, summaryNonMasked := c.splitIncidental(summary)
	for _, p := range titleNFLMasked {
		note(ReasonIncidentalNFLMention, "title-incidental", p)
		titleIncidental, incidental = true, true
	}
	for _, p := range summaryNFLMasked {
		note(ReasonIncidentalNFLMention, "summary-incidental", p)
		incidental = true
	}
	for _, p := range titleNonMasked {
		note(ReasonIncidentalNonNFL, "title-incidental", p)
	}
	for _, p := range summaryNonMasked {
		note(ReasonIncidentalNonNFL, "summary-incidental", p)
	}

	for _, t := range c.textTerms {
		nfl := t.reason == ReasonTextNFLTerm || t.reason == ReasonTextNFLTeam
		for _, tag := range tags {
			if hasRelevancePhrase(tag, t.phrase) {
				if nfl {
					tagNFL = true
					note(ReasonTagNFL, "tag", t.phrase)
				} else {
					tagNon = true
					note(ReasonTagNonNFL, "tag", t.phrase)
				}
			}
		}
		for _, f := range []struct {
			name, text   string
			isNFL, isNon *bool
		}{
			{"title", title, &titleNFL, &titleNon},
			{"summary", summary, &summaryNFL, &summaryNon},
		} {
			if hasRelevancePhrase(f.text, t.phrase) {
				if nfl {
					*f.isNFL = true
				} else {
					*f.isNon = true
				}
				note(t.reason, f.name, t.phrase)
			}
		}
		if hasRelevancePhrase(slug, t.phrase) {
			if nfl {
				slugNFL = true
				note(ReasonURLSlugNFL, "slug", t.phrase)
			} else {
				slugNon = true
				note(ReasonURLSlugNonNFL, "slug", t.phrase)
			}
		}
	}
	for _, t := range c.collegeTerms {
		if hasRelevancePhrase(title, t.phrase) {
			college = true
			note(t.reason, "title", t.phrase)
		}
		for _, tag := range tags {
			if hasRelevancePhrase(tag, t.phrase) {
				college = true
				note(t.reason, "tag", t.phrase)
			}
		}
	}
	for _, t := range c.weakTerms {
		isTeam := t.reason == ReasonWeakTeamName
		for _, f := range []struct{ name, text string }{{"title", title}, {"summary", summary}} {
			if !hasRelevancePhrase(f.text, t.phrase) {
				continue
			}
			note(t.reason, f.name, t.phrase)
			if isTeam {
				teamName = true
				headlineTeam = headlineTeam || f.name == "title"
			} else {
				football = true
			}
		}
		for _, tag := range tags {
			if hasRelevancePhrase(tag, t.phrase) {
				note(t.reason, "tag", t.phrase)
				if isTeam {
					teamName, headlineTeam = true, true
				} else {
					football = true
				}
			}
		}
		if isTeam && hasRelevancePhrase(slug, t.phrase) {
			teamName = true
			note(t.reason, "slug", t.phrase)
		}
	}
	if len(c.abbreviations) > 0 {
		upper := upperTokens(in.Title)
		for _, ab := range c.abbreviations {
			if upper[ab] {
				teamName, headlineTeam = true, true
				note(ReasonWeakTeamName, "title", strings.ToLower(ab))
			}
		}
	}

	primaryNFL := titleNFL || tagNFL
	primaryNon := titleNon || tagNon
	// NFL context that a stronger non-NFL subject overrules.
	nflContext := summaryNFL || urlNFL || slugNFL || incidental || teamName
	// A URL hint confirmed by a team name: a section by any team mention
	// (headline, summary, tag or slug), an explicit slug by a team mention
	// outside the URL.
	corroborated := (urlNFL && teamName) || (slugNFL && (urlNFL || headlineTeam || summaryNFL))
	secondaryNFL := summaryNFL || corroborated
	secondaryNon := summaryNon || slugNon

	var decision RelevanceDecision
	var outcome string
	switch {
	case title == "" && summary == "" && len(tags) == 0 && len(segs) == 0:
		decision, outcome = RelevanceAmbiguous, ReasonEmptyInput
	case urlNFL && urlNon:
		decision, outcome = RelevanceAmbiguous, ReasonConflicting
	case urlNon:
		decision, outcome = RelevanceRejectNonNFL, ReasonURLSectionDecides
	case primaryNFL && primaryNon:
		decision, outcome = RelevanceAmbiguous, ReasonConflictingPrimary
	case primaryNon:
		decision, outcome = RelevanceRejectNonNFL, ReasonExplicitNonNFL
		if summaryNFL || urlNFL || slugNFL || incidental {
			outcome = ReasonPrimaryNonNFL
		}
	case college && tagNFL && !titleNFL:
		// Ruleset 4 (issue #338): a feed category is publisher routing, like
		// a URL section. It never outranks a college headline subject.
		decision, outcome = RelevanceAmbiguous, ReasonConflictingPrimary
	case primaryNFL:
		decision, outcome = RelevanceAcceptNFL, ReasonExplicitNFL
	case college && (headlineTeam || summaryNFL):
		decision, outcome = RelevanceAmbiguous, ReasonConflictingPrimary
	case college:
		decision, outcome = RelevanceRejectNonNFL, ReasonExplicitNonNFL
		if nflContext {
			outcome = ReasonPrimaryNonNFL
		}
	case secondaryNFL && secondaryNon:
		decision, outcome = RelevanceAmbiguous, ReasonConflicting
	case secondaryNon:
		decision, outcome = RelevanceRejectNonNFL, ReasonExplicitNonNFL
	case titleIncidental:
		decision, outcome = RelevanceAmbiguous, ReasonIncidentalNFL
	case summaryNFL:
		decision, outcome = RelevanceAcceptNFL, ReasonExplicitNFL
	case corroborated:
		decision, outcome = RelevanceAcceptNFL, ReasonCorroboratedNFL
	case incidental:
		decision, outcome = RelevanceAmbiguous, ReasonIncidentalNFL
	case teamName || football || urlNFL || slugNFL:
		decision, outcome = RelevanceAmbiguous, ReasonWeakOnly
	default:
		decision, outcome = RelevanceRejectNonNFL, ReasonNoNFLEvidence
	}
	reasons[outcome] = true

	return RelevanceResult{
		Decision:       decision,
		Reasons:        sortedKeys(reasons),
		Evidence:       sortedKeys(evidence),
		RulesetVersion: c.version,
	}
}

func sortedKeys(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// CategoryAllSports is the sources.yaml category for mixed-sport feeds.
const CategoryAllSports = "all-sports"

// VerificationRequiresNFLFilter is the sources.yaml verification value that
// puts a source behind the NFL relevance gate.
const VerificationRequiresNFLFilter = "requires_nfl_filter"
