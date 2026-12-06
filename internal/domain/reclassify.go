package domain

import (
	"context"
	"sort"
	"strings"
	"time"
)

// Issue #337 (GATE-04): reclassification of stored records.
//
// Fixing the admission gate (GATE-01..03) does not remove records the old
// gate already accepted. Reclassification re-runs the current gate and team
// attribution over every stored story, offline, from stored metadata only
// (title, summary, URL, source ID and any stored feed categories), and plans
// one action per story:
//
//   - keep: still admitted, teams unchanged;
//   - retag: still admitted, but the stored teams differ from the current
//     attribution (a false team association is dropped, a missed one added);
//   - quarantine: not admitted any more (reject_non_nfl), or not decidable
//     from what is stored (ambiguous, including missing metadata: withheld
//     for review, never guessed);
//   - already_quarantined: hidden by an earlier run.
//
// Nothing is fetched. Quarantine hides a story from every public projection
// without deleting it (see AdmissionStore).

// Reclassification actions.
const (
	ReclassifyKeep               = "keep"
	ReclassifyRetag              = "retag"
	ReclassifyQuarantine         = "quarantine"
	ReclassifyAlreadyQuarantined = "already_quarantined"
)

// Reclassification notes: why a decision may need operator review.
const (
	// NoteUnknownSource: the source ID is not in the sources file; the
	// strict policy applied (fail closed).
	NoteUnknownSource = "unknown_source"
	// NoteNoStoredCategories: the story predates stored admission evidence,
	// so its feed categories are not available to the classifier.
	NoteNoStoredCategories = "no_stored_categories"
	// NoteMissingMetadata: the stored title, summary and URL are all empty;
	// the story is withheld for review rather than classified on nothing.
	NoteMissingMetadata = "missing_metadata"
)

// Bounds on the feed categories stored as admission evidence: short labels
// only, never article text.
const (
	MaxStoredCategories   = 16
	MaxStoredCategoryRune = 64
)

// AdmissionRecord is the versioned admission outcome stored with every
// admitted story at ingest (issue #337), so later reclassifications see the
// same evidence the gate saw. It holds reason codes and bounded feed
// categories, never article bodies.
type AdmissionRecord struct {
	RulesetVersion string            `json:"rulesetVersion"`
	Policy         AdmissionPolicy   `json:"policy"`
	Decision       RelevanceDecision `json:"decision"`
	Reasons        []string          `json:"reasons,omitempty"`
	Categories     []string          `json:"categories,omitempty"`
	// Competition is the competition classifier's decision (issue #309);
	// absent for entries admitted by the NFL relevance gate alone. Decision
	// stays the relevance league's own admission decision, so an entry
	// admitted for another league only records reject_non_nfl there.
	Competition *CompetitionRecord `json:"competition,omitempty"`
}

// CompetitionRecord is the stored competition decision of an admitted entry
// (issue #309): reproducible from the recorded ruleset version and catalog
// digest.
type CompetitionRecord struct {
	RulesetVersion string             `json:"rulesetVersion"`
	CatalogDigest  string             `json:"catalogDigest"`
	Outcome        CompetitionOutcome `json:"outcome"`
	Leagues        []string           `json:"leagues,omitempty"`
	Primary        string             `json:"primary,omitempty"`
	Reasons        []string           `json:"reasons,omitempty"`
}

// NewCompetitionAdmissionRecord builds the record of one competition gate
// decision: the relevance league's admission plus the competition decision.
func NewCompetitionAdmissionRecord(policy AdmissionPolicy, res CompetitionResult, categories []string) *AdmissionRecord {
	rec := NewAdmissionRecord(policy, res.Relevance, res.RelevanceAdmission, categories)
	rec.Competition = &CompetitionRecord{
		RulesetVersion: res.RulesetVersion,
		CatalogDigest:  res.CatalogDigest,
		Outcome:        res.Outcome,
		Leagues:        append([]string(nil), res.Leagues...),
		Primary:        res.Primary,
		Reasons:        append([]string(nil), res.Reasons...),
	}
	return rec
}

// NewAdmissionRecord builds the record of one gate decision.
func NewAdmissionRecord(policy AdmissionPolicy, res RelevanceResult, decision RelevanceDecision, categories []string) *AdmissionRecord {
	return &AdmissionRecord{
		RulesetVersion: res.RulesetVersion,
		Policy:         policy,
		Decision:       decision,
		Reasons:        append([]string(nil), res.Reasons...),
		Categories:     BoundedCategories(categories),
	}
}

// BoundedCategories trims, de-duplicates and caps feed categories for
// storage. The first MaxStoredCategories distinct labels are kept in feed
// order, each cut to MaxStoredCategoryRune runes.
func BoundedCategories(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, c := range in {
		c = strings.Join(strings.Fields(c), " ")
		if r := []rune(c); len(r) > MaxStoredCategoryRune {
			c = string(r[:MaxStoredCategoryRune])
		}
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
		if len(out) == MaxStoredCategories {
			break
		}
	}
	return out
}

