package domain

import (
	"sort"
	"strings"
	"time"
)

// Issue #343 (EVID-04): audit of a recomputed export against the deployed
// one.
//
// Story evidence and story teams are not persisted: every export derives
// them from the stored articles with the current rules (docs/evidence.md,
// docs/team-attribution.md). Correcting published stories is therefore a
// re-export, and this audit shows what the re-export changes before it is
// published: per story the old and new evidence state and teams, the story
// clusters that split or merge, and whether the candidate's homepage cards
// and story pages (which feed the team listings) agree. It compares two
// documents and reads nothing else: no database, no network, no article.

// Snapshot audit change kinds.
const (
	AuditEvidenceChanged = "evidence_changed"
	AuditTeamsChanged    = "teams_changed"
	AuditSplit           = "split"
	AuditMerge           = "merge"
	AuditRemoved         = "removed"
	AuditAdded           = "added"
	AuditUnchanged       = "unchanged"
)

// StoryPageView is the part of a published story page the audit compares
// with the homepage: its article URLs, its teams (the team listing taxonomy)
// and its evidence state.
type StoryPageView struct {
	Path     string   `json:"path"`
	URLs     []string `json:"urls"`
	Teams    []string `json:"teams,omitempty"`
	Evidence string   `json:"evidence"`
}

// StoryPageViews projects the story-page projection of a snapshot to the
// page views the audit compares with the homepage (issue #456 / SNAP-07):
// the pages travel with the snapshot itself, so the audit reads them from
// the candidate homepage.json instead of a content directory.
func StoryPageViews(pages []SnapshotStoryPage) []StoryPageView {
	if len(pages) == 0 {
		return nil
	}
	out := make([]StoryPageView, 0, len(pages))
	for _, p := range pages {
		urls := make([]string, 0, len(p.Articles))
		for _, a := range p.Articles {
			urls = append(urls, a.URL)
		}
		out = append(out, StoryPageView{Path: p.Canonical, URLs: urls, Teams: p.Teams, Evidence: p.Evidence})
	}
	return out
}

// SnapshotAuditOptions bounds and extends the audit.
type SnapshotAuditOptions struct {
	// Since bounds the audit to stories last published at or after it on
	// either side. Zero audits every story; a story without a parseable
	// publication time is always audited.
	Since time.Time
	// CheckURLs are article URLs whose story is reported on both sides.
	CheckURLs []string
	// Pages are the candidate's story pages; when set, every candidate
	// homepage story is checked against its page.
	Pages []StoryPageView
	// Limit bounds every listed section (changes, cluster changes,
	// removed, added, unverified) to its first Limit entries; counts and
	// the review always cover every story (issue #344). Zero lists all.
	Limit int
}

// AuditStoryState is one side of a story in the audit. Issue #344 adds
// what a reviewer needs to judge it without opening the site: its members
// (sources and article URLs), score, evidence reasons, claims and the
// distinct reports and origins behind them.
type AuditStoryState struct {
	StoryID   string   `json:"story_id"`
	Title     string   `json:"title"`
	Evidence  string   `json:"evidence"`
	Teams     []string `json:"teams,omitempty"`
	Score     float64  `json:"score"`
	Reasons   []string `json:"reasons,omitempty"`
	Claims    []string `json:"claims,omitempty"` // "claim=state", sorted
	Reports   int      `json:"reports,omitempty"`
	Origins   int      `json:"origins,omitempty"`
	SourceIDs []string `json:"source_ids,omitempty"`
	URLs      []string `json:"urls,omitempty"`
}

