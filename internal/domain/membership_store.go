package domain

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// League-aware persistence (issue #307, ML-02). Records keep a single global
// identity; a competition membership is an attribute of that one record and
// is never stored as a per-league copy. Two feed entries that carry the same
// canonical URL share a URL identity (URLKey) and therefore one membership:
// the merge of theirs.

// MembershipStatus says where a stored record's membership comes from.
type MembershipStatus string

const (
	// MembershipPending: stored before league-aware storage, or written
	// without a membership; the backfill has not looked at it yet.
	MembershipPending MembershipStatus = ""
	// MembershipAssigned: written with a membership by the engine.
	MembershipAssigned MembershipStatus = "assigned"
	// MembershipLegacy: backfilled with the legacy league because the record
	// carries trusted provenance (the admission gate admitted it).
	MembershipLegacy MembershipStatus = "legacy"
	// MembershipReview: the backfill could not justify any league; the
	// record has no membership and awaits reclassification. It is never
	// silently assumed to belong to the legacy league.
	MembershipReview MembershipStatus = "review"
)

// MembershipStatuses lists the statuses in reporting order.
var MembershipStatuses = []MembershipStatus{MembershipPending, MembershipAssigned, MembershipLegacy, MembershipReview}

// Label returns a printable name ("pending" for the empty status).
func (s MembershipStatus) Label() string {
	if s == MembershipPending {
		return "pending"
	}
	return string(s)
}

// URLKey is the global URL identity of a feed entry: its fully canonical URL
// (CanonicalURL: tracking parameters, case, www and trailing slash ignored).
// Empty for an empty URL.
func URLKey(rawURL string) string {
	if strings.TrimSpace(rawURL) == "" {
		return ""
	}
	return CanonicalURL(rawURL)
}

// StoryScope selects stored stories by competition and publication time.
type StoryScope struct {
	// Competitions are league IDs; a story is in scope when its URL
	// identity concerns at least one of them. Empty selects every story
	// (the global scope).
	Competitions []string
	// From and Until bound stories.published_at, both inclusive and UTC
	// (issue #427). Zero means unbounded on that side; both zero is the
	// explicit full-history scope used by maintenance and audit reads.
	From  time.Time
	Until time.Time
}

// IsGlobal reports whether the scope selects every competition.
func (s StoryScope) IsGlobal() bool { return len(s.Competitions) == 0 }

// HasTimeBounds reports whether the scope bounds the publication time at all.
func (s StoryScope) HasTimeBounds() bool { return !s.From.IsZero() || !s.Until.IsZero() }

// ScopedStoryLister lists stored stories by competition and publication time
// scope (issues #307, #427). Each URL identity is returned once, carrying the
// merged membership of the in-scope rows that share it, and a story concerning
// several competitions is returned once, never once per competition. A
// time-bounded scope only reads the published-at range (both bounds
// inclusive), in newest-first order.
type ScopedStoryLister interface {
	ListScoped(ctx context.Context, scope StoryScope) ([]Story, error)
}

// ScopedRuleLister lists the correction rules that apply to one competition:
// the global rules (no competition) and that competition's own rules.
type ScopedRuleLister interface {
	ListRulesFor(competition string) ([]CorrectionRule, error)
}

// MarshalMembership encodes a membership for storage; a nil or zero
// membership is stored as "".
func MarshalMembership(m *CompetitionMembership) string {
	if m == nil || m.IsZero() {
		return ""
	}
	b, err := json.Marshal(m)
	if err != nil {
		return ""
	}
	return string(b)
}

// UnmarshalMembership decodes a stored membership; "" (or a zero one) is nil.
func UnmarshalMembership(s string) (*CompetitionMembership, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	var m CompetitionMembership
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return nil, fmt.Errorf("decode competition membership: %w", err)
	}
	if m.IsZero() {
		return nil, nil
	}
	return &m, nil
}

// MembershipRole is a competition's role in a membership.
type MembershipRole string

const (
	// RolePrimary is the competition the record is mainly about.
	RolePrimary MembershipRole = "primary"
	// RoleRelated is another competition the record explicitly concerns.
	RoleRelated MembershipRole = "related"
)

// MembershipIndexEntry is one row of the league-scoped index.
type MembershipIndexEntry struct {
	Competition string
	Role        MembershipRole
}

