package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Routine content window diagnostics and timestamp audit/repair (issue #427).
// Nothing here runs on a routine read path: the window query itself lives in
// membership.go, and these are the explicit maintenance operations an operator
// runs to explain an empty working set or to repair legacy timestamp formats.

// ReportStoryWindowDB reports the visible stored rows against a time-bounded
// scope. InWindow counts rows published inside the inclusive bounds, Expired
// the rows published before From (a story group with a member inside the
// window is counted here and in Groups), Future the rows published after
// Until, and Undated the rows with no usable publication time (a subset of
// Expired). It is a diagnostic full pass over the visible rows, never a
// routine read.
func ReportStoryWindowDB(ctx context.Context, db *sql.DB, scope domain.StoryScope) (domain.StoryWindowReport, error) {
	rep := domain.StoryWindowReport{From: scope.From, Until: scope.Until}
	where, args := windowReportWhere(scope)
	var inWindow, expired, future, undated sql.NullInt64
	now := domain.FormatStoredTimestamp(scope.Until)
	if scope.Until.IsZero() {
		now = ""
	}
	from := domain.FormatStoredTimestamp(scope.From)
	// #nosec G202: the WHERE clause is built from constants and placeholders
	err := db.QueryRowContext(ctx, `SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN published_at >= ? AND (? = '' OR published_at <= ?) THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN published_at < ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN ? <> '' AND published_at > ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN COALESCE(published_at, '') = '' OR published_at = '0001-01-01T00:00:00Z' THEN 1 ELSE 0 END), 0)
		FROM stories WHERE `+where, append([]any{from, now, now, from, now, now}, args...)...).
		Scan(&rep.Stored, &inWindow, &expired, &future, &undated)
	if err != nil {
		return rep, fmt.Errorf("report story window: %w", err)
	}
	rep.InWindow, rep.Expired, rep.Future, rep.Undated = int(inWindow.Int64), int(expired.Int64), int(future.Int64), int(undated.Int64)
	if scope.From.IsZero() {
		rep.InWindow = rep.Stored
	}
	if !scope.From.IsZero() {
		groups, err := countWindowGroupsDB(ctx, db, scope)
		if err != nil {
			return rep, err
		}
		rep.Groups = groups
	}
	return rep, nil
}

// windowReportWhere is the visible rows of a scope: competition scope only,
// since the window columns are aggregated in the same query.
func windowReportWhere(scope domain.StoryScope) (string, []any) {
	where := visibleStoriesWhere
	var args []any
	if !scope.IsGlobal() {
		where += ` AND ` + scopedCompetitionPredicate(len(scope.Competitions))
		args = append(args, scopedCompetitionArgs(scope.Competitions)...)
	}
	return where, args
}

func countWindowGroupsDB(ctx context.Context, db *sql.DB, scope domain.StoryScope) (int, error) {
	where, args := windowReportWhere(scope)
	where += ` AND stories.dedupe_key = '' AND stories.published_at < ?`
	args = append(args, domain.FormatStoredTimestamp(scope.From))
	where += ` AND EXISTS (
		SELECT 1 FROM story_articles sa
		JOIN articles a ON a.article_id = sa.article_id
		WHERE sa.story_id = stories.story_id AND a.published_at >= ?`
	args = append(args, domain.FormatStoredTimestamp(scope.From))
	if !scope.Until.IsZero() {
		where += ` AND a.published_at <= ?`
		args = append(args, domain.FormatStoredTimestamp(scope.Until))
	}
	where += `)`
	var n int
	// #nosec G202: the WHERE clause is built from constants and placeholders
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM stories WHERE `+where, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("count window groups: %w", err)
	}
	return n, nil
}

// Timestamp issues reported by AuditStoryTimestampsDB.
const (
	// TimestampNonCanonical is a parseable timestamp stored in another form
	// (e.g. a UTC offset or a zone-less SQL date); repair canonicalizes it
	// without changing the instant.
	TimestampNonCanonical = "non_canonical"
	// TimestampUnparseable is a timestamp no known format can read; repair
	// leaves it untouched.
	TimestampUnparseable = "unparseable"
	// TimestampMissing is the zero instant the repository writes for an
	// undated entry; repair leaves it untouched.
	TimestampMissing = "missing"
	// TimestampFuture is a timestamp beyond the publication clock skew of
	// the audit's as-of; repair canonicalizes the form but never clamps it.
	TimestampFuture = "future"
)

// TimestampAnomaly is one stored story timestamp the audit reports.
type TimestampAnomaly struct {
	StoryID   string `json:"storyId"`
	StoryKey  string `json:"storyKey"`
	Stored    string `json:"stored"`
	Canonical string `json:"canonical,omitempty"`
	Issue     string `json:"issue"`
	// Source is the source of the story's earliest stored article: the
	// per-source timestamp anomaly diagnostic (issue #446). It is best
	// effort — empty on a database whose article links predate the
	// story_articles mapping — and never changes what is reported.
	Source string `json:"source,omitempty"`
}

// Repairable reports whether repair can rewrite the row without changing the
// instant it denotes: a parseable, non-missing value stored in another form.
func (a TimestampAnomaly) Repairable() bool {
	return a.Canonical != "" && a.Stored != a.Canonical && a.Issue != TimestampUnparseable && a.Issue != TimestampMissing
}

// TimestampAudit is the read-only result of auditing the stored publication
// timestamps. The scan reads the covering (published_at, story_id) index, not
// story_data; the story key is fetched only for a reported row.
type TimestampAudit struct {
	Scanned   int                `json:"scanned"`
	Canonical int                `json:"canonical"`
	Limit     int                `json:"limit"`
	Truncated bool               `json:"truncated"`
	Anomalies []TimestampAnomaly `json:"anomalies"`
}

// TimestampAuditLimit bounds the reported anomalies of one audit.
const TimestampAuditLimit = 500

// AuditStoryTimestampsDB reports the stored stories whose published_at is not
// the canonical UTC form, cannot be parsed, has no date, or sits beyond the
// publication skew of asOf. It never writes.
func AuditStoryTimestampsDB(ctx context.Context, db *sql.DB, asOf time.Time) (TimestampAudit, error) {
	audit := TimestampAudit{Limit: TimestampAuditLimit}
	rows, err := db.QueryContext(ctx, `SELECT story_id, published_at FROM stories ORDER BY story_id`)
	if err != nil {
		return audit, fmt.Errorf("audit timestamps: %w", err)
	}
	var pending []TimestampAnomaly
	for rows.Next() {
		var id, stored string
		if err := rows.Scan(&id, &stored); err != nil {
			_ = rows.Close()
			return audit, fmt.Errorf("scan timestamp: %w", err)
		}
		audit.Scanned++
		anomaly, ok := classifyStoredTimestamp(id, stored, asOf)
		if !ok {
			audit.Canonical++
			continue
		}
		pending = append(pending, anomaly)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return audit, fmt.Errorf("iterate timestamps: %w", err)
	}
	if len(pending) > audit.Limit {
		pending = pending[:audit.Limit]
		audit.Truncated = true
	}
	for i := range pending {
		if err := db.QueryRowContext(ctx, `SELECT story_key FROM stories WHERE story_id = ?`, pending[i].StoryID).
			Scan(&pending[i].StoryKey); err != nil {
			return audit, fmt.Errorf("read story key %s: %w", pending[i].StoryID, err)
		}
		// Issue #446: per-source diagnostics. Best effort: a database
		// without the article link schema keeps an empty Source.
		_ = db.QueryRowContext(ctx,
			`SELECT a.source_id FROM story_articles sa JOIN articles a ON a.article_id = sa.article_id
			 WHERE sa.story_id = ? ORDER BY a.published_at ASC, a.article_id ASC LIMIT 1`,
			pending[i].StoryID).Scan(&pending[i].Source)
	}
	audit.Anomalies = pending
	return audit, nil
}

// classifyStoredTimestamp reports why a stored timestamp needs attention.
// ok is false for the canonical form of a valid, past instant.
func classifyStoredTimestamp(storyID, stored string, asOf time.Time) (TimestampAnomaly, bool) {
	if strings.TrimSpace(stored) == "" {
		return TimestampAnomaly{StoryID: storyID, Stored: stored, Issue: TimestampMissing}, true
	}
	t, ok := domain.ParseStoredTimestamp(stored)
	if !ok {
		return TimestampAnomaly{StoryID: storyID, Stored: stored, Issue: TimestampUnparseable}, true
	}
	canonical := domain.FormatStoredTimestamp(t)
	anomaly := TimestampAnomaly{StoryID: storyID, Stored: stored, Canonical: canonical}
	switch {
	case t.IsZero():
		anomaly.Issue = TimestampMissing
	case !asOf.IsZero() && t.After(asOf.Add(domain.PublicationSkew)):
		anomaly.Issue = TimestampFuture
	case canonical != stored:
		anomaly.Issue = TimestampNonCanonical
	default:
		return TimestampAnomaly{}, false
	}
	return anomaly, true
}

// TimestampRepair is the result of repairing the audited timestamps.
type TimestampRepair struct {
	Audit    TimestampAudit `json:"audit"`
	Repaired int            `json:"repaired"`
	// Skipped lists the reported rows repair cannot safely rewrite (an
	// unparseable or missing timestamp) or did not rewrite because the row
	// changed since the audit.
	Skipped []TimestampAnomaly `json:"skipped,omitempty"`
	DryRun  bool               `json:"dryRun"`
}

// RepairStoryTimestampsDB rewrites the audited non-canonical timestamps into
// the canonical UTC form without changing the instant they denote, and
// without touching story_id, story_key or any other column. Unparseable and
// missing values are reported, never guessed; future values keep their
// instant (they are withheld by the window, not clamped). Each write is
// guarded by the value the audit read, so a concurrent change is never
// overwritten. With dryRun the plan is reported and nothing is written.
//
// The audit reports at most TimestampAuditLimit anomalies, so rerun the repair
// until it reports none on a database with a large legacy backlog.
func RepairStoryTimestampsDB(ctx context.Context, db *sql.DB, asOf time.Time, dryRun bool) (TimestampRepair, error) {
	audit, err := AuditStoryTimestampsDB(ctx, db, asOf)
	if err != nil {
		return TimestampRepair{}, err
	}
	repair := TimestampRepair{Audit: audit, DryRun: dryRun}
	for _, a := range audit.Anomalies {
		if !a.Repairable() {
			repair.Skipped = append(repair.Skipped, a)
			continue
		}
		if dryRun {
			repair.Repaired++
			continue
		}
		res, err := db.ExecContext(ctx,
			`UPDATE stories SET published_at = ? WHERE story_id = ? AND published_at = ?`,
			a.Canonical, a.StoryID, a.Stored)
		if err != nil {
			return repair, fmt.Errorf("repair timestamp %s: %w", a.StoryID, err)
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			repair.Skipped = append(repair.Skipped, a)
			continue
		}
		repair.Repaired++
	}
	return repair, nil
}

var _ domain.StoryWindowReporter = (*Repository)(nil)

// ReportStoryWindow implements domain.StoryWindowReporter.
func (r *Repository) ReportStoryWindow(ctx context.Context, scope domain.StoryScope) (domain.StoryWindowReport, error) {
	return ReportStoryWindowDB(ctx, r.db, scope)
}
