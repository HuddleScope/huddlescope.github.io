package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/HuddleScope/huddlescope.github.io/internal/application"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// reclassifyLeaseTTL bounds how long an interrupted apply can block ingest.
// The lease is renewed before every batch.
const reclassifyLeaseTTL = 10 * time.Minute

func newRelevanceReclassifyCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "reclassify",
		Short: "Audit stored stories with the current NFL gate; quarantine what it no longer admits",
		Long: `Operator-invoked reclassification of stored records (issue #337 / GATE-04).

Every stored story (or those of --source) is re-run, offline, through the
current NFL admission gate and team attribution, from stored metadata only:
title, summary, URL, source ID and, for stories ingested after this feature,
the feed categories stored with them. Nothing is fetched. Each story is
planned as:

  keep                 still admitted, teams unchanged
  retag                still admitted, stale team associations rewritten
  quarantine           no longer admitted (reject_non_nfl), or not decidable
                       from what is stored (ambiguous: withheld for review)
  already_quarantined  hidden by an earlier run

Without --apply this is a dry run and performs no writes: it lists every
non-keep story with its source, URL, decision and reason codes, the story
clusters and team pages it changes, and the status of each --check-url.

--apply requires --ruleset (the version the dry run was reviewed under) and
--backup-dir. It holds the distributed ingest lease, writes a JSON backup of
every affected row before any mutation, refuses to change more than
--max-changes stories, and writes in transactions of --batch-size stories.
Quarantine never deletes a story: it hides it from every projection (homepage,
latest, archive, team/person/tag pages, story pages), and retention imports,
replays and re-ingest cannot lift it. Re-running is idempotent. Undo a run
with: huddlescope relevance reclassify rollback --backup FILE

See docs/reclassify.md for the runbook.`,
		Annotations: map[string]string{"commandType": "relevance_reclassify"},
	}
	cmd.Flags().Bool("dry-run", false, "Report only; perform no writes (the default without --apply)")
	cmd.Flags().Bool("apply", false, "Write the plan: quarantine and retag (requires --ruleset and --backup-dir)")
	cmd.Flags().StringSlice("source", nil, "Limit the run to this source ID (repeatable; default: every source)")
	cmd.Flags().Duration("since", 0, "Bounded lookback: only stories published within this window (e.g. 336h; default: every stored story)")
	cmd.Flags().String("only", "", "Write only this action: retag or quarantine (the other is still reported, as deferred)")
	cmd.Flags().StringSlice("check-url", nil, "Known-bad URL whose status is reported explicitly (repeatable)")
	cmd.Flags().String("ruleset", "", "Expected NFL relevance ruleset version (required with --apply)")
	cmd.Flags().String("backup-dir", "", "Directory for the pre-apply backup (required with --apply)")
	cmd.Flags().Int("max-changes", application.DefaultReclassifyMaxChanges, "Refuse an apply that would change more stories than this")
	cmd.Flags().Int("batch-size", application.DefaultReclassifyBatchSize, "Stories per transaction")
	cmd.Flags().Bool("require-clean-urls", false, "Exit 1 when a --check-url is still visible after the run")
	cmd.Flags().StringP("output", "o", "text", "Output format: text|json")

	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return runReclassify(cmd, d)
	}
	cmd.AddCommand(newReclassifyRollbackCommand(d))
	return cmd
}

