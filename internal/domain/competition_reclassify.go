package domain

import (
	"sort"
)

// Competition reclassification of stored stories (issue #667 / HS-062):
// re-run the current competition classifier over the metadata stored with
// each story and repair the membership the ingest wrote. It never hides a
// story: a story the current classifier withholds is reported for review and
// left untouched, and quarantines belong to `relevance reclassify` (the NFL
// admission gate), not to this path.

// StoredClassifiableRecord is one stored story as competition
// reclassification sees it.
type StoredClassifiableRecord struct {
	StoryKey   string
	SourceID   string
	URL        string
	Title      string // display title (original casing) when stored
	Summary    string
	Categories []string // stored feed categories, when the ingest stored them
	// Status is the row's membership status; only assigned rows are planned.
	Status MembershipStatus
	// Membership is the membership stored in story_data; nil when the row
	// carries none.
	Membership *CompetitionMembership
	// StoryData is the verbatim story_data payload of the row.
	StoryData string
	// URLKey is the row's stored URL identity (empty when it has none).
	URLKey string
}

// Competition reclassification actions.
const (
	// ReclassifyActionKeep: the stored membership is what the current
	// classifier computes. Nothing is written.
	ReclassifyActionKeep = "keep"
	// ReclassifyActionRematch: the current classifier accepts a different
	// membership; the plan rewrites the row.
	ReclassifyActionRematch = "rematch"
	// ReclassifyActionReview: the current classifier does not accept the
	// stored text (withheld or unsupported). The row is left untouched and
	// reported for review; reclassification never hides or re-leagues on a
	// guess.
	ReclassifyActionReview = "review"
	// ReclassifyActionNoHints: a legacy row whose stored membership carries
	// no source hints. Its feed scope is unknown, so it is left untouched.
	ReclassifyActionNoHints = "no_hints"
	// ReclassifyActionUnassigned: the row is not an assigned membership row
	// (pending, review or legacy). Left untouched.
	ReclassifyActionUnassigned = "unassigned"
)

// NoteUnknownSource is declared in reclassify.go (the NFL gate reclassification
// uses the same note); the competition planner reuses it.

// CompetitionReclassifyItem is the planned action for one stored story.
type CompetitionReclassifyItem struct {
	StoryKey string                 `json:"story_key"`
	SourceID string                 `json:"source_id"`
	URL      string                 `json:"url"`
	Title    string                 `json:"title"`
	Action   string                 `json:"action"`
	Policy   AdmissionPolicy        `json:"policy"`
	Before   *CompetitionMembership `json:"before,omitempty"`
	After    *CompetitionMembership `json:"after,omitempty"`
	Reasons  []string               `json:"reasons,omitempty"`
	Notes    []string               `json:"notes,omitempty"`
}

// CompetitionReclassifyPlan is the outcome of planning one reclassification:
// the row changes to write (stories table only) and one item per story seen,
// ordered by source, URL and story key.
type CompetitionReclassifyPlan struct {
	RulesetVersion string                      `json:"rulesetVersion"`
	Changes        []MembershipChange          `json:"changes"`
	Items          []CompetitionReclassifyItem `json:"items"`
}

// Counts returns the planned items by action.
func (p CompetitionReclassifyPlan) Counts() map[string]int {
	out := map[string]int{}
	for _, it := range p.Items {
		out[it.Action]++
	}
	return out
}

// CompetitionReclassifyPlanner re-runs the competition classifier over stored
// records. It is pure and deterministic: identical records, ruleset and
// configuration always yield the identical plan.
type CompetitionReclassifyPlanner struct {
	Classifier *CompetitionClassifier
	// PolicyFor returns a source's effective admission policy and whether
	// the source is configured. Unknown sources are classified strictly.
	PolicyFor func(sourceID string) (AdmissionPolicy, bool)
}

// Plan computes the membership of every stored, assigned story with hints and
// plans one row change per story whose membership differs from the current
// classifier's. Quarantined and unreadable rows are the caller's responsibility
// to exclude.
func (p CompetitionReclassifyPlanner) Plan(records []StoredClassifiableRecord) CompetitionReclassifyPlan {
	plan := CompetitionReclassifyPlan{}
	if p.Classifier != nil {
		plan.RulesetVersion = p.Classifier.Version()
	}
	for _, r := range records {
		plan.Items = append(plan.Items, p.planOne(r, &plan))
	}
	sort.Slice(plan.Items, func(i, j int) bool {
		a, b := plan.Items[i], plan.Items[j]
		if a.SourceID != b.SourceID {
			return a.SourceID < b.SourceID
		}
		if a.URL != b.URL {
			return a.URL < b.URL
		}
		return a.StoryKey < b.StoryKey
	})
	sort.Slice(plan.Changes, func(i, j int) bool {
		return plan.Changes[i].Key < plan.Changes[j].Key
	})
	return plan
}

func (p CompetitionReclassifyPlanner) planOne(r StoredClassifiableRecord, plan *CompetitionReclassifyPlan) CompetitionReclassifyItem {
	it := CompetitionReclassifyItem{
		StoryKey: r.StoryKey,
		SourceID: r.SourceID,
		URL:      r.URL,
		Title:    r.Title,
		Before:   r.Membership,
	}

	if r.Status != MembershipAssigned || r.Membership == nil || r.Membership.IsZero() {
		it.Action = ReclassifyActionUnassigned
		return it
	}
	hints := r.Membership.Hints
	if len(hints) == 0 {
		it.Action = ReclassifyActionNoHints
		return it
	}

	policy := AdmissionStrict
	if p.PolicyFor != nil {
		if pol, ok := p.PolicyFor(r.SourceID); ok {
			policy = pol
		} else {
			it.Notes = append(it.Notes, NoteUnknownSource)
		}
	}
	it.Policy = policy

	res := p.Classifier.Classify(CompetitionInput{
		RelevanceInput: RelevanceInput{Title: r.Title, Summary: r.Summary, URL: r.URL, Tags: r.Categories},
		Hints:          hints,
		Policy:         policy,
	})
	next := res.CompetitionMembership(hints)
	it.Reasons = append(it.Reasons, res.Reasons...)
	if next == nil {
		// The current classifier withholds the stored text: leave the row
		// exactly as it is and report it. Never a guess, never a hide.
		it.Action = ReclassifyActionReview
		return it
	}
	it.After = next
	if r.Membership.Equal(*next) {
		it.Action = ReclassifyActionKeep
		return it
	}

	it.Action = ReclassifyActionRematch
	data, err := SetCompetitionsInStoryData([]byte(r.StoryData), next)
	if err != nil {
		// An undecodable payload is reported, never rewritten.
		it.Action = ReclassifyActionReview
		it.Notes = append(it.Notes, NoteUnreadablePayload)
		return it
	}
	plan.Changes = append(plan.Changes, MembershipChange{
		Table:   "stories",
		Key:     r.StoryKey,
		Primary: next.Primary,
		Reason:  ReasonReclassified,
		Prev:    MembershipRowState{URLKey: r.URLKey, Status: r.Status, StoryData: r.StoryData},
		Next:    MembershipRowState{URLKey: r.URLKey, Status: MembershipAssigned, StoryData: string(data)},
	})
	return it
}

// NoteUnreadablePayload: the stored story_data cannot be decoded, so the row
// is reported and left untouched.
const NoteUnreadablePayload = "unreadable_payload"
