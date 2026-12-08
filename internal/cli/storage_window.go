package cli

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage/sqlite"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #427: explicit maintenance commands for the routine content window and
// the stored publication timestamps. They are read-only except for the
// guarded `storage timestamps repair --apply`; nothing here runs on the
// routine read path.

// storySQLStore is the SQL handle the storage adapters expose.
type storySQLStore interface {
	DB() *sql.DB
	Close() error
}

// openStorySQL opens the configured repository and returns its SQL handle.
func openStorySQL(cmd *cobra.Command, d *Deps) (config.Config, *sql.DB, func() error, error) {
	cfg, err := loadConfigFromFlags(cmd, d)("", config.Overrides{})
	if err != nil {
		return config.Config{}, nil, nil, NewExitError(1, fmt.Errorf("load config: %w", err))
	}
	repo, err := d.NewRepository(cfg.Storage())
	if err != nil {
		return cfg, nil, nil, NewExitError(1, fmt.Errorf("open storage: %w", err))
	}
	store, ok := repo.(storySQLStore)
	if !ok {
		if closer, ok := repo.(interface{ Close() error }); ok {
			_ = closer.Close()
		}
		return cfg, nil, nil, NewExitError(2, fmt.Errorf("storage backend %q does not expose a SQL handle", cfg.StorageBackend))
	}
	return cfg, store.DB(), store.Close, nil
}

func newStorageWindowCommand(d *Deps) *cobra.Command {
	var days int
	var output string
	cmd := &cobra.Command{
		Use:   "window",
		Short: "Report the routine content window and how many stored stories it holds (read-only)",
		Long: `Report the routine content window (issue #427): the inclusive range
[as-of - days, as-of + clock skew] that clustering, ranking and publication
read, and how the stored visible stories distribute over it.

  stored     visible stories in the database
  inWindow   published inside the window (the routine working set)
  expired    published before the window (a group with a member inside
             is counted here and in groups)
  future     published beyond the publication clock skew
  undated    no usable publication time (a subset of expired)
  groups     persisted groups whose representative expired but which
             still carry an article inside the window

The command is a measurement tool, not a routine read.`,
		Annotations: map[string]string{"commandType": "storage"},
	}
	cmd.Flags().IntVar(&days, "days", 0, "Window length in days (0 = HSC_CONTENT_RETENTION_DAYS / default 14)")
	cmd.Flags().StringVarP(&output, "output", "o", "text", "Output format: text|json")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if output != "text" && output != "json" {
			return NewExitError(2, fmt.Errorf("--output must be text or json"))
		}
		cmd.SilenceUsage = true
		cfg, db, closeDB, err := openStorySQL(cmd, d)
		if err != nil {
			return err
		}
		defer func() { _ = closeDB() }()
		if days <= 0 {
			days = cfg.ContentRetentionDays
			if days <= 0 {
				days = domain.DefaultContentRetentionDays
			}
		}
		window := domain.NewContentWindow(d.Now(), days)
		rep, err := sqlite.ReportStoryWindowDB(ctxOf(cmd), db, window.Scope(nil))
		if err != nil {
			return NewExitError(1, err)
		}
		return writeWindowReport(cmd.OutOrStdout(), output, window, rep)
	}
	return cmd
}

func writeWindowReport(w io.Writer, output string, window domain.ContentWindow, rep domain.StoryWindowReport) error {
	if output == "json" {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(struct {
			AsOf      string                   `json:"asOf"`
			Retention string                   `json:"retention"`
			From      string                   `json:"from"`
			Until     string                   `json:"until"`
			Stories   domain.StoryWindowReport `json:"stories"`
		}{
			AsOf:      window.AsOf.UTC().Format(time.RFC3339),
			Retention: window.Retention.String(),
			From:      window.From().UTC().Format(time.RFC3339),
			Until:     window.Until().UTC().Format(time.RFC3339),
			Stories:   rep,
		})
	}
	_, _ = fmt.Fprintf(w, "routine content window: %s .. %s (as-of %s, %s)\n",
		rep.From.UTC().Format(time.RFC3339), rep.Until.UTC().Format(time.RFC3339),
		window.AsOf.UTC().Format(time.RFC3339), window.Retention)
	_, _ = fmt.Fprintf(w, "  %-10s %d\n", "stored", rep.Stored)
	_, _ = fmt.Fprintf(w, "  %-10s %d\n", "inWindow", rep.InWindow)
	_, _ = fmt.Fprintf(w, "  %-10s %d\n", "expired", rep.Expired)
	_, _ = fmt.Fprintf(w, "  %-10s %d\n", "future", rep.Future)
	_, _ = fmt.Fprintf(w, "  %-10s %d\n", "undated", rep.Undated)
	_, _ = fmt.Fprintf(w, "  %-10s %d\n", "groups", rep.Groups)
	if rep.Stored > 0 {
		_, _ = fmt.Fprintf(w, "candidate reduction: %d of %d stored stories outside the window (%.1f%%)\n",
			rep.Stored-rep.InWindow-rep.Groups, rep.Stored,
			100*float64(rep.Stored-rep.InWindow-rep.Groups)/float64(rep.Stored))
	}
	return nil
}

func newTimestampsCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "timestamps",
		Short: "Audit and repair stored publication timestamps (issue #427)",
		Long: `The routine content window compares stories.published_at lexicographically,
so every stored value must be the canonical UTC form
(YYYY-MM-DDTHH:MM:SSZ). audit lists the rows that are not: a UTC offset or a
legacy zone-less format, an unparseable value, a missing date, or a date
beyond the publication clock skew. repair rewrites the parseable non-canonical
rows into the canonical form without changing the instant they denote; it
never touches a story_id or story_key, never guesses an unparseable value and
never clamps a future date (the window withholds those instead).`,
		Annotations: map[string]string{"commandType": "storage"},
	}
	cmd.AddCommand(newTimestampsAuditCommand(d))
	cmd.AddCommand(newTimestampsRepairCommand(d))
	return cmd
}

func newTimestampsAuditCommand(d *Deps) *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "audit",
		Short: "Report stored publication timestamps that are not canonical UTC (read-only)",
	}
	cmd.Flags().StringVarP(&output, "output", "o", "text", "Output format: text|json")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if output != "text" && output != "json" {
			return NewExitError(2, fmt.Errorf("--output must be text or json"))
		}
		cmd.SilenceUsage = true
		_, db, closeDB, err := openStorySQL(cmd, d)
		if err != nil {
			return err
		}
		defer func() { _ = closeDB() }()
		audit, err := sqlite.AuditStoryTimestampsDB(ctxOf(cmd), db, d.Now().UTC())
		if err != nil {
			return NewExitError(1, err)
		}
		return writeTimestampAudit(cmd.OutOrStdout(), output, audit)
	}
	return cmd
}

func newTimestampsRepairCommand(d *Deps) *cobra.Command {
	var output string
	var apply bool
	cmd := &cobra.Command{
		Use:   "repair",
		Short: "Rewrite non-canonical publication timestamps (dry run unless --apply)",
	}
	cmd.Flags().StringVarP(&output, "output", "o", "text", "Output format: text|json")
	cmd.Flags().BoolVar(&apply, "apply", false, "Write the repairs (default: dry run)")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if output != "text" && output != "json" {
			return NewExitError(2, fmt.Errorf("--output must be text or json"))
		}
		cmd.SilenceUsage = true
		_, db, closeDB, err := openStorySQL(cmd, d)
		if err != nil {
			return err
		}
		defer func() { _ = closeDB() }()
		repair, err := sqlite.RepairStoryTimestampsDB(ctxOf(cmd), db, d.Now().UTC(), !apply)
		if err != nil {
			return NewExitError(1, err)
		}
		return writeTimestampRepair(cmd.OutOrStdout(), output, repair)
	}
	return cmd
}

func writeTimestampAudit(w io.Writer, output string, audit sqlite.TimestampAudit) error {
	if output == "json" {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(audit)
	}
	_, _ = fmt.Fprintf(w, "publication timestamps: %d scanned, %d canonical, %d anomalies",
		audit.Scanned, audit.Canonical, len(audit.Anomalies))
	if audit.Truncated {
		_, _ = fmt.Fprintf(w, " (report limited to %d)", audit.Limit)
	}
	_, _ = fmt.Fprintln(w)
	for _, a := range audit.Anomalies {
		_, _ = fmt.Fprintf(w, "  %-13s %s  stored=%q canonical=%q\n", a.Issue, a.StoryID, a.Stored, a.Canonical)
	}
	if len(audit.Anomalies) == 0 {
		_, _ = fmt.Fprintln(w, "every stored timestamp is canonical UTC")
	}
	return nil
}

func writeTimestampRepair(w io.Writer, output string, repair sqlite.TimestampRepair) error {
	if output == "json" {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(repair)
	}
	mode := "apply"
	if repair.DryRun {
		mode = "dry-run"
	}
	_, _ = fmt.Fprintf(w, "publication timestamp repair (%s): %d repairable, %d skipped\n",
		mode, repair.Repaired, len(repair.Skipped))
	for _, a := range repair.Skipped {
		_, _ = fmt.Fprintf(w, "  skipped %-13s %s  stored=%q\n", a.Issue, a.StoryID, a.Stored)
	}
	if repair.DryRun {
		_, _ = fmt.Fprintln(w, "dry run: nothing was written (pass --apply to write)")
	}
	return nil
}
