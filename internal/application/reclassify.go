package application

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #337 (GATE-04): operator-invoked reclassification of stored records.
// See domain/reclassify.go for the per-story actions and docs/reclassify.md
// for the runbook.

// Defaults bounding one apply.
const (
	DefaultReclassifyMaxChanges = 200
	DefaultReclassifyBatchSize  = 25
)

// ErrReclassifyTooManyChanges is returned (before anything is written) when
// an apply would change more stories than the operator allowed.
var ErrReclassifyTooManyChanges = errors.New("reclassification exceeds --max-changes; nothing was written")

// URL check statuses.
const (
	URLNotStored          = "not_stored"
	URLVisible            = "visible"
	URLWillBeQuarantined  = "will_be_quarantined"
	URLQuarantined        = "quarantined"
	URLAlreadyQuarantined = "already_quarantined"
)

// ReclassifyOptions controls one reclassification run.
type ReclassifyOptions struct {
	// Apply writes the plan; false is a dry run that performs no writes.
	Apply bool
	// Sources limits the run to these source IDs (empty: every source).
	Sources []string
	// Since bounds the run to stories published within this window before
	// Now (issue #343). Zero audits every stored story. Stories without a
	// stored publication time are always audited: their age is unknown.
	Since time.Duration
	// Only limits what is written to one action, ReclassifyRetag or
	// ReclassifyQuarantine (issue #343): the other actions are still planned
	// and reported, counted as deferred, and never written. Empty writes
	// every action.
	Only string
	// CheckURLs are known-bad URLs whose status is reported explicitly.
	CheckURLs []string
	// MaxChanges bounds an apply (quarantines + team rewrites).
	MaxChanges int
	// BatchSize is the number of stories per transaction.
	BatchSize int
	RunID     string
	Now       time.Time
	// Backup persists the backup before any mutation and returns where it
	// was written. Required for an apply that changes anything.
	Backup func(ReclassifyBackup) (string, error)
	// Checkpoint runs before every batch (e.g. renewing the distributed
	// lease); an error stops the apply before that batch.
	Checkpoint func(ctx context.Context) error
}

// ImpactedGroup is a current story cluster that loses members.
type ImpactedGroup struct {
	GroupID   string   `json:"group_id"`
	Headline  string   `json:"headline"`
	Members   int      `json:"members"`
	Removed   int      `json:"removed"`
	Outcome   string   `json:"outcome"` // "removed" (empty after) or "shrunk"
	StoryKeys []string `json:"story_keys"`
}

// ImpactedTeam is a team page whose story set changes.
type ImpactedTeam struct {
	Slug    string `json:"slug"`
	Removed int    `json:"removed"`
	Added   int    `json:"added"`
}

// URLCheck is the status of one known-bad URL.
type URLCheck struct {
	URL       string   `json:"url"`
	Status    string   `json:"status"`
	StoryKeys []string `json:"story_keys,omitempty"`
}

// ApplyStats counts what an apply wrote.
type ApplyStats struct {
	Quarantined int `json:"quarantined"`
	Retagged    int `json:"retagged"`
	Batches     int `json:"batches"`
}

// ReclassifyReport is the stable JSON document of `relevance reclassify`.
type ReclassifyReport struct {
	Mode           string   `json:"mode"` // "dry-run" or "apply"
	RunID          string   `json:"run_id"`
	RulesetVersion string   `json:"ruleset_version"`
	Scope          []string `json:"scope"`
	Since          string   `json:"since,omitempty"`
	Only           string   `json:"only,omitempty"`
	// Deferred counts planned changes that --only excludes from this run.
	Deferred       map[string]int          `json:"deferred,omitempty"`
	Audited        int                     `json:"audited"`
	Counts         map[string]int          `json:"counts"`
	Items          []domain.ReclassifyItem `json:"items"`
	ImpactedGroups []ImpactedGroup         `json:"impacted_groups"`
	ImpactedTeams  []ImpactedTeam          `json:"impacted_teams"`
	URLChecks      []URLCheck              `json:"url_checks,omitempty"`
	Backup         string                  `json:"backup,omitempty"`
	Applied        *ApplyStats             `json:"applied,omitempty"`
}

