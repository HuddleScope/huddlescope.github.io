package domain

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// EntityKind distinguishes roster players from coaching staff in the
// controlled entity registry (issue #32 / HS-032).
type EntityKind string

const (
	// EntityPlayer is a roster player.
	EntityPlayer EntityKind = "player"
	// EntityCoach is a coaching (or front-office) staff member.
	EntityCoach EntityKind = "coach"
)

// EntityTeamSpan is a temporal team association of a registry entity: the
// entity belonged to the team from year From to year To (both inclusive).
// A zero From means "no lower bound"; a zero To means "to this day".
type EntityTeamSpan struct {
	// Team is the team slug from conf/teams.yaml. A namespaced team ID
	// ("nfl:detroit-lions", "ncaa:alabama" — issue #308/#376), a team
	// display name or an alias is accepted at construction and resolved to
	// its slug when a team registry is available.
	Team string
	From int
	To   int

	// TeamID and League are resolved at construction from the team
	// registry: the team's stable ID ("nfl:detroit-lions") and the
	// competition it plays in. They let a mention resolve by the story's
	// leagues when its teams are not attributed yet (#376). Zero without a
	// team registry.
	TeamID string
	League string
}

// Covers reports whether teamSlug (or the team's namespaced ID) is the
// span's team at instant at.
func (s EntityTeamSpan) Covers(teamSlug string, at time.Time) bool {
	if s.Team == "" || teamSlug == "" {
		return false
	}
	if !strings.EqualFold(s.Team, teamSlug) && !strings.EqualFold(s.TeamID, teamSlug) {
		return false
	}
	return s.coversYear(at.Year())
}

// coversYear reports whether year falls inside the span's season range.
func (s EntityTeamSpan) coversYear(year int) bool {
	if s.From != 0 && year < s.From {
		return false
	}
	if s.To != 0 && year > s.To {
		return false
	}
	return true
}

// RegistryEntity is one controlled roster or coaching entity (issue #32 /
// HS-032). Identity is stable: Slug never changes, and Name, Aliases and the
// temporal Teams spans model the changes without inventing new identities.
type RegistryEntity struct {
	// Slug is the stable URL slug. It is derived from Name when empty.
	Slug string
	// Name is the canonical display name.
	Name string
	// Kind is EntityPlayer or EntityCoach.
	Kind EntityKind
	// Aliases are alternative spellings that resolve to this entity
	// ("Patrick Mahomes", "Mahomes", "PM").
	Aliases []string
	// Teams are the temporal team associations.
	Teams []EntityTeamSpan
}

// EntityRegistry is the controlled entity registry: the only names the
// pipeline resolves with certainty. Registry entities are global identities
// (issue #376): their slug never changes across competitions, and temporal
// spans model NCAA, CFL and NFL moves. Dynamic extraction (issue #264) still
// publishes people, but only registry matches are confidently identified;
// a mention of a shared alias is resolved by the story's teams, leagues and
// time, and an unresolvable mention is never attached.
type EntityRegistry struct {
	entries []RegistryEntity
	bySlug  map[string]*RegistryEntity
	// byAlias maps every normalized name/alias to the slugs that use it.
	// More than one slug means the alias alone is ambiguous.
	byAlias map[string][]string
}

// NewEntityRegistry validates and indexes a controlled registry. It rejects
// an empty name, an unknown kind, a duplicate slug, a self-conflicting alias
// and a malformed team span. An empty Slug is derived from Name.
func NewEntityRegistry(entries []RegistryEntity) (*EntityRegistry, error) {
	return newEntityRegistry(entries, nil)
}

// NewEntityRegistryWithTeams validates and indexes a registry, resolving each
// span's Team (a slug, display name or alias) to a team slug when teams is
// non-nil. A name the team registry cannot resolve is an error: a span that
// points nowhere would silently break disambiguation.
func NewEntityRegistryWithTeams(entries []RegistryEntity, teams *TeamRegistry) (*EntityRegistry, error) {
	return newEntityRegistry(entries, teams)
}