func runReclassify(cmd *cobra.Command, d *Deps) error {
	dryRun, _ := cmd.Flags().GetBool("dry-run")
	apply, _ := cmd.Flags().GetBool("apply")
	sources, _ := cmd.Flags().GetStringSlice("source")
	since, _ := cmd.Flags().GetDuration("since")
	only, _ := cmd.Flags().GetString("only")
	checkURLs, _ := cmd.Flags().GetStringSlice("check-url")
	ruleset, _ := cmd.Flags().GetString("ruleset")
	backupDir, _ := cmd.Flags().GetString("backup-dir")
	maxChanges, _ := cmd.Flags().GetInt("max-changes")
	batchSize, _ := cmd.Flags().GetInt("batch-size")
	requireClean, _ := cmd.Flags().GetBool("require-clean-urls")
	output, _ := cmd.Flags().GetString("output")

	if output != "text" && output != "json" {
		return NewExitError(2, fmt.Errorf("--output must be text or json"))
	}
	if dryRun && apply {
		return NewExitError(2, fmt.Errorf("--dry-run and --apply are mutually exclusive"))
	}
	if apply && strings.TrimSpace(ruleset) == "" {
		return NewExitError(2, fmt.Errorf("--apply requires --ruleset (the version the dry run was reviewed under)"))
	}
	if apply && strings.TrimSpace(backupDir) == "" {
		return NewExitError(2, fmt.Errorf("--apply requires --backup-dir"))
	}
	if only != "" && only != domain.ReclassifyRetag && only != domain.ReclassifyQuarantine {
		return NewExitError(2, fmt.Errorf("--only must be retag or quarantine"))
	}
	if since < 0 {
		return NewExitError(2, fmt.Errorf("--since must not be negative"))
	}
	if maxChanges <= 0 || batchSize <= 0 {
		return NewExitError(2, fmt.Errorf("--max-changes and --batch-size must be > 0"))
	}
	cmd.SilenceUsage = true

	cfg, err := loadConfigFromFlags(cmd, d)("", config.Overrides{})
	if err != nil {
		return NewExitError(1, fmt.Errorf("load config: %w", err))
	}
	classifier, err := cfg.RelevanceClassifier()
	if err != nil {
		return NewExitError(1, fmt.Errorf("build relevance classifier: %w", err))
	}
	if classifier == nil {
		return NewExitError(1, fmt.Errorf("no NFL relevance ruleset loaded (%s): nothing to reclassify against", cfg.RelevanceFile))
	}
	if apply && classifier.Version() != strings.TrimSpace(ruleset) {
		return NewExitError(2, fmt.Errorf("--ruleset %s does not match the loaded ruleset %s; review a dry run under the loaded ruleset first", ruleset, classifier.Version()))
	}
	registry := cfg.SourceRegistry()
	for _, id := range sources {
		if _, ok := registry.Get(id); !ok {
			return NewExitError(2, fmt.Errorf("unknown source %q", id))
		}
	}
	teams, err := cfg.TeamRegistry()
	if err != nil {
		return NewExitError(1, fmt.Errorf("build team registry: %w", err))
	}
	repo, err := d.NewRepository(cfg.Storage())
	if err != nil {
		return NewExitError(1, fmt.Errorf("open repository: %w", err))
	}
	if c, ok := repo.(io.Closer); ok {
		defer func() { _ = c.Close() }()
	}
	if d.NewAdmissionStore == nil {
		return NewExitError(1, fmt.Errorf("admission store not configured"))
	}
	store, err := d.NewAdmissionStore(cfg.Storage())
	if err != nil {
		return NewExitError(1, fmt.Errorf("open admission store: %w", err))
	}
	defer func() { _ = store.Close() }()

	app := application.New(
		application.WithRepository(repo),
		application.WithRegistry(registry),
		application.WithTeamRegistry(teams),
		application.WithRelevanceClassifier(classifier),
		application.WithClusterer(cfg.ClustererSettings()),
	)

	now := d.Now().UTC()
	runID := "reclassify-" + now.Format("20060102T150405Z")
	opts := application.ReclassifyOptions{
		Apply:      apply,
		Sources:    sources,
		Since:      since,
		Only:       only,
		CheckURLs:  checkURLs,
		MaxChanges: maxChanges,
		BatchSize:  batchSize,
		RunID:      runID,
		Now:        now,
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	if apply {
		release, checkpoint, err := acquireReclassifyLease(ctx, d, cfg, runID)
		if err != nil {
			return err
		}
		defer release()
		opts.Checkpoint = checkpoint
		opts.Backup = func(b application.ReclassifyBackup) (string, error) {
			return writeReclassifyBackup(backupDir, b)
		}
	}

	rep, runErr := app.Reclassify(ctx, store, opts)
	if output == "json" {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			return fmt.Errorf("encode reclassify report: %w", err)
		}
	} else if err := writeReclassifyText(cmd.OutOrStdout(), rep); err != nil {
		return err
	}
	if runErr != nil {
		if errors.Is(runErr, application.ErrReclassifyTooManyChanges) {
			return NewExitError(3, runErr)
		}
		return NewExitError(1, runErr)
	}
	if requireClean {
		for _, c := range rep.URLChecks {
			if c.Status == application.URLVisible || (apply && c.Status == application.URLWillBeQuarantined) {
				return NewExitError(1, fmt.Errorf("checked URL still visible: %s", c.URL))
			}
		}
	}
	return nil
}

// acquireReclassifyLease takes the distributed ingest lease so no ingest
// writes while the apply runs (issue #160). It fails closed: a lease held by
// another host or a lease DB error stops the apply before any write. The
// returned checkpoint renews the lease before each batch.
func acquireReclassifyLease(ctx context.Context, d *Deps, cfg config.Config, runID string) (func(), func(context.Context) error, error) {
	return acquireOperatorLease(ctx, d, cfg, "relevance-"+runID)
}