// ReclassifyBackup is written before any mutation. It holds everything a
// rollback needs (the run ID, the quarantine entries, the conditional team
// rewrites) and the verbatim prior payload of every affected story.
type ReclassifyBackup struct {
	Format         string                   `json:"format"`
	RunID          string                   `json:"run_id"`
	CreatedAt      string                   `json:"created_at"`
	RulesetVersion string                   `json:"ruleset_version"`
	Quarantine     []domain.QuarantineEntry `json:"quarantine"`
	TeamRewrites   []domain.TeamRewrite     `json:"team_rewrites"`
	Rows           []domain.StoredRow       `json:"rows"`
}

// ReclassifyBackupFormat identifies the backup document.
const ReclassifyBackupFormat = "huddlescope-reclassify-backup/v1"

// Reclassify audits every stored story with the current admission gate and
// team attribution and, with opts.Apply, quarantines the stories that are no
// longer admitted and rewrites stale team associations. A dry run performs
// no writes at all.
func (a *Application) Reclassify(ctx context.Context, store domain.AdmissionStore, opts ReclassifyOptions) (ReclassifyReport, error) {
	if a.relevance == nil {
		return ReclassifyReport{}, ErrRelevanceGateUnavailable
	}
	if store == nil {
		return ReclassifyReport{}, fmt.Errorf("admission store not configured")
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = DefaultReclassifyBatchSize
	}
	if opts.MaxChanges <= 0 {
		opts.MaxChanges = DefaultReclassifyMaxChanges
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now().UTC()
	}

	records, err := store.ListStoredRecords(ctx)
	if err != nil {
		return ReclassifyReport{}, err
	}
	scoped := scopeRecords(records, opts.Sources)
	if opts.Since > 0 {
		scoped = sinceRecords(scoped, opts.Now.Add(-opts.Since))
	}

	planner := domain.ReclassifyPlanner{
		Classifier: a.relevance,
		Teams:      a.teamRegistry,
		PolicyFor:  a.policyFor,
	}
	items := planner.Plan(scoped)

	rep := ReclassifyReport{
		Mode:           "dry-run",
		RunID:          opts.RunID,
		RulesetVersion: a.relevance.Version(),
		Scope:          scopeLabel(opts.Sources),
		Audited:        len(items),
		Counts:         map[string]int{},
		Items:          []domain.ReclassifyItem{},
	}
	if opts.Apply {
		rep.Mode = "apply"
	}
	if opts.Since > 0 {
		rep.Since = opts.Now.Add(-opts.Since).UTC().Format(time.RFC3339)
	}
	switch opts.Only {
	case "", domain.ReclassifyRetag, domain.ReclassifyQuarantine:
	default:
		return rep, fmt.Errorf("unsupported --only %q (want %s or %s)", opts.Only, domain.ReclassifyRetag, domain.ReclassifyQuarantine)
	}
	rep.Only = opts.Only
	var quarantine []domain.QuarantineEntry
	var rewrites []domain.TeamRewrite
	var written []domain.ReclassifyItem
	for _, it := range items {
		rep.Counts[it.Action]++
		if it.Action == domain.ReclassifyKeep {
			continue
		}
		rep.Items = append(rep.Items, it)
		if opts.Only != "" && it.Action != opts.Only && it.Action != domain.ReclassifyAlreadyQuarantined {
			if rep.Deferred == nil {
				rep.Deferred = map[string]int{}
			}
			rep.Deferred[it.Action]++
			continue
		}
		written = append(written, it)
		switch it.Action {
		case domain.ReclassifyQuarantine:
			quarantine = append(quarantine, domain.QuarantineEntry{
				StoryKey: it.StoryKey, URL: it.URL, SourceID: it.SourceID,
				Decision: it.Decision, Policy: it.Policy, RulesetVersion: rep.RulesetVersion,
				Reasons: it.Reasons, Evidence: it.Evidence,
				RunID: opts.RunID, QuarantinedAt: opts.Now.UTC(),
			})
		case domain.ReclassifyRetag:
			rewrites = append(rewrites, domain.TeamRewrite{StoryKey: it.StoryKey, Before: it.TeamsBefore, After: it.TeamsAfter})
		}
	}
	rep.ImpactedTeams = impactedTeams(written)
	rep.ImpactedGroups, err = a.impactedGroups(quarantine)
	if err != nil {
		return rep, err
	}
	rep.URLChecks = checkURLs(records, quarantine, opts.CheckURLs, false)

	if !opts.Apply {
		return rep, nil
	}
	changes := len(quarantine) + len(rewrites)
	if changes > opts.MaxChanges {
		return rep, fmt.Errorf("%w: %d changes planned, limit %d", ErrReclassifyTooManyChanges, changes, opts.MaxChanges)
	}
	stats := &ApplyStats{}
	rep.Applied = stats
	if changes == 0 {
		return rep, nil // idempotent re-run: nothing left to do
	}
	if opts.Backup == nil {
		return rep, fmt.Errorf("apply requires a backup destination; nothing was written")
	}
	keys := make([]string, 0, changes)
	for _, q := range quarantine {
		keys = append(keys, q.StoryKey)
	}
	for _, rw := range rewrites {
		keys = append(keys, rw.StoryKey)
	}
	rows, err := store.StoredRows(ctx, keys)
	if err != nil {
		return rep, fmt.Errorf("read rows for backup: %w", err)
	}
	backupPath, err := opts.Backup(ReclassifyBackup{
		Format:         ReclassifyBackupFormat,
		RunID:          opts.RunID,
		CreatedAt:      opts.Now.UTC().Format(time.RFC3339),
		RulesetVersion: rep.RulesetVersion,
		Quarantine:     quarantine,
		TeamRewrites:   rewrites,
		Rows:           rows,
	})
	if err != nil {
		return rep, fmt.Errorf("write backup (nothing was written to the database): %w", err)
	}
	rep.Backup = backupPath

	for start := 0; start < len(quarantine); start += opts.BatchSize {
		batch := quarantine[start:min(start+opts.BatchSize, len(quarantine))]
		if err := checkpoint(ctx, opts); err != nil {
			return rep, err
		}
		n, err := store.Quarantine(ctx, batch)
		if err != nil {
			return rep, err
		}
		stats.Quarantined += n
		stats.Batches++
	}
	for start := 0; start < len(rewrites); start += opts.BatchSize {
		batch := rewrites[start:min(start+opts.BatchSize, len(rewrites))]
		if err := checkpoint(ctx, opts); err != nil {
			return rep, err
		}
		n, err := store.RewriteTeams(ctx, batch)
		if err != nil {
			return rep, err
		}
		stats.Retagged += n
		stats.Batches++
	}

	// Re-read the store so the URL checks report the persisted state.
	after, err := store.ListStoredRecords(ctx)
	if err != nil {
		return rep, fmt.Errorf("verify apply: %w", err)
	}
	rep.URLChecks = checkURLs(after, nil, opts.CheckURLs, true)
	return rep, nil
}