// IndexEntries returns the league-scoped index rows of a membership: its
// primary competition and each related one, once each. Hints alone index
// nothing: a hint is a prior, never a membership.
func (m CompetitionMembership) IndexEntries() []MembershipIndexEntry {
	var out []MembershipIndexEntry
	seen := map[string]bool{}
	if m.Primary != "" {
		seen[m.Primary] = true
		out = append(out, MembershipIndexEntry{Competition: m.Primary, Role: RolePrimary})
	}
	for _, id := range m.Related {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, MembershipIndexEntry{Competition: id, Role: RoleRelated})
	}
	return out
}

// LegacyMembership is the membership the backfill gives a record with
// trusted legacy provenance: the legacy league as hint and primary.
func LegacyMembership(league string) *CompetitionMembership {
	return &CompetitionMembership{Hints: []string{league}, Primary: league}
}

// TrustedLegacyProvenance reports whether a stored story's own record
// justifies the legacy league: the admission gate recorded that it admitted
// the story. Stories without a gate record (stored before it existed), and
// rejected or ambiguous ones, are not trusted.
func TrustedLegacyProvenance(s Story) bool {
	return s.Admission != nil && s.Admission.Decision == RelevanceAcceptNFL
}

// MembershipValidation is the VALIDATE step's report (issue #307).
type MembershipValidation struct {
	Stories  map[string]int `json:"stories"`
	Articles map[string]int `json:"articles"`
	// MissingURLKey counts feed-entry rows with a URL but no url_key.
	MissingURLKey int `json:"missingUrlKey"`
	// IndexMismatches counts rows whose league index differs from the
	// membership stored on the row.
	IndexMismatches int `json:"indexMismatches"`
	// OrphanIndexRows counts index rows whose record no longer exists.
	OrphanIndexRows int `json:"orphanIndexRows"`
	// UnknownCompetitions lists indexed league IDs the registry does not
	// define (sorted).
	UnknownCompetitions []string `json:"unknownCompetitions,omitempty"`
}

// Problems lists what blocks the cutover; empty means the stored
// memberships are complete and consistent. Rows flagged for review are not
// a problem: they are deliberately left without a league.
func (v MembershipValidation) Problems() []string {
	var out []string
	if n := v.Stories[MembershipPending.Label()]; n > 0 {
		out = append(out, fmt.Sprintf("%d stories not backfilled", n))
	}
	if n := v.Articles[MembershipPending.Label()]; n > 0 {
		out = append(out, fmt.Sprintf("%d articles not backfilled", n))
	}
	if v.MissingURLKey > 0 {
		out = append(out, fmt.Sprintf("%d rows without a url_key", v.MissingURLKey))
	}
	if v.IndexMismatches > 0 {
		out = append(out, fmt.Sprintf("%d rows whose league index differs from their membership", v.IndexMismatches))
	}
	if v.OrphanIndexRows > 0 {
		out = append(out, fmt.Sprintf("%d orphan league index rows", v.OrphanIndexRows))
	}
	if len(v.UnknownCompetitions) > 0 {
		out = append(out, fmt.Sprintf("unknown competitions in the index: %s", strings.Join(v.UnknownCompetitions, ", ")))
	}
	return out
}

// SetCompetitionsInStoryData returns data with its "competitions" key set to
// m, every other key kept byte for byte. A nil or zero membership removes the
// key. It is the shared write path of the membership backfill and the
// competition reclassification (issue #667).
func SetCompetitionsInStoryData(data []byte, m *CompetitionMembership) ([]byte, error) {
	obj := map[string]json.RawMessage{}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &obj); err != nil {
			return nil, fmt.Errorf("decode story_data: %w", err)
		}
	}
	if m == nil || m.IsZero() {
		delete(obj, "competitions")
	} else {
		b, err := json.Marshal(m)
		if err != nil {
			return nil, err
		}
		obj["competitions"] = b
	}
	return json.Marshal(obj)
}

// MembershipRowState is a row's membership state: what the backfill writes
// (Next) and what the rollback restores (Prev).
type MembershipRowState struct {
	URLKey       string           `json:"urlKey"`
	Status       MembershipStatus `json:"status"`
	Competitions string           `json:"competitions,omitempty"` // articles
	StoryData    string           `json:"storyData,omitempty"`    // stories
}

