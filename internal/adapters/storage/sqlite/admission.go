package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// visibleStoriesWhere is the predicate every public read of the stories table
// applies (issue #337): a story is hidden when it, or its canonical URL, is
// in admission_quarantine. The URL match also hides a re-ingested copy of a
// quarantined article stored under a new story_key.
const visibleStoriesWhere = `NOT EXISTS (
	SELECT 1 FROM admission_quarantine q
	WHERE q.story_key = stories.story_key
	   OR (q.url <> '' AND q.url = COALESCE(stories.canonical_url, ''))
)`

// AdmissionStore implements domain.AdmissionStore over a *sql.DB (sqlite
// file or Turso/libSQL). The caller owns the handle and its migrations.
type AdmissionStore struct {
	db    *sql.DB
	owned bool
}

// NewAdmissionStoreFromDB wraps an existing, migrated handle. Close does not
// close it.
func NewAdmissionStoreFromDB(db *sql.DB) *AdmissionStore {
	return &AdmissionStore{db: db}
}

// NewOwnedAdmissionStore wraps a handle the store closes on Close.
func NewOwnedAdmissionStore(db *sql.DB) *AdmissionStore {
	return &AdmissionStore{db: db, owned: true}
}

// Close closes the handle when the store owns it.
func (s *AdmissionStore) Close() error {
	if s.owned {
		return s.db.Close()
	}
	return nil
}

// ListStoredRecords implements domain.AdmissionStore.
func (s *AdmissionStore) ListStoredRecords(ctx context.Context) ([]domain.StoredRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT stories.story_key, stories.story_data, stories.display_title,
		COALESCE(stories.canonical_url, ''), CASE WHEN `+visibleStoriesWhere+` THEN 0 ELSE 1 END
		FROM stories ORDER BY stories.story_key`)
	if err != nil {
		return nil, fmt.Errorf("list stored records: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []domain.StoredRecord
	for rows.Next() {
		var key, displayTitle, canonicalURL string
		var data []byte
		var quarantined int
		if err := rows.Scan(&key, &data, &displayTitle, &canonicalURL, &quarantined); err != nil {
			return nil, fmt.Errorf("scan stored record: %w", err)
		}
		var st domain.Story
		if err := st.UnmarshalJSON(data); err != nil {
			return nil, fmt.Errorf("unmarshal story %s: %w", key, err)
		}
		if strings.TrimSpace(st.DisplayTitle) == "" {
			st.DisplayTitle = displayTitle
		}
		url := st.URL
		if url == "" {
			url = canonicalURL
		}
		out = append(out, domain.StoredRecord{
			StoryKey:    key,
			SourceID:    st.Source,
			URL:         url,
			Title:       st.Display(),
			Summary:     st.Summary,
			Teams:       st.Teams,
			PublishedAt: st.PublishedAt,
			Admission:   st.Admission,
			Quarantined: quarantined == 1,
		})
	}
	return out, rows.Err()
}

// StoredRows implements domain.AdmissionStore.
func (s *AdmissionStore) StoredRows(ctx context.Context, storyKeys []string) ([]domain.StoredRow, error) {
	var out []domain.StoredRow
	for _, key := range storyKeys {
		var data string
		err := s.db.QueryRowContext(ctx, `SELECT story_data FROM stories WHERE story_key = ?`, key).Scan(&data)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read story %s: %w", key, err)
		}
		out = append(out, domain.StoredRow{StoryKey: key, StoryData: data})
	}
	return out, nil
}

// Quarantine implements domain.AdmissionStore: one transaction, INSERT OR
// IGNORE so a re-run never duplicates or rewrites an earlier decision.
func (s *AdmissionStore) Quarantine(ctx context.Context, entries []domain.QuarantineEntry) (int, error) {
	if len(entries) == 0 {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin quarantine: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	inserted := 0
	for _, e := range entries {
		reasons, _ := json.Marshal(nonNil(e.Reasons))
		evidence, _ := json.Marshal(nonNil(e.Evidence))
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO admission_quarantine
			(story_key, url, source_id, decision, policy, ruleset_version, reasons, evidence, run_id, quarantined_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			e.StoryKey, e.URL, e.SourceID, string(e.Decision), string(e.Policy), e.RulesetVersion,
			string(reasons), string(evidence), e.RunID, e.QuarantinedAt.UTC().Format(time.RFC3339))
		if err != nil {
			return 0, fmt.Errorf("quarantine %s: %w", e.StoryKey, err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			inserted++
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit quarantine: %w", err)
	}
	return inserted, nil
}

// RewriteTeams implements domain.AdmissionStore: one transaction; a row is
// rewritten only while its stored teams still equal Before.
func (s *AdmissionStore) RewriteTeams(ctx context.Context, rewrites []domain.TeamRewrite) (int, error) {
	if len(rewrites) == 0 {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin team rewrite: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	changed := 0
	for _, rw := range rewrites {
		var data string
		err := tx.QueryRowContext(ctx, `SELECT story_data FROM stories WHERE story_key = ?`, rw.StoryKey).Scan(&data)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("read story %s: %w", rw.StoryKey, err)
		}
		var st domain.Story
		if err := st.UnmarshalJSON([]byte(data)); err != nil {
			return 0, fmt.Errorf("unmarshal story %s: %w", rw.StoryKey, err)
		}
		current := domain.MergeTeamSlugs(nil, st.Teams)
		if !equalStringArrays(current, domain.MergeTeamSlugs(nil, rw.Before)) {
			continue // already rewritten, or changed since the plan
		}
		// MarshalJSON writes "teams" only, so a legacy "entities" key that
		// UnmarshalJSON merged into Teams is dropped with the rewrite.
		st.Teams = domain.MergeTeamSlugs(nil, rw.After)
		out, err := st.MarshalJSON()
		if err != nil {
			return 0, fmt.Errorf("marshal story %s: %w", rw.StoryKey, err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE stories SET story_data = ?, updated_at = datetime('now') WHERE story_key = ?`,
			string(out), rw.StoryKey); err != nil {
			return 0, fmt.Errorf("rewrite teams of %s: %w", rw.StoryKey, err)
		}
		changed++
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit team rewrite: %w", err)
	}
	return changed, nil
}

// ReleaseQuarantine implements domain.AdmissionStore: one transaction, only
// rows written by runID.
func (s *AdmissionStore) ReleaseQuarantine(ctx context.Context, runID string, storyKeys []string) (int, error) {
	if len(storyKeys) == 0 {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin release: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	released := 0
	for _, key := range storyKeys {
		res, err := tx.ExecContext(ctx, `DELETE FROM admission_quarantine WHERE story_key = ? AND run_id = ?`, key, runID)
		if err != nil {
			return 0, fmt.Errorf("release %s: %w", key, err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			released++
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit release: %w", err)
	}
	return released, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

var _ domain.AdmissionStore = (*AdmissionStore)(nil)
