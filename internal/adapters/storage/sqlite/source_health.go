package sqlite

import (
	"context"
	"fmt"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/sqlbusy"
)

// Issue #27 (HS-027): the ingest-run repository also persists the per-source
// quality state (domain.SourceHealthStore) in the same database.

var _ domain.SourceHealthStore = (*IngestRunRepository)(nil)

const sourceHealthColumns = `source_id, last_run_id, last_attempt_at, last_success_at, last_new_items_at,
	consecutive_failures, consecutive_not_modified, recent_outcomes, malformed_last, malformed_total,
	last_http_status, last_error, backoff_until,
	gate_ruleset_version, gate_classified, gate_accepted, gate_rejected, gate_ambiguous, last_reason,
	logo_url, logo_provenance, logo_width, logo_height, logo_observed_at`

// LoadSourceHealth implements domain.SourceHealthStore.
func (r *IngestRunRepository) LoadSourceHealth(ctx context.Context) (map[string]domain.SourceHealthState, error) {
	return LoadSourceHealthDB(ctx, r.db)
}

// LoadSourceHealthDB reads the persisted source-health rows over any query
// surface (*sql.DB or the working-set loader's read transaction, issue #451).
func LoadSourceHealthDB(ctx context.Context, q storyQuerier) (map[string]domain.SourceHealthState, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+sourceHealthColumns+` FROM source_health`)
	if err != nil {
		return nil, fmt.Errorf("load source health: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]domain.SourceHealthState)
	for rows.Next() {
		var (
			st                               domain.SourceHealthState
			attempt, success, newItems, back string
			gate                             domain.RelevanceCounts
			reason                           string
			logo                             domain.PublisherLogo
			logoObserved                     string
		)
		if err := rows.Scan(&st.SourceID, &st.LastRunID, &attempt, &success, &newItems,
			&st.ConsecutiveFailures, &st.ConsecutiveNotModified, &st.Recent, &st.MalformedLast, &st.MalformedTotal,
			&st.LastHTTPStatus, &st.LastError, &back,
			&gate.RulesetVersion, &gate.Classified, &gate.Accepted, &gate.Rejected, &gate.Ambiguous, &reason,
			&logo.URL, &logo.Provenance, &logo.Width, &logo.Height, &logoObserved); err != nil {
			return nil, fmt.Errorf("scan source health: %w", err)
		}
		// Zero counters without a ruleset version mean "no gate" (ungated
		// source, or a row written before migration 014).
		if gate != (domain.RelevanceCounts{}) {
			st.LastGate = &gate
		}
		for _, f := range []struct {
			raw string
			dst **time.Time
		}{{attempt, &st.LastAttemptAt}, {success, &st.LastSuccessAt}, {newItems, &st.LastNewItemsAt}, {back, &st.BackoffUntil}} {
			t, err := parseOptionalTime(f.raw)
			if err != nil {
				return nil, fmt.Errorf("source health %s: %w", st.SourceID, err)
			}
			*f.dst = t
		}
		st.LastReason = domain.FeedReason(reason)
		if st.Logo, err = scanLogo(logo, logoObserved); err != nil {
			return nil, fmt.Errorf("source health %s: %w", st.SourceID, err)
		}
		out[st.SourceID] = st
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate source health: %w", err)
	}
	return out, nil
}

// SaveSourceHealth implements domain.SourceHealthStore (upsert by source_id,
// in one transaction). Transient lock errors retry the whole save with
// backoff (issue #651): INSERT OR REPLACE makes the replay idempotent, and
// the ingest pipeline treats a health-persistence failure as a warning, so a
// persistent lock must not turn into an endless stall.
func (r *IngestRunRepository) SaveSourceHealth(ctx context.Context, states []domain.SourceHealthState) error {
	return sqlbusy.Do(func() error {
		return r.saveSourceHealthOnce(ctx, states)
	})
}

func (r *IngestRunRepository) saveSourceHealthOnce(ctx context.Context, states []domain.SourceHealthState) error {
	ctx, cancel := opCtx(ctx)
	defer cancel()

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("save source health: %w", err)
	}
	now := formatTime(time.Now())
	for _, st := range states {
		if st.SourceID == "" {
			continue
		}
		var gate domain.RelevanceCounts
		if st.LastGate != nil {
			gate = *st.LastGate
		}
		logoURL, logoProv, logoW, logoH, logoAt := logoColumns(st.Logo)
		_, err := tx.ExecContext(ctx, `
			INSERT OR REPLACE INTO source_health (`+sourceHealthColumns+`, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			st.SourceID, st.LastRunID, formatOptionalTime(st.LastAttemptAt), formatOptionalTime(st.LastSuccessAt),
			formatOptionalTime(st.LastNewItemsAt), st.ConsecutiveFailures, st.ConsecutiveNotModified, st.Recent,
			st.MalformedLast, st.MalformedTotal, st.LastHTTPStatus, st.LastError, formatOptionalTime(st.BackoffUntil),
			gate.RulesetVersion, gate.Classified, gate.Accepted, gate.Rejected, gate.Ambiguous, string(st.LastReason),
			logoURL, string(logoProv), logoW, logoH, logoAt, now)
		if err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("save source health %s: %w", st.SourceID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit source health: %w", err)
	}
	return nil
}

func formatOptionalTime(t *time.Time) string {
	if t == nil {
		return ""
	}
	return formatTime(*t)
}

func parseOptionalTime(s string) (*time.Time, error) {
	if s == "" {
		return nil, nil
	}
	t, err := parseTime(s)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// logoColumns flattens a logo into its bounded columns (issue #407). A
// logo that is not a safe https reference with a known provenance is stored
// as no logo, so only bounded, validated metadata reaches the database.
func logoColumns(l *domain.PublisherLogo) (string, domain.LogoProvenance, int, int, string) {
	if l == nil || !l.Provenance.Valid() {
		return "", "", 0, 0, ""
	}
	u, err := domain.NormalizeImageURL(l.URL, "")
	if err != nil {
		return "", "", 0, 0, ""
	}
	w, h := l.Width, l.Height
	if w < 0 || w > domain.MaxImageDimension {
		w = 0
	}
	if h < 0 || h > domain.MaxImageDimension {
		h = 0
	}
	at := ""
	if !l.ObservedAt.IsZero() {
		at = formatTime(l.ObservedAt)
	}
	return u, l.Provenance, w, h, at
}

// scanLogo rebuilds the logo from its columns; an empty URL is no logo.
func scanLogo(l domain.PublisherLogo, observed string) (*domain.PublisherLogo, error) {
	if l.URL == "" {
		return nil, nil
	}
	t, err := parseOptionalTime(observed)
	if err != nil {
		return nil, fmt.Errorf("logo observed_at: %w", err)
	}
	if t != nil {
		l.ObservedAt = *t
	}
	return &l, nil
}
