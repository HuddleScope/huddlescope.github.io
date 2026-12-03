package domain

// Article evidence classification (issue #340, EVID-01).
//
// The classifier reads the permitted feed metadata of one article (headline,
// summary and the feed's byline) and decides how well that article supports
// the news it carries. It never fetches the article, never calls a model and
// never looks at the URL or the publisher's brand: a /rumor-mill/ path, a
// team site or a network name is not evidence of anything. The vocabulary
// lives in conf/evidence.yaml (versioned); the rules below are fixed Go, so
// the same metadata and ruleset version always produce the same assessment.
//
// The assessment is article-level: it describes what this article's own
// metadata says about its main claim. It is not claim-level (one article can
// carry several claims) and it is not story-level: aggregating evidence
// across independent reports of the same story is EVID-02 (#341). See
// docs/evidence.md for the precise meaning of each state and reason.

import (
	"bytes"
	"fmt"
	"html"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// EvidenceScopeArticle is the only scope the classifier produces: the
// assessment covers one article's own metadata.
const EvidenceScopeArticle = "article"

// Evidence reason codes. They are stable identifiers: exports, docs and
// tests depend on them, so a code is never renamed, only added.
const (
	// EvidenceReasonNoRuleset: no evidence ruleset is loaded; nothing is
	// inferred (state unknown).
	EvidenceReasonNoRuleset = "no_ruleset"
	// EvidenceReasonNoMetadata: no usable headline, summary or byline.
	EvidenceReasonNoMetadata = "no_metadata"
	// EvidenceReasonNoSignal: metadata present but it says nothing about
	// where the news comes from (state unknown).
	EvidenceReasonNoSignal = "no_evidence_signal"
	// EvidenceReasonOfficialConfirmation: an official actor (the team, the
	// league, a coach, a spokesperson, a configured team name) is the
	// subject of a confirmation verb that is not negated.
	EvidenceReasonOfficialConfirmation = "official_confirmation"
	// EvidenceReasonNegatedConfirmation: an official actor has not, or
	// declined to, confirm ("the Saints have not confirmed").
	EvidenceReasonNegatedConfirmation = "negated_confirmation"
	// EvidenceReasonCorroboration: the article itself cites independent
	// corroboration ("multiple reports", "independently confirmed").
	EvidenceReasonCorroboration = "explicit_corroboration"
	// EvidenceReasonSpeculation: the article presents its news as rumor or
	// speculation ("rumored", "speculation", "unconfirmed").
	EvidenceReasonSpeculation = "speculation"
	// EvidenceReasonRefutedSpeculation: a rumor is mentioned only to be
	// denied or addressed ("Saints shot down rumors"): the article reports
	// the rebuttal, it is not itself a rumor.
	EvidenceReasonRefutedSpeculation = "refuted_speculation"
	// EvidenceReasonNamedAttribution: the news is attributed to a named
	// person or outlet ("per NFL Network's Ian Rapoport").
	EvidenceReasonNamedAttribution = "named_attribution"
	// EvidenceReasonSourceAttribution: the news is attributed to unnamed
	// sources ("a league source said").
	EvidenceReasonSourceAttribution = "source_attribution"
	// EvidenceReasonHedgedAttribution: the news is attributed to reports
	// without naming them ("reportedly", "is said to").
	EvidenceReasonHedgedAttribution = "hedged_attribution"
	// EvidenceReasonReportPrefix: a "Report:" or "Sources:" headline prefix.
	EvidenceReasonReportPrefix = "report_prefix"
	// EvidenceReasonQuotedStatement: an on-record statement ("Moore said").
	EvidenceReasonQuotedStatement = "quoted_statement"
	// EvidenceReasonByline: the feed names a person as the article's author.
	EvidenceReasonByline = "byline"
	// EvidenceReasonRetraction: the article corrects or retracts earlier
	// reporting ("retracted the report"). Informational at article level.
	EvidenceReasonRetraction = "retraction"
)

// Attribution kinds.
const (
	AttributionByline = "byline"
	AttributionNamed  = "named"
)

// Bounds on attribution provenance: short names, few of them.
const (
	maxAttributions     = 4
	maxAttributionRunes = 80
	maxAttributionWords = 5
	// confirmationActorWindow is how many tokens may separate an official
	// actor from its confirmation verb ("Saints coach Kellen Moore confirmed").
	confirmationActorWindow = 4
	// negationWindow is how many tokens before a verb or term a negation is
	// looked for ("has not yet confirmed").
	negationWindow = 3
	// corroborationNegationWindow is wider: corroboration phrases are
	// longer ("no outlet has independently confirmed the report").
	corroborationNegationWindow = 5
	// rebuttalWindow is how many tokens before a speculation term a rebuttal
	// is looked for ("shot down the latest trade rumors").
	rebuttalWindow = 6
)

// quoteToken replaces quoted text: words inside quotation marks are someone
// else's words and never classify the article.
const quoteToken = "hsquotedspan"

// EvidenceAttribution is one piece of attribution provenance.
type EvidenceAttribution struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// EvidenceAssessment is the classifier's result for one article.
type EvidenceAssessment struct {
	State          EvidenceLevel         `json:"state"`
	Scope          string                `json:"scope"`
	Reasons        []string              `json:"reasons"`
	Attribution    []EvidenceAttribution `json:"attribution,omitempty"`
	RulesetVersion string                `json:"ruleset_version,omitempty"`
}

// EvidenceInput is the permitted feed metadata of one article.
type EvidenceInput struct {
	Title   string
	Summary string
	// Author is the feed's byline (RSS author / dc:creator name), if any.
	Author string
}

// EvidenceRules is the versioned vocabulary (conf/evidence.yaml). Every
// entry is a word or phrase matched on whole tokens after normalization.
type EvidenceRules struct {
	Version              string   `yaml:"version"`
	SpeculationTerms     []string `yaml:"speculation_terms"`
	RebuttalTerms        []string `yaml:"rebuttal_terms"`
	HedgeTerms           []string `yaml:"hedge_terms"`
	ReportingVerbs       []string `yaml:"reporting_verbs"`
	AttributionPhrases   []string `yaml:"attribution_phrases"`
	ReportNouns          []string `yaml:"report_nouns"`
	PerUnits             []string `yaml:"per_units"`
	SourceTerms          []string `yaml:"source_terms"`
	SpeechVerbs          []string `yaml:"speech_verbs"`
	ConfirmationVerbs    []string `yaml:"confirmation_verbs"`
	OfficialActors       []string `yaml:"official_actors"`
	NonOfficialPhrases   []string `yaml:"non_official_phrases"`
	NegationTerms        []string `yaml:"negation_terms"`
	CorroborationTerms   []string `yaml:"corroboration_terms"`
	BylineNonPersonTerms []string `yaml:"byline_non_person_terms"`
	// RetractionTerms mark a correction or retraction of earlier reporting
	// ("retracted", "walked back"). They never change an article's own
	// state; the story-level resolver treats them as a dispute (EVID-02).
	RetractionTerms []string `yaml:"retraction_terms"`
	// ClaimKinds maps a claim kind (injury, absence_season, …) to the
	// phrases that make an article carry that claim. Story evidence is
	// aggregated per claim kind, so confirming an injury never confirms a
	// season-ending absence (EVID-02, docs/evidence.md).
	ClaimKinds map[string][]string `yaml:"claim_kinds"`
}

// ParseEvidenceRules decodes conf/evidence.yaml strictly: an unknown key is
// an error, so a misspelled list never silently disables a rule.
func ParseEvidenceRules(data []byte) (EvidenceRules, error) {
	var rules EvidenceRules
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&rules); err != nil {
		return EvidenceRules{}, err
	}
	return rules, nil
}

