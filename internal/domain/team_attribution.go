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
	// TeamRoleOpponent is a team named as the other side of a game ("in
	// Sunday's loss to the Bengals", "will start against the Packers",
	// issue #342). It is part of the news only when the story is about the
	// game itself (a recap or a preview) or, with no other event, when the
	// headline names the matchup.
	TeamRoleOpponent TeamMentionRole = "opponent"
	// TeamRoleComparison is a team named only for comparison ("like the
	// Bengals", "than the Chiefs", issue #342): never attributed.
	TeamRoleComparison TeamMentionRole = "comparison"
)

// TeamEvent is the kind of news a story reports, read from cue phrases in
// the headline (then the summary when the headline has none). It decides
// whether an opponent is part of the news (issue #342).
type TeamEvent string

const (
	// TeamEventGame is a game recap or preview: both sides are the news.
	TeamEventGame TeamEvent = "game"
	// TeamEventInjury is an injury or injury report: the opponent of the
	// game the injury happened in, or of the next one, is context.
	TeamEventInjury TeamEvent = "injury"
	// TeamEventTransaction is a signing, release, trade, hire or firing:
	// trade partners are named without opponent cues and stay attributed.
	TeamEventTransaction TeamEvent = "transaction"
	// TeamEventOther is any other story.
	TeamEventOther TeamEvent = "other"
)

// Reasons a mention is not attributed.
const (
	TeamReasonBackground         = "background_mention"
	TeamReasonNoNFLContext       = "weak_alias_without_nfl_context"
	TeamReasonCityUncorroborated = "city_alias_uncorroborated"
	TeamReasonAttributed         = "attributed"
	TeamReasonNotAdmitted        = "entry_not_admitted"
	TeamReasonContextualOpponent = "contextual_opponent"
	TeamReasonComparison         = "comparison_mention"
	TeamReasonGameParticipant    = "game_participant"
	// TeamReasonAmbiguous is an alias several teams share ("Lions") that
	// the story's leagues and evidence do not resolve to one (#308).
	TeamReasonAmbiguous = "ambiguous_alias"
	// TeamReasonOutOfLeague is an unshared nickname, city or abbreviation
	// of a team outside the story's leagues (#391): "storm" or "Kings" in
	// an NFL story is a word or another sport's team, not a UFL team.
	TeamReasonOutOfLeague       = "out_of_league_alias"
	teamEventCueScore           = "score"
	defaultContextCueGap        = 2
	maxScoreValue               = 99
	teamFieldTitle              = "title"
	teamFieldSummary            = "summary"
	teamContextWindow           = 4
	defaultBackgroundClauseGap  = 3
	teamMaskToken               = "_"
	teamCoordinationConjunction = "and"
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
	// OpponentCues make a following team mention the opponent of a game
	// ("against", "vs", "loss to", issue #342).
	OpponentCues []string
	// ComparisonCues make a following team mention a comparison ("like",
	// "than", "compared to"): never attributed.
	ComparisonCues []string
	// MaxCueGap bounds the tokens between an opponent or comparison cue and
	// the team (0: default 2). No other team may sit in between.
	MaxCueGap int
	// GameEventCues, InjuryEventCues and TransactionEventCues name the
	// event a story reports. Injury and transaction win over game: "Shough
	// out indefinitely after injury in loss to Bengals" is an injury story.
	// Two adjacent numbers ("24-17") are also a game cue.
	GameEventCues        []string
	InjuryEventCues      []string
	TransactionEventCues []string
	// ProgramNameLeagues are leagues whose teams are named after a program
	// rather than a city (colleges, issue #315): the place part of the name
	// ("Indiana" for "Indiana Hoosiers") is attributed on its own, like a
	// nickname, but only in a headline of a story of the team's own league. Elsewhere it
	// stays a city alias that only corroborates, so "Bears sign Alabama
	// product" never attributes the college.
	ProgramNameLeagues []string
}

// TeamAttributionInput is the story text attribution reads.
type TeamAttributionInput struct {
	Title   string
	Summary string
	// NFLContext is true when the story was admitted as NFL news. Without it
	// only full team names are attributed: a nickname, city or abbreviation
	// alone never creates a team association.
	NFLContext bool
	// Leagues are the competitions the story belongs to (its source hints
	// and classification, issue #307). They resolve an alias several teams
	// share: "Lions" in a CFL story is the BC Lions (#308). Empty means
	// unknown: shared aliases are then resolved from evidence alone.
	Leagues []string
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
	// Candidates are the teams a shared alias can name (sorted, #308);
	// set only when there is more than one. Slug is then the team the
	// evidence resolved it to, or "" when it stays unresolved.
	Candidates []string `json:"candidates,omitempty"`
	// Resolution is the evidence that chose Slug among Candidates:
	// "league", "named_team", "geography" or "co_mentioned_league".
	Resolution string `json:"resolution,omitempty"`
}

