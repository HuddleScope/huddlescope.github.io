// Package domain contains core domain models and interfaces.
package domain

import (
	"strings"
	"sync"
)

// Team represents an NFL team with all its identifying information.
type Team struct {
	Slug         string   // Stable URL slug (e.g., "new-york-giants")
	Name         string   // Full legal name (e.g., "New York Giants")
	ShortName    string   // Short name (e.g., "Giants")
	Abbreviation string   // Official abbreviation (e.g., "NYG")
	Aliases      []string // Common alternative names and nicknames
	Division     string   // NFL division from conf/teams.yaml (e.g., "afc east"); optional
	// OtherSportNames are other leagues' teams that share this team's
	// nickname ("Florida Panthers"): masked before attribution (#336).
	OtherSportNames []string
}

// TeamRegistry holds a lookup map for all known team names/aliases to slugs.
type TeamRegistry struct {
	mu      sync.RWMutex
	bySlug  map[string]*Team
	byAlias map[string]string // normalized alias → slug
	attr    *teamAttributor   // typed attribution (issue #336)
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
// background mentions with rules (conf/teams.yaml `attribution:`, #336).
func NewTeamRegistryWithRules(rules TeamAttributionRules, teams ...Team) (*TeamRegistry, error) {
	r := &TeamRegistry{
		bySlug:  make(map[string]*Team),
		byAlias: make(map[string]string),
	}
	for i := range teams {
		r.addTeam(&teams[i])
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
// ("former Falcons coach") never.
func (r *TeamRegistry) Attribute(in TeamAttributionInput) TeamAttribution {
	if r == nil || r.attr == nil {
		return TeamAttribution{Teams: []string{}}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.attr.attribute(in)
}

// addTeam inserts a team into the registry.
func (r *TeamRegistry) addTeam(t *Team) {
	r.mu.Lock()
	defer r.mu.Unlock()

	// Register by slug
	r.bySlug[t.Slug] = t

	// Register name (full name) as alias
	r.byAlias[normalizeAlias(t.Name)] = t.Slug

	// Register short name if distinct from full name
	if t.ShortName != t.Name {
		r.byAlias[normalizeAlias(t.ShortName)] = t.Slug
	}

	// Register abbreviation
	r.byAlias[normalizeAlias(t.Abbreviation)] = t.Slug

	// Register aliases
	for _, alias := range t.Aliases {
		normalized := normalizeAlias(alias)
		// Skip empty aliases (shouldn't happen in config, but defensive)
		if normalized != "" {
			r.byAlias[normalized] = t.Slug
		}
	}
}

// normalizeAlias normalizes an alias for lookup (lowercase, trimmed).
func normalizeAlias(alias string) string {
	return strings.TrimSpace(strings.ToLower(alias))
}

// Lookup returns the team slug for a given name/alias, and a boolean indicating if found.
func (r *TeamRegistry) Lookup(alias string) (slug string, found bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	slug, found = r.byAlias[normalizeAlias(alias)]
	return slug, found
}

// Get returns the full Team for a given slug.
func (r *TeamRegistry) Get(slug string) (*Team, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, found := r.bySlug[slug]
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

// All returns all teams in the registry (copy).
func (r *TeamRegistry) All() []Team {
	r.mu.RLock()
	defer r.mu.RUnlock()

	count := len(r.bySlug)
	result := make([]Team, 0, count)
	for _, t := range r.bySlug {
		result = append(result, *t)
	}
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