// EvidenceClassifier applies an EvidenceRules ruleset. It is immutable and
// safe for concurrent use. A nil classifier classifies everything as
// unknown (no_ruleset): without rules nothing is inferred.
type EvidenceClassifier struct {
	version       string
	speculation   [][]string
	rebuttal      [][]string
	hedge         [][]string
	reporting     map[string]bool
	attribution   [][]string
	reportNouns   map[string]bool
	perUnits      map[string]bool
	source        [][]string
	speech        map[string]bool
	confirmation  [][]string
	actors        [][]string
	nonOfficial   [][]string
	negation      [][]string
	corroboration [][]string
	nonPerson     map[string]bool
	retraction    [][]string
	// claims are the claim-kind phrases, longest first; claimKind maps a
	// joined phrase to its kind.
	claims    [][]string
	claimKind map[string]string
}

// NewEvidenceClassifier validates the ruleset and builds a classifier. The
// configured team names and short names are official actors too ("the
// Saints confirmed").
func NewEvidenceClassifier(rules EvidenceRules, teams []Team) (*EvidenceClassifier, error) {
	if strings.TrimSpace(rules.Version) == "" {
		return nil, fmt.Errorf("evidence ruleset: version is required")
	}
	c := &EvidenceClassifier{version: strings.TrimSpace(rules.Version)}
	// A phrase may belong to one list only, except the lists whose overlap
	// is meaningful (per is both an attribution phrase and checked against
	// per_units; "reports" is both a reporting verb and a report noun).
	owner := map[string]string{}
	exclusive := func(field string, raw []string) ([][]string, error) {
		out := make([][]string, 0, len(raw))
		for _, r := range raw {
			p := NormalizeRelevanceText(r)
			if p == "" {
				return nil, fmt.Errorf("evidence ruleset: empty %s entry %q", field, r)
			}
			if prev, ok := owner[p]; ok && prev != field {
				return nil, fmt.Errorf("evidence ruleset: %q is both %s and %s", p, prev, field)
			}
			owner[p] = field
			out = append(out, strings.Fields(p))
		}
		return sortPhrases(out), nil
	}
	set := func(field string, raw []string) (map[string]bool, error) {
		out := make(map[string]bool, len(raw))
		for _, r := range raw {
			p := NormalizeRelevanceText(r)
			if p == "" || strings.Contains(p, " ") {
				return nil, fmt.Errorf("evidence ruleset: %s entry %q must be one word", field, r)
			}
			out[p] = true
		}
		return out, nil
	}
	var err error
	lists := []struct {
		field string
		raw   []string
		dst   *[][]string
	}{
		{"speculation_terms", rules.SpeculationTerms, &c.speculation},
		{"rebuttal_terms", rules.RebuttalTerms, &c.rebuttal},
		{"hedge_terms", rules.HedgeTerms, &c.hedge},
		{"attribution_phrases", rules.AttributionPhrases, &c.attribution},
		{"source_terms", rules.SourceTerms, &c.source},
		{"confirmation_verbs", rules.ConfirmationVerbs, &c.confirmation},
		{"official_actors", rules.OfficialActors, &c.actors},
		{"non_official_phrases", rules.NonOfficialPhrases, &c.nonOfficial},
		{"negation_terms", rules.NegationTerms, &c.negation},
		{"corroboration_terms", rules.CorroborationTerms, &c.corroboration},
		{"retraction_terms", rules.RetractionTerms, &c.retraction},
	}
	for _, l := range lists {
		if *l.dst, err = exclusive(l.field, l.raw); err != nil {
			return nil, err
		}
	}
	sets := []struct {
		field string
		raw   []string
		dst   *map[string]bool
	}{
		{"reporting_verbs", rules.ReportingVerbs, &c.reporting},
		{"report_nouns", rules.ReportNouns, &c.reportNouns},
		{"per_units", rules.PerUnits, &c.perUnits},
		{"speech_verbs", rules.SpeechVerbs, &c.speech},
		{"byline_non_person_terms", rules.BylineNonPersonTerms, &c.nonPerson},
	}
	for _, s := range sets {
		if *s.dst, err = set(s.field, s.raw); err != nil {
			return nil, err
		}
	}
	if err := c.buildClaimKinds(rules.ClaimKinds); err != nil {
		return nil, err
	}
	if len(c.confirmation) > 0 && len(c.actors) == 0 && len(teams) == 0 {
		return nil, fmt.Errorf("evidence ruleset: confirmation_verbs need official_actors")
	}
	// Team names are official actors. They are not in the exclusivity
	// check: they come from conf/teams.yaml, not from this ruleset.
	seen := map[string]bool{}
	for _, a := range c.actors {
		seen[strings.Join(a, " ")] = true
	}
	for _, t := range teams {
		for _, n := range []string{t.Name, t.ShortName} {
			p := NormalizeRelevanceText(n)
			if p != "" && !seen[p] {
				seen[p] = true
				c.actors = append(c.actors, strings.Fields(p))
			}
		}
	}
	c.actors = sortPhrases(c.actors)
	return c, nil
}