// TeamAttribution is the outcome: the attributed team slugs (sorted) and
// every mention found, attributed or not, in text order (headline first).
type TeamAttribution struct {
	Teams []string `json:"teams"`
	// Background are teams mentioned only as background affiliations and
	// not attributed (sorted): a clustering hint, never a team page.
	Background []string `json:"background,omitempty"`
	// Context are teams mentioned only as a contextual opponent or a
	// comparison and not attributed (sorted, issue #342): a clustering
	// hint, never a team page or team-based scoring.
	Context []string `json:"context,omitempty"`
	// Event is the kind of news the story reports, with the cue that set it.
	Event    TeamEvent     `json:"event"`
	EventCue string        `json:"event_cue,omitempty"`
	Mentions []TeamMention `json:"mentions,omitempty"`
}

// teamPhrase is one alias of one team as normalized tokens. Teams sharing an
// alias each have their own phrase; they are adjacent in the sorted table.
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
	teams         map[string]*Team      // slug -> team
	phrases       []teamPhrase          // longest first, then lexical, then slug
	abbreviations map[string][]string   // upper-case abbreviation -> slugs (sorted)
	cities        map[string][][]string // slug -> city phrases (geography)
	masks         [][]string            // other-sport names, longest first
	prefixes      [][]string            // background prefixes
	clauses       [][]string            // background clauses
	maxGap        int                   // tokens allowed between clause and team
	opponents     [][]string            // opponent cues (#342)
	comparisons   [][]string            // comparison cues (#342)
	cueGap        int                   // tokens allowed between cue and team
	events        []eventCues           // event cues, in priority order
	programNames  map[string]bool       // leagues attributed by program name
}

// eventCues are the cue phrases of one event kind.
type eventCues struct {
	event TeamEvent
	cues  [][]string
}

