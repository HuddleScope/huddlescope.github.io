package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotregistry"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotv1"
)

// NewSnapshotCommand returns the `snapshot` command (issue #454 / SNAP-05):
// offline operations on the JSON-only v1 artifact. Building the artifact is
// part of `export run --json-artifact`; validate, inspect and restore never
// touch a database, Turso or credentials — they read one file.
func NewSnapshotCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "snapshot",
		Short: "Offline operations on JSON-only v1 snapshot artifacts",
		Long: "Validate, inspect and restore the immutable, versioned, JSON-only\n" +
			"snapshot artifact (schema/snapshot/v1). These operations need no storage\n" +
			"backend and no credentials: they read exactly one .tar.gz file.",
	}
	cmd.AddCommand(newSnapshotValidateCmd(), newSnapshotInspectCmd(), newSnapshotRestoreCmd(),
		newSnapshotPublishCmd(), newSnapshotResolveCmd(), newSnapshotCleanupCmd())
	return cmd
}

func newSnapshotValidateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "validate <artifact.tar.gz>",
		Short: "Validate a JSON snapshot artifact (fail closed)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			manifest, err := snapshotv1.Validate(args[0])
			if err != nil {
				return err
			}
			out, _ := json.MarshalIndent(manifest, "", "  ")
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "valid: %s\n%s\n", args[0], out)
			return nil
		},
	}
}

func newSnapshotInspectCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "inspect <artifact.tar.gz>",
		Short: "Print the manifest and document counts of a JSON snapshot artifact",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			manifest, err := snapshotv1.Inspect(args[0])
			if err != nil {
				return err
			}
			out, _ := json.MarshalIndent(manifest, "", "  ")
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(out))
			return nil
		},
	}
}

func newSnapshotRestoreCmd() *cobra.Command {
	var toDir string
	cmd := &cobra.Command{
		Use:   "restore <artifact.tar.gz>",
		Short: "Restore a JSON snapshot artifact into a directory",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if toDir == "" {
				return fmt.Errorf("--to is required")
			}
			manifest, err := snapshotv1.Restore(args[0], toDir)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "restored %s to %s (generation %s)\n", args[0], toDir, manifest.GenerationID)
			return nil
		},
	}
	cmd.Flags().StringVar(&toDir, "to", "", "Destination directory (created if missing)")
	return cmd
}

// snapshotRegistryClient builds the GHCR client for the publish/resolve/
// cleanup commands. Credentials come from the environment only (never
// echoed): HSC_GHCR_USER + HSC_GHCR_TOKEN (classic PAT with
// read:packages/write:packages, plus delete:packages for cleanup), or
// GITHUB_TOKEN in Actions with the repository owner as user.
func snapshotRegistryClient(repoFlag string) (*snapshotregistry.GHCR, error) {
	repo := repoFlag
	if repo == "" {
		repo = os.Getenv("HSC_SNAPSHOT_REPO")
	}
	if repo == "" {
		repo = snapshotregistry.DefaultRepo
	}
	user := os.Getenv("HSC_GHCR_USER")
	token := os.Getenv("HSC_GHCR_TOKEN")
	if user == "" && token != "" {
		user = os.Getenv("GITHUB_REPOSITORY_OWNER")
	}
	if token == "" {
		token = os.Getenv("GITHUB_TOKEN")
	}
	return snapshotregistry.NewGHCR(repo, user, token)
}

func newSnapshotPublishCmd() *cobra.Command {
	var repoFlag string
	var force bool
	cmd := &cobra.Command{
		Use:   "publish <artifact.tar.gz>",
		Short: "Publish a validated snapshot artifact to GHCR (verified, idempotent)",
		Long: "Validate the artifact (SNAP-05 rules), push it to the GHCR package under immutable " +
			"generation/revision tags, verify the upload (manifest + blob readback) and print the " +
			"delivery receipt. Requires HSC_GHCR_USER + HSC_GHCR_TOKEN (classic PAT, write:packages) " +
			"or GITHUB_TOKEN in Actions. A candidate older than the committed generation is refused " +
			"unless --force is set.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			reg, err := snapshotRegistryClient(repoFlag)
			if err != nil {
				return err
			}
			receipt, err := snapshotregistry.Publish(cmd.Context(), reg, args[0], time.Now().UTC(), force)
			if err != nil {
				return err
			}
			out, _ := json.MarshalIndent(receipt, "", "  ")
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "published %s\n%s\n", args[0], out)
			return nil
		},
	}
	cmd.Flags().StringVar(&repoFlag, "repo", "", "Package reference (default $HSC_SNAPSHOT_REPO or "+snapshotregistry.DefaultRepo+")")
	cmd.Flags().BoolVar(&force, "force", false, "Publish even when the candidate is older than the committed generation")
	return cmd
}