// sortPhrases orders phrases longest first, then alphabetically, so the
// matching order (and therefore the result) never depends on YAML order.
func sortPhrases(ps [][]string) [][]string {
	sort.SliceStable(ps, func(i, j int) bool {
		if len(ps[i]) != len(ps[j]) {
			return len(ps[i]) > len(ps[j])
		}
		return strings.Join(ps[i], " ") < strings.Join(ps[j], " ")
	})
	return ps
}

// Version returns the ruleset version ("" for a nil classifier).
func (c *EvidenceClassifier) Version() string {
	if c == nil {
		return ""
	}
	return c.version
}

// evidenceSentence is one sentence: case-preserving tokens and their
// lower-case form share the same boundaries.
type evidenceSentence struct {
	raw   string // sanitized sentence text, quotes masked
	cased []string
	lower []string
	// clause[i] is true when token i opens a new clause: it follows a comma,
	// colon, dash or parenthesis (issue #344). A name never runs across a
	// clause boundary, so "loss to the Bengals, NFL Network's Tom Pelissero
	// reported" names Pelissero, not "Bengals NFL Network Tom Pelissero".
	// The tokens themselves are unchanged.
	clause []bool
}

// opensClause reports whether token i starts a new clause.
func (s evidenceSentence) opensClause(i int) bool {
	return i >= 0 && i < len(s.clause) && s.clause[i]
}