func checkpoint(ctx context.Context, opts ReclassifyOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if opts.Checkpoint == nil {
		return nil
	}
	return opts.Checkpoint(ctx)
}

// RollbackReport is the result of rolling back one apply.
type RollbackReport struct {
	RunID    string `json:"run_id"`
	DryRun   bool   `json:"dry_run"`
	Released int    `json:"released"`
	Restored int    `json:"restored"`
	// Planned counts what the backup would undo.
	PlannedReleases int `json:"planned_releases"`
	PlannedRestores int `json:"planned_restores"`
}

// RollbackReclassification undoes one apply from its backup: it lifts the
// quarantines that run wrote and restores the previous teams of the stories
// it retagged (only where the stored teams are still the ones it wrote).
func RollbackReclassification(ctx context.Context, store domain.AdmissionStore, backup ReclassifyBackup, dryRun bool, batchSize int) (RollbackReport, error) {
	if backup.Format != ReclassifyBackupFormat {
		return RollbackReport{}, fmt.Errorf("unsupported backup format %q (want %s)", backup.Format, ReclassifyBackupFormat)
	}
	if strings.TrimSpace(backup.RunID) == "" {
		return RollbackReport{}, fmt.Errorf("backup has no run_id")
	}
	if batchSize <= 0 {
		batchSize = DefaultReclassifyBatchSize
	}
	rep := RollbackReport{
		RunID: backup.RunID, DryRun: dryRun,
		PlannedReleases: len(backup.Quarantine), PlannedRestores: len(backup.TeamRewrites),
	}
	if dryRun {
		return rep, nil
	}
	keys := make([]string, 0, len(backup.Quarantine))
	for _, q := range backup.Quarantine {
		keys = append(keys, q.StoryKey)
	}
	for start := 0; start < len(keys); start += batchSize {
		n, err := store.ReleaseQuarantine(ctx, backup.RunID, keys[start:min(start+batchSize, len(keys))])
		if err != nil {
			return rep, err
		}
		rep.Released += n
	}
	reverse := make([]domain.TeamRewrite, 0, len(backup.TeamRewrites))
	for _, rw := range backup.TeamRewrites {
		reverse = append(reverse, domain.TeamRewrite{StoryKey: rw.StoryKey, Before: rw.After, After: rw.Before})
	}
	for start := 0; start < len(reverse); start += batchSize {
		n, err := store.RewriteTeams(ctx, reverse[start:min(start+batchSize, len(reverse))])
		if err != nil {
			return rep, err
		}
		rep.Restored += n
	}
	return rep, nil
}