// StoredRecord is one stored story as reclassification sees it.
type StoredRecord struct {
	StoryKey    string
	SourceID    string
	URL         string
	Title       string // display title (original casing) when stored
	Summary     string
	Teams       []string
	PublishedAt time.Time
	// Admission is the evidence stored at ingest; nil for older rows.
	Admission   *AdmissionRecord
	Quarantined bool
}

// ReclassifyItem is the planned action for one stored story.
type ReclassifyItem struct {
	StoryKey    string            `json:"story_key"`
	SourceID    string            `json:"source_id"`
	URL         string            `json:"url"`
	Title       string            `json:"title"`
	PublishedAt string            `json:"published_at"`
	Action      string            `json:"action"`
	Decision    RelevanceDecision `json:"decision"`
	Policy      AdmissionPolicy   `json:"policy"`
	Reasons     []string          `json:"reasons"`
	Evidence    []string          `json:"evidence,omitempty"`
	Notes       []string          `json:"notes,omitempty"`
	// History compares the stored admission record with the current gate
	// (issue #339): unrecorded legacy rows, records the current gate now
	// withholds (recorded_admitted_now_withheld), policy or ruleset
	// changes, or consistent.
	History     string   `json:"history"`
	TeamsBefore []string `json:"teams_before,omitempty"`
	TeamsAfter  []string `json:"teams_after,omitempty"`
	// TeamRoles explains a retag (issue #343): for every team dropped or
	// added, the role and reason the current attribution gives it.
	TeamRoles []TeamRoleChange `json:"team_roles,omitempty"`
}

// Team role changes of a retag (issue #343).
const (
	TeamChangeRemoved = "removed"
	TeamChangeAdded   = "added"
	// ReasonNotMentioned: a stored team the stored text no longer names.
	ReasonNotMentioned = "not_mentioned"
)

// TeamRoleChange is one team a retag drops or adds, with the role and the
// reason the current attribution gives it ("cincinnati-bengals removed:
// opponent, contextual_opponent").
type TeamRoleChange struct {
	Slug   string          `json:"slug"`
	Change string          `json:"change"`
	Role   TeamMentionRole `json:"role,omitempty"`
	Reason string          `json:"reason"`
	Cue    string          `json:"cue,omitempty"`
}