// isClausePunct reports whether r separates clauses inside a sentence.
func isClausePunct(r rune) bool {
	switch r {
	case ',', ':', '(', ')', '[', ']', '—', '–':
		return true
	}
	return false
}

// newEvidenceSentence tokenizes one sentence and records where its clauses
// start. Tokens are exactly normalizeRelevance(raw): clause punctuation is
// a separator there too.
func newEvidenceSentence(raw string) (evidenceSentence, bool) {
	var cased []string
	var clause []bool
	for _, part := range strings.FieldsFunc(raw, isClausePunct) {
		toks := strings.Fields(normalizeRelevance(part, false))
		for k, t := range toks {
			cased = append(cased, t)
			clause = append(clause, k == 0 && len(cased) > 1)
		}
	}
	if len(cased) == 0 {
		return evidenceSentence{}, false
	}
	lower := make([]string, len(cased))
	for i, t := range cased {
		lower[i] = strings.ToLower(t)
	}
	return evidenceSentence{raw: raw, cased: cased, lower: lower, clause: clause}, true
}

// signals collects what the rules found across all sentences.
type evidenceSignals struct {
	reasons     map[string]bool
	attribution map[EvidenceAttribution]bool
	speculation bool
	confirmed   bool
	negated     bool
	corroborate bool
	attributed  bool
}

// Classify assesses one article. It is pure and deterministic.
func (c *EvidenceClassifier) Classify(in EvidenceInput) EvidenceAssessment {
	if c == nil {
		return EvidenceAssessment{State: EvidenceUnknown, Scope: EvidenceScopeArticle,
			Reasons: []string{EvidenceReasonNoRuleset}}
	}
	sig := &evidenceSignals{reasons: map[string]bool{}, attribution: map[EvidenceAttribution]bool{}}

	title := cleanEvidenceText(in.Title)
	summary := cleanEvidenceText(in.Summary)
	sentences := append(splitEvidenceSentences(title), splitEvidenceSentences(summary)...)

	if title != "" {
		c.headlinePrefix(title, sig)
	}
	for _, s := range sentences {
		c.scanSentence(s, sig)
	}
	for _, name := range c.bylinePeople(in.Author) {
		sig.reasons[EvidenceReasonByline] = true
		sig.attribution[EvidenceAttribution{Kind: AttributionByline, Name: name}] = true
		sig.attributed = true
	}

	out := EvidenceAssessment{Scope: EvidenceScopeArticle, RulesetVersion: c.version}
	switch {
	case len(sentences) == 0 && !sig.reasons[EvidenceReasonByline]:
		out.State = EvidenceUnknown
		sig.reasons[EvidenceReasonNoMetadata] = true
	case sig.confirmed:
		out.State = EvidenceConfirmed
	case sig.speculation:
		out.State = EvidenceUnverified
	case sig.corroborate:
		out.State = EvidenceCorroborated
	case sig.attributed:
		out.State = EvidenceReported
	case sig.negated:
		// An official has not confirmed and nobody is named as the source.
		out.State = EvidenceUnverified
	default:
		out.State = EvidenceUnknown
		sig.reasons[EvidenceReasonNoSignal] = true
	}
	out.Reasons = sortedKeys(sig.reasons)
	out.Attribution = sortedAttributions(sig.attribution)
	return out
}