// acquireOperatorLease takes the distributed ingest lease for an operator
// command that writes stored records (reclassification, the league
// membership backfill). It fails closed and returns a release func and a
// checkpoint that renews the lease before each batch.
func acquireOperatorLease(ctx context.Context, d *Deps, cfg config.Config, holder string) (func(), func(context.Context) error, error) {
	if d.NewLeaseRepo == nil {
		return nil, nil, NewExitError(1, fmt.Errorf("lease repository not configured; refusing to apply without the ingest lease"))
	}
	leases, err := d.NewLeaseRepo(cfg.Storage())
	if err != nil {
		return nil, nil, NewExitError(1, fmt.Errorf("open ingest lease: %w", err))
	}
	lease, ok, err := leases.Acquire(ctx, holder, reclassifyLeaseTTL)
	if err != nil {
		_ = leases.Close()
		return nil, nil, NewExitError(1, fmt.Errorf("acquire ingest lease: %w", err))
	}
	if !ok {
		_ = leases.Close()
		until := "unknown"
		if lease != nil {
			until = lease.LeaseUntil.UTC().Format(time.RFC3339)
		}
		return nil, nil, NewExitError(1, fmt.Errorf("ingest lease held by %s until %s; retry when it is free (nothing was written)", holderIDOf(lease), until))
	}
	release := func() {
		_ = leases.Release(context.Background(), lease)
		_ = leases.Close()
	}
	checkpoint := func(ctx context.Context) error {
		renewed, err := leases.Renew(ctx, lease, reclassifyLeaseTTL)
		if err != nil {
			return fmt.Errorf("renew ingest lease: %w", err)
		}
		if !renewed {
			return fmt.Errorf("ingest lease lost; stopping before the next batch (re-run to resume)")
		}
		return nil
	}
	return release, checkpoint, nil
}

func holderIDOf(l *domain.Lease) string {
	if l == nil || l.HolderID == "" {
		return "another host"
	}
	return l.HolderID
}

// writeReclassifyBackup writes the backup atomically (temp file + rename)
// with owner-only permissions and returns its path.
func writeReclassifyBackup(dir string, b application.ReclassifyBackup) (string, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("create backup dir: %w", err)
	}
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode backup: %w", err)
	}
	path := filepath.Join(dir, b.RunID+".json")
	if _, err := os.Stat(path); err == nil {
		return "", fmt.Errorf("backup %s already exists", path)
	}
	tmp, err := os.CreateTemp(dir, ".reclassify-*.json")
	if err != nil {
		return "", fmt.Errorf("create backup: %w", err)
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return "", fmt.Errorf("write backup: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return "", fmt.Errorf("sync backup: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return "", fmt.Errorf("close backup: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		_ = os.Remove(tmp.Name())
		return "", fmt.Errorf("persist backup: %w", err)
	}
	return path, nil
}

func newReclassifyRollbackCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "rollback",
		Short: "Undo one reclassify apply from its backup",
		Long: `Undo one 'relevance reclassify --apply' run (issue #337) from the backup it
wrote: lift the quarantines that run wrote and restore the previous teams of
the stories it retagged, only where the stored teams are still the ones it
wrote. Holds the ingest lease. Idempotent. --dry-run reports what would be
undone without writing.`,
		Annotations: map[string]string{"commandType": "relevance_reclassify_rollback"},
	}
	cmd.Flags().String("backup", "", "Backup file written by the apply (required)")
	cmd.Flags().Bool("dry-run", false, "Report what would be undone; perform no writes")
	cmd.Flags().Int("batch-size", application.DefaultReclassifyBatchSize, "Stories per transaction")
	cmd.Flags().StringP("output", "o", "text", "Output format: text|json")

	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		path, _ := cmd.Flags().GetString("backup")
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		batchSize, _ := cmd.Flags().GetInt("batch-size")
		output, _ := cmd.Flags().GetString("output")
		if strings.TrimSpace(path) == "" {
			return NewExitError(2, fmt.Errorf("--backup is required"))
		}
		if output != "text" && output != "json" {
			return NewExitError(2, fmt.Errorf("--output must be text or json"))
		}
		cmd.SilenceUsage = true

		data, err := os.ReadFile(filepath.Clean(path))
		if err != nil {
			return NewExitError(1, fmt.Errorf("read backup: %w", err))
		}
		var backup application.ReclassifyBackup
		if err := json.Unmarshal(data, &backup); err != nil {
			return NewExitError(1, fmt.Errorf("parse backup: %w", err))
		}

		cfg, err := loadConfigFromFlags(cmd, d)("", config.Overrides{})
		if err != nil {
			return NewExitError(1, fmt.Errorf("load config: %w", err))
		}
		if d.NewAdmissionStore == nil {
			return NewExitError(1, fmt.Errorf("admission store not configured"))
		}
		store, err := d.NewAdmissionStore(cfg.Storage())
		if err != nil {
			return NewExitError(1, fmt.Errorf("open admission store: %w", err))
		}
		defer func() { _ = store.Close() }()

		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}
		if !dryRun {
			release, _, err := acquireReclassifyLease(ctx, d, cfg, "rollback-"+backup.RunID)
			if err != nil {
				return err
			}
			defer release()
		}
		rep, err := application.RollbackReclassification(ctx, store, backup, dryRun, batchSize)
		if err != nil {
			return NewExitError(1, err)
		}
		out := cmd.OutOrStdout()
		if output == "json" {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			return enc.Encode(rep)
		}
		_, _ = fmt.Fprintf(out, "rollback of %s (dry-run=%t): quarantines %d/%d released, team rewrites %d/%d restored\n",
			rep.RunID, rep.DryRun, rep.Released, rep.PlannedReleases, rep.Restored, rep.PlannedRestores)
		return nil
	}
	return cmd
}

