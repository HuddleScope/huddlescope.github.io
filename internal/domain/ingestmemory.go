package domain

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// IngestMemory is the in-memory story state one generation ingests against
// (issue #452 / SNAP-03): built from the loaded working set, it answers the
// per-entry identity questions — created, updated, unchanged, quarantined —
// with map lookups and no SQL in the hot path. The editorial merge rules it
// applies are the storage contract's rules, mirrored here so a generation's
// decisions are identical to the durable path's; persistence re-applies them
// transactionally (repo.Upsert) and stays authoritative for the durable row.
//
// Determinism: the graph preserves insertion order, every index keeps a
// deterministic order (first-seen, then story ID), and the change set is
// derived from initial and final states. Identical input state, rules and
// clock produce equivalent decisions; iteration order cannot alter output.
type IngestMemory struct {
	AsOf  time.Time
	Scope StoryScope
	// Revision is the working-set revision the graph was built from: the
	// exact state the generation's change set derives from (issue #453).
	Revision string
	stories  []*Story // insertion order; index positions are stable
	byID     map[string]int
	// byDedupe maps a non-blank dedupe key to the story indices carrying
	// it, first-seen first (then story ID): the identity order the storage
	// contract resolves duplicates in. Non-unique keys keep every row; no
	// arbitrary row is chosen.
	byDedupe map[string][]int
	// byURL maps the canonical URL identity to the story indices carrying
	// it (never empty URLs), insertion order within one identity.
	byURL      map[string][]int
	quarKeys   map[string]bool
	quarURLs   map[string]bool
	changes    []IngestChange
	clock      func() time.Time
	collisions int
}

// IngestChange is one story's transition in this generation, recorded in
// decision order: the identity resolved, the decision and whether the stored
// content changed.
type IngestChange struct {
	StoryID      string       `json:"story_id"`
	Identity     string       `json:"identity"`
	Status       UpsertStatus `json:"status"`
	Changed      bool         `json:"changed"`
	Quarantined  bool         `json:"quarantined"`
	Collision    bool         `json:"collision"`
	PublishedAt  time.Time    `json:"published_at"`
	Competitions []string     `json:"competitions,omitempty"`
}

// IngestDecision is what the graph decided for one incoming story.
type IngestDecision struct {
	StoryID     string       `json:"story_id"`
	Identity    string       `json:"identity"` // "new", "key", "url", "quarantine"
	Status      UpsertStatus `json:"status"`
	Changed     bool         `json:"changed"`
	Quarantined bool         `json:"quarantined"`
	Collision   bool         `json:"collision"`
}

// Identity constants of an ingest decision.
const (
	IngestIdentityNew        = "new"
	IngestIdentityKey        = "key"
	IngestIdentityURL        = "url"
	IngestIdentityQuarantine = "quarantine"
)