// MembershipChange is one planned row change of the backfill.
type MembershipChange struct {
	Table   string             `json:"table"` // stories | articles
	Key     string             `json:"key"`   // story_key | article_id
	Primary string             `json:"primary,omitempty"`
	Reason  string             `json:"reason"`
	Prev    MembershipRowState `json:"prev"`
	Next    MembershipRowState `json:"next"`
}

// Backfill reason codes.
const (
	ReasonStoredMembership = "stored_membership"    // the row already carried one
	ReasonAdmittedByGate   = "admitted_by_gate"     // trusted legacy provenance
	ReasonNoGateRecord     = "no_gate_record"       // stored before the gate record
	ReasonGateNotAdmitted  = "gate_not_admitted"    // rejected or ambiguous record
	ReasonQuarantined      = "quarantined"          // hidden by reclassification
	ReasonDerivedMembers   = "derived_from_members" // group of resolved articles
	ReasonUnresolvedMember = "unresolved_members"   // a member has no league
	ReasonFromSourceStory  = "from_source_story"    // article of a stored entry
	ReasonNoSourceStory    = "no_source_story"      // article without its entry
	ReasonUnreadable       = "unreadable_record"    // story_data cannot be decoded
	ReasonURLKeyOnly       = "url_key_only"         // only the url_key was missing
	ReasonReclassified     = "reclassified"         // membership rewritten by competition reclassification (issue #667)
)

// MembershipPlan is the backfill plan (issue #307).
type MembershipPlan struct {
	LegacyLeague string             `json:"legacyLeague"`
	Changes      []MembershipChange `json:"changes"`
}

// Counts returns the planned changes by "table/status".
func (p MembershipPlan) Counts() map[string]int {
	out := map[string]int{}
	for _, c := range p.Changes {
		out[c.Table+"/"+c.Next.Status.Label()]++
	}
	return out
}

// MembershipStore runs the backfill and validation of stored memberships.
type MembershipStore interface {
	// PlanBackfill computes, without writing, the membership of every
	// pending row (and every missing url_key). Rerunning after an apply
	// plans nothing: the migration is idempotent.
	PlanBackfill(ctx context.Context, legacyLeague string) (MembershipPlan, error)
	// ApplyBackfill writes the plan in transactions of batchSize rows. A
	// row is only written while it is still in its planned Prev state, so
	// a concurrent write is never overwritten. checkpoint (optional) runs
	// before each batch. It returns the rows written and the batches.
	ApplyBackfill(ctx context.Context, changes []MembershipChange, batchSize int, checkpoint func(context.Context) error) (int, int, error)
	// Restore puts rows written by a backfill back to their Prev state
	// (rollback), only while they are still in their Next state.
	Restore(ctx context.Context, changes []MembershipChange, batchSize int) (int, error)
	// Validate reports completeness and index consistency; known are the
	// registry's league IDs (nil skips the unknown-competition check).
	Validate(ctx context.Context, known []string) (MembershipValidation, error)
	// RebuildIndex recomputes the league index from the stored rows.
	RebuildIndex(ctx context.Context) error
	// ListClassifiableStories returns every stored, non-quarantined, readable
	// story with the fields competition reclassification needs (issue #667):
	// identity, stored metadata, membership status and stored membership.
	ListClassifiableStories(ctx context.Context) ([]StoredClassifiableRecord, error)
	Close() error
}

// SourceHintMembership is the membership an entry gets at ingest from its
// source's configured leagues alone (issue #307): the leagues as hints and,
// when the source covers exactly one league, that league as primary (the
// ResolveMembership rule without a classification). nil when the source
// lists no league (legacy single-league mode).
func SourceHintMembership(leagues []string) *CompetitionMembership {
	var hints []string
	seen := map[string]bool{}
	for _, l := range leagues {
		if l == "" || seen[l] {
			continue
		}
		seen[l] = true
		hints = append(hints, l)
	}
	if len(hints) == 0 {
		return nil
	}
	m := &CompetitionMembership{Hints: hints}
	if len(hints) == 1 {
		m.Primary = hints[0]
	}
	return m
}
