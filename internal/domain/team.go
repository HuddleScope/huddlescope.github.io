// Package domain contains core domain models and interfaces.
package domain

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Team is one football team of any competition (issue #308, ML-03).
//
// A team has two identifiers. ID is its stable, league-namespaced identity
// ("nfl:detroit-lions", "cfl:bc-lions", "ncaa:alabama"): resolution,
// candidate sets and catalogs refer to it. Slug is its globally unique URL
// and storage key ("detroit-lions"): stored stories and team pages refer to
// it, so the NFL teams keep the slugs they had before #308.
//
// The ID namespace is the competition the identity belongs to, which need
// not be the league the team plays in this season: an NCAA team is
// "ncaa:<key>" whether it plays in FBS or FCS, so a subdivision or
// conference change never changes its identity. Where it plays is League
// (now) and Affiliations (per season).
type Team struct {
	Slug         string   // Stable URL slug (e.g., "new-york-giants")
	Name         string   // Full legal name (e.g., "New York Giants")
	ShortName    string   // Short name (e.g., "Giants")
	Abbreviation string   // Official abbreviation (e.g., "NYG")
	Aliases      []string // Common alternative names and nicknames
	Division     string   // Division label from conf/teams.yaml (e.g., "afc east"); optional
	// OtherSportNames are other sports' teams that share this team's
	// nickname ("Florida Panthers"): masked before attribution (#336).
	OtherSportNames []string
	// Website is the team's official website (https URL), linked from the
	// team's page on the site. Optional.
	Website string

	// ID is the stable namespaced identity ("nfl:detroit-lions"). Empty
	// means derived: League + ":" + Slug, or Slug alone when no league is
	// known (single-league legacy mode).
	ID string
	// League is the competition (a league of conf/leagues.yaml) the team
	// currently plays in; empty in single-league legacy mode.
	League string
	// Affiliations record where the team played each season, separately
	// from its identity (optional).
	Affiliations []TeamAffiliation
}

// TeamAffiliation is a team's competition membership in one season.
type TeamAffiliation struct {
	Season     string // "2026" or "2026-27"
	League     string // league ID ("ncaa-fbs")
	Conference string // conference ID within the league (optional)
	Division   string // division ID within the conference (optional)
}

// teamIDRe is the namespaced team ID format: a competition ID, a colon and
// a key made of lowercase words joined by hyphens.
var teamIDRe = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*:[a-z0-9]+(-[a-z0-9]+)*$`)

// ValidTeamID reports whether id has the namespaced team ID format.
func ValidTeamID(id string) bool {
	return teamIDRe.MatchString(id)
}

// TeamIDNamespace returns the namespace of a namespaced team ID ("ncaa" for
// "ncaa:alabama"), or "" when id has none.
func TeamIDNamespace(id string) string {
	ns, _, ok := strings.Cut(id, ":")
	if !ok {
		return ""
	}
	return ns
}

// Identity returns the team's stable ID (see Team.ID).
func (t Team) Identity() string {
	switch {
	case t.ID != "":
		return t.ID
	case t.League != "":
		return t.League + ":" + t.Slug
	default:
		return t.Slug
	}
}

// AffiliationFor returns the team's affiliation in season.
func (t Team) AffiliationFor(season string) (TeamAffiliation, bool) {
	for _, a := range t.Affiliations {
		if a.Season == season {
			return a, true
		}
	}
	return TeamAffiliation{}, false
}

// inLeague reports whether the team plays in, or has its identity in, any
// of leagues. Without a league (legacy mode) a team is in every league.
func (t *Team) inLeague(leagues map[string]bool) bool {
	if t.League == "" && t.ID == "" {
		return true
	}
	return leagues[t.League] || leagues[TeamIDNamespace(t.Identity())]
}

// TeamRegistry holds every configured team, indexed by slug, by ID and by
// alias. An alias maps to the set of teams it can name (issue #308): "Lions"
// is both the Detroit Lions and the BC Lions, and neither overwrites the
// other. Attribution decides between candidates from the story's evidence.
type TeamRegistry struct {
	mu      sync.RWMutex
	bySlug  map[string]*Team
	byID    map[string]*Team
	byAlias map[string][]string // normalized alias → candidate slugs (sorted)
	attr    *teamAttributor     // typed attribution (issue #336)
}

// NewTeamRegistry creates a new registry from a slice of Team, with no
// background attribution rules. It panics on an invalid team table; use
// NewTeamRegistryWithRules to get the error instead.
func NewTeamRegistry(teams ...Team) *TeamRegistry {
	r, err := NewTeamRegistryWithRules(TeamAttributionRules{}, teams...)
	if err != nil {
		panic(err)
	}
	return r
}

// NewTeamRegistryWithRules creates a registry whose attribution recognizes
// background mentions with rules (conf/teams.yaml `attribution:`, #336). It
// rejects a duplicate slug or ID and a malformed ID.
func NewTeamRegistryWithRules(rules TeamAttributionRules, teams ...Team) (*TeamRegistry, error) {
	r := &TeamRegistry{
		bySlug:  make(map[string]*Team),
		byID:    make(map[string]*Team),
		byAlias: make(map[string][]string),
	}
	for i := range teams {
		if err := r.addTeam(&teams[i]); err != nil {
			return nil, err
		}
	}
	for alias, slugs := range r.byAlias {
		sort.Strings(slugs)
		r.byAlias[alias] = slugs
	}
	attr, err := newTeamAttributor(r.bySlug, rules)
	if err != nil {
		return nil, err
	}
	r.attr = attr
	return r, nil
}

// Attribute returns the teams a story is about, with a typed trace of every
// mention (issue #336). Full team names are always attributed; nicknames,
// city names and abbreviations only with NFL context; background mentions
// ("former Falcons coach") never. An alias several teams share is resolved
// from the story's leagues and evidence, or left unresolved (#308).
func (r *TeamRegistry) Attribute(in TeamAttributionInput) TeamAttribution {
	if r == nil || r.attr == nil {
		return TeamAttribution{Teams: []string{}}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.attr.attribute(in)
}

// addTeam inserts a team into the registry.
func (r *TeamRegistry) addTeam(t *Team) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if strings.TrimSpace(t.Slug) == "" {
		return fmt.Errorf("team %q: empty slug", t.Name)
	}
	if _, dup := r.bySlug[t.Slug]; dup {
		return fmt.Errorf("duplicate team slug %q", t.Slug)
	}
	id := t.Identity()
	if (t.ID != "" || t.League != "") && !ValidTeamID(id) {
		return fmt.Errorf("team %s: id %q must be <competition>:<key> in lowercase words joined by hyphens", t.Slug, id)
	}
	if prev, dup := r.byID[id]; dup {
		return fmt.Errorf("team %s: id %q is already used by team %s", t.Slug, id, prev.Slug)
	}
	r.bySlug[t.Slug] = t
	r.byID[id] = t

	r.addAlias(t.Name, t.Slug)
	r.addAlias(t.ShortName, t.Slug)
	r.addAlias(t.Abbreviation, t.Slug)
	for _, alias := range t.Aliases {
		r.addAlias(alias, t.Slug)
	}
	return nil
}

// addAlias adds slug to the candidate set of alias (never replacing another
// team's claim).
func (r *TeamRegistry) addAlias(alias, slug string) {
	n := normalizeAlias(alias)
	if n == "" {
		return
	}
	for _, s := range r.byAlias[n] {
		if s == slug {
			return
		}
	}
	r.byAlias[n] = append(r.byAlias[n], slug)
}

// normalizeAlias normalizes an alias for lookup (lowercase, trimmed).
func normalizeAlias(alias string) string {
	return strings.TrimSpace(strings.ToLower(alias))
}

// Lookup returns the team slug a name/alias names. found is false when no
// team or more than one team uses the alias: an ambiguous alias ("Lions"
// with both the Detroit and the BC Lions configured) never picks one. Use
// Candidates for the full set.
func (r *TeamRegistry) Lookup(alias string) (slug string, found bool) {
	c := r.Candidates(alias)
	if len(c) != 1 {
		return "", false
	}
	return c[0], true
}

// Candidates returns the slugs of every team that uses alias (sorted), or
// nil when none does.
func (r *TeamRegistry) Candidates(alias string) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]string(nil), r.byAlias[normalizeAlias(alias)]...)
}

// Get returns the full Team for a given slug.
func (r *TeamRegistry) Get(slug string) (*Team, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, found := r.bySlug[slug]
	return t, found
}

// GetByID returns the team with a stable ID ("nfl:detroit-lions").
func (r *TeamRegistry) GetByID(id string) (*Team, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, found := r.byID[id]
	return t, found
}

// Extract returns the teams attributed to text read as an NFL headline
// (see Attribute): background mentions are skipped, abbreviations are
// matched case-sensitively and the output is sorted.
func (r *TeamRegistry) Extract(text string) []string {
	if text == "" {
		return nil
	}
	return r.Attribute(TeamAttributionInput{Title: text, NFLContext: true}).Teams
}

// All returns all teams in the registry (copy), sorted by slug.
func (r *TeamRegistry) All() []Team {
	r.mu.RLock()
	defer r.mu.RUnlock()

	result := make([]Team, 0, len(r.bySlug))
	for _, t := range r.bySlug {
		result = append(result, *t)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Slug < result[j].Slug })
	return result
}

// Count returns the number of teams in the registry.
func (r *TeamRegistry) Count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.bySlug)
}

// Known returns the slugs (in input order) that are defined in the registry,
// i.e. in conf/teams.yaml (issue #266). Unknown or stale slugs are dropped so
// only configured teams reach the site. A nil registry knows no teams.
func (r *TeamRegistry) Known(slugs []string) []string {
	if r == nil {
		return nil
	}
	var known []string
	for _, slug := range slugs {
		if _, ok := r.Get(slug); ok {
			known = append(known, slug)
		}
	}
	return known
}

// DefaultTeamRegistry returns an empty registry.
// DEPRECATED: Teams should be loaded from config via Config.TeamRegistry().
// This function is kept for backward compatibility and testing only.
// DO NOT USE IN PRODUCTION - teams must be loaded from conf/teams.yaml
func DefaultTeamRegistry() *TeamRegistry {
	return NewTeamRegistry()
}

// NewTeamRegistryFromSlice creates a TeamRegistry from a slice of Team.
func NewTeamRegistryFromSlice(teams []Team) *TeamRegistry {
	return NewTeamRegistry(teams...)
}

// ValidateTeamCompetitions checks the teams' league identity against the
// competition registry (issue #308): League must be a league of reg; an
// explicit ID's namespace must be that league or one of its ancestor
// groupings ("ncaa:alabama" in "ncaa-fbs"), so the identity survives a move
// between sibling leagues; and every seasonal affiliation must name a
// league of reg with a valid season and, when given, one of its conferences
// and divisions. A team without League or ID (legacy mode) is not checked.
func ValidateTeamCompetitions(reg *CompetitionRegistry, teams []Team) error {
	if reg == nil {
		return nil
	}
	for _, t := range teams {
		if t.League == "" && t.ID == "" {
			continue
		}
		if t.League == "" {
			return fmt.Errorf("team %s: id %q needs a league", t.Slug, t.ID)
		}
		if c, ok := reg.Get(t.League); !ok || c.Kind != CompetitionLeague {
			return fmt.Errorf("team %s: league %q is not a league of the competition registry", t.Slug, t.League)
		}
		if ns := TeamIDNamespace(t.Identity()); !competitionWithin(reg, t.League, ns) {
			return fmt.Errorf("team %s: id %q must be namespaced by its league %q or one of its groupings", t.Slug, t.Identity(), t.League)
		}
		seen := map[string]bool{}
		for _, a := range t.Affiliations {
			if err := validateAffiliation(reg, a); err != nil {
				return fmt.Errorf("team %s: %w", t.Slug, err)
			}
			if seen[a.Season] {
				return fmt.Errorf("team %s: season %q has two affiliations", t.Slug, a.Season)
			}
			seen[a.Season] = true
			if ns := TeamIDNamespace(t.Identity()); !competitionWithin(reg, a.League, ns) {
				return fmt.Errorf("team %s: %s affiliation %q is outside its identity namespace %q", t.Slug, a.Season, a.League, ns)
			}
		}
	}
	return nil
}

// competitionWithin reports whether ancestor is league itself or one of its
// ancestor groupings in reg.
func competitionWithin(reg *CompetitionRegistry, league, ancestor string) bool {
	for id, depth := league, 0; id != "" && depth <= MaxCompetitionDepth; depth++ {
		if id == ancestor {
			return true
		}
		c, ok := reg.Get(id)
		if !ok {
			return false
		}
		id = c.Parent
	}
	return false
}

func validateAffiliation(reg *CompetitionRegistry, a TeamAffiliation) error {
	if !seasonID.MatchString(a.Season) {
		return fmt.Errorf("affiliation season %q must be a year (2026) or a split year (2026-27)", a.Season)
	}
	c, ok := reg.Get(a.League)
	if !ok || c.Kind != CompetitionLeague {
		return fmt.Errorf("%s affiliation: league %q is not a league of the competition registry", a.Season, a.League)
	}
	if a.Conference == "" {
		if a.Division != "" {
			return fmt.Errorf("%s affiliation: division %q needs a conference", a.Season, a.Division)
		}
		return nil
	}
	for _, conf := range c.Conferences {
		if conf.ID != a.Conference {
			continue
		}
		if a.Division == "" {
			return nil
		}
		for _, d := range conf.Divisions {
			if d.ID == a.Division {
				return nil
			}
		}
		return fmt.Errorf("%s affiliation: division %q is not in conference %q of %s", a.Season, a.Division, a.Conference, a.League)
	}
	return fmt.Errorf("%s affiliation: conference %q is not in league %s", a.Season, a.Conference, a.League)
}
