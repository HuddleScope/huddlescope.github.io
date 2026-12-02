package domain

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
)

// Issue #336 (GATE-03): team attribution. A team is attached to a story only
// when the story is about it, not whenever one of its aliases appears in the
// text. Every mention is typed (which alias kind matched, in which field, in
// which role) so an attribution can always be traced back to its evidence.

// TeamAliasKind is the strength of the alias that matched.
type TeamAliasKind string

const (
	// TeamAliasFullName is the full team name or a qualified form of the
	// nickname ("Atlanta Falcons", "NY Giants"): unambiguous on its own.
	TeamAliasFullName TeamAliasKind = "full_name"
	// TeamAliasNickname is a bare nickname ("Falcons", "Giants", "Niners").
	// Several are shared with other leagues, so it only counts in an NFL
	// context.
	TeamAliasNickname TeamAliasKind = "nickname"
	// TeamAliasCity is a city or region alias ("Green Bay", "Washington").
	// It is also a place or a surname ("Parker Washington"), so it only
	// corroborates a team named by another alias in the same story.
	TeamAliasCity TeamAliasKind = "city"
	// TeamAliasAbbreviation is the official abbreviation ("ATL"). It is
	// matched case-sensitively on the original text, never in an all-caps
	// field, and only counts in an NFL context.
	TeamAliasAbbreviation TeamAliasKind = "abbreviation"
)

// TeamMentionRole says how a mention relates to the story.
type TeamMentionRole string

const (
	// TeamRolePrimary is a mention in the headline: the story's subject.
	TeamRolePrimary TeamMentionRole = "primary"
	// TeamRoleSecondary is a mention in the summary (an opponent, a trade
	// partner): still directly involved in the news.
	TeamRoleSecondary TeamMentionRole = "secondary"
	// TeamRoleBackground is a historical or background affiliation ("a
	// former Atlanta Falcons head coach"): never attributed.
	TeamRoleBackground TeamMentionRole = "background"
)

// Reasons a mention is not attributed.
const (
	TeamReasonBackground         = "background_mention"
	TeamReasonNoNFLContext       = "weak_alias_without_nfl_context"
	TeamReasonCityUncorroborated = "city_alias_uncorroborated"
	TeamReasonAttributed         = "attributed"
	TeamReasonNotAdmitted        = "entry_not_admitted"
	teamFieldTitle               = "title"
	teamFieldSummary             = "summary"
	teamContextWindow            = 4
	defaultBackgroundClauseGap   = 3
	teamMaskToken                = "_"
	teamCoordinationConjunction  = "and"
)

// TeamAttributionRules configure how background mentions are recognized
// (conf/teams.yaml, `attribution:`). All phrases are matched on normalized
// whole tokens.
type TeamAttributionRules struct {
	// BackgroundPrefixes make an immediately following team mention
	// background ("former", "ex": "former Falcons coach").
	BackgroundPrefixes []string
	// BackgroundClauses make a team mention background when it follows the
	// clause within MaxClauseGap tokens ("who coached the Falcons").
	BackgroundClauses []string
	// MaxClauseGap bounds the tokens between a clause and the team (0:
	// default 3).
	MaxClauseGap int
}

// TeamAttributionInput is the story text attribution reads.
type TeamAttributionInput struct {
	Title   string
	Summary string
	// NFLContext is true when the story was admitted as NFL news. Without it
	// only full team names are attributed: a nickname, city or abbreviation
	// alone never creates a team association.
	NFLContext bool
}

// TeamMention is one matched alias, with its evidence.
type TeamMention struct {
	Slug       string          `json:"slug"`
	Field      string          `json:"field"`
	Matched    string          `json:"matched"`
	Kind       TeamAliasKind   `json:"kind"`
	Role       TeamMentionRole `json:"role"`
	Cue        string          `json:"cue,omitempty"`
	Context    string          `json:"context"`
	Attributed bool            `json:"attributed"`
	Reason     string          `json:"reason"`
}

// TeamAttribution is the outcome: the attributed team slugs (sorted) and
// every mention found, attributed or not, in text order (headline first).
type TeamAttribution struct {
	Teams []string `json:"teams"`
	// Background are teams mentioned only as background affiliations and
	// not attributed (sorted): a clustering hint, never a team page.
	Background []string      `json:"background,omitempty"`
	Mentions   []TeamMention `json:"mentions,omitempty"`
}

