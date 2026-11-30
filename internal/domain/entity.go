package domain

import (
	"sort"
	"strings"
)

// EntityRef is a dynamically extracted entity (a person or a topic tag) with a
// URL-safe slug and a display name (issue #263 / NEWS-02). People and tags are
// data produced by extraction (NEWS-03 / NEWS-04), never an enumeration in
// code. Teams are not EntityRefs: they are slugs from the external
// conf/teams.yaml registry.
type EntityRef struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

// NewEntityRef builds an EntityRef from a display name. It returns false when
// the name has no usable slug (empty or punctuation only).
func NewEntityRef(name string) (EntityRef, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return EntityRef{}, false
	}
	slug := ComputeStorySlugFromHeadline(name)
	if slug == "" || slug == "untitled" {
		return EntityRef{}, false
	}
	return EntityRef{Slug: slug, Name: name}, true
}

// MergeEntityRefs returns the union of a and b keyed by slug, sorted by slug.
// The first occurrence of a slug wins (its display name is kept). Refs with
// an empty slug are dropped. It returns nil when there is nothing to merge.
func MergeEntityRefs(a, b []EntityRef) []EntityRef {
	seen := make(map[string]bool, len(a)+len(b))
	var out []EntityRef
	for _, list := range [][]EntityRef{a, b} {
		for _, r := range list {
			slug := strings.TrimSpace(r.Slug)
			if slug == "" || seen[slug] {
				continue
			}
			seen[slug] = true
			out = append(out, EntityRef{Slug: slug, Name: r.Name})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

// MergeTeamSlugs returns the sorted, de-duplicated union of team slugs,
// dropping blank entries. It returns nil when there is nothing to merge.
func MergeTeamSlugs(a, b []string) []string {
	seen := make(map[string]bool, len(a)+len(b))
	var out []string
	for _, list := range [][]string{a, b} {
		for _, s := range list {
			s = strings.TrimSpace(s)
			if s == "" || seen[s] {
				continue
			}
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// entityRefsEqual reports whether two ref lists hold the same slugs
// (order-insensitive).
func entityRefsEqual(a, b []EntityRef) bool {
	return sliceEqual(entityRefSlugs(a), entityRefSlugs(b))
}

func entityRefSlugs(refs []EntityRef) []string {
	out := make([]string, 0, len(refs))
	for _, r := range refs {
		out = append(out, r.Slug)
	}
	return out
}