func newEntityRegistry(entries []RegistryEntity, teams *TeamRegistry) (*EntityRegistry, error) {
	r := &EntityRegistry{
		entries: make([]RegistryEntity, 0, len(entries)),
		bySlug:  map[string]*RegistryEntity{},
		byAlias: map[string][]string{},
	}
	seenSlug := map[string]bool{}
	for _, e := range entries {
		e.Name = strings.TrimSpace(e.Name)
		if e.Name == "" {
			return nil, fmt.Errorf("entity registry: an entity has no name")
		}
		if e.Kind != EntityPlayer && e.Kind != EntityCoach {
			return nil, fmt.Errorf("entity registry: %q has kind %q; want %q or %q", e.Name, e.Kind, EntityPlayer, EntityCoach)
		}
		if e.Slug == "" {
			ref, ok := NewEntityRef(e.Name)
			if !ok {
				return nil, fmt.Errorf("entity registry: %q has no usable slug", e.Name)
			}
			e.Slug = ref.Slug
		}
		if seenSlug[e.Slug] {
			return nil, fmt.Errorf("entity registry: duplicate slug %q", e.Slug)
		}
		seenSlug[e.Slug] = true
		for i := range e.Teams {
			span := &e.Teams[i]
			span.Team = strings.TrimSpace(span.Team)
			if span.Team == "" {
				return nil, fmt.Errorf("entity registry: %q has a team span with no team", e.Name)
			}
			if span.From != 0 && span.To != 0 && span.From > span.To {
				return nil, fmt.Errorf("entity registry: %q has a team span %s from %d to %d", e.Name, span.Team, span.From, span.To)
			}
			if teams != nil {
				resolved, ok := resolveSpanTeam(teams, span.Team)
				if !ok {
					return nil, fmt.Errorf("entity registry: %q belongs to unknown team %q", e.Name, span.Team)
				}
				span.Team = resolved.Slug
				span.TeamID = resolved.Identity()
				span.League = resolved.League
			}
		}
		for _, alias := range append([]string{e.Name}, e.Aliases...) {
			alias = strings.TrimSpace(alias)
			if alias == "" {
				return nil, fmt.Errorf("entity registry: %q has an empty alias", e.Name)
			}
			n := normalizePersonName(alias)
			if n == "" {
				return nil, fmt.Errorf("entity registry: %q has alias %q with no letters or digits", e.Name, alias)
			}
			var slugs []string
			for _, s := range r.byAlias[n] {
				if s == e.Slug {
					return nil, fmt.Errorf("entity registry: %q uses alias %q twice", e.Name, alias)
				}
				slugs = append(slugs, s)
			}
			r.byAlias[n] = append(slugs, e.Slug)
		}
		copyEntry := e
		r.entries = append(r.entries, copyEntry)
	}
	sort.Slice(r.entries, func(i, j int) bool { return r.entries[i].Slug < r.entries[j].Slug })
	for i := range r.entries {
		r.bySlug[r.entries[i].Slug] = &r.entries[i]
	}
	for n := range r.byAlias {
		sort.Strings(r.byAlias[n])
	}
	return r, nil
}

