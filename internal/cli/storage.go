package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/HuddleScope/huddlescope.github.io/internal/application"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// membershipBackupFormat identifies a league-membership backfill backup.
const membershipBackupFormat = "huddlescope-membership-backfill"

// defaultMembershipBatchSize bounds the rows per backfill transaction.
const defaultMembershipBatchSize = 500

// membershipBackup is the pre-migration backup written (and verified) before
// any backfill write: every row the backfill changes, with its previous and
// new state. Rollback restores the previous state from it.
type membershipBackup struct {
	Format       string                    `json:"format"`
	Version      int                       `json:"version"`
	RunID        string                    `json:"runId"`
	CreatedAt    string                    `json:"createdAt"`
	LegacyLeague string                    `json:"legacyLeague"`
	SHA256       string                    `json:"sha256"` // of the JSON-encoded changes
	Changes      []domain.MembershipChange `json:"changes"`
}

// NewStorageCommand creates the `storage` command tree (issue #307):
//
//	storage memberships plan       dry run of the league-membership backfill
//	storage memberships apply      backup, then backfill (holds the lease)
//	storage memberships validate   completeness and index consistency
//	storage memberships rollback   undo an apply from its backup
//	storage memberships reindex    rebuild the league index from the rows
func NewStorageCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "storage",
		Short: "Maintain stored records (league-aware migration)",
		Annotations: map[string]string{
			"commandType": "storage",
		},
	}
	cmd.AddCommand(newMembershipsCommand(d))
	cmd.AddCommand(newStorageWindowCommand(d))
	cmd.AddCommand(newTimestampsCommand(d))
	return cmd
}

func newMembershipsCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "memberships",
		Short: "Backfill and validate league memberships of stored news (issue #307)",
		Long: `League-aware storage migration (issue #307 / ML-02): expand, backfill,
validate, cutover. See docs/league-storage.md for the runbook.

The expand step (migration 018) runs automatically when the database is
opened: it only adds columns, the league index and indexes. These commands run
the other steps:

  plan      report what the backfill would write (no writes)
  apply     write a verified backup of every affected row, then backfill in
            batches while holding the ingest lease; rerunning is safe
  validate  exit 1 unless every row is backfilled and the league index
            matches the stored memberships (the cutover gate)
  rollback  restore the rows of one apply from its backup
  reindex   rebuild the league index from the stored rows

The backfill gives a stored story the legacy league (--league, default: the
registry's default league) only with trusted provenance: the admission gate
recorded that it admitted the story. Anything else (no gate record, rejected
or ambiguous, quarantined) is flagged 'review' with no league, never silently
assigned.`,
	}
	cmd.AddCommand(newMembershipsPlanCommand(d))
	cmd.AddCommand(newMembershipsApplyCommand(d))
	cmd.AddCommand(newMembershipsReclassifyCommand(d))
	cmd.AddCommand(newMembershipsValidateCommand(d))
	cmd.AddCommand(newMembershipsRollbackCommand(d))
	cmd.AddCommand(newMembershipsReindexCommand(d))
	return cmd
}

func openMembershipStore(cmd *cobra.Command, d *Deps) (config.Config, domain.MembershipStore, error) {
	cfg, err := loadConfigFromFlags(cmd, d)("", config.Overrides{})
	if err != nil {
		return cfg, nil, NewExitError(1, fmt.Errorf("load config: %w", err))
	}
	if d.NewMembershipStore == nil {
		return cfg, nil, NewExitError(1, fmt.Errorf("membership store not configured"))
	}
	store, err := d.NewMembershipStore(cfg.Storage())
	if err != nil {
		return cfg, nil, NewExitError(1, fmt.Errorf("open membership store: %w", err))
	}
	return cfg, store, nil
}

// legacyLeague resolves the league trusted legacy records are given: the
// --league flag, else the registry's single default league.
func legacyLeague(cfg config.Config, flag string) (string, error) {
	if cfg.Competitions == nil {
		return "", fmt.Errorf("no competition registry is loaded (%s); the backfill needs one", cfg.LeaguesFile)
	}
	if flag = strings.TrimSpace(flag); flag != "" {
		if !isLeague(cfg.Competitions, flag) {
			return "", fmt.Errorf("--league %q is not a league of the registry", flag)
		}
		return flag, nil
	}
	defs := cfg.Competitions.Defaults()
	if len(defs) != 1 {
		return "", fmt.Errorf("the registry defaults to %d leagues (%s); pass --league", len(defs), strings.Join(defs, ", "))
	}
	return defs[0], nil
}

