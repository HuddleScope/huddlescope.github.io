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
	// Team is the team slug from conf/teams.yaml. A team display name or
	// alias is accepted at construction and resolved to its slug when a
	// team registry is available.
	Team string
	From int
	To   int
}

// Covers reports whether teamSlug is the span's team at instant at.
func (s EntityTeamSpan) Covers(teamSlug string, at time.Time) bool {
	if s.Team == "" || teamSlug == "" {
		return false
	}
	if !strings.EqualFold(s.Team, teamSlug) {
		return false
	}
	year := at.Year()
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
// pipeline resolves with certainty. Dynamic extraction (issue #264) still
// publishes people, but only registry matches are confidently identified;
// a mention of a shared alias is resolved by team context and time, and an
// unresolvable mention is never attached.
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
		for _, span := range e.Teams {
			span.Team = strings.TrimSpace(span.Team)
			if span.Team == "" {
				return nil, fmt.Errorf("entity registry: %q has a team span with no team", e.Name)
			}
			if span.From != 0 && span.To != 0 && span.From > span.To {
				return nil, fmt.Errorf("entity registry: %q has a team span %s from %d to %d", e.Name, span.Team, span.From, span.To)
			}
			if teams != nil {
				if _, known := teams.Get(span.Team); !known {
					slug, ok := teams.Lookup(span.Team)
					if !ok {
						return nil, fmt.Errorf("entity registry: %q belongs to unknown team %q", e.Name, span.Team)
					}
					span.Team = slug
				}
			}
		}
		for _, alias := range append([]string{e.Name}, e.Aliases...) {
			alias = strings.TrimSpace(alias)
			if alias == "" {
				return nil, fmt.Errorf("entity registry: %q has an empty alias", e.Name)
			}
			n := normalizeAlias(alias)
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

// Knows reports whether any entity uses the name or alias (including
// ambiguous ones).
func (r *EntityRegistry) Knows(name string) bool {
	if r == nil {
		return false
	}
	_, ok := r.byAlias[normalizeAlias(name)]
	return ok
}

// Resolve maps a mention to the one entity it identifies. A unique alias
// match is confident. An alias shared by several entities is resolved by the
// story context: the entity affiliated with teamSlug at instant at, when
// exactly one is. Any other ambiguous mention resolves to nothing — a shared
// name is never guessed, so an arbitrary name never becomes an entity.
func (r *EntityRegistry) Resolve(name, teamSlug string, at time.Time) (*RegistryEntity, bool) {
	if r == nil {
		return nil, false
	}
	slugs := r.byAlias[normalizeAlias(name)]
	if len(slugs) == 0 {
		return nil, false
	}
	if len(slugs) == 1 {
		return r.bySlug[slugs[0]], true
	}
	var match *RegistryEntity
	for _, slug := range slugs {
		e := r.bySlug[slug]
		if !r.AffiliatedAt(e, teamSlug, at) {
			continue
		}
		if match != nil {
			return nil, false // affiliated with several: still ambiguous
		}
		match = e
	}
	return match, match != nil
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
