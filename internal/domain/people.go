package domain

import (
	"html"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// PeopleConfig tunes dynamic people extraction (issue #264 / NEWS-03). It is
// loaded from conf/entities.yaml: there is no roster and no vocabulary in
// code, only the heuristics below.
type PeopleConfig struct {
	// MinSources is the number of distinct sources that must mention a
	// candidate (without a strong signal) before it is published as a person.
	MinSources int
	// Stopwords are words (case-insensitive) that can never be part of a
	// person's name: weekdays, months, leagues, events, generic headline words.
	Stopwords []string
	// RolePrefixes are words that, right before a name, mark it as a person
	// (e.g. "QB", "coach", "GM"). Case-insensitive.
	RolePrefixes []string
	// BlockedNames are full phrases that look like names but are not people
	// (e.g. "Monday Night", "Super Bowl"). Case-insensitive.
	BlockedNames []string
	// Aliases map a variant to its canonical name (e.g. "Pat Mahomes" ->
	// "Patrick Mahomes").
	Aliases map[string]string
}

// PersonStrength classifies the evidence behind a person candidate.
type PersonStrength int

const (
	// PersonWeak comes from a title-cased headline, where capitalised words
	// are not evidence of a proper noun. Used only if promoted elsewhere.
	PersonWeak PersonStrength = iota
	// PersonNormal comes from sentence-cased text (a mid-sentence proper noun).
	PersonNormal
	// PersonStrong is preceded by a role ("QB Joe Burrow"), a team possessive
	// ("Titans' Cam Ward") or a quote attribution ("said Andy Reid").
	PersonStrong
)

// PersonCandidate is one person mention extracted from a text.
type PersonCandidate struct {
	Ref      EntityRef
	Strength PersonStrength
	// TitleCase is true when the mention comes from a title-cased headline,
	// where capitalisation (and even a role prefix) is weaker evidence.
	TitleCase bool
}

// PersonExtractor extracts person names from news titles and summaries
// without a roster (issue #264). It is deterministic and explainable: every
// candidate comes from capitalised tokens, filtered by the configured
// stopwords, team names (conf/teams.yaml) and source names (conf/sources.yaml).
type PersonExtractor struct {
	minSources int
	stop       map[string]bool
	roles      map[string]bool
	blocked    map[string]bool
	aliases    map[string]string // lowercased variant -> canonical
	excluded   [][]string        // lowercased token phrases that are never people
	teamWords  map[string]bool   // single words that name a team (short names)
	// registry is the controlled entity registry (issue #32 / HS-032):
	// mentions of registry names/aliases resolve to their canonical, stable
	// identity and are always published; a shared alias without team context
	// is never attached.
	registry *EntityRegistry
}

// SetEntityRegistry attaches the controlled entity registry (issue #32 /
// HS-032). A nil registry keeps the pure dynamic behaviour (issue #264).
func (e *PersonExtractor) SetEntityRegistry(r *EntityRegistry) { e.registry = r }

var (
	// personTokenRe matches word tokens, keeping inner apostrophes, hyphens
	// and initials ("Ja'Marr", "Smith-Njigba", "A.J.").
	personTokenRe = regexp.MustCompile(`[\p{L}\p{N}](?:[\p{L}\p{N}'’\-]|\.[\p{L}])*\.?|[.!?:;|,"“”()\[\]–—]`)
	initialsRe    = regexp.MustCompile(`^(?:\p{Lu}\.){1,3}$`)
	suffixes      = map[string]bool{"jr": true, "jr.": true, "sr": true, "sr.": true, "ii": true, "iii": true, "iv": true}
	quoteVerbs    = map[string]bool{"said": true, "says": true, "told": true, "tells": true, "added": true, "explained": true}
)

// NewPersonExtractor builds an extractor. teams and sourceNames provide the
// phrases that are never people (team names, short names, cities, aliases and
// publication names).
func NewPersonExtractor(cfg PeopleConfig, teams *TeamRegistry, sourceNames []string) *PersonExtractor {
	e := &PersonExtractor{
		minSources: cfg.MinSources,
		stop:       lowerSet(cfg.Stopwords),
		roles:      lowerSet(cfg.RolePrefixes),
		blocked:    lowerSet(cfg.BlockedNames),
		aliases:    make(map[string]string, len(cfg.Aliases)),
		teamWords:  make(map[string]bool),
	}
	if e.minSources <= 0 {
		e.minSources = 2
	}
	for variant, canonical := range cfg.Aliases {
		e.aliases[strings.ToLower(strings.TrimSpace(variant))] = strings.TrimSpace(canonical)
	}
	if teams != nil {
		for _, t := range teams.All() {
			e.excludePhrase(t.Name)
			e.excludePhrase(t.ShortName)
			if city := strings.TrimSpace(strings.TrimSuffix(t.Name, t.ShortName)); city != "" {
				e.excludePhrase(city)
			}
			for _, a := range t.Aliases {
				e.excludePhrase(a)
			}
			e.teamWords[strings.ToLower(t.ShortName)] = true
		}
	}
	for _, s := range sourceNames {
		e.excludePhrase(s)
	}
	return e
}

func (e *PersonExtractor) excludePhrase(p string) {
	words := strings.Fields(strings.ToLower(p))
	if len(words) > 0 {
		e.excluded = append(e.excluded, words)
	}
}

// Candidates extracts person candidates from a title and a summary.
func (e *PersonExtractor) Candidates(title, summary string) []PersonCandidate {
	var out []PersonCandidate
	out = append(out, e.extract(title, isTitleCased(title))...)
	out = append(out, e.extract(summary, false)...)
	return out
}

type personToken struct {
	text  string
	punct bool
}

func tokenizePeopleText(text string) []personToken {
	text = html.UnescapeString(text)
	text = strings.NewReplacer("’", "'", "‘", "'", " ", " ").Replace(text)
	var toks []personToken
	for _, m := range personTokenRe.FindAllString(text, -1) {
		// A period inside a word that is not an initial ("Mendoza.Raiders",
		// a missing space in the feed) ends the token.
		if dot := strings.Index(m, "."); dot >= 2 && dot < len(m)-1 && !initialsRe.MatchString(m) {
			toks = append(toks, personToken{text: m[:dot]}, personToken{text: ".", punct: true})
			m = m[dot+1:]
		}
		r := []rune(m)
		toks = append(toks, personToken{text: m, punct: len(r) == 1 && !unicode.IsLetter(r[0]) && !unicode.IsDigit(r[0])})
	}
	return toks
}

func (e *PersonExtractor) extract(text string, titleCase bool) []PersonCandidate {
	toks := tokenizePeopleText(text)
	var out []PersonCandidate
	for i := 0; i < len(toks); {
		if !e.isNameToken(toks[i].text) {
			i++
			continue
		}
		j := i
		for j < len(toks) && e.isNameToken(toks[j].text) {
			j++
		}
		out = append(out, e.fromRun(toks, i, j, titleCase)...)
		i = j
	}
	return out
}

// isNameToken reports whether a token can belong to a name: capitalised
// word, initials ("A.J."), a short all-caps first name ("DK", "CJ") or a
// generational suffix. Stopwords and roles never can.
func (e *PersonExtractor) isNameToken(tok string) bool {
	low := strings.ToLower(strings.TrimRight(tok, "."))
	if e.stop[low] || e.roles[low] {
		return false
	}
	if suffixes[strings.ToLower(tok)] {
		return true
	}
	r := []rune(tok)
	if len(r) == 0 || !unicode.IsUpper(r[0]) {
		return false
	}
	if initialsRe.MatchString(tok) {
		return true
	}
	hasLower := false
	for _, c := range r {
		if unicode.IsLower(c) {
			hasLower = true
			break
		}
	}
	if hasLower {
		return !strings.HasSuffix(tok, ".") // a trailing period ends a sentence
	}
	// All caps: only 2-letter forms like "DK", "CJ", "AJ" (roles are excluded above).
	return len(r) == 2
}

func (e *PersonExtractor) fromRun(toks []personToken, i, j int, titleCase bool) []PersonCandidate {
	words := make([]string, 0, j-i)
	for k := i; k < j; k++ {
		words = append(words, toks[k].text)
	}
	// A trailing possessive ends the name: "Watson's" -> "Watson".
	last := words[len(words)-1]
	for _, suf := range []string{"'s", "'"} {
		if strings.HasSuffix(last, suf) && len(last) > len(suf) {
			words[len(words)-1] = strings.TrimSuffix(last, suf)
			break
		}
	}
	// A possessive inside the run splits it: "Titans' Cam Ward" -> team + name.
	for k := 0; k < len(words)-1; k++ {
		if strings.HasSuffix(words[k], "'s") || strings.HasSuffix(words[k], "'") {
			owner := strings.ToLower(strings.TrimSuffix(strings.TrimSuffix(words[k], "'s"), "'"))
			rest := e.fromRun(toks, i+k+1, j, titleCase)
			if e.teamWords[owner] {
				for n := range rest {
					rest[n].Strength = PersonStrong
				}
			}
			return rest
		}
	}

	// In a title-cased headline the capitalised run usually continues past
	// the name ("Brock Purdy Uncertain For..."): keep the first two words,
	// plus a generational suffix.
	if titleCase && len(words) > 2 {
		keep := 2
		if suffixes[strings.ToLower(words[2])] {
			keep = 3
		}
		words = words[:keep]
	}

	strength := PersonNormal
	if titleCase {
		strength = PersonWeak
	}
	if i > 0 && !toks[i-1].punct {
		prev := strings.ToLower(toks[i-1].text)
		if e.roles[prev] || quoteVerbs[prev] {
			strength = PersonStrong
		}
		if strings.HasSuffix(prev, "'") || strings.HasSuffix(prev, "'s") {
			if e.teamWords[strings.TrimSuffix(strings.TrimSuffix(prev, "'s"), "'")] {
				strength = PersonStrong
			}
		}
	}
	if j < len(toks) && !toks[j].punct && quoteVerbs[strings.ToLower(toks[j].text)] && !titleCase {
		strength = PersonStrong
	}
	// Sentence-start capitalisation is not evidence in sentence-cased text.
	if strength == PersonNormal && (i == 0 || toks[i-1].punct) && !titleCase {
		strength = PersonWeak
	}

	name, ok := e.validName(words)
	if !ok {
		return nil
	}
	ref, ok := NewEntityRef(name)
	if !ok {
		return nil
	}
	return []PersonCandidate{{Ref: ref, Strength: strength, TitleCase: titleCase}}
}

// validName checks the token run and returns the canonical display name.
func (e *PersonExtractor) validName(words []string) (string, bool) {
	// Drop a leading generational suffix (cannot start a name).
	for len(words) > 0 && suffixes[strings.ToLower(words[0])] {
		words = words[1:]
	}
	n := len(words)
	core := n
	if n > 0 && suffixes[strings.ToLower(words[n-1])] {
		core = n - 1
	}
	if core < 2 || core > 3 {
		return "", false
	}
	name := strings.Join(words, " ")
	low := strings.ToLower(name)
	if canonical, ok := e.aliases[low]; ok {
		return canonical, true
	}
	if e.blocked[low] {
		return "", false
	}
	lw := strings.Fields(low)
	for _, phrase := range e.excluded {
		if containsPhrase(lw, phrase) {
			return "", false
		}
	}
	return name, true
}

func containsPhrase(words, phrase []string) bool {
	if len(phrase) == 0 || len(phrase) > len(words) {
		return false
	}
	for i := 0; i+len(phrase) <= len(words); i++ {
		match := true
		for k := range phrase {
			if words[i+k] != phrase[k] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// isTitleCased reports whether a headline capitalises most of its longer
// words, in which case capitalisation is not evidence of a proper noun.
func isTitleCased(text string) bool {
	total, upper := 0, 0
	for _, t := range tokenizePeopleText(text) {
		if t.punct || len([]rune(t.text)) <= 3 {
			continue
		}
		total++
		if unicode.IsUpper([]rune(t.text)[0]) {
			upper++
		}
	}
	return total >= 3 && float64(upper)/float64(total) >= 0.6
}

// PersonDecision explains why a candidate was or was not published.
type PersonDecision struct {
	Ref     EntityRef `json:"person"`
	Sources int       `json:"sources"`
	Stories int       `json:"stories"`
	Strong  bool      `json:"strong"`
	// Registry marks a candidate resolved by the controlled entity registry
	// (issue #32): its identity is confidently known and it is always
	// published.
	Registry  bool `json:"registry,omitempty"`
	Published bool `json:"published"`
}

// AssignPeople extracts candidates from every story and returns the people
// to attach to each story ID, plus one decision per candidate for
// diagnostics. A candidate is published when it has a strong signal in
// sentence-cased text, or when at least MinSources distinct sources mention
// it with evidence (a sentence-cased mention, or a strong title-case one
// such as "QB Joe Burrow"). Plain title-case mentions are attached only to
// people published on other evidence.
func (e *PersonExtractor) AssignPeople(stories []Story) (map[string][]EntityRef, []PersonDecision) {
	type stat struct {
		name     map[string]int
		sources  map[string]bool
		stories  int
		strong   bool
		registry bool
	}
	stats := map[string]*stat{}
	perStory := make(map[string][]PersonCandidate, len(stories))
	for _, s := range stories {
		cands := e.Candidates(s.Display(), s.Summary)
		if e.registry != nil {
			// Issue #32: resolve registry names to their canonical identity
			// (phrase matches on configured aliases, plus dynamic candidates
			// that name a registry entity), and drop mentions of a shared
			// alias the story context cannot disambiguate — an arbitrary
			// name never becomes an entity.
			var storyTeam string
			if len(s.Teams) == 1 {
				storyTeam = s.Teams[0]
			}
			cands = e.registryPass(s, storyTeam, cands)
		}
		perStory[s.ID] = cands
		seen := map[string]bool{}
		for _, c := range cands {
			st := stats[c.Ref.Slug]
			if st == nil {
				st = &stat{name: map[string]int{}, sources: map[string]bool{}}
				stats[c.Ref.Slug] = st
			}
			st.name[c.Ref.Name]++
			if c.Strength >= PersonNormal {
				st.sources[s.Source] = true
			}
			if c.Strength == PersonStrong && !c.TitleCase {
				st.strong = true
			}
			if e.registry != nil && e.registry.Knows(c.Ref.Name) {
				st.registry = true
			}
			if !seen[c.Ref.Slug] {
				st.stories++
				seen[c.Ref.Slug] = true
			}
		}
	}

	published := map[string]EntityRef{}
	decisions := make([]PersonDecision, 0, len(stats))
	for slug, st := range stats {
		ok := st.strong || st.registry || len(st.sources) >= e.minSources
		ref := EntityRef{Slug: slug, Name: mostFrequent(st.name)}
		if ok {
			published[slug] = ref
		}
		decisions = append(decisions, PersonDecision{Ref: ref, Sources: len(st.sources), Stories: st.stories, Strong: st.strong, Registry: st.registry, Published: ok})
	}
	sort.Slice(decisions, func(i, j int) bool {
		if decisions[i].Stories != decisions[j].Stories {
			return decisions[i].Stories > decisions[j].Stories
		}
		return decisions[i].Ref.Slug < decisions[j].Ref.Slug
	})

	out := make(map[string][]EntityRef, len(stories))
	for id, cands := range perStory {
		var refs []EntityRef
		for _, c := range cands {
			if ref, ok := published[c.Ref.Slug]; ok {
				refs = MergeEntityRefs(refs, []EntityRef{ref})
			}
		}
		if len(refs) > 0 {
			out[id] = refs
		}
	}
	return out, decisions
}

// registryPass applies the controlled entity registry (issue #32) to one
// story: it adds exact phrase matches of configured aliases (the one-word
// "Mahomes" never reaches the dynamic extractor, which needs multi-word
// runs), canonicalises dynamic candidates that name a registry entity, and
// drops ambiguous mentions the team context and time cannot resolve.
func (e *PersonExtractor) registryPass(s Story, team string, cands []PersonCandidate) []PersonCandidate {
	var out []PersonCandidate
	seenSlug := map[string]bool{}
	titleCase := isTitleCased(s.Display())
	for _, text := range []string{s.Display(), s.Summary} {
		low := strings.ToLower(text)
		used := make([]bool, len(low))
		for _, alias := range e.registry.Aliases() {
			a := strings.ToLower(strings.TrimSpace(alias))
			if a == "" {
				continue
			}
			from := 0
			for {
				idx := strings.Index(low[from:], a)
				if idx < 0 {
					break
				}
				start, end := from+idx, from+idx+len(a)
				from = end
				if (start > 0 && isWordRuneAt(low, start-1)) || (end < len(low) && isWordRuneAt(low, end)) {
					continue // not a whole-word mention
				}
				covered := false
				for i := start; i < end; i++ {
					if used[i] {
						covered = true
						break
					}
				}
				if covered {
					continue // a longer alias already claimed this mention
				}
				ent, ok := e.registry.Resolve(alias, team, s.PublishedAt)
				if !ok {
					continue // ambiguous without context: never attached
				}
				for i := start; i < end; i++ {
					used[i] = true
				}
				if !seenSlug[ent.Slug] {
					seenSlug[ent.Slug] = true
					out = append(out, PersonCandidate{Ref: ent.Ref(), Strength: PersonStrong, TitleCase: titleCase})
				}
			}
		}
	}
	for _, c := range cands {
		if ent, ok := e.registry.Resolve(c.Ref.Name, team, s.PublishedAt); ok {
			if !seenSlug[ent.Slug] {
				seenSlug[ent.Slug] = true
				out = append(out, PersonCandidate{Ref: ent.Ref(), Strength: PersonStrong, TitleCase: c.TitleCase})
			}
			continue
		}
		if e.registry.Knows(c.Ref.Name) {
			continue // ambiguous shared name: never attached
		}
		out = append(out, c)
	}
	return out
}

// isWordRuneAt reports whether the rune starting at byte i of s is a letter
// or digit, so an alias only matches on whole word boundaries.
func isWordRuneAt(s string, i int) bool {
	if i < 0 || i >= len(s) {
		return false
	}
	if s[i] < utf8.RuneSelf {
		return unicode.IsLetter(rune(s[i])) || unicode.IsDigit(rune(s[i]))
	}
	r, _ := utf8.DecodeRuneInString(s[i:])
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func mostFrequent(counts map[string]int) string {
	best, bestN := "", -1
	for name, n := range counts {
		if n > bestN || (n == bestN && name < best) {
			best, bestN = name, n
		}
	}
	return best
}

func lowerSet(words []string) map[string]bool {
	set := make(map[string]bool, len(words))
	for _, w := range words {
		if w = strings.ToLower(strings.TrimSpace(w)); w != "" {
			set[w] = true
		}
	}
	return set
}