// NewIngestMemory builds the ingest graph from a loaded working set. The
// clock stamps first-seen on created stories; passing nil uses time.Now (UTC).
func NewIngestMemory(ws *WorkingSet, clock func() time.Time) (*IngestMemory, error) {
	if ws == nil {
		return nil, fmt.Errorf("ingest memory requires a working set")
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	m := &IngestMemory{
		AsOf:     ws.AsOf,
		Scope:    ws.Scope,
		Revision: ws.Revision,
		byID:     map[string]int{},
		byDedupe: map[string][]int{},
		byURL:    map[string][]int{},
		quarKeys: map[string]bool{},
		quarURLs: map[string]bool{},
		clock:    clock,
	}
	// The tombstones are loaded bounded-full (issue #451), so the graph can
	// reconcile the quarantine before any entry is admitted: a quarantined
	// identity is never stored again, whatever the entry carries.
	for _, t := range ws.Tombstones {
		if t.StoryKey != "" {
			m.quarKeys[t.StoryKey] = true
		}
		if t.URL != "" {
			m.quarURLs[t.URL] = true
		}
	}
	for i := range ws.Stories {
		m.insert(&ws.Stories[i])
	}
	return m, nil
}

// insert indexes one story without reordering any identity group.
func (m *IngestMemory) insert(s *Story) {
	idx := len(m.stories)
	m.stories = append(m.stories, s)
	m.byID[s.ID] = idx
	if k := strings.TrimSpace(s.DedupeKey); k != "" {
		m.byDedupe[k] = append(m.byDedupe[k], idx)
		// Keep the group in first-seen order (then story ID), the order the
		// storage contract resolves duplicate rows in.
		group := m.byDedupe[k]
		sort.SliceStable(group, func(a, b int) bool {
			la, lb := m.stories[group[a]], m.stories[group[b]]
			if !la.FirstSeenAt.Equal(lb.FirstSeenAt) {
				return la.FirstSeenAt.Before(lb.FirstSeenAt)
			}
			return la.ID < lb.ID
		})
	}
	if u := strings.TrimSpace(s.CanonicalURL); u != "" {
		m.byURL[u] = append(m.byURL[u], idx)
	}
}

// Quarantined reports whether an incoming story is withheld by the loaded
// tombstones: its story key or its canonical URL is quarantined, exactly the
// predicate every public read applies (issue #337).
func (m *IngestMemory) Quarantined(s Story) bool {
	if m.quarKeys[s.ID] {
		return true
	}
	return s.CanonicalURL != "" && m.quarURLs[s.CanonicalURL]
}

// Apply decides what one incoming story does to the graph. It never mutates
// the durable store: the decision feeds the generation's change set, and the
// persistence step re-applies the merge rules transactionally.
func (m *IngestMemory) Apply(in Story) (IngestDecision, error) {
	if strings.TrimSpace(in.ID) == "" {
		return IngestDecision{}, fmt.Errorf("ingest story without an ID")
	}
	if m.Quarantined(in) {
		d := IngestDecision{StoryID: in.ID, Identity: IngestIdentityQuarantine, Status: UpsertUnchanged, Quarantined: true}
		m.record(d, false)
		return d, nil
	}

	idx, identity := m.lookup(in)
	if idx < 0 {
		stored := in
		if stored.FirstSeenAt.IsZero() {
			stored.FirstSeenAt = m.clock()
		}
		if stored.UpdatedAt.IsZero() {
			stored.UpdatedAt = stored.FirstSeenAt
		}
		m.insert(&stored)
		d := IngestDecision{StoryID: in.ID, Identity: IngestIdentityNew, Status: UpsertCreated, Changed: true}
		m.record(d, true)
		return d, nil
	}

	prev := m.stories[idx]
	target, changed := MergeIngestStory(*prev, in)
	m.stories[idx] = &target
	// Identity columns never change on merge (the storage contract), so the
	// dedupe and URL indexes stay valid; only the stored content moved.
	d := IngestDecision{StoryID: in.ID, Identity: identity, Status: UpsertUpdated, Changed: changed}
	if !changed {
		d.Status = UpsertUnchanged
	}
	collision := len(m.byDedupe[strings.TrimSpace(in.DedupeKey)]) > 1
	d.Collision = collision
	if collision {
		m.collisions++
	}
	m.record(d, changed)
	return d, nil
}

// lookup resolves the stored row an incoming story belongs to: its story ID
// first (the story_key identity), otherwise the earliest-seen row of a
// non-blank dedupe key, otherwise the canonical URL identity. A blank dedupe
// key is not an identity and never matches.
func (m *IngestMemory) lookup(in Story) (int, string) {
	if idx, ok := m.byID[in.ID]; ok {
		return idx, IngestIdentityKey
	}
	if k := strings.TrimSpace(in.DedupeKey); k != "" {
		if group := m.byDedupe[k]; len(group) > 0 {
			return group[0], IngestIdentityKey
		}
	}
	if u := strings.TrimSpace(in.CanonicalURL); u != "" {
		if group := m.byURL[u]; len(group) > 0 {
			return group[0], IngestIdentityURL
		}
	}
	return -1, ""
}

func (m *IngestMemory) record(d IngestDecision, changed bool) {
	c := IngestChange{
		StoryID:     d.StoryID,
		Identity:    d.Identity,
		Status:      d.Status,
		Changed:     changed,
		Quarantined: d.Quarantined,
		Collision:   d.Collision,
	}
	// A quarantined identity never entered the graph: there is no stored
	// state to report beyond the decision itself.
	if idx, ok := m.byID[d.StoryID]; ok {
		c.PublishedAt = m.stories[idx].PublishedAt
		c.Competitions = competitionIDs(m.stories[idx].Competitions)
	}
	m.changes = append(m.changes, c)
}

func competitionIDs(mm *CompetitionMembership) []string {
	if mm == nil || mm.IsZero() {
		return nil
	}
	return mm.Competitions()
}

// Changes returns the generation's change set in decision order.
func (m *IngestMemory) Changes() []IngestChange {
	out := make([]IngestChange, len(m.changes))
	copy(out, m.changes)
	return out
}

// ChangesByID returns the change set sorted by story ID: the deterministic
// derivation from the initial and final states, stable across runs.
func (m *IngestMemory) ChangesByID() []IngestChange {
	out := m.Changes()
	sort.SliceStable(out, func(a, b int) bool { return out[a].StoryID < out[b].StoryID })
	return out
}

// Collisions reports how many incoming stories resolved a non-unique dedupe
// key: legacy duplicates carrying the same key. They are surfaced, never
// silently merged across sources.
func (m *IngestMemory) Collisions() int { return m.collisions }

// Stories returns the graph's final story state in insertion order.
func (m *IngestMemory) Stories() []Story {
	out := make([]Story, 0, len(m.stories))
	for _, s := range m.stories {
		out = append(out, *s)
	}
	return out
}

// MergeIngestStory applies the storage contract's merge rules to an incoming
// copy of a stored story and reports whether the stored content changes. It
// is the single source of the in-memory merge semantics; the durable path
// applies the same rules transactionally.
//
// Rules (mirroring the storage contract, issue #428-era behaviour):
//   - entities are a union unless the incoming copy carries the complete
//     current attribution of its text (TeamsAttributed), which replaces;
//   - images follow MergeStoredImages;
//   - a copy without a membership keeps the stored one;
//   - a copy without a byline keeps the stored one;
//   - the stored first-seen is preserved;
//   - change detection clears the run-stamped values (updatedAt, join-decision
//     timestamps) and reads an empty list as absent: a replay that differs
//     only in those is unchanged.
func MergeIngestStory(prev, in Story) (Story, bool) {
	incomingMembership := in.Competitions != nil
	teams := mergeStringLists(prev.Teams, in.Teams)
	if in.TeamsAttributed {
		teams = normalizeStringList(in.Teams)
	}
	in.Teams = teams
	in.People = MergeEntityRefs(prev.People, in.People)
	in.Tags = MergeEntityRefs(prev.Tags, in.Tags)
	if !incomingMembership {
		in.Competitions = prev.Competitions
	}
	in.Images = MergeStoredImages(prev.Images, in)
	if in.Author == "" {
		in.Author = SanitizeByline(prev.Author)
	}
	if !prev.FirstSeenAt.IsZero() {
		in.FirstSeenAt = prev.FirstSeenAt
	}
	changed := !ingestStoriesEqual(comparableIngestStory(in), comparableIngestStory(prev))
	return in, changed
}

// mergeStringLists unions two string lists, deduplicated and sorted.
func mergeStringLists(a, b []string) []string {
	return normalizeStringList(append(append([]string{}, a...), b...))
}

func normalizeStringList(in []string) []string {
	if in == nil {
		return []string{}
	}
	seen := map[string]bool{}
	out := []string{}
	for _, e := range in {
		if !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	sort.Strings(out)
	return out
}

// comparableIngestStory is the form the unchanged-detection compares: the
// run-stamped values (updatedAt, join-decision timestamps) are cleared and an
// empty list reads as absent, so an identical replay is unchanged.
func comparableIngestStory(s Story) Story {
	s.UpdatedAt = time.Time{}
	if len(s.JoinReasons) > 0 {
		jr := make([]JoinDecision, len(s.JoinReasons))
		copy(jr, s.JoinReasons)
		for i := range jr {
			jr[i].At = ""
		}
		s.JoinReasons = jr
	} else {
		s.JoinReasons = nil
	}
	if len(s.Teams) == 0 {
		s.Teams = nil
	}
	if len(s.People) == 0 {
		s.People = nil
	}
	if len(s.Tags) == 0 {
		s.Tags = nil
	}
	if len(s.ArticleIDs) == 0 {
		s.ArticleIDs = nil
	}
	if len(s.Images) == 0 {
		s.Images = nil
	}
	if s.Competitions != nil && s.Competitions.IsZero() {
		s.Competitions = nil
	}
	return s
}

// ingestStoriesEqual compares two story payloads for content equality.
func ingestStoriesEqual(a, b Story) bool {
	ab, err := a.MarshalJSON()
	if err != nil {
		return false
	}
	bb, err := b.MarshalJSON()
	if err != nil {
		return false
	}
	return string(ab) == string(bb)
}
