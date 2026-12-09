package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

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
	cmd.AddCommand(newSnapshotValidateCmd(), newSnapshotInspectCmd(), newSnapshotRestoreCmd())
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