// teamPhrase is one alias as normalized tokens.
type teamPhrase struct {
	tokens []string
	slug   string
	kind   TeamAliasKind
	// upperLead is set for an abbreviation-qualified alias ("NO Saints"):
	// its first token must be written in upper case in the original text,
	// so "no saints" in ordinary prose never matches.
	upperLead string
}

// teamAttributor holds the compiled attribution tables of a registry.
type teamAttributor struct {
	phrases       []teamPhrase      // longest first, then lexical
	abbreviations map[string]string // upper-case abbreviation -> slug
	masks         [][]string        // other-sport names, longest first
	prefixes      [][]string        // background prefixes
	clauses       [][]string        // background clauses
	maxGap        int               // tokens allowed between clause and team
}

// classifyAlias returns the kind of a normalized alias of t.
func classifyAlias(t *Team, alias string) TeamAliasKind {
	name := NormalizeRelevanceText(t.Name)
	short := NormalizeRelevanceText(t.ShortName)
	city := strings.TrimSpace(strings.TrimSuffix(name, short))
	abbr := NormalizeRelevanceText(t.Abbreviation)
	switch {
	case alias == name:
		return TeamAliasFullName
	case city != "" && city != name && alias == city:
		return TeamAliasCity
	case short != "" && alias != short && strings.HasSuffix(alias, " "+short):
		// A qualified nickname ("ny giants") is as strong as the full name,
		// unless the qualifier is the abbreviation ("no saints", "atl
		// falcons"), which reads as ordinary words once lower-cased.
		if strings.TrimSpace(strings.TrimSuffix(alias, short)) == abbr {
			return TeamAliasNickname
		}
		return TeamAliasFullName
	default:
		return TeamAliasNickname
	}
}

// newTeamAttributor builds the attribution tables. Teams are read in slug
// order and the first team to claim a phrase keeps it, so the tables never
// depend on input order.
func newTeamAttributor(teams map[string]*Team, rules TeamAttributionRules) (*teamAttributor, error) {
	a := &teamAttributor{abbreviations: map[string]string{}, maxGap: rules.MaxClauseGap}
	if a.maxGap < 0 {
		return nil, fmt.Errorf("team attribution: max_clause_gap must be >= 0")
	}
	if a.maxGap == 0 {
		a.maxGap = defaultBackgroundClauseGap
	}
	slugs := make([]string, 0, len(teams))
	for s := range teams {
		slugs = append(slugs, s)
	}
	sort.Strings(slugs)

	owner := map[string]bool{}
	addPhrase := func(raw, slug string, t *Team) {
		p := NormalizeRelevanceText(raw)
		// An abbreviation is matched case-sensitively only, never as a
		// lower-case phrase: "atl" or "no" in ordinary text never maps.
		if p == "" || owner[p] || p == NormalizeRelevanceText(t.Abbreviation) {
			return
		}
		owner[p] = true
		tp := teamPhrase{tokens: strings.Fields(p), slug: slug, kind: classifyAlias(t, p)}
		if ab := NormalizeRelevanceText(t.Abbreviation); len(tp.tokens) > 1 && tp.tokens[0] == ab {
			tp.upperLead = strings.ToUpper(ab)
		}
		a.phrases = append(a.phrases, tp)
	}
	seenMask := map[string]bool{}
	for _, slug := range slugs {
		t := teams[slug]
		addPhrase(t.Name, slug, t)
		addPhrase(t.ShortName, slug, t)
		for _, al := range t.Aliases {
			addPhrase(al, slug, t)
		}
		if ab := strings.ToUpper(strings.TrimSpace(t.Abbreviation)); ab != "" {
			if _, taken := a.abbreviations[ab]; !taken {
				a.abbreviations[ab] = slug
			}
		}
		for _, raw := range t.OtherSportNames {
			p := NormalizeRelevanceText(raw)
			if p == "" {
				return nil, fmt.Errorf("team %s: empty other_sport_names entry %q", slug, raw)
			}
			if !seenMask[p] {
				seenMask[p] = true
				a.masks = append(a.masks, strings.Fields(p))
			}
		}
	}
	sort.Slice(a.phrases, func(i, j int) bool {
		x, y := a.phrases[i].tokens, a.phrases[j].tokens
		if len(x) != len(y) {
			return len(x) > len(y)
		}
		return strings.Join(x, " ") < strings.Join(y, " ")
	})
	sortLongestFirst(a.masks)

	var err error
	if a.prefixes, err = tokenPhrases(rules.BackgroundPrefixes, "background_prefixes"); err != nil {
		return nil, err
	}
	if a.clauses, err = tokenPhrases(rules.BackgroundClauses, "background_clauses"); err != nil {
		return nil, err
	}
	return a, nil
}