func isLeague(r *domain.CompetitionRegistry, id string) bool {
	c, ok := r.Get(id)
	return ok && c.Kind == domain.CompetitionLeague
}

func ctxOf(cmd *cobra.Command) context.Context {
	if ctx := cmd.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

func checkOutputFlag(cmd *cobra.Command) (string, error) {
	output, _ := cmd.Flags().GetString("output")
	if output != "text" && output != "json" {
		return "", NewExitError(2, fmt.Errorf("--output must be text or json"))
	}
	return output, nil
}

func newMembershipsPlanCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "plan",
		Short: "Report what the league-membership backfill would write (no writes)",
	}
	cmd.Flags().String("league", "", "Legacy league for trusted records (default: the registry default)")
	cmd.Flags().StringP("output", "o", "text", "Output format: text|json")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		output, err := checkOutputFlag(cmd)
		if err != nil {
			return err
		}
		cmd.SilenceUsage = true
		cfg, store, err := openMembershipStore(cmd, d)
		if err != nil {
			return err
		}
		defer func() { _ = store.Close() }()
		flag, _ := cmd.Flags().GetString("league")
		league, err := legacyLeague(cfg, flag)
		if err != nil {
			return NewExitError(2, err)
		}
		plan, err := store.PlanBackfill(ctxOf(cmd), league)
		if err != nil {
			return NewExitError(1, err)
		}
		return writePlan(cmd.OutOrStdout(), output, "dry-run", plan, "")
	}
	return cmd
}

func writePlan(w io.Writer, output, mode string, plan domain.MembershipPlan, backup string) error {
	if output == "json" {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(struct {
			Mode   string                `json:"mode"`
			Backup string                `json:"backup,omitempty"`
			Counts map[string]int        `json:"counts"`
			Plan   domain.MembershipPlan `json:"plan"`
		}{mode, backup, plan.Counts(), plan})
	}
	_, _ = fmt.Fprintf(w, "league membership backfill (%s): legacy league %s, %d row changes\n", mode, plan.LegacyLeague, len(plan.Changes))
	counts := plan.Counts()
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		_, _ = fmt.Fprintf(w, "  %-22s %d\n", k, counts[k])
	}
	reasons := map[string]int{}
	for _, c := range plan.Changes {
		reasons[c.Table+"/"+c.Reason]++
	}
	keys = keys[:0]
	for k := range reasons {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) > 0 {
		_, _ = fmt.Fprintln(w, "by reason:")
		for _, k := range keys {
			_, _ = fmt.Fprintf(w, "  %-34s %d\n", k, reasons[k])
		}
	}
	if backup != "" {
		_, _ = fmt.Fprintf(w, "backup: %s\n", backup)
	}
	if mode == "dry-run" {
		_, _ = fmt.Fprintln(w, "dry run: nothing was written")
	}
	return nil
}

func newMembershipsApplyCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "apply",
		Short: "Back up, then backfill league memberships (holds the ingest lease)",
	}
	cmd.Flags().String("league", "", "Legacy league for trusted records (default: the registry default)")
	cmd.Flags().String("backup-dir", "", "Directory for the verified pre-migration backup (required)")
	cmd.Flags().Int("batch-size", defaultMembershipBatchSize, "Rows per transaction")
	cmd.Flags().StringP("output", "o", "text", "Output format: text|json")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		output, err := checkOutputFlag(cmd)
		if err != nil {
			return err
		}
		backupDir, _ := cmd.Flags().GetString("backup-dir")
		batchSize, _ := cmd.Flags().GetInt("batch-size")
		if strings.TrimSpace(backupDir) == "" {
			return NewExitError(2, fmt.Errorf("--backup-dir is required"))
		}
		if batchSize <= 0 {
			return NewExitError(2, fmt.Errorf("--batch-size must be > 0"))
		}
		cmd.SilenceUsage = true
		cfg, store, err := openMembershipStore(cmd, d)
		if err != nil {
			return err
		}
		defer func() { _ = store.Close() }()
		flag, _ := cmd.Flags().GetString("league")
		league, err := legacyLeague(cfg, flag)
		if err != nil {
			return NewExitError(2, err)
		}
		ctx := ctxOf(cmd)
		runID := "memberships-" + d.Now().UTC().Format("20060102T150405Z")
		release, checkpoint, err := acquireOperatorLease(ctx, d, cfg, "storage-"+runID)
		if err != nil {
			return err
		}
		defer release()

		// Plan under the lease so no ingest write lands between plan and apply.
		plan, err := store.PlanBackfill(ctx, league)
		if err != nil {
			return NewExitError(1, err)
		}
		backup := ""
		if len(plan.Changes) > 0 {
			backup, err = writeMembershipBackup(backupDir, runID, d.Now().UTC().Format("2006-01-02T15:04:05Z"), plan)
			if err != nil {
				return NewExitError(1, fmt.Errorf("pre-migration backup: %w (nothing was written)", err))
			}
			written, batches, err := store.ApplyBackfill(ctx, plan.Changes, batchSize, checkpoint)
			if err != nil {
				return NewExitError(1, fmt.Errorf("backfill stopped after %d rows in %d batches: %w (re-run to resume; rollback with --backup %s)", written, batches, err, backup))
			}
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "backfill wrote %d rows in %d batches\n", written, batches)
		}
		return writePlan(cmd.OutOrStdout(), output, "apply", plan, backup)
	}
	return cmd
}

// writeMembershipBackup writes the backup atomically with owner-only
// permissions, then reads it back and verifies it before returning: a
// backfill never writes without a backup that is known to restore.
func writeMembershipBackup(dir, runID, createdAt string, plan domain.MembershipPlan) (string, error) {
	changes, err := json.Marshal(plan.Changes)
	if err != nil {
		return "", fmt.Errorf("encode changes: %w", err)
	}
	sum := sha256.Sum256(changes)
	b := membershipBackup{
		Format: membershipBackupFormat, Version: 1, RunID: runID, CreatedAt: createdAt,
		LegacyLeague: plan.LegacyLeague, SHA256: hex.EncodeToString(sum[:]), Changes: plan.Changes,
	}
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode backup: %w", err)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("create backup dir: %w", err)
	}
	path := filepath.Join(dir, runID+".json")
	if _, err := os.Stat(path); err == nil {
		return "", fmt.Errorf("backup %s already exists", path)
	}
	tmp, err := os.CreateTemp(dir, ".memberships-*.json")
	if err != nil {
		return "", fmt.Errorf("create backup: %w", err)
	}
	fail := func(e error) (string, error) {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return "", e
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		return fail(fmt.Errorf("write backup: %w", err))
	}
	if err := tmp.Sync(); err != nil {
		return fail(fmt.Errorf("sync backup: %w", err))
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return "", fmt.Errorf("close backup: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		_ = os.Remove(tmp.Name())
		return "", fmt.Errorf("persist backup: %w", err)
	}
	got, err := readMembershipBackup(path)
	if err != nil {
		return "", fmt.Errorf("verify backup: %w", err)
	}
	if len(got.Changes) != len(plan.Changes) {
		return "", fmt.Errorf("verify backup: %d changes read back, %d planned", len(got.Changes), len(plan.Changes))
	}
	return path, nil
}

// readMembershipBackup reads a backup and verifies its format and checksum.
func readMembershipBackup(path string) (membershipBackup, error) {
	var b membershipBackup
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return b, fmt.Errorf("read backup: %w", err)
	}
	if err := json.Unmarshal(data, &b); err != nil {
		return b, fmt.Errorf("parse backup: %w", err)
	}
	if b.Format != membershipBackupFormat || b.Version != 1 {
		return b, fmt.Errorf("not a membership backfill backup (format %q, version %d)", b.Format, b.Version)
	}
	changes, err := json.Marshal(b.Changes)
	if err != nil {
		return b, fmt.Errorf("encode changes: %w", err)
	}
	sum := sha256.Sum256(changes)
	if hex.EncodeToString(sum[:]) != b.SHA256 {
		return b, fmt.Errorf("backup checksum mismatch: the file is corrupt or was edited")
	}
	return b, nil
}

func newMembershipsReclassifyCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "reclassify",
		Short: "Re-run the competition classifier over stored memberships (issue #667)",
		Long: `Competition reclassification of stored stories (issue #667 / HS-062).

The command re-runs the current competition classifier over every stored,
assigned story (or those of --source), offline, from stored metadata only:
title, summary, URL, source ID, stored feed categories and the source's
configured leagues (the stored hints). It never fetches articles and never
quarantines: a story the current classifier withholds is reported as
'review' and left exactly as it is.

Each story is planned as:

  keep      the stored membership is what the current classifier computes
  rematch   the membership is rewritten (story_data.competitions and the
            league index), e.g. an evidence-free college feed item stored
            as NFL before the fix of issue #665
  review    the current classifier withholds the stored text: untouched,
            reported for review
  no_hints  a legacy row without stored hints: untouched
  unassigned  not an assigned membership row: untouched

Without --apply this is a dry run and performs no writes. --apply requires
--ruleset (the competition ruleset version the dry run was reviewed under)
and --backup-dir. It holds the distributed ingest lease, writes a verified
JSON backup of every affected row before any mutation, refuses to change
more than --max-changes stories, and writes in transactions of
--batch-size. Rows changed since the plan are left alone. Undo a run with:

  huddlescope storage memberships rollback --backup FILE`,
	}
	cmd.Flags().Bool("apply", false, "Write the plan: rewrite the memberships of the rematch stories (requires --ruleset and --backup-dir)")
	cmd.Flags().StringArray("source", nil, "Limit the run to this source ID (repeatable; default: every source)")
	cmd.Flags().String("ruleset", "", "Expected competition ruleset version (required with --apply)")
	cmd.Flags().String("backup-dir", "", "Directory for the pre-apply backup (required with --apply)")
	cmd.Flags().Int("batch-size", defaultMembershipBatchSize, "Rows per transaction")
	cmd.Flags().Int("max-changes", application.DefaultReclassifyMaxChanges, "Refuse an apply that would change more stories than this")
	cmd.Flags().StringP("output", "o", "text", "Output format: text|json")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		output, err := checkOutputFlag(cmd)
		if err != nil {
			return err
		}
		sources, _ := cmd.Flags().GetStringArray("source")
		ruleset, _ := cmd.Flags().GetString("ruleset")
		backupDir, _ := cmd.Flags().GetString("backup-dir")
		batchSize, _ := cmd.Flags().GetInt("batch-size")
		maxChanges, _ := cmd.Flags().GetInt("max-changes")
		apply, _ := cmd.Flags().GetBool("apply")
		cmd.SilenceUsage = true
		if batchSize <= 0 {
			return NewExitError(2, fmt.Errorf("--batch-size must be > 0"))
		}
		if maxChanges <= 0 {
			return NewExitError(2, fmt.Errorf("--max-changes must be > 0"))
		}
		if apply && strings.TrimSpace(ruleset) == "" {
			return NewExitError(2, fmt.Errorf("--apply requires --ruleset"))
		}
		if apply && strings.TrimSpace(backupDir) == "" {
			return NewExitError(2, fmt.Errorf("--apply requires --backup-dir"))
		}
		cfg, store, err := openMembershipStore(cmd, d)
		if err != nil {
			return err
		}
		defer func() { _ = store.Close() }()
		classifier, err := cfg.CompetitionClassifier()
		if err != nil {
			return NewExitError(1, fmt.Errorf("build competition classifier: %w", err))
		}
		if apply && classifier.Version() != strings.TrimSpace(ruleset) {
			return NewExitError(2, fmt.Errorf("--ruleset %s does not match the loaded competition ruleset %s; review a dry run under the loaded ruleset first", ruleset, classifier.Version()))
		}
		registry := cfg.SourceRegistry()
		planner := domain.CompetitionReclassifyPlanner{
			Classifier: classifier,
			PolicyFor: func(sourceID string) (domain.AdmissionPolicy, bool) {
				src, ok := registry.Get(sourceID)
				if !ok {
					return domain.AdmissionStrict, false
				}
				return src.EffectiveAdmission(), true
			},
		}
		records, err := store.ListClassifiableStories(ctxOf(cmd))
		if err != nil {
			return NewExitError(1, err)
		}
		if len(sources) > 0 {
			want := map[string]bool{}
			for _, s := range sources {
				want[strings.TrimSpace(s)] = true
			}
			var scoped []domain.StoredClassifiableRecord
			for _, r := range records {
				if want[r.SourceID] {
					scoped = append(scoped, r)
				}
			}
			records = scoped
		}
		plan := planner.Plan(records)
		mode := "dry-run"
		backup := ""
		if apply {
			if len(plan.Changes) > maxChanges {
				return NewExitError(3, fmt.Errorf("the plan would rewrite %d stories, above --max-changes %d; review the dry run and raise the bound deliberately", len(plan.Changes), maxChanges))
			}
			ctx := ctxOf(cmd)
			runID := "memberships-reclassify-" + d.Now().UTC().Format("20060102T150405Z")
			release, checkpoint, err := acquireOperatorLease(ctx, d, cfg, "storage-"+runID)
			if err != nil {
				return err
			}
			defer release()
			if len(plan.Changes) > 0 {
				backup, err = writeMembershipBackup(backupDir, runID, d.Now().UTC().Format("2006-01-02T15:04:05Z"), domain.MembershipPlan{Changes: plan.Changes})
				if err != nil {
					return NewExitError(1, fmt.Errorf("pre-apply backup: %w (nothing was written)", err))
				}
				written, batches, err := store.ApplyBackfill(ctx, plan.Changes, batchSize, checkpoint)
				if err != nil {
					return NewExitError(1, fmt.Errorf("reclassify stopped after %d rows in %d batches: %w (re-run to resume; rollback with --backup %s)", written, batches, err, backup))
				}
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "reclassify wrote %d rows in %d batches\n", written, batches)
			}
			mode = "apply"
		}
		return writeReclassifyPlan(cmd.OutOrStdout(), output, mode, plan, backup)
	}
	return cmd
}