// Aliases returns every configured alias (canonical names included),
// deduplicated case-insensitively and sorted by decreasing length, so the
// longest mention wins when phrases overlap.
func (r *EntityRegistry) Aliases() []string {
	if r == nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, e := range r.entries {
		for _, a := range append([]string{e.Name}, e.Aliases...) {
			a = strings.TrimSpace(a)
			if a == "" || seen[strings.ToLower(a)] {
				continue
			}
			seen[strings.ToLower(a)] = true
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

// Entities returns every entry, sorted by slug.
func (r *EntityRegistry) Entities() []RegistryEntity {
	if r == nil {
		return nil
	}
	out := make([]RegistryEntity, len(r.entries))
	copy(out, r.entries)
	return out
}

// Get returns the entity with the given slug.
func (r *EntityRegistry) Get(slug string) (*RegistryEntity, bool) {
	if r == nil {
		return nil, false
	}
	e, ok := r.bySlug[slug]
	return e, ok
}

// resolveSpanTeam resolves a span's team by slug, then namespaced team ID
// (issue #308/#376), then display name or alias.
func resolveSpanTeam(teams *TeamRegistry, name string) (*Team, bool) {
	if t, ok := teams.Get(name); ok {
		return t, true
	}
	if t, ok := teams.GetByID(name); ok {
		return t, true
	}
	slug, ok := teams.Lookup(name)
	if !ok {
		return nil, false
	}
	return teams.Get(slug)
}

// Knows reports whether any entity uses the name or alias (including
// ambiguous ones). Spelling variants (accents, initials, suffixes,
// punctuation) match like Resolve does (issue #376).
func (r *EntityRegistry) Knows(name string) bool {
	if r == nil {
		return false
	}
	return len(r.lookupAlias(name)) > 0
}

// lookupAlias returns the slugs that use the mention's alias, with the
// spelling-variant matching of normalizePersonName and a suffix fallback:
// "Patrick Mahomes Jr." matches the registry's "Patrick Mahomes" even when
// no entry carries the suffix, while a mention that does match exactly is
// never suffix-stripped ("John Smith Sr" must not fall back to "John
// Smith").
func (r *EntityRegistry) lookupAlias(mention string) []string {
	if slugs := r.byAlias[normalizePersonName(mention)]; len(slugs) > 0 {
		return slugs
	}
	if base, ok := stripPersonSuffix(mention); ok {
		return r.byAlias[normalizePersonName(base)]
	}
	return nil
}

// PersonEvidence is the context of a person mention (issue #376): the teams
// attributed to the story (by the #308 team resolver), the competitions the
// story concerns, and the story's publication time.
type PersonEvidence struct {
	// Teams are team slugs or namespaced team IDs.
	Teams []string
	// Leagues are competition IDs (conf/leagues.yaml).
	Leagues []string
	// At is the instant of the mention.
	At time.Time
}

// Resolve maps a mention to the one entity it identifies, given the mention
// evidence. A unique alias match is confident. An alias shared by several
// entities — two people who are homonyms — is resolved by the evidence: the
// entity whose team span covers one of the story's teams at the story's
// time, or whose team plays in one of the story's leagues, when exactly one
// is. Any other ambiguous mention resolves to nothing: an unresolved mention
// is never attached and never merges two identities.
func (r *EntityRegistry) ResolveIn(mention string, ev PersonEvidence) (*RegistryEntity, bool) {
	if r == nil {
		return nil, false
	}
	slugs := r.lookupAlias(mention)
	if len(slugs) == 0 {
		return nil, false
	}
	if len(slugs) == 1 {
		return r.bySlug[slugs[0]], true
	}
	leagues := make(map[string]bool, len(ev.Leagues))
	for _, l := range ev.Leagues {
		leagues[l] = true
	}
	var match *RegistryEntity
	for _, slug := range slugs {
		e := r.bySlug[slug]
		if !e.affiliatedWithEvidence(ev.Teams, leagues, ev.At) {
			continue
		}
		if match != nil {
			return nil, false // affiliated with several: still ambiguous
		}
		match = e
	}
	return match, match != nil
}

// affiliatedWithEvidence reports whether the entity belonged to one of teams
// at instant at, or played in one of leagues at that time (issue #376). A
// zero instant skips the season bounds: the league evidence alone decides.
func (e *RegistryEntity) affiliatedWithEvidence(teams []string, leagues map[string]bool, at time.Time) bool {
	for i := range e.Teams {
		span := &e.Teams[i]
		if len(teams) > 0 {
			for _, t := range teams {
				if span.Covers(t, at) {
					return true
				}
			}
		}
		if len(leagues) == 0 {
			continue
		}
		inLeague := (span.League != "" && leagues[span.League]) || leagues[TeamIDNamespace(span.TeamID)]
		if inLeague && (at.IsZero() || span.coversYear(at.Year())) {
			return true
		}
	}
	return false
}

// Resolve maps a mention to the one entity it identifies with a single team
// context. Prefer ResolveIn, which resolves by the story's teams, leagues
// and time (issue #376).
func (r *EntityRegistry) Resolve(name, teamSlug string, at time.Time) (*RegistryEntity, bool) {
	if r == nil {
		return nil, false
	}
	ev := PersonEvidence{At: at}
	if teamSlug != "" {
		ev.Teams = []string{teamSlug}
	}
	return r.ResolveIn(name, ev)
}

// AffiliatedAt reports whether the entity belonged to teamSlug at instant at
// according to its temporal team spans.
func (r *EntityRegistry) AffiliatedAt(e *RegistryEntity, teamSlug string, at time.Time) bool {
	if e == nil || teamSlug == "" || at.IsZero() {
		return false
	}
	for _, span := range e.Teams {
		if span.Covers(teamSlug, at) {
			return true
		}
	}
	return false
}

// Ref returns the stable EntityRef of the entity.
func (e RegistryEntity) Ref() EntityRef {
	return EntityRef{Slug: e.Slug, Name: e.Name}
}