func tokenPhrases(raw []string, field string) ([][]string, error) {
	seen := map[string]bool{}
	var out [][]string
	for _, r := range raw {
		p := NormalizeRelevanceText(r)
		if p == "" {
			return nil, fmt.Errorf("team attribution: empty %s entry %q", field, r)
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, strings.Fields(p))
		}
	}
	sortLongestFirst(out)
	return out, nil
}

func sortLongestFirst(ps [][]string) {
	sort.Slice(ps, func(i, j int) bool {
		if len(ps[i]) != len(ps[j]) {
			return len(ps[i]) > len(ps[j])
		}
		return strings.Join(ps[i], " ") < strings.Join(ps[j], " ")
	})
}

// fieldMention is a mention with its token span, before role assignment.
type fieldMention struct {
	TeamMention
	start, end int
}

// attribute runs attribution over both fields.
func (a *teamAttributor) attribute(in TeamAttributionInput) TeamAttribution {
	var mentions []TeamMention
	for _, f := range []struct{ name, text string }{{teamFieldTitle, in.Title}, {teamFieldSummary, in.Summary}} {
		for _, m := range a.scanField(f.name, f.text, in.NFLContext) {
			mentions = append(mentions, m.TeamMention)
		}
	}
	// A city alias only corroborates: it is attributed when the same team is
	// also attributed through a non-city alias.
	named := map[string]bool{}
	for _, m := range mentions {
		if m.Attributed && m.Kind != TeamAliasCity {
			named[m.Slug] = true
		}
	}
	attributed := map[string]bool{}
	for i := range mentions {
		m := &mentions[i]
		if m.Attributed && m.Kind == TeamAliasCity && !named[m.Slug] {
			m.Attributed, m.Reason = false, TeamReasonCityUncorroborated
		}
		if m.Attributed {
			attributed[m.Slug] = true
		}
	}
	teams := make([]string, 0, len(attributed))
	for s := range attributed {
		teams = append(teams, s)
	}
	sort.Strings(teams)
	var background []string
	seen := map[string]bool{}
	for _, m := range mentions {
		if m.Role == TeamRoleBackground && !attributed[m.Slug] && !seen[m.Slug] {
			seen[m.Slug] = true
			background = append(background, m.Slug)
		}
	}
	sort.Strings(background)
	return TeamAttribution{Teams: teams, Background: background, Mentions: mentions}
}

// scanField finds every team mention in one field and decides, for each,
// its role and whether it is attributed.
func (a *teamAttributor) scanField(field, text string, nflContext bool) []fieldMention {
	lower := strings.Fields(normalizeRelevance(text, true))
	orig := strings.Fields(normalizeRelevance(text, false))
	if len(lower) == 0 || len(lower) != len(orig) {
		return nil
	}
	// Other-sport names ("Florida Panthers", "San Francisco Giants") are
	// masked first so the NFL nickname inside them never matches.
	toks := append([]string(nil), lower...)
	for i := 0; i < len(toks); i++ {
		for _, m := range a.masks {
			if i+len(m) <= len(toks) && tokensEqual(toks[i:i+len(m)], m) {
				for j := i; j < i+len(m); j++ {
					toks[j] = teamMaskToken
				}
				i += len(m) - 1
				break
			}
		}
	}
	shouting := a.shouting(text, orig)

	var found []fieldMention
	for i := 0; i < len(toks); i++ {
		matched := false
		for _, p := range a.phrases {
			n := len(p.tokens)
			if i+n <= len(toks) && tokensEqual(toks[i:i+n], p.tokens) &&
				(p.upperLead == "" || (!shouting && orig[i] == p.upperLead)) {
				found = append(found, fieldMention{
					TeamMention: TeamMention{Slug: p.slug, Field: field, Matched: strings.Join(p.tokens, " "), Kind: p.kind},
					start:       i, end: i + n,
				})
				i += n - 1
				matched = true
				break
			}
		}
		if matched || shouting || toks[i] == teamMaskToken {
			continue
		}
		if slug, ok := a.abbreviations[orig[i]]; ok {
			found = append(found, fieldMention{
				TeamMention: TeamMention{Slug: slug, Field: field, Matched: orig[i], Kind: TeamAliasAbbreviation},
				start:       i, end: i + 1,
			})
		}
	}

	for k := range found {
		m := &found[k]
		m.Context = tokenWindow(lower, m.start, m.end)
		if cue := a.backgroundCue(toks, m.start); cue != "" {
			m.Role, m.Cue = TeamRoleBackground, cue
		} else if k > 0 && found[k-1].Role == TeamRoleBackground && coordinated(toks, found[k-1].end, m.start) {
			// "a former Atlanta Falcons and Seattle Seahawks head coach":
			// the background cue covers the whole list.
			m.Role, m.Cue = TeamRoleBackground, found[k-1].Cue
		} else if field == teamFieldTitle {
			m.Role = TeamRolePrimary
		} else {
			m.Role = TeamRoleSecondary
		}
		switch {
		case m.Role == TeamRoleBackground:
			m.Reason = TeamReasonBackground
		case m.Kind != TeamAliasFullName && !nflContext:
			m.Reason = TeamReasonNoNFLContext
		default:
			m.Attributed, m.Reason = true, TeamReasonAttributed
		}
	}
	return found
}