// writeReclassifyPlan reports a competition reclassification plan as text or
// JSON. The dry run lists every rematch and review item; nothing is written.
func writeReclassifyPlan(w io.Writer, output, mode string, plan domain.CompetitionReclassifyPlan, backup string) error {
	if output == "json" {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(struct {
			Mode           string                           `json:"mode"`
			RunType        string                           `json:"runType"`
			RulesetVersion string                           `json:"rulesetVersion"`
			Backup         string                           `json:"backup,omitempty"`
			Counts         map[string]int                   `json:"counts"`
			Plan           domain.CompetitionReclassifyPlan `json:"plan"`
		}{mode, "competition-reclassify", plan.RulesetVersion, backup, plan.Counts(), plan})
	}
	counts := plan.Counts()
	_, _ = fmt.Fprintf(w, "competition reclassification (%s): ruleset %s, %d stories planned as rematch\n", mode, plan.RulesetVersion, len(plan.Changes))
	actions := []string{domain.ReclassifyActionRematch, domain.ReclassifyActionReview, domain.ReclassifyActionKeep, domain.ReclassifyActionNoHints, domain.ReclassifyActionUnassigned}
	for _, a := range actions {
		if counts[a] > 0 {
			_, _ = fmt.Fprintf(w, "  %-12s %d\n", a, counts[a])
		}
	}
	if len(plan.Changes) > 0 {
		_, _ = fmt.Fprintln(w, "\nrematch (stored primary -> new primary):")
		for _, it := range plan.Items {
			if it.Action != domain.ReclassifyActionRematch {
				continue
			}
			before, after := "", ""
			if it.Before != nil {
				before = it.Before.Primary
			}
			if it.After != nil {
				after = it.After.Primary
			}
			_, _ = fmt.Fprintf(w, "  %-32s %s -> %s  %s\n", it.SourceID, before, after, it.URL)
		}
	}
	if backup != "" {
		_, _ = fmt.Fprintf(w, "backup: %s\n", backup)
	}
	if mode == "dry-run" {
		_, _ = fmt.Fprintln(w, "dry run: nothing was written")
	}
	return nil
}

func newMembershipsValidateCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Check that every row is backfilled and the league index is consistent",
	}
	cmd.Flags().StringP("output", "o", "text", "Output format: text|json")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		output, err := checkOutputFlag(cmd)
		if err != nil {
			return err
		}
		cmd.SilenceUsage = true
		cfg, store, err := openMembershipStore(cmd, d)
		if err != nil {
			return err
		}
		defer func() { _ = store.Close() }()
		var known []string
		if cfg.Competitions != nil {
			known = cfg.Competitions.Leagues()
		}
		v, err := store.Validate(ctxOf(cmd), known)
		if err != nil {
			return NewExitError(1, err)
		}
		problems := v.Problems()
		w := cmd.OutOrStdout()
		if output == "json" {
			enc := json.NewEncoder(w)
			enc.SetIndent("", "  ")
			if err := enc.Encode(struct {
				domain.MembershipValidation
				OK       bool     `json:"ok"`
				Problems []string `json:"problems,omitempty"`
			}{v, len(problems) == 0, problems}); err != nil {
				return err
			}
		} else {
			for _, t := range []struct {
				name   string
				counts map[string]int
			}{{"stories", v.Stories}, {"articles", v.Articles}} {
				_, _ = fmt.Fprintf(w, "%-9s", t.name)
				for _, st := range domain.MembershipStatuses {
					_, _ = fmt.Fprintf(w, "  %s %d", st.Label(), t.counts[st.Label()])
				}
				_, _ = fmt.Fprintln(w)
			}
			if len(problems) == 0 {
				_, _ = fmt.Fprintln(w, "ok: memberships are complete and the league index is consistent")
			}
			for _, p := range problems {
				_, _ = fmt.Fprintf(w, "problem: %s\n", p)
			}
		}
		if len(problems) > 0 {
			return NewExitError(1, fmt.Errorf("league memberships are not ready for cutover: %s", strings.Join(problems, "; ")))
		}
		return nil
	}
	return cmd
}

func newMembershipsRollbackCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "rollback",
		Short: "Restore the rows of one backfill apply from its backup",
	}
	cmd.Flags().String("backup", "", "Backup file written by the apply (required)")
	cmd.Flags().Int("batch-size", defaultMembershipBatchSize, "Rows per transaction")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		path, _ := cmd.Flags().GetString("backup")
		batchSize, _ := cmd.Flags().GetInt("batch-size")
		if strings.TrimSpace(path) == "" {
			return NewExitError(2, fmt.Errorf("--backup is required"))
		}
		if batchSize <= 0 {
			return NewExitError(2, fmt.Errorf("--batch-size must be > 0"))
		}
		cmd.SilenceUsage = true
		b, err := readMembershipBackup(path)
		if err != nil {
			return NewExitError(1, err)
		}
		cfg, store, err := openMembershipStore(cmd, d)
		if err != nil {
			return err
		}
		defer func() { _ = store.Close() }()
		ctx := ctxOf(cmd)
		release, _, err := acquireOperatorLease(ctx, d, cfg, "storage-rollback-"+b.RunID)
		if err != nil {
			return err
		}
		defer release()
		n, err := store.Restore(ctx, b.Changes, batchSize)
		if err != nil {
			return NewExitError(1, fmt.Errorf("rollback stopped after %d rows: %w (re-run to resume)", n, err))
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "rollback of %s: restored %d of %d rows (rows changed since the apply are left alone)\n",
			b.RunID, n, len(b.Changes))
		return nil
	}
	return cmd
}

func newMembershipsReindexCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "reindex",
		Short: "Rebuild the league index from the memberships stored on the rows",
	}
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		cmd.SilenceUsage = true
		_, store, err := openMembershipStore(cmd, d)
		if err != nil {
			return err
		}
		defer func() { _ = store.Close() }()
		if err := store.RebuildIndex(ctxOf(cmd)); err != nil {
			return NewExitError(1, err)
		}
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), "league index rebuilt")
		return nil
	}
	return cmd
}