// teamCity returns the normalized city or region of t: its full name
// without the nickname ("detroit" for "Detroit Lions"), or "".
func teamCity(t *Team) string {
	name := NormalizeRelevanceText(t.Name)
	short := NormalizeRelevanceText(t.ShortName)
	city := strings.TrimSpace(strings.TrimSuffix(name, short))
	if city == name {
		return ""
	}
	return city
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
	a := &teamAttributor{teams: teams, abbreviations: map[string][]string{}, cities: map[string][][]string{},
		maxGap: rules.MaxClauseGap, cueGap: rules.MaxCueGap, programNames: map[string]bool{}}
	for _, l := range rules.ProgramNameLeagues {
		if l = strings.TrimSpace(l); l != "" {
			a.programNames[l] = true
		}
	}
	if a.maxGap < 0 {
		return nil, fmt.Errorf("team attribution: max_clause_gap must be >= 0")
	}
	if a.maxGap == 0 {
		a.maxGap = defaultBackgroundClauseGap
	}
	if a.cueGap < 0 {
		return nil, fmt.Errorf("team attribution: max_cue_gap must be >= 0")
	}
	if a.cueGap == 0 {
		a.cueGap = defaultContextCueGap
	}
	slugs := make([]string, 0, len(teams))
	for s := range teams {
		slugs = append(slugs, s)
	}
	sort.Strings(slugs)

	// Every team keeps every alias it declares (issue #308): a phrase two
	// teams share is a candidate set, resolved per story, never a first or
	// last write wins.
	owned := map[string]bool{} // phrase + "\x00" + slug
	phrases := map[string]bool{}
	addPhrase := func(raw, slug string, t *Team) {
		p := NormalizeRelevanceText(raw)
		// An abbreviation is matched case-sensitively only, never as a
		// lower-case phrase: "atl" or "no" in ordinary text never maps.
		if p == "" || owned[p+"\x00"+slug] || p == NormalizeRelevanceText(t.Abbreviation) {
			return
		}
		owned[p+"\x00"+slug] = true
		phrases[p] = true
		tp := teamPhrase{tokens: strings.Fields(p), slug: slug, kind: classifyAlias(t, p)}
		if ab := NormalizeRelevanceText(t.Abbreviation); len(tp.tokens) > 1 && tp.tokens[0] == ab {
			tp.upperLead = strings.ToUpper(ab)
		}
		if tp.kind == TeamAliasCity {
			a.cities[slug] = append(a.cities[slug], tp.tokens)
		}
		a.phrases = append(a.phrases, tp)
	}
	seenMask := map[string]bool{}
	var masks [][]string
	for _, slug := range slugs {
		t := teams[slug]
		addPhrase(t.Name, slug, t)
		addPhrase(t.ShortName, slug, t)
		for _, al := range t.Aliases {
			addPhrase(al, slug, t)
		}
		if city := teamCity(t); city != "" && !owned[city+"\x00"+slug] {
			a.cities[slug] = append(a.cities[slug], strings.Fields(city))
		}
		if ab := strings.ToUpper(strings.TrimSpace(t.Abbreviation)); ab != "" {
			a.abbreviations[ab] = append(a.abbreviations[ab], slug)
		}
		for _, raw := range t.OtherSportNames {
			p := NormalizeRelevanceText(raw)
			if p == "" {
				return nil, fmt.Errorf("team %s: empty other_sport_names entry %q", slug, raw)
			}
			if !seenMask[p] {
				seenMask[p] = true
				masks = append(masks, strings.Fields(p))
			}
		}
	}
	// A configured team is never masked as another sport's team: once the
	// BC Lions are in the registry, "BC Lions" is a candidate, not noise.
	for _, m := range masks {
		if !phrases[strings.Join(m, " ")] {
			a.masks = append(a.masks, m)
		}
	}
	sort.Slice(a.phrases, func(i, j int) bool {
		x, y := a.phrases[i].tokens, a.phrases[j].tokens
		if len(x) != len(y) {
			return len(x) > len(y)
		}
		if jx, jy := strings.Join(x, " "), strings.Join(y, " "); jx != jy {
			return jx < jy
		}
		return a.phrases[i].slug < a.phrases[j].slug
	})
	sortLongestFirst(a.masks)

	var err error
	if a.prefixes, err = tokenPhrases(rules.BackgroundPrefixes, "background_prefixes"); err != nil {
		return nil, err
	}
	if a.clauses, err = tokenPhrases(rules.BackgroundClauses, "background_clauses"); err != nil {
		return nil, err
	}
	if a.opponents, err = tokenPhrases(rules.OpponentCues, "opponent_cues"); err != nil {
		return nil, err
	}
	if a.comparisons, err = tokenPhrases(rules.ComparisonCues, "comparison_cues"); err != nil {
		return nil, err
	}
	for _, ev := range []struct {
		event TeamEvent
		raw   []string
		field string
	}{
		{TeamEventInjury, rules.InjuryEventCues, "event_cues.injury"},
		{TeamEventTransaction, rules.TransactionEventCues, "event_cues.transaction"},
		{TeamEventGame, rules.GameEventCues, "event_cues.game"},
	} {
		cues, err := tokenPhrases(ev.raw, ev.field)
		if err != nil {
			return nil, err
		}
		a.events = append(a.events, eventCues{event: ev.event, cues: cues})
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
	event, eventCue := a.event(in.Title, in.Summary)
	var mentions []TeamMention
	for _, f := range []struct{ name, text string }{{teamFieldTitle, in.Title}, {teamFieldSummary, in.Summary}} {
		for _, m := range a.scanField(f.name, f.text, in.NFLContext, event) {
			mentions = append(mentions, m.TeamMention)
		}
	}
	a.resolveCandidates(mentions, in)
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
		// A program name (issue #315) stands on its own only in the
		// headline: "in Charlotte, North Carolina" in a summary is a place.
		program := m.Field == teamFieldTitle && a.programNamed(m.Slug, in.Leagues)
		if m.Attributed && m.Kind == TeamAliasCity && !named[m.Slug] && !program {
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
	var background, context []string
	seen := map[string]bool{}
	for _, m := range mentions {
		if m.Slug == "" || attributed[m.Slug] || seen[m.Slug] {
			continue
		}
		switch m.Role {
		case TeamRoleBackground:
			seen[m.Slug] = true
			background = append(background, m.Slug)
		case TeamRoleOpponent, TeamRoleComparison:
			seen[m.Slug] = true
			context = append(context, m.Slug)
		}
	}
	sort.Strings(background)
	sort.Strings(context)
	return TeamAttribution{Teams: teams, Background: background, Context: context,
		Event: event, EventCue: eventCue, Mentions: mentions}
}

// event returns the kind of news a story reports and the cue that set it:
// the headline decides, the summary only when the headline has no cue.
// Within a field injury wins over transaction, and both over game.
func (a *teamAttributor) event(title, summary string) (TeamEvent, string) {
	for _, text := range []string{title, summary} {
		toks := strings.Fields(NormalizeRelevanceText(text))
		for _, ev := range a.events {
			if cue := findPhrase(toks, ev.cues); cue != "" {
				return ev.event, cue
			}
			if ev.event == TeamEventGame && len(ev.cues) > 0 && hasScore(toks) {
				return TeamEventGame, teamEventCueScore
			}
		}
	}
	return TeamEventOther, ""
}

// findPhrase returns the first phrase (longest first) found anywhere in toks.
func findPhrase(toks []string, phrases [][]string) string {
	for _, p := range phrases {
		for i := 0; i+len(p) <= len(toks); i++ {
			if tokensEqual(toks[i:i+len(p)], p) {
				return strings.Join(p, " ")
			}
		}
	}
	return ""
}

// hasScore reports two adjacent small numbers ("24-17" normalizes to "24
// 17"): a game score.
func hasScore(toks []string) bool {
	for i := 0; i+1 < len(toks); i++ {
		if isScoreValue(toks[i]) && isScoreValue(toks[i+1]) {
			return true
		}
	}
	return false
}

func isScoreValue(t string) bool {
	if t == "" || len(t) > 2 {
		return false
	}
	n := 0
	for _, r := range t {
		if r < '0' || r > '9' {
			return false
		}
		n = n*10 + int(r-'0')
	}
	return n <= maxScoreValue
}

// scanField finds every team mention in one field and decides, for each,
// its role and whether it is attributed.
func (a *teamAttributor) scanField(field, text string, nflContext bool, event TeamEvent) []fieldMention {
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
		if m, ok := a.matchPhrase(toks, orig, i, shouting, field); ok {
			found = append(found, m)
			i = m.end - 1
			continue
		}
		if shouting || toks[i] == teamMaskToken {
			continue
		}
		if slugs, ok := a.abbreviations[orig[i]]; ok {
			found = append(found, fieldMention{
				TeamMention: newTeamMention(slugs, field, orig[i], TeamAliasAbbreviation),
				start:       i, end: i + 1,
			})
		}
	}

	for k := range found {
		m := &found[k]
		m.Context = tokenWindow(lower, m.start, m.end)
		prevEnd := 0
		if k > 0 {
			prevEnd = found[k-1].end
		}
		if cue := a.backgroundCue(toks, m.start); cue != "" {
			m.Role, m.Cue = TeamRoleBackground, cue
		} else if cue := a.contextCue(toks, prevEnd, m.start, a.comparisons); cue != "" {
			m.Role, m.Cue = TeamRoleComparison, cue
		} else if cue := a.contextCue(toks, prevEnd, m.start, a.opponents); cue != "" {
			m.Role, m.Cue = TeamRoleOpponent, cue
		} else if k > 0 && cuedRole(found[k-1].Role) && coordinated(toks, found[k-1].end, m.start) {
			// "a former Atlanta Falcons and Seattle Seahawks head coach",
			// "against the Bengals and the Steelers": the cue covers the
			// whole list.
			m.Role, m.Cue = found[k-1].Role, found[k-1].Cue
		} else if field == teamFieldTitle {
			m.Role = TeamRolePrimary
		} else {
			m.Role = TeamRoleSecondary
		}
		switch {
		case m.Role == TeamRoleBackground:
			m.Reason = TeamReasonBackground
		case m.Role == TeamRoleComparison:
			m.Reason = TeamReasonComparison
		case m.Role == TeamRoleOpponent && !opponentInNews(event, field):
			m.Reason = TeamReasonContextualOpponent
		case m.Kind != TeamAliasFullName && !nflContext:
			m.Reason = TeamReasonNoNFLContext
		case m.Role == TeamRoleOpponent && event == TeamEventGame:
			m.Attributed, m.Reason = true, TeamReasonGameParticipant
		default:
			m.Attributed, m.Reason = true, TeamReasonAttributed
		}
	}
	return found
}

// matchPhrase returns the mention of the longest alias starting at token i,
// with every team that declares it as a candidate (issue #308).
func (a *teamAttributor) matchPhrase(toks, orig []string, i int, shouting bool, field string) (fieldMention, bool) {
	for k, p := range a.phrases {
		n := len(p.tokens)
		if i+n > len(toks) || !tokensEqual(toks[i:i+n], p.tokens) {
			continue
		}
		// Collect the run of teams sharing this phrase (adjacent once
		// sorted), keeping those whose case condition holds.
		var slugs []string
		kind := TeamAliasKind("")
		for _, q := range a.phrases[k:] {
			if !tokensEqual(q.tokens, p.tokens) {
				break
			}
			if q.upperLead != "" && (shouting || orig[i] != q.upperLead) {
				continue
			}
			slugs = append(slugs, q.slug)
			kind = strongerAliasKind(kind, q.kind)
		}
		if len(slugs) == 0 {
			continue
		}
		return fieldMention{
			TeamMention: newTeamMention(slugs, field, strings.Join(p.tokens, " "), kind),
			start:       i, end: i + n,
		}, true
	}
	return fieldMention{}, false
}

// newTeamMention builds an unresolved mention of one or more candidates.
func newTeamMention(slugs []string, field, matched string, kind TeamAliasKind) TeamMention {
	m := TeamMention{Field: field, Matched: matched, Kind: kind}
	if len(slugs) == 1 {
		m.Slug = slugs[0]
	} else {
		m.Candidates = append([]string(nil), slugs...)
	}
	return m
}

// strongerAliasKind returns the stronger of two kinds for a shared phrase:
// a phrase that is the full name of one candidate counts as a full name.
func strongerAliasKind(a, b TeamAliasKind) TeamAliasKind {
	rank := map[TeamAliasKind]int{"": 0, TeamAliasCity: 1, TeamAliasAbbreviation: 2, TeamAliasNickname: 3, TeamAliasFullName: 4}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

// dropOutOfLeague leaves unresolved every unshared nickname, city or
// abbreviation mention of a team that plays outside the story's leagues
// (issue #391). A shared alias already drops such candidates; an unshared
// one names the only team that declares it, so a nickname that is an
// ordinary word ("storm", "defenders") would otherwise attribute another
// league's team to every story using the word. A full name ("Orlando
// Storm") still names its team in any story.
func (a *teamAttributor) dropOutOfLeague(mentions []TeamMention, leagues map[string]bool) {
	for i := range mentions {
		m := &mentions[i]
		if len(m.Candidates) > 0 || m.Slug == "" || m.Kind == TeamAliasFullName {
			continue
		}
		if t := a.teams[m.Slug]; t == nil || t.inLeague(leagues) {
			continue
		}
		m.Slug = ""
		if m.Attributed {
			m.Attributed, m.Reason = false, TeamReasonOutOfLeague
		}
	}
}

// resolveCandidates decides which team each shared-alias mention names
// (issue #308), deterministically, from the story's evidence:
//
//  1. league: candidates outside the story's leagues are dropped (when
//     that leaves any);
//  2. then each remaining candidate scores 4 when the story also names it
//     unambiguously (a full name, an unshared nickname or abbreviation), 2
//     when its city or region appears in the story, and 1 when it plays in
//     the league of a team the story names unambiguously.
//
// The single best-scoring candidate wins. A tie, or no evidence at all,
// leaves the mention unresolved: it is traced with its candidates and never
// attributed. With story leagues, an unshared alias other than a full name
// of a team outside them is unresolved too (dropOutOfLeague).
func (a *teamAttributor) resolveCandidates(mentions []TeamMention, in TeamAttributionInput) {
	leagues := map[string]bool{}
	for _, l := range in.Leagues {
		if l = strings.TrimSpace(l); l != "" {
			leagues[l] = true
		}
	}
	if len(leagues) > 0 {
		a.dropOutOfLeague(mentions, leagues)
	}
	named := map[string]bool{}
	namedLeagues := map[string]bool{}
	for _, m := range mentions {
		if len(m.Candidates) == 0 && m.Slug != "" {
			named[m.Slug] = true
			if t := a.teams[m.Slug]; t != nil && t.League != "" {
				namedLeagues[t.League] = true
			}
		}
	}
	var storyToks []string
	for i := range mentions {
		m := &mentions[i]
		if len(m.Candidates) == 0 {
			continue
		}
		cands := m.Candidates
		if len(leagues) > 0 {
			var inLeague []string
			for _, s := range cands {
				if t := a.teams[s]; t != nil && t.inLeague(leagues) {
					inLeague = append(inLeague, s)
				}
			}
			if len(inLeague) > 0 {
				cands = inLeague
			}
		}
		if len(cands) == 1 {
			m.Slug, m.Resolution = cands[0], "league"
			continue
		}
		if storyToks == nil {
			storyToks = strings.Fields(NormalizeRelevanceText(in.Title + " . " + in.Summary))
		}
		best, bestScore, tie, why := "", 0, false, ""
		for _, s := range cands {
			score, reason := 0, ""
			if named[s] {
				score, reason = score+4, "named_team"
			}
			if a.cityInStory(s, storyToks) {
				score += 2
				if reason == "" {
					reason = "geography"
				}
			}
			if t := a.teams[s]; t != nil && t.League != "" && namedLeagues[t.League] {
				score++
				if reason == "" {
					reason = "co_mentioned_league"
				}
			}
			switch {
			case score > bestScore:
				best, bestScore, tie, why = s, score, false, reason
			case score == bestScore && score > 0:
				tie = true
			}
		}
		if bestScore > 0 && !tie {
			m.Slug, m.Resolution = best, why
			continue
		}
		m.Slug = ""
		if m.Attributed {
			m.Attributed, m.Reason = false, TeamReasonAmbiguous
		}
	}
}

// cityInStory reports whether a city or region of team slug appears in the
// story tokens.
func (a *teamAttributor) cityInStory(slug string, toks []string) bool {
	return findPhrase(toks, a.cities[slug]) != ""
}

// cuedRole reports a role set by a cue, which a coordinated list inherits.
func cuedRole(r TeamMentionRole) bool {
	return r == TeamRoleBackground || r == TeamRoleOpponent || r == TeamRoleComparison
}

// opponentInNews reports whether an opponent is part of the news: in a game
// recap or preview always; in a story with no other event only when the
// headline names the matchup ("Saints host Bengals"). The opponent of an
// injury, a transaction or anything named only in the summary is context.
func opponentInNews(event TeamEvent, field string) bool {
	return event == TeamEventGame || (event == TeamEventOther && field == teamFieldTitle)
}

// contextCue returns the cue of cues that governs a mention starting at
// token start, within cueGap tokens and after the previous mention (which
// ends at from), or "".
func (a *teamAttributor) contextCue(toks []string, from, start int, cues [][]string) string {
	for gap := 0; gap <= a.cueGap && start-gap >= from; gap++ {
		end := start - gap
		for _, c := range cues {
			if len(c) <= end-from && tokensEqual(toks[end-len(c):end], c) {
				return strings.Join(c, " ")
			}
		}
	}
	return ""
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
	// Event is the kind of news read from the text (issue #342), with the
	// cue that set it.
	Event    TeamEvent     `json:"event"`
	EventCue string        `json:"event_cue,omitempty"`
	Mentions []TeamMention `json:"mentions,omitempty"`
}

// TraceAttribution classifies an entry, admits it under policy and, when
// admitted, attributes its teams. Mentions are always traced; without
// admission they are evaluated without NFL context and none is attributed.
func TraceAttribution(c *RelevanceClassifier, policy AdmissionPolicy, reg *TeamRegistry, in RelevanceInput) AttributionTrace {
	res := c.Classify(in)
	tr := AttributionTrace{Relevance: res, Policy: policy, Admission: policy.Admit(res), Teams: []string{}}
	admitted := tr.Admission == RelevanceAcceptNFL
	var leagues []string
	if admitted {
		// An admitted entry is news of the classifier's league: a nickname
		// another competition shares resolves to that league's team.
		leagues = c.admittedLeagues()
	}
	attr := reg.Attribute(TeamAttributionInput{Title: in.Title, Summary: SanitizeHTML(in.Summary, 1024), NFLContext: admitted, Leagues: leagues})
	tr.Mentions = attr.Mentions
	tr.Event, tr.EventCue = attr.Event, attr.EventCue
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

// programNamed reports whether slug's city alias names its program in a
// story of leagues: the team plays in a ProgramNameLeagues league and the
// story belongs to that league (issue #315).
func (a *teamAttributor) programNamed(slug string, leagues []string) bool {
	t := a.teams[slug]
	if t == nil || !a.programNames[t.League] {
		return false
	}
	for _, l := range leagues {
		if l == t.League {
			return true
		}
	}
	return false
}