// backgroundCue returns the background prefix or clause that governs a
// mention starting at token start, or "".
func (a *teamAttributor) backgroundCue(toks []string, start int) string {
	before := toks[:start]
	for _, p := range a.prefixes {
		if len(p) <= len(before) && tokensEqual(before[len(before)-len(p):], p) {
			return strings.Join(p, " ")
		}
	}
	for gap := 0; gap <= a.maxGap && gap <= len(before); gap++ {
		end := len(before) - gap
		for _, c := range a.clauses {
			if len(c) <= end && tokensEqual(before[end-len(c):end], c) {
				return strings.Join(c, " ")
			}
		}
	}
	return ""
}

// coordinated reports whether the tokens between two mentions only join them
// into one list ("Falcons and Seahawks", "Falcons, Seahawks").
func coordinated(toks []string, from, to int) bool {
	for _, t := range toks[from:to] {
		if t != teamCoordinationConjunction && t != "or" && t != "the" {
			return false
		}
	}
	return true
}

func tokenWindow(toks []string, start, end int) string {
	lo, hi := start-teamContextWindow, end+teamContextWindow
	if lo < 0 {
		lo = 0
	}
	if hi > len(toks) {
		hi = len(toks)
	}
	return strings.Join(toks[lo:hi], " ")
}

// shouting reports whether a field is written in capitals throughout ("JIM
// MORA FIRED"): its upper-case words are not abbreviations. A field made only
// of abbreviations ("NYG") is not shouting.
func (a *teamAttributor) shouting(text string, orig []string) bool {
	for _, r := range text {
		if unicode.IsLower(r) {
			return false
		}
	}
	for _, t := range orig {
		if _, ok := a.abbreviations[t]; !ok && strings.ToLower(t) != t {
			return true
		}
	}
	return false
}

// AttributionTrace is the reproducible trace of one entry through admission
// and team attribution, as ingest runs them (issue #336): the classifier
// decision, the admission decision under the source's policy, and the teams
// attributed with every mention found. Teams is empty unless the entry is
// admitted: a team never overrides a rejected or ambiguous decision.
type AttributionTrace struct {
	Relevance RelevanceResult   `json:"relevance"`
	Policy    AdmissionPolicy   `json:"policy"`
	Admission RelevanceDecision `json:"admission"`
	Teams     []string          `json:"teams"`
	Mentions  []TeamMention     `json:"mentions,omitempty"`
}

// TraceAttribution classifies an entry, admits it under policy and, when
// admitted, attributes its teams. Mentions are always traced; without
// admission they are evaluated without NFL context and none is attributed.
func TraceAttribution(c *RelevanceClassifier, policy AdmissionPolicy, reg *TeamRegistry, in RelevanceInput) AttributionTrace {
	res := c.Classify(in)
	tr := AttributionTrace{Relevance: res, Policy: policy, Admission: policy.Admit(res), Teams: []string{}}
	admitted := tr.Admission == RelevanceAcceptNFL
	attr := reg.Attribute(TeamAttributionInput{Title: in.Title, Summary: SanitizeHTML(in.Summary, 1024), NFLContext: admitted})
	tr.Mentions = attr.Mentions
	if admitted {
		tr.Teams = attr.Teams
	} else {
		for i := range tr.Mentions {
			if tr.Mentions[i].Attributed {
				tr.Mentions[i].Attributed = false
				tr.Mentions[i].Reason = TeamReasonNotAdmitted
			}
		}
	}
	return tr
}