// policyFor is the planner's view of the source registry: the source's
// effective policy, or strict when the source is unknown (fail closed).
func (a *Application) policyFor(sourceID string) (domain.AdmissionPolicy, bool) {
	if a.registry == nil {
		return domain.AdmissionStrict, false
	}
	src, ok := a.registry.Get(sourceID)
	if !ok {
		return domain.AdmissionStrict, false
	}
	return src.EffectiveAdmission(), true
}

// impactedGroups clusters the currently visible stories exactly as the
// export does and reports every cluster that loses members.
func (a *Application) impactedGroups(quarantine []domain.QuarantineEntry) ([]ImpactedGroup, error) {
	out := []ImpactedGroup{}
	if len(quarantine) == 0 || a.clusteringEngine == nil || a.repo == nil {
		return out, nil
	}
	removed := make(map[string]bool, len(quarantine))
	for _, q := range quarantine {
		removed[q.StoryKey] = true
	}
	stories, err := a.repo.List()
	if err != nil {
		return nil, fmt.Errorf("list stories: %w", err)
	}
	for _, g := range a.clusteringEngine.Cluster(a.storiesToArticles(withTitle(stories))) {
		var keys []string
		for _, art := range g.Articles {
			if removed[art.ID] {
				keys = append(keys, art.ID)
			}
		}
		if len(keys) == 0 {
			continue
		}
		sort.Strings(keys)
		outcome := "shrunk"
		if len(keys) == len(g.Articles) {
			outcome = "removed"
		}
		headline := g.DisplayHeadline
		if headline == "" {
			headline = g.Headline
		}
		out = append(out, ImpactedGroup{
			GroupID: g.ID, Headline: headline, Members: len(g.Articles),
			Removed: len(keys), Outcome: outcome, StoryKeys: keys,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].GroupID < out[j].GroupID })
	return out, nil
}