func writeReclassifyText(w io.Writer, rep application.ReclassifyReport) error {
	_, _ = fmt.Fprintf(w, "NFL reclassification (%s): run %s, ruleset %s, scope %s\n",
		rep.Mode, rep.RunID, rep.RulesetVersion, strings.Join(rep.Scope, ","))
	_, _ = fmt.Fprintf(w, "audited %d: keep %d, retag %d, quarantine %d, already quarantined %d\n",
		rep.Audited, rep.Counts[domain.ReclassifyKeep], rep.Counts[domain.ReclassifyRetag],
		rep.Counts[domain.ReclassifyQuarantine], rep.Counts[domain.ReclassifyAlreadyQuarantined])
	if rep.Since != "" {
		_, _ = fmt.Fprintf(w, "lookback: stories published since %s (and undated ones)\n", rep.Since)
	}
	if rep.Only != "" {
		_, _ = fmt.Fprintf(w, "only: %s is written; deferred (reported, not written): retag %d, quarantine %d\n",
			rep.Only, rep.Deferred[domain.ReclassifyRetag], rep.Deferred[domain.ReclassifyQuarantine])
	}
	if rep.Mode == "dry-run" {
		_, _ = fmt.Fprintln(w, "dry run: nothing was written")
	}
	if rep.Applied != nil {
		_, _ = fmt.Fprintf(w, "applied: quarantined %d, retagged %d in %d batches\n", rep.Applied.Quarantined, rep.Applied.Retagged, rep.Applied.Batches)
	}
	if rep.Backup != "" {
		_, _ = fmt.Fprintf(w, "backup: %s\n", rep.Backup)
	}
	if len(rep.Items) > 0 {
		_, _ = fmt.Fprintln(w)
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "ACTION\tSOURCE\tDECISION\tPOLICY\tHISTORY\tSTORY\tURL\tREASONS\tTEAMS")
		for _, it := range rep.Items {
			reasons := strings.Join(it.Reasons, " ")
			if len(it.Notes) > 0 {
				reasons += " [" + strings.Join(it.Notes, " ") + "]"
			}
			teams := strings.Join(it.TeamsBefore, ",")
			if it.Action == domain.ReclassifyRetag {
				teams += " -> " + strings.Join(it.TeamsAfter, ",")
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
				it.Action, it.SourceID, it.Decision, it.Policy, it.History, it.StoryKey, it.URL, reasons, teams)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	var roles []string
	for _, it := range rep.Items {
		for _, r := range it.TeamRoles {
			line := fmt.Sprintf("  %s %-8s %-24s %s", it.StoryKey, r.Change, r.Slug, r.Reason)
			if r.Role != "" {
				line += " (" + string(r.Role)
				if r.Cue != "" {
					line += ", cue \"" + r.Cue + "\""
				}
				line += ")"
			}
			roles = append(roles, line)
		}
	}
	if len(roles) > 0 {
		_, _ = fmt.Fprintln(w, "\nteam role changes:")
		for _, l := range roles {
			_, _ = fmt.Fprintln(w, l)
		}
	}
	if len(rep.ImpactedGroups) > 0 {
		_, _ = fmt.Fprintln(w, "\nimpacted story clusters:")
		for _, g := range rep.ImpactedGroups {
			_, _ = fmt.Fprintf(w, "  %-8s %s  %d of %d members  %s\n", g.Outcome, g.GroupID, g.Removed, g.Members, g.Headline)
		}
	}
	if len(rep.ImpactedTeams) > 0 {
		_, _ = fmt.Fprintln(w, "\nimpacted team pages:")
		for _, t := range rep.ImpactedTeams {
			_, _ = fmt.Fprintf(w, "  %-28s -%d +%d\n", t.Slug, t.Removed, t.Added)
		}
	}
	if len(rep.URLChecks) > 0 {
		_, _ = fmt.Fprintln(w, "\nchecked URLs:")
		for _, c := range rep.URLChecks {
			_, _ = fmt.Fprintf(w, "  %-20s %s\n", c.Status, c.URL)
		}
	}
	return nil
}
