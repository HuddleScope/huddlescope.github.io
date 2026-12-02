package cli

import (
	"encoding/json"
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// NewIngestSourcesCommand creates `ingest sources` (issue #27 / HS-027): the
// per-source quality diagnostics from the shared database.
func NewIngestSourcesCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sources",
		Short: "Show per-source feed quality diagnostics from the shared database",
		Long: `Show each configured source's feed quality (issue #27): diagnosis,
failure rate over the recent window, consecutive failures and 304 responses,
malformed entries, last success, last new item, and any active backoff.

Diagnoses keep source outages apart from lack of news:
  healthy      reachable and recently publishing
  quiet        reachable, but no new items for longer than health.quiet_after
  filtered     like quiet, for a gated (mixed-sport) feed whose latest fetch
               was entirely withheld by the NFL relevance gate (not a failure)
  unchanged    repeated 304 Not Modified answers
  degraded     reachable, but the last fetch had malformed entries
  outage       the latest attempt failed
  backing_off  failing repeatedly; skipped until the backoff expires
  disabled     disabled in conf/sources.yaml
  unknown      never attempted

The reason column is the code of the latest failure (issue #329), e.g.
rate_limited, forbidden, auth_required, payment_required, bot_challenge,
invalid_url, retired, unavailable, timeout: it tells a rate limit, an
invalid URL and an explicit access denial apart. It is empty after a
success, so a quiet feed shows diagnosis "quiet" and no reason.

Like 'ingest status', this reads the shared database: the memory backend is
rejected and any database error exits non-zero without a verdict.

To reproduce one source's access problem, use 'ingest sources check'.`,
		Annotations: map[string]string{
			"commandType": "ingest_sources",
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			output, _ := cmd.Flags().GetString("output")
			return runIngestSources(cmd, d, output)
		},
	}
	cmd.Flags().String("output", "text", "Output format (text/json)")
	cmd.AddCommand(NewIngestSourcesCheckCommand(d))
	return cmd
}

// sourceDiagnosticsJSON is the stable JSON row of `ingest sources`.
type sourceDiagnosticsJSON struct {
	SourceID               string  `json:"source_id"`
	Enabled                bool    `json:"enabled"`
	Diagnosis              string  `json:"diagnosis"`
	FailureRate            float64 `json:"failure_rate"`
	Attempts               int     `json:"attempts"`
	ConsecutiveFailures    int     `json:"consecutive_failures"`
	ConsecutiveNotModified int     `json:"consecutive_not_modified"`
	MalformedLast          int     `json:"malformed_last"`
	MalformedTotal         int     `json:"malformed_total"`
	LastHTTPStatus         int     `json:"last_http_status"`
	LastAttemptAt          *string `json:"last_attempt_at"`
	LastSuccessAt          *string `json:"last_success_at"`
	LastNewItemsAt         *string `json:"last_new_items_at"`
	BackoffUntil           *string `json:"backoff_until"`
	LastError              string  `json:"last_error,omitempty"`
	// Reason is the latest failure's reason code (issue #329).
	Reason string `json:"reason,omitempty"`
	// NFLGate holds the latest gate counters of a gated source (#178).
	NFLGate *domain.RelevanceCounts `json:"nfl_gate,omitempty"`
}

func runIngestSources(cmd *cobra.Command, d *Deps, output string) error {
	repo, cfg, err := openIngestRuns(cmd, d)
	if err != nil {
		return err
	}
	defer func() { _ = repo.Close() }() //nolint:errcheck

	store, ok := repo.(domain.SourceHealthStore)
	if !ok {
		return fmt.Errorf("storage backend %q does not record feed quality", cfg.StorageBackend)
	}
	states, err := store.LoadSourceHealth(cmd.Context())
	if err != nil {
		return fmt.Errorf("load feed quality: %w", err)
	}
	now, err := cfg.EffectiveNow(d.Now())
	if err != nil {
		return fmt.Errorf("resolve effective clock: %w", err)
	}

	rows := make([]sourceDiagnosticsJSON, 0, len(cfg.Sources))
	for _, src := range cfg.SourceRegistry().All() {
		row := sourceDiagnosticsJSON{SourceID: src.ID, Enabled: src.Enabled}
		var state *domain.SourceHealthState
		if st, ok := states[src.ID]; ok {
			state = &st
			row.FailureRate = float64(int(st.FailureRate()*1000+0.5)) / 1000
			row.Attempts = st.Attempts()
			row.ConsecutiveFailures = st.ConsecutiveFailures
			row.ConsecutiveNotModified = st.ConsecutiveNotModified
			row.MalformedLast = st.MalformedLast
			row.MalformedTotal = st.MalformedTotal
			row.LastHTTPStatus = st.LastHTTPStatus
			row.LastAttemptAt = rfc3339(st.LastAttemptAt)
			row.LastSuccessAt = rfc3339(st.LastSuccessAt)
			row.LastNewItemsAt = rfc3339(st.LastNewItemsAt)
			row.BackoffUntil = rfc3339(st.BackoffUntil)
			row.LastError = st.LastError
			row.Reason = string(st.LastReason)
			row.NFLGate = st.LastGate
		}
		row.Diagnosis = string(domain.DiagnoseSource(src.Enabled, state, cfg.HealthPolicyFor(src.ID), now))
		rows = append(rows, row)
	}

	if output == "json" {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		if err := enc.Encode(map[string]any{"sources": rows}); err != nil {
			return fmt.Errorf("encode sources: %w", err)
		}
		return nil
	}

	tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "SOURCE\tDIAGNOSIS\tREASON\tFAIL RATE\tFAILS\t304s\tMALFORMED\tLAST SUCCESS\tLAST NEW ITEM\tBACKOFF UNTIL")
	for _, r := range rows {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%.0f%% (%d)\t%d\t%d\t%d\t%s\t%s\t%s\n",
			r.SourceID, r.Diagnosis, orDash(nonEmpty(r.Reason)), r.FailureRate*100, r.Attempts, r.ConsecutiveFailures,
			r.ConsecutiveNotModified, r.MalformedLast, orDash(r.LastSuccessAt), orDash(r.LastNewItemsAt), orDash(r.BackoffUntil))
	}
	return tw.Flush()
}

func rfc3339(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format(time.RFC3339)
	return &s
}

func orDash(s *string) string {
	if s == nil {
		return "-"
	}
	return *s
}