// StoryAuditChange is a story present on both sides whose evidence or
// teams changed.
type StoryAuditChange struct {
	Kinds          []string `json:"kinds"`
	Title          string   `json:"title"`
	StoryIDBefore  string   `json:"story_id_before"`
	StoryIDAfter   string   `json:"story_id_after"`
	SourceIDs      []string `json:"source_ids"`
	URLs           []string `json:"urls"`
	EvidenceBefore string   `json:"evidence_before"`
	EvidenceAfter  string   `json:"evidence_after"`
	TeamsBefore    []string `json:"teams_before,omitempty"`
	TeamsAfter     []string `json:"teams_after,omitempty"`
	TeamsRemoved   []string `json:"teams_removed,omitempty"`
	TeamsAdded     []string `json:"teams_added,omitempty"`
	// Before and after scores and evidence detail (issue #344).
	ScoreBefore  float64  `json:"score_before"`
	ScoreAfter   float64  `json:"score_after"`
	ClaimsBefore []string `json:"claims_before,omitempty"`
	ClaimsAfter  []string `json:"claims_after,omitempty"`
	ReasonsAfter []string `json:"reasons_after,omitempty"`
	ReportsAfter int      `json:"reports_after,omitempty"`
	OriginsAfter int      `json:"origins_after,omitempty"`
}

// AuditReview is the measurement a reviewer starts from (issue #344): how
// many rumor labels and team links the candidate removes or adds, and how
// many stories merge or split. Whether each removal fixed a false label or
// link, and whether a merge is genuine, is decided by reviewing the listed
// stories; docs/evidence-golden.md records the reviewed results.
type AuditReview struct {
	// RumorLabelsBefore/After count in-window stories labelled unverified
	// on each side.
	RumorLabelsBefore int `json:"rumor_labels_before"`
	RumorLabelsAfter  int `json:"rumor_labels_after"`
	// RumorLabelsRemoved/Added count matched stories leaving or entering
	// unverified.
	RumorLabelsRemoved int `json:"rumor_labels_removed"`
	RumorLabelsAdded   int `json:"rumor_labels_added"`
	// TeamLinksRemoved/Added count story-team links across matched
	// stories.
	TeamLinksRemoved int `json:"team_links_removed"`
	TeamLinksAdded   int `json:"team_links_added"`
	Merges           int `json:"merges"`
	Splits           int `json:"splits"`
}

// ClusterChange is a story that splits into several candidate stories, or
// several baseline stories merged into one.
type ClusterChange struct {
	Kind   string   `json:"kind"`
	Before []string `json:"before"`
	After  []string `json:"after"`
	Title  string   `json:"title"`
	URLs   []string `json:"urls"`
}

// PageMismatch is a candidate homepage story whose story page disagrees
// with it, or has no page.
type PageMismatch struct {
	StoryID  string `json:"story_id"`
	Path     string `json:"path,omitempty"`
	Field    string `json:"field"` // "page", "teams" or "evidence"
	Homepage string `json:"homepage"`
	Page     string `json:"page"`
}

// AuditURLCheck reports the story of one checked URL on both sides.
type AuditURLCheck struct {
	URL    string           `json:"url"`
	Before *AuditStoryState `json:"before,omitempty"`
	After  *AuditStoryState `json:"after,omitempty"`
}

// SnapshotAudit is the stable JSON document of `export audit`.
type SnapshotAudit struct {
	BaselineGeneratedAt  string             `json:"baseline_generated_at"`
	CandidateGeneratedAt string             `json:"candidate_generated_at"`
	Since                string             `json:"since,omitempty"`
	BaselineStories      int                `json:"baseline_stories"`
	CandidateStories     int                `json:"candidate_stories"`
	Counts               map[string]int     `json:"counts"`
	EvidenceTransitions  map[string]int     `json:"evidence_transitions"`
	Changes              []StoryAuditChange `json:"changes"`
	ClusterChanges       []ClusterChange    `json:"cluster_changes"`
	Removed              []AuditStoryState  `json:"removed"`
	Added                []AuditStoryState  `json:"added"`
	PagesChecked         int                `json:"pages_checked"`
	PageMismatches       []PageMismatch     `json:"page_mismatches"`
	URLChecks            []AuditURLCheck    `json:"url_checks,omitempty"`
	// Review and Unverified (issue #344): the measurement and the
	// candidate stories still labelled unverified, to review for false
	// rumor labels.
	Review     AuditReview       `json:"review"`
	Unverified []AuditStoryState `json:"unverified"`
	// Truncated is set when Limit cut a listed section.
	Truncated bool `json:"truncated,omitempty"`
}

