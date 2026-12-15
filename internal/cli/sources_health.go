package cli

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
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
  off_season   like quiet, but every league the source covers is off-season
               (season_months in conf/leagues.yaml): expected, not an error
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

Health is also reported per league (issue #310): each league's sources are
summarized into a verdict (healthy, quiet, off_season, degraded, outage,
unknown, no_sources, or disabled for a league switched off in
conf/leagues.yaml). One league's outage never changes another league's
verdict, and disabled sources stay listed although they are not polled.
--league limits the sources and leagues shown.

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
	cmd.Flags().StringSlice("league", nil, "Show only the sources and health of these leagues or groupings (default: every league)")
	cmd.AddCommand(NewIngestSourcesCheckCommand(d))
	cmd.AddCommand(NewIngestSourcesDiscoverCommand(d))
	return cmd
}

// sourceDiagnosticsJSON is the stable JSON row of `ingest sources`.
type sourceDiagnosticsJSON struct {
	SourceID string `json:"source_id"`
	Enabled  bool   `json:"enabled"`
	// Leagues, Scope and Team describe the registration (issue #310).
	Leagues                []string `json:"leagues"`
	Scope                  string   `json:"scope,omitempty"`
	Team                   string   `json:"team,omitempty"`
	Diagnosis              string   `json:"diagnosis"`
	FailureRate            float64  `json:"failure_rate"`
	Attempts               int      `json:"attempts"`
	ConsecutiveFailures    int      `json:"consecutive_failures"`
	ConsecutiveNotModified int      `json:"consecutive_not_modified"`
	MalformedLast          int      `json:"malformed_last"`
	MalformedTotal         int      `json:"malformed_total"`
	LastHTTPStatus         int      `json:"last_http_status"`
	LastAttemptAt          *string  `json:"last_attempt_at"`
	LastSuccessAt          *string  `json:"last_success_at"`
	LastNewItemsAt         *string  `json:"last_new_items_at"`
	BackoffUntil           *string  `json:"backoff_until"`
	LastError              string   `json:"last_error,omitempty"`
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

	var selection []string
	if flags, _ := cmd.Flags().GetStringSlice("league"); len(flags) > 0 {
		if selection, err = cfg.SelectLeagues(flags); err != nil {
			return err
		}
	}

	rows := make([]sourceDiagnosticsJSON, 0, len(cfg.Sources))
	byLeague := map[string][]domain.SourceDiagnosis{}
	for _, src := range cfg.SourceRegistry().All() {
		if !src.Covers(selection) {
			continue
		}
		row := sourceDiagnosticsJSON{
			SourceID: src.ID,
			Enabled:  src.Enabled,
			Leagues:  nonNilStrings(src.Leagues),
			Scope:    string(src.Scope),
			Team:     src.Team,
		}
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
		offSeason := cfg.Competitions.OffSeason(activeLeagues(cfg, src.Leagues), now)
		diagnosis := domain.DiagnoseSourceInSeason(src.Enabled, state, cfg.HealthPolicyFor(src.ID), now, offSeason)
		row.Diagnosis = string(diagnosis)
		rows = append(rows, row)
		for _, l := range src.Leagues {
			byLeague[l] = append(byLeague[l], diagnosis)
		}
	}
	leagues := leagueHealth(cfg, selection, byLeague, now)

	if output == "json" {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		if err := enc.Encode(map[string]any{"sources": rows, "leagues": leagues}); err != nil {
			return fmt.Errorf("encode sources: %w", err)
		}
		return nil
	}

	tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "SOURCE\tLEAGUES\tDIAGNOSIS\tREASON\tFAIL RATE\tFAILS\t304s\tMALFORMED\tLAST SUCCESS\tLAST NEW ITEM\tBACKOFF UNTIL")
	for _, r := range rows {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%.0f%% (%d)\t%d\t%d\t%d\t%s\t%s\t%s\n",
			r.SourceID, orDash(nonEmpty(strings.Join(r.Leagues, ","))), r.Diagnosis, orDash(nonEmpty(r.Reason)), r.FailureRate*100, r.Attempts, r.ConsecutiveFailures,
			r.ConsecutiveNotModified, r.MalformedLast, orDash(r.LastSuccessAt), orDash(r.LastNewItemsAt), orDash(r.BackoffUntil))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if len(leagues) == 0 {
		return nil
	}
	_, _ = fmt.Fprintln(cmd.OutOrStdout())
	tw = tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "LEAGUE\tVERDICT\tACTIVE\tOFF-SEASON\tSOURCES")
	for _, l := range leagues {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%t\t%t\t%s\n", l.League, l.Verdict, l.Active, l.OffSeason, diagnosisCounts(l.Sources))
	}
	return tw.Flush()
}

// activeLeagues keeps the leagues that are active: a source's disabled
// leagues neither make it in season nor off-season.
func activeLeagues(cfg config.Config, leagues []string) []string {
	var out []string
	for _, l := range leagues {
		if cfg.Competitions.IsActive(l) {
			out = append(out, l)
		}
	}
	return out
}

// leagueHealth summarizes every registry league (or the selected ones) from
// the diagnoses of the sources covering it (issue #310). Nil in legacy
// single-league mode.
func leagueHealth(cfg config.Config, selection []string, byLeague map[string][]domain.SourceDiagnosis, now time.Time) []domain.LeagueHealth {
	if cfg.Competitions == nil {
		return nil
	}
	ids := selection
	if len(ids) == 0 {
		ids = cfg.Competitions.Leagues()
	}
	out := make([]domain.LeagueHealth, 0, len(ids))
	for _, l := range ids {
		active := cfg.Competitions.IsActive(l)
		out = append(out, domain.SummarizeLeagueHealth(l, active, active && !cfg.Competitions.InSeason(l, now), byLeague[l]))
	}
	return out
}

// diagnosisCounts renders per-diagnosis source counts ("healthy=3
// disabled=1"), sorted by diagnosis.
func diagnosisCounts(counts map[domain.SourceDiagnosis]int) string {
	if len(counts) == 0 {
		return "-"
	}
	keys := make([]string, 0, len(counts))
	for d := range counts {
		keys = append(keys, string(d))
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", k, counts[domain.SourceDiagnosis(k)]))
	}
	return strings.Join(parts, " ")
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