func newSnapshotResolveCmd() *cobra.Command {
	var repoFlag string
	var outDir string
	cmd := &cobra.Command{
		Use:   "resolve",
		Short: "Resolve the highest eligible committed generation (never a mutable tag)",
		Long: "List tags, parse producer metadata and select the highest eligible generation by " +
			"(dataAsOf, generatedAt, generationId). With --out, the artifact is pulled pinned to the " +
			"verified digest, validated and restored into the directory.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			reg, err := snapshotRegistryClient(repoFlag)
			if err != nil {
				return err
			}
			best, err := snapshotregistry.Resolve(cmd.Context(), reg, time.Now().UTC())
			if err != nil {
				return err
			}
			if best == nil {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "no eligible committed generation")
				return nil
			}
			out, _ := json.MarshalIndent(best, "", "  ")
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(out))
			if outDir == "" {
				return nil
			}
			blob, err := snapshotregistry.Pull(cmd.Context(), reg, best.Digest, best.Producer.ArchiveSHA256)
			if err != nil {
				return err
			}
			tmp, err := os.CreateTemp("", "snapshot-*.tar.gz")
			if err != nil {
				return err
			}
			tmpName := tmp.Name()
			defer func() { _ = os.Remove(tmpName) }()
			if _, err := tmp.Write(blob); err != nil {
				_ = tmp.Close()
				return err
			}
			if err := tmp.Close(); err != nil {
				return err
			}
			manifest, err := snapshotv1.Validate(tmpName)
			if err != nil {
				return fmt.Errorf("pulled artifact failed validation: %w", err)
			}
			if _, err := snapshotv1.Restore(tmpName, outDir); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "restored generation %s to %s\n", manifest.GenerationID, outDir)
			return nil
		},
	}
	cmd.Flags().StringVar(&repoFlag, "repo", "", "Package reference (default $HSC_SNAPSHOT_REPO or "+snapshotregistry.DefaultRepo+")")
	cmd.Flags().StringVar(&outDir, "out", "", "Optional directory to restore the resolved artifact into")
	return cmd
}

func newSnapshotCleanupCmd() *cobra.Command {
	var repoFlag string
	var olderThan time.Duration
	var apply bool
	cmd := &cobra.Command{
		Use:   "cleanup",
		Short: "Prune package versions older than the retention window (dry-run by default)",
		Long: "Apply the 14-day retention policy to the dedicated snapshot package only: age is " +
			"measured from the generation (data-as-of), artifacts whose hard expiry has not passed are " +
			"protected, and deletions are verified against a fresh version listing. Dry-run is the " +
			"default; --apply is the only path that deletes. Requires delete:packages (PAT) or a " +
			"repo-linked GITHUB_TOKEN with package admin.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			reg, err := snapshotRegistryClient(repoFlag)
			if err != nil {
				return err
			}
			report, err := snapshotregistry.Cleanup(cmd.Context(), reg, time.Now().UTC(), olderThan, apply)
			if err != nil {
				return err
			}
			out, _ := json.MarshalIndent(report, "", "  ")
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(out))
			if !apply {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "dry-run: no versions deleted (use --apply)")
			}
			if !report.OK() {
				return fmt.Errorf("cleanup reported %d unconfirmed deletion(s)", len(report.Failures))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&repoFlag, "repo", "", "Package reference (default $HSC_SNAPSHOT_REPO or "+snapshotregistry.DefaultRepo+")")
	cmd.Flags().DurationVar(&olderThan, "older-than", snapshotregistry.DefaultRetention, "Retention window (default 14d)")
	cmd.Flags().BoolVar(&apply, "apply", false, "Delete the candidate versions (default false = dry-run)")
	return cmd
}