// StoryEvidenceState is the stable evidence string of a snapshot story:
// evidenceLevelCSS when valid, else the decoded level.
func StoryEvidenceState(s SnapshotStory) string {
	if l, ok := ParseEvidenceLevel(s.EvidenceLevelCSS); ok {
		return l.String()
	}
	return s.EvidenceLevel.String()
}

// AuditSnapshots compares a baseline snapshot (the deployed one) with a
// candidate (the recomputed export). It is pure and deterministic.
func AuditSnapshots(baseline, candidate Snapshot, opts SnapshotAuditOptions) SnapshotAudit {
	a := SnapshotAudit{
		BaselineGeneratedAt:  baseline.GeneratedAt,
		CandidateGeneratedAt: candidate.GeneratedAt,
		BaselineStories:      len(baseline.Stories),
		CandidateStories:     len(candidate.Stories),
		Counts:               map[string]int{},
		EvidenceTransitions:  map[string]int{},
		Changes:              []StoryAuditChange{},
		ClusterChanges:       []ClusterChange{},
		Removed:              []AuditStoryState{},
		Added:                []AuditStoryState{},
		PageMismatches:       []PageMismatch{},
		Unverified:           []AuditStoryState{},
	}
	if !opts.Since.IsZero() {
		a.Since = opts.Since.UTC().Format(time.RFC3339)
	}
	old, cur := baseline.Stories, candidate.Stories
	oldByURL, curByURL := storiesByURL(old), storiesByURL(cur)
	inWindow := func(s SnapshotStory) bool { return storyInWindow(s, opts.Since) }

	// Baseline story -> candidate stories sharing an article, and back.
	fwd := make([][]int, len(old))
	for i, s := range old {
		fwd[i] = overlapping(storyURLs(s), curByURL)
	}
	back := make([][]int, len(cur))
	for j, s := range cur {
		back[j] = overlapping(storyURLs(s), oldByURL)
	}

	for i, s := range old {
		matches := fwd[i]
		window := inWindow(s)
		for _, j := range matches {
			window = window || inWindow(cur[j])
		}
		if !window {
			continue
		}
		switch {
		case len(matches) == 0:
			a.Removed = append(a.Removed, auditState(s))
			a.Counts[AuditRemoved]++
		case len(matches) > 1:
			after := make([]string, 0, len(matches))
			for _, j := range matches {
				after = append(after, cur[j].ID)
			}
			a.ClusterChanges = append(a.ClusterChanges, ClusterChange{
				Kind: AuditSplit, Before: []string{s.ID}, After: after, Title: s.Title, URLs: publisherURLs(s),
			})
			a.Counts[AuditSplit]++
		case len(back[matches[0]]) == 1:
			c := cur[matches[0]]
			ch := compareStories(s, c)
			if len(ch.Kinds) == 0 {
				a.Counts[AuditUnchanged]++
				continue
			}
			for _, k := range ch.Kinds {
				a.Counts[k]++
			}
			if ch.EvidenceBefore != ch.EvidenceAfter {
				a.EvidenceTransitions[ch.EvidenceBefore+"->"+ch.EvidenceAfter]++
				switch {
				case ch.EvidenceBefore == EvidenceUnverified.String():
					a.Review.RumorLabelsRemoved++
				case ch.EvidenceAfter == EvidenceUnverified.String():
					a.Review.RumorLabelsAdded++
				}
			}
			a.Review.TeamLinksRemoved += len(ch.TeamsRemoved)
			a.Review.TeamLinksAdded += len(ch.TeamsAdded)
			a.Changes = append(a.Changes, ch)
		}
	}
	for j, s := range cur {
		matches := back[j]
		window := inWindow(s)
		for _, i := range matches {
			window = window || inWindow(old[i])
		}
		if !window {
			continue
		}
		switch {
		case len(matches) == 0:
			a.Added = append(a.Added, auditState(s))
			a.Counts[AuditAdded]++
		case len(matches) > 1:
			before := make([]string, 0, len(matches))
			for _, i := range matches {
				before = append(before, old[i].ID)
			}
			a.ClusterChanges = append(a.ClusterChanges, ClusterChange{
				Kind: AuditMerge, Before: before, After: []string{s.ID}, Title: s.Title, URLs: publisherURLs(s),
			})
			a.Counts[AuditMerge]++
		}
	}
	for _, s := range old {
		if inWindow(s) && StoryEvidenceState(s) == EvidenceUnverified.String() {
			a.Review.RumorLabelsBefore++
		}
	}
	for _, s := range cur {
		if inWindow(s) && StoryEvidenceState(s) == EvidenceUnverified.String() {
			a.Review.RumorLabelsAfter++
			a.Unverified = append(a.Unverified, auditState(s))
		}
	}
	a.Review.Merges, a.Review.Splits = a.Counts[AuditMerge], a.Counts[AuditSplit]
	if opts.Pages != nil {
		a.PageMismatches, a.PagesChecked = checkPages(cur, opts.Pages, inWindow)
	}
	for _, u := range opts.CheckURLs {
		chk := AuditURLCheck{URL: u}
		if i, ok := oldByURL[CanonicalURL(u)]; ok && len(i) > 0 {
			st := auditState(old[i[0]])
			chk.Before = &st
		}
		if j, ok := curByURL[CanonicalURL(u)]; ok && len(j) > 0 {
			st := auditState(cur[j[0]])
			chk.After = &st
		}
		a.URLChecks = append(a.URLChecks, chk)
	}
	if opts.Limit > 0 {
		a.Changes, a.Truncated = limitList(a.Changes, opts.Limit, a.Truncated)
		a.ClusterChanges, a.Truncated = limitList(a.ClusterChanges, opts.Limit, a.Truncated)
		a.Removed, a.Truncated = limitList(a.Removed, opts.Limit, a.Truncated)
		a.Added, a.Truncated = limitList(a.Added, opts.Limit, a.Truncated)
		a.Unverified, a.Truncated = limitList(a.Unverified, opts.Limit, a.Truncated)
	}
	return a
}