// teamRoleChanges explains the difference between the stored and the
// current teams from the attribution's mentions, sorted by slug.
func teamRoleChanges(before, after []string, attr TeamAttribution) []TeamRoleChange {
	in := func(list []string, s string) bool {
		for _, x := range list {
			if x == s {
				return true
			}
		}
		return false
	}
	mention := func(slug string, attributed bool) (TeamMention, bool) {
		for _, m := range attr.Mentions {
			if m.Slug == slug && m.Attributed == attributed {
				return m, true
			}
		}
		return TeamMention{}, false
	}
	var out []TeamRoleChange
	for _, s := range before {
		if in(after, s) {
			continue
		}
		c := TeamRoleChange{Slug: s, Change: TeamChangeRemoved, Reason: ReasonNotMentioned}
		if m, ok := mention(s, false); ok {
			c.Role, c.Reason, c.Cue = m.Role, m.Reason, m.Cue
		}
		out = append(out, c)
	}
	for _, s := range after {
		if in(before, s) {
			continue
		}
		c := TeamRoleChange{Slug: s, Change: TeamChangeAdded}
		if m, ok := mention(s, true); ok {
			c.Role, c.Reason, c.Cue = m.Role, m.Reason, m.Cue
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

// ReclassifyPlanner applies the current gate and attribution to stored
// records. It is pure and deterministic: identical records, ruleset and
// configuration always yield the identical plan.
type ReclassifyPlanner struct {
	Classifier *RelevanceClassifier
	Teams      *TeamRegistry
	// PolicyFor returns a source's effective admission policy and whether
	// the source is configured. Unknown sources are classified strictly.
	PolicyFor func(sourceID string) (AdmissionPolicy, bool)
}

// Plan returns one item per record, ordered by source, URL and story key.
func (p ReclassifyPlanner) Plan(records []StoredRecord) []ReclassifyItem {
	items := make([]ReclassifyItem, 0, len(records))
	for _, r := range records {
		items = append(items, p.planOne(r))
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.SourceID != b.SourceID {
			return a.SourceID < b.SourceID
		}
		if a.URL != b.URL {
			return a.URL < b.URL
		}
		return a.StoryKey < b.StoryKey
	})
	return items
}

func (p ReclassifyPlanner) planOne(r StoredRecord) ReclassifyItem {
	it := p.planDecision(r)
	ruleset := ""
	if p.Classifier != nil {
		ruleset = p.Classifier.Version()
	}
	it.History = CompareAdmissionRecord(r.Admission, it.Policy, it.Decision, ruleset)
	return it
}

func (p ReclassifyPlanner) planDecision(r StoredRecord) ReclassifyItem {
	it := ReclassifyItem{
		StoryKey:    r.StoryKey,
		SourceID:    r.SourceID,
		URL:         r.URL,
		Title:       r.Title,
		TeamsBefore: MergeTeamSlugs(nil, r.Teams),
	}
	if !r.PublishedAt.IsZero() {
		it.PublishedAt = r.PublishedAt.UTC().Format(time.RFC3339)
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

	var categories []string
	if r.Admission != nil {
		categories = r.Admission.Categories
	} else {
		it.Notes = append(it.Notes, NoteNoStoredCategories)
	}

	if strings.TrimSpace(r.Title+r.Summary+r.URL) == "" {
		// Nothing to classify: withhold for review, never guess.
		it.Notes = append(it.Notes, NoteMissingMetadata)
		it.Decision = RelevanceAmbiguous
		it.Reasons = []string{ReasonEmptyInput}
		it.Action = quarantineAction(r)
		return it
	}

	res := p.Classifier.Classify(RelevanceInput{
		Title: r.Title, Summary: r.Summary, URL: r.URL, Tags: categories,
	})
	it.Decision = policy.Admit(res)
	it.Reasons = res.Reasons
	it.Evidence = res.Evidence

	if it.Decision != RelevanceAcceptNFL {
		it.Action = quarantineAction(r)
		return it
	}
	if r.Quarantined {
		// Admitted now but hidden by an earlier run: only an explicit
		// rollback lifts a quarantine, never a reclassification.
		it.Action = ReclassifyAlreadyQuarantined
		return it
	}

	it.Action = ReclassifyKeep
	if p.Teams != nil {
		// Stored teams carry the attribution of the ingest that wrote them;
		// feed team hints are never set by the RSS adapter, so the current
		// attribution of the stored text is the complete answer (#336).
		// The row is admitted as news of the classifier's league, which
		// resolves nicknames other competitions share (issue #315).
		attr := p.Teams.Attribute(TeamAttributionInput{
			Title: r.Title, Summary: r.Summary, NFLContext: true, Leagues: p.Classifier.admittedLeagues(),
		})
		it.TeamsAfter = MergeTeamSlugs(nil, attr.Teams)
		if !sliceEqual(it.TeamsBefore, it.TeamsAfter) {
			it.Action = ReclassifyRetag
			it.TeamRoles = teamRoleChanges(it.TeamsBefore, it.TeamsAfter, attr)
		}
	}
	return it
}

func quarantineAction(r StoredRecord) string {
	if r.Quarantined {
		return ReclassifyAlreadyQuarantined
	}
	return ReclassifyQuarantine
}

// QuarantineEntry is one persisted quarantine decision.
type QuarantineEntry struct {
	StoryKey       string            `json:"story_key"`
	URL            string            `json:"url"`
	SourceID       string            `json:"source_id"`
	Decision       RelevanceDecision `json:"decision"`
	Policy         AdmissionPolicy   `json:"policy"`
	RulesetVersion string            `json:"ruleset_version"`
	Reasons        []string          `json:"reasons"`
	Evidence       []string          `json:"evidence,omitempty"`
	RunID          string            `json:"run_id"`
	QuarantinedAt  time.Time         `json:"quarantined_at"`
}

// TeamRewrite replaces a story's stored teams. It is conditional: it only
// applies while the stored teams still equal Before, so a re-run, a
// concurrent change or a rollback never clobbers newer data.
type TeamRewrite struct {
	StoryKey string   `json:"story_key"`
	Before   []string `json:"before"`
	After    []string `json:"after"`
}

// StoredRow is the verbatim stored payload of a story, kept in the backup
// written before any mutation.
type StoredRow struct {
	StoryKey  string `json:"story_key"`
	StoryData string `json:"story_data"`
}

// AdmissionStore is the persistence port of reclassification (issue #337).
// Implementations: sqlite (driver-agnostic over *sql.DB) for sqlite-file and
// Turso. Every mutating call is one transaction and idempotent.
type AdmissionStore interface {
	// ListStoredRecords returns every story in the hot table, quarantined
	// ones included (flagged).
	ListStoredRecords(ctx context.Context) ([]StoredRecord, error)
	// StoredRows returns the verbatim payload of the given stories.
	StoredRows(ctx context.Context, storyKeys []string) ([]StoredRow, error)
	// Quarantine inserts the entries, ignoring stories already quarantined,
	// and returns how many were inserted.
	Quarantine(ctx context.Context, entries []QuarantineEntry) (int, error)
	// RewriteTeams applies the conditional rewrites and returns how many
	// rows changed.
	RewriteTeams(ctx context.Context, rewrites []TeamRewrite) (int, error)
	// ReleaseQuarantine removes the quarantine of the given stories when it
	// was written by runID, and returns how many were removed.
	ReleaseQuarantine(ctx context.Context, runID string, storyKeys []string) (int, error)
	Close() error
}