// cleanEvidenceText makes arbitrary feed text safe to scan: invalid UTF-8
// and control characters become spaces, HTML is stripped and entities are
// decoded. Malformed input degrades to fewer signals, never to an error.
func cleanEvidenceText(s string) string {
	if s == "" {
		return ""
	}
	s = strings.ToValidUTF8(s, " ")
	if strings.ContainsAny(s, "<&") {
		s = html.UnescapeString(SanitizeHTML(s, len(s)+1))
	}
	s = strings.Map(func(r rune) rune {
		if r == utf8.RuneError || (unicode.IsControl(r) && r != '\n') {
			return ' '
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

// splitEvidenceSentences splits text on sentence punctuation, masks quoted
// spans and tokenizes each sentence. A period inside an abbreviation
// ("St. Louis", "U.S.") does not end a sentence when the next word is lower
// case or a single capital precedes it; an occasional wrong split only
// narrows a window, it never creates a signal.
func splitEvidenceSentences(text string) []evidenceSentence {
	if text == "" {
		return nil
	}
	runes := []rune(text)
	var out []evidenceSentence
	var cur strings.Builder
	inQuote := false
	flush := func() {
		raw := strings.TrimSpace(cur.String())
		cur.Reset()
		if raw == "" {
			return
		}
		if s, ok := newEvidenceSentence(raw); ok {
			out = append(out, s)
		}
	}
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case isQuoteMark(r):
			if !inQuote {
				cur.WriteString(" " + quoteToken + " ")
			}
			inQuote = !inQuote
			continue
		case inQuote:
			continue
		case r == '\n' || r == ';' || r == '!' || r == '?':
			flush()
			continue
		case r == '.':
			if !endsSentence(runes, i) {
				cur.WriteRune(r)
				continue
			}
			flush()
			continue
		}
		cur.WriteRune(r)
	}
	flush()
	return out
}

func isQuoteMark(r rune) bool {
	return r == '"' || r == '“' || r == '”' || r == '«' || r == '»'
}

// endsSentence reports whether the period at runes[i] ends a sentence.
func endsSentence(runes []rune, i int) bool {
	// A single capital before the period ("U.S.", "J.") is an initial.
	if i >= 1 && unicode.IsUpper(runes[i-1]) && (i == 1 || !isWordRune(runes[i-2])) {
		return false
	}
	// Abbreviations like "St." or "Jr.": a lower-case or digit continuation.
	for j := i + 1; j < len(runes); j++ {
		if unicode.IsSpace(runes[j]) {
			continue
		}
		return !unicode.IsLower(runes[j]) && !unicode.IsDigit(runes[j])
	}
	return true
}

// headlinePrefix recognizes "Report:" / "Sources:" headline prefixes.
func (c *EvidenceClassifier) headlinePrefix(title string, sig *evidenceSignals) {
	head, _, ok := strings.Cut(title, ":")
	if !ok {
		return
	}
	words := strings.Fields(NormalizeRelevanceText(head))
	if len(words) != 1 {
		return
	}
	switch {
	case c.reportNouns[words[0]]:
		sig.reasons[EvidenceReasonReportPrefix] = true
		sig.attributed = true
	case phraseAt(words, 0, c.source) != nil:
		sig.reasons[EvidenceReasonReportPrefix] = true
		sig.reasons[EvidenceReasonSourceAttribution] = true
		sig.attributed = true
	}
}

// scanSentence applies every rule to one sentence.
func (c *EvidenceClassifier) scanSentence(s evidenceSentence, sig *evidenceSignals) {
	lower := s.lower
	// Media brands that contain an actor word ("NFL Network", "team
	// reporter") are blanked for actor matching only.
	actorTokens := maskPhrases(lower, c.nonOfficial)
	hasSource := false
	corroboration, corroborationNegated := false, false

	for i := 0; i < len(lower); i++ {
		if p := phraseAt(lower, i, c.source); p != nil {
			hasSource = true
		}
		if p := phraseAt(lower, i, c.hedge); p != nil {
			sig.reasons[EvidenceReasonHedgedAttribution] = true
			sig.attributed = true
		}
		if p := phraseAt(lower, i, c.speculation); p != nil {
			if c.hasBefore(lower, i, rebuttalWindow, c.rebuttal) {
				sig.reasons[EvidenceReasonRefutedSpeculation] = true
				sig.attributed = true
			} else {
				sig.reasons[EvidenceReasonSpeculation] = true
				sig.speculation = true
			}
		}
		if p := phraseAt(lower, i, c.corroboration); p != nil {
			corroboration = true
			// Overlapping phrases ("independently confirmed the report")
			// share one negation: any negated hit negates the sentence.
			if c.hasBefore(lower, i, corroborationNegationWindow, c.negation) {
				corroborationNegated = true
			}
		}
		if p := phraseAt(lower, i, c.attribution); p != nil {
			c.attributionTarget(s, i+len(p), lower[i] == "per" && len(p) == 1, sig)
		}
		if c.reporting[lower[i]] {
			c.reportingVerb(s, i, sig)
		}
		if c.speech[lower[i]] && c.speakerNear(s, i) {
			sig.reasons[EvidenceReasonQuotedStatement] = true
			sig.attributed = true
		}
		if p := phraseAt(lower, i, c.confirmation); p != nil {
			c.confirmationVerb(s, actorTokens, i, len(p), sig)
		}
		if phraseAt(lower, i, c.retraction) != nil {
			sig.reasons[EvidenceReasonRetraction] = true
		}
	}
	switch {
	case corroborationNegated:
		sig.reasons[EvidenceReasonNegatedConfirmation] = true
		sig.negated = true
	case corroboration:
		sig.reasons[EvidenceReasonCorroboration] = true
		sig.corroborate = true
		sig.attributed = true
	}
	// Unnamed sources need a verb of saying or reporting in the sentence
	// ("sources said"); "revenue sources" alone is not attribution.
	if hasSource && c.sentenceHasAttributionVerb(lower) {
		sig.reasons[EvidenceReasonSourceAttribution] = true
		sig.attributed = true
	}
}

func (c *EvidenceClassifier) sentenceHasAttributionVerb(lower []string) bool {
	for i, t := range lower {
		if c.speech[t] || c.reporting[t] || phraseAt(lower, i, c.confirmation) != nil ||
			phraseAt(lower, i, c.attribution) != nil {
			return true
		}
	}
	return false
}

// attributionTarget classifies what follows "according to" / "per".
func (c *EvidenceClassifier) attributionTarget(s evidenceSentence, j int, isPer bool, sig *evidenceSignals) {
	if j >= len(s.lower) {
		return
	}
	next := s.lower[j]
	if isPer && c.perUnits[next] {
		return // "yards per game"
	}
	// Unnamed targets: "according to sources", "per a league source",
	// "per reports".
	for k := j; k < len(s.lower) && k < j+3; k++ {
		if phraseAt(s.lower, k, c.source) != nil {
			sig.reasons[EvidenceReasonSourceAttribution] = true
			sig.attributed = true
			return
		}
		if c.reportNouns[s.lower[k]] {
			sig.reasons[EvidenceReasonHedgedAttribution] = true
			sig.attributed = true
			return
		}
	}
	if name := capitalizedRun(s, j, 1); name != "" {
		sig.reasons[EvidenceReasonNamedAttribution] = true
		sig.attribution[EvidenceAttribution{Kind: AttributionNamed, Name: name}] = true
		sig.attributed = true
		return
	}
	if !isPer {
		// "according to the team" and similar: attributed, unnamed.
		sig.reasons[EvidenceReasonHedgedAttribution] = true
		sig.attributed = true
	}
}

// reportingVerb handles "reported" / "reporting" / "reports". A capitalized
// subject right before the verb is a named attribution ("Schefter
// reported"); otherwise the report is unnamed. "reports" is also a noun
// ("injury reports"), so it counts only with a named subject or "that".
func (c *EvidenceClassifier) reportingVerb(s evidenceSentence, i int, sig *evidenceSignals) {
	named := namedSubject(s, i)
	isNoun := c.reportNouns[s.lower[i]]
	followedByThat := i+1 < len(s.lower) && s.lower[i+1] == "that"
	switch {
	case named != "" && (i-1 > 0 || !isNoun):
		sig.reasons[EvidenceReasonNamedAttribution] = true
		sig.attribution[EvidenceAttribution{Kind: AttributionNamed, Name: named}] = true
		sig.attributed = true
	case !isNoun || followedByThat:
		sig.reasons[EvidenceReasonHedgedAttribution] = true
		sig.attributed = true
	}
}

// namedSubject returns the run of capitalized tokens right before position
// i ("NFL Network Ian Rapoport" before "reported"), or "".
func namedSubject(s evidenceSentence, i int) string {
	if i == 0 || s.opensClause(i) || !isCapitalized(s.cased[i-1]) || s.lower[i-1] == quoteToken {
		return ""
	}
	start := i - 1
	for start > 0 && !s.opensClause(start) && i-start < maxAttributionWords && isCapitalized(s.cased[start-1]) {
		start--
	}
	return boundedName(s.cased[start:i])
}

// speakerNear reports whether a speech verb has an identifiable speaker: a
// quote in the sentence, or a capitalized name right before or after it
// ("Moore said", "said Moore").
func (c *EvidenceClassifier) speakerNear(s evidenceSentence, i int) bool {
	for _, t := range s.lower {
		if t == quoteToken {
			return true
		}
	}
	if i > 0 && i-1 > 0 && isCapitalized(s.cased[i-1]) {
		return true
	}
	return i+1 < len(s.cased) && isCapitalized(s.cased[i+1])
}

// confirmationVerb decides whether a confirmation verb at i is an official
// confirmation: an official actor must be its subject (within the actor
// window before it, or after "by" in the passive), no unnamed source may
// stand between them ("a team source confirmed"), and it must not be
// negated ("has not confirmed", "declined to confirm").
func (c *EvidenceClassifier) confirmationVerb(s evidenceSentence, actorTokens []string, i, n int, sig *evidenceSignals) {
	actor := false
	for start := i - 1; start >= 0 && start >= i-confirmationActorWindow-3; start-- {
		p := phraseAt(actorTokens, start, c.actors)
		if p == nil {
			continue
		}
		end := start + len(p)
		if end > i || i-end > confirmationActorWindow {
			continue
		}
		if containsAnyPhrase(s.lower[end:i], c.source) || (end < len(s.lower) && phraseAt(s.lower, end, c.source) != nil) {
			return // the source confirmed, not the actor
		}
		actor = true
		break
	}
	if !actor {
		// Passive: "was confirmed by the Saints".
		for k := i + n; k < len(s.lower) && k <= i+n+1; k++ {
			if s.lower[k] != "by" {
				continue
			}
			for m := k + 1; m < len(actorTokens) && m <= k+3; m++ {
				if p := phraseAt(actorTokens, m, c.actors); p != nil {
					actor = !containsAnyPhrase(s.lower[k+1:m+len(p)], c.source) &&
						(m+len(p) >= len(s.lower) || phraseAt(s.lower, m+len(p), c.source) == nil)
					break
				}
			}
		}
	}
	if !actor {
		// A journalist or outlet confirming is attribution, not an official
		// confirmation ("NFL Network's Ian Rapoport confirmed").
		// Only "confirm" verbs: "NFL Network announced its crew" or "Shough
		// officially ruled out" attribute nothing.
		if !strings.HasPrefix(s.lower[i], "confirm") {
			return
		}
		if name := namedSubject(s, i); name != "" && !c.hasBefore(s.lower, i, negationWindow, c.negation) {
			sig.reasons[EvidenceReasonNamedAttribution] = true
			sig.attribution[EvidenceAttribution{Kind: AttributionNamed, Name: name}] = true
			sig.attributed = true
		}
		return
	}
	if c.hasBefore(s.lower, i, negationWindow, c.negation) {
		sig.reasons[EvidenceReasonNegatedConfirmation] = true
		sig.negated = true
		return
	}
	sig.reasons[EvidenceReasonOfficialConfirmation] = true
	sig.confirmed = true
}

// bylinePeople returns the person names in a feed byline. A byline that
// is a brand or a desk ("CBS Sports Staff", "NFL.com") is not a person and
// gives no attribution. Several authors may be joined by "and" or commas.
func (c *EvidenceClassifier) bylinePeople(author string) []string {
	author = cleanEvidenceText(author)
	if author == "" {
		return nil
	}
	var out []string
	for _, part := range splitAuthors(author) {
		cased := strings.Fields(normalizeRelevance(part, false))
		if len(cased) < 2 || len(cased) > 4 {
			continue
		}
		person := true
		for _, t := range cased {
			if !isCapitalized(t) || c.nonPerson[strings.ToLower(t)] || strings.IndexFunc(t, unicode.IsDigit) >= 0 {
				person = false
				break
			}
		}
		if person {
			if name := boundedName(cased); name != "" {
				out = append(out, name)
			}
		}
	}
	return out
}

func splitAuthors(s string) []string {
	s = strings.NewReplacer(" and ", ",", " & ", ",", ";", ",", "|", ",").Replace(s)
	return strings.Split(s, ",")
}

// hasBefore reports whether one of phrases ends within window tokens
// before position i (quoted spans excluded).
func (c *EvidenceClassifier) hasBefore(tokens []string, i, window int, phrases [][]string) bool {
	lo := i - window - 2
	if lo < 0 {
		lo = 0
	}
	for k := lo; k < i; k++ {
		if p := phraseAt(tokens, k, phrases); p != nil && k+len(p) <= i && i-(k+len(p)) < window {
			return true
		}
	}
	return false
}

// phraseAt returns the first phrase (longest first) that matches tokens at
// position i, or nil.
func phraseAt(tokens []string, i int, phrases [][]string) []string {
	for _, p := range phrases {
		if i+len(p) > len(tokens) {
			continue
		}
		ok := true
		for k, w := range p {
			if tokens[i+k] != w {
				ok = false
				break
			}
		}
		if ok {
			return p
		}
	}
	return nil
}

func containsAnyPhrase(tokens []string, phrases [][]string) bool {
	for i := range tokens {
		if phraseAt(tokens, i, phrases) != nil {
			return true
		}
	}
	return false
}

// maskPhrases returns a copy of tokens with every phrase occurrence blanked.
func maskPhrases(tokens []string, phrases [][]string) []string {
	out := append([]string(nil), tokens...)
	for i := 0; i < len(out); i++ {
		if p := phraseAt(tokens, i, phrases); p != nil {
			for k := range p {
				out[i+k] = ""
			}
			i += len(p) - 1
		}
	}
	return out
}

func isCapitalized(tok string) bool {
	r, _ := utf8.DecodeRuneInString(tok)
	return unicode.IsUpper(r)
}

// capitalizedRun returns the run of capitalized tokens starting at j (at
// least min tokens) within one clause, bounded, or "".
func capitalizedRun(s evidenceSentence, j, minWords int) string {
	end := j
	for end < len(s.cased) && end-j < maxAttributionWords && isCapitalized(s.cased[end]) && (end == j || !s.opensClause(end)) {
		end++
	}
	if end-j < minWords {
		return ""
	}
	return boundedName(s.cased[j:end])
}

func boundedName(tokens []string) string {
	name := strings.Join(tokens, " ")
	if r := []rune(name); len(r) > maxAttributionRunes {
		name = strings.TrimSpace(string(r[:maxAttributionRunes]))
	}
	return name
}

func sortedAttributions(m map[EvidenceAttribution]bool) []EvidenceAttribution {
	if len(m) == 0 {
		return nil
	}
	out := make([]EvidenceAttribution, 0, len(m))
	for a := range m {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > maxAttributions {
		out = out[:maxAttributions]
	}
	return out
}

// ArticleEvidenceInput returns the evidence input of an article. The display
// title keeps the feed's original casing, which the attribution rules read.
func ArticleEvidenceInput(a Article) EvidenceInput {
	return EvidenceInput{Title: a.Display(), Summary: a.Summary, Author: a.Author}
}

// maxBylineRunes bounds a stored byline.
const maxBylineRunes = 120

// SanitizeByline returns a feed byline safe to store and classify: markup
// stripped, e-mail addresses and a leading "By" removed, whitespace
// collapsed and the length bounded. Only names are kept, never contact
// details.
func SanitizeByline(s string) string {
	s = cleanEvidenceText(s)
	if s == "" {
		return ""
	}
	words := strings.Fields(s)
	kept := words[:0]
	for _, w := range words {
		if strings.Contains(w, "@") {
			continue
		}
		kept = append(kept, strings.Trim(w, "()<>[]"))
	}
	if len(kept) > 0 && strings.EqualFold(kept[0], "by") {
		kept = kept[1:]
	}
	out := strings.TrimSpace(strings.Join(kept, " "))
	out = strings.Trim(out, " ,;|-")
	if r := []rune(out); len(r) > maxBylineRunes {
		out = strings.TrimSpace(string(r[:maxBylineRunes]))
	}
	return out
}