// limitList keeps the first n entries of a listed section.
func limitList[T any](in []T, n int, truncated bool) ([]T, bool) {
	if len(in) <= n {
		return in, truncated
	}
	return in[:n], true
}

func compareStories(before, after SnapshotStory) StoryAuditChange {
	tb, ta := sortedSet(before.Teams), sortedSet(after.Teams)
	ch := StoryAuditChange{
		Title:          after.Title,
		StoryIDBefore:  before.ID,
		StoryIDAfter:   after.ID,
		SourceIDs:      storySources(after),
		URLs:           publisherURLs(after),
		EvidenceBefore: StoryEvidenceState(before),
		EvidenceAfter:  StoryEvidenceState(after),
		TeamsBefore:    tb,
		TeamsAfter:     ta,
		TeamsRemoved:   setMinus(tb, ta),
		TeamsAdded:     setMinus(ta, tb),
		ScoreBefore:    before.Score,
		ScoreAfter:     after.Score,
		ClaimsBefore:   storyClaims(before),
		ClaimsAfter:    storyClaims(after),
		ReasonsAfter:   sortedSet(after.EvidenceReasons),
		ReportsAfter:   after.EvidenceReports,
		OriginsAfter:   after.EvidenceOrigins,
	}
	if ch.EvidenceBefore != ch.EvidenceAfter {
		ch.Kinds = append(ch.Kinds, AuditEvidenceChanged)
	}
	if len(ch.TeamsRemoved)+len(ch.TeamsAdded) > 0 {
		ch.Kinds = append(ch.Kinds, AuditTeamsChanged)
	}
	return ch
}