// impactedTeams counts, per team page, the stories leaving it (quarantined
// or no longer attributed) and joining it (newly attributed).
func impactedTeams(items []domain.ReclassifyItem) []ImpactedTeam {
	byTeam := map[string]*ImpactedTeam{}
	get := func(slug string) *ImpactedTeam {
		if t, ok := byTeam[slug]; ok {
			return t
		}
		t := &ImpactedTeam{Slug: slug}
		byTeam[slug] = t
		return t
	}
	for _, it := range items {
		switch it.Action {
		case domain.ReclassifyQuarantine:
			for _, s := range it.TeamsBefore {
				get(s).Removed++
			}
		case domain.ReclassifyRetag:
			after := toSet(it.TeamsAfter)
			before := toSet(it.TeamsBefore)
			for _, s := range it.TeamsBefore {
				if !after[s] {
					get(s).Removed++
				}
			}
			for _, s := range it.TeamsAfter {
				if !before[s] {
					get(s).Added++
				}
			}
		}
	}
	out := make([]ImpactedTeam, 0, len(byTeam))
	for _, t := range byTeam {
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

// checkURLs reports each known-bad URL: not stored, visible, already
// quarantined, or quarantined by the pending plan. After an apply (applied)
// a hidden URL is reported as quarantined.
func checkURLs(records []domain.StoredRecord, pending []domain.QuarantineEntry, urls []string, applied bool) []URLCheck {
	if len(urls) == 0 {
		return nil
	}
	willQuarantine := map[string]bool{}
	for _, q := range pending {
		willQuarantine[q.StoryKey] = true
	}
	out := make([]URLCheck, 0, len(urls))
	for _, raw := range urls {
		want := comparableURL(raw)
		chk := URLCheck{URL: strings.TrimSpace(raw), Status: URLNotStored}
		visible, planned, hidden := false, false, false
		for _, r := range records {
			if want == "" || comparableURL(r.URL) != want {
				continue
			}
			chk.StoryKeys = append(chk.StoryKeys, r.StoryKey)
			switch {
			case r.Quarantined:
				hidden = true
			case willQuarantine[r.StoryKey]:
				planned = true
			default:
				visible = true
			}
		}
		switch {
		case visible:
			chk.Status = URLVisible
		case planned:
			chk.Status = URLWillBeQuarantined
		case hidden && applied:
			chk.Status = URLQuarantined
		case hidden:
			chk.Status = URLAlreadyQuarantined
		}
		sort.Strings(chk.StoryKeys)
		out = append(out, chk)
	}
	return out
}

// comparableURL normalizes a URL for identity checks: scheme and host
// lowercased, query and fragment dropped, trailing slash trimmed.
func comparableURL(raw string) string {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return strings.TrimRight(strings.ToLower(raw), "/")
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host) + strings.TrimRight(u.Path, "/")
}

// sinceRecords keeps the records published at or after cutoff, and those
// without a stored publication time (issue #343).
func sinceRecords(records []domain.StoredRecord, cutoff time.Time) []domain.StoredRecord {
	var out []domain.StoredRecord
	for _, r := range records {
		if r.PublishedAt.IsZero() || !r.PublishedAt.Before(cutoff) {
			out = append(out, r)
		}
	}
	return out
}

func scopeRecords(records []domain.StoredRecord, sources []string) []domain.StoredRecord {
	if len(sources) == 0 {
		return records
	}
	want := toSet(sources)
	var out []domain.StoredRecord
	for _, r := range records {
		if want[r.SourceID] {
			out = append(out, r)
		}
	}
	return out
}

func scopeLabel(sources []string) []string {
	if len(sources) == 0 {
		return []string{"all"}
	}
	out := append([]string(nil), sources...)
	sort.Strings(out)
	return out
}

func toSet(ss []string) map[string]bool {
	m := make(map[string]bool, len(ss))
	for _, s := range ss {
		m[s] = true
	}
	return m
}