// checkPages compares each candidate homepage story with the story page
// sharing its articles: same teams (so the team listings agree) and same
// evidence state.
func checkPages(stories []SnapshotStory, pages []StoryPageView, inWindow func(SnapshotStory) bool) ([]PageMismatch, int) {
	byURL := map[string][]int{}
	for i, p := range pages {
		for _, u := range p.URLs {
			k := CanonicalURL(u)
			byURL[k] = append(byURL[k], i)
		}
	}
	out := []PageMismatch{}
	checked := 0
	for _, s := range stories {
		if !inWindow(s) {
			continue
		}
		checked++
		matches := overlapping(storyURLs(s), byURL)
		if len(matches) != 1 {
			paths := make([]string, 0, len(matches))
			for _, i := range matches {
				paths = append(paths, pages[i].Path)
			}
			out = append(out, PageMismatch{StoryID: s.ID, Field: "page",
				Homepage: s.Title, Page: strings.Join(paths, ",")})
			continue
		}
		p := pages[matches[0]]
		ht, pt := strings.Join(sortedSet(s.Teams), ","), strings.Join(sortedSet(p.Teams), ",")
		if ht != pt {
			out = append(out, PageMismatch{StoryID: s.ID, Path: p.Path, Field: "teams", Homepage: ht, Page: pt})
		}
		pe := "unknown"
		if l, ok := ParseEvidenceLevel(p.Evidence); ok {
			pe = l.String()
		}
		if he := StoryEvidenceState(s); he != pe {
			out = append(out, PageMismatch{StoryID: s.ID, Path: p.Path, Field: "evidence", Homepage: he, Page: pe})
		}
	}
	return out, checked
}

func auditState(s SnapshotStory) AuditStoryState {
	return AuditStoryState{StoryID: s.ID, Title: s.Title, Evidence: StoryEvidenceState(s), Teams: sortedSet(s.Teams),
		Score: s.Score, Reasons: sortedSet(s.EvidenceReasons), Claims: storyClaims(s),
		Reports: s.EvidenceReports, Origins: s.EvidenceOrigins, SourceIDs: storySources(s), URLs: publisherURLs(s)}
}

// storyClaims renders a story's claims as sorted "claim=state" strings.
func storyClaims(s SnapshotStory) []string {
	var out []string
	for _, c := range s.EvidenceClaims {
		out = append(out, c.Claim+"="+c.State.String())
	}
	return sortedSet(out)
}

func storyInWindow(s SnapshotStory, since time.Time) bool {
	if since.IsZero() {
		return true
	}
	t, err := time.Parse(time.RFC3339, s.LastPublishedAt)
	if err != nil {
		return true
	}
	return !t.Before(since)
}

// publisherURLs are the story's article URLs as published, for reports.
func publisherURLs(s SnapshotStory) []string {
	var out []string
	for _, p := range s.Publishers {
		out = append(out, p.URL)
	}
	return sortedSet(out)
}

// storyURLs are the canonical article URLs that identify a story across
// exports (tracking parameters, host case and "www." never matter).
func storyURLs(s SnapshotStory) []string {
	var out []string
	for _, p := range s.Publishers {
		if u := CanonicalURL(p.URL); u != "" {
			out = append(out, u)
		}
	}
	return sortedSet(out)
}

func storySources(s SnapshotStory) []string {
	var out []string
	for _, p := range s.Publishers {
		out = append(out, p.ID)
	}
	return sortedSet(out)
}

func storiesByURL(stories []SnapshotStory) map[string][]int {
	m := map[string][]int{}
	for i, s := range stories {
		for _, u := range storyURLs(s) {
			m[u] = append(m[u], i)
		}
	}
	return m
}

// overlapping returns the sorted, distinct indexes sharing any URL.
func overlapping(urls []string, index map[string][]int) []int {
	seen := map[int]bool{}
	var out []int
	for _, u := range urls {
		for _, i := range index[u] {
			if !seen[i] {
				seen[i] = true
				out = append(out, i)
			}
		}
	}
	sort.Ints(out)
	return out
}

func sortedSet(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func setMinus(a, b []string) []string {
	drop := map[string]bool{}
	for _, s := range b {
		drop[s] = true
	}
	var out []string
	for _, s := range a {
		if !drop[s] {
			out = append(out, s)
		}
	}
	return out
}
