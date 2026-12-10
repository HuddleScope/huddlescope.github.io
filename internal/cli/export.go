package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/HuddleScope/huddlescope.github.io/internal/runner"
)

// NewExportCommand creates the export command.
func NewExportCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "export",
		Short: "Export stories to Hugo site (generate homepage.json and story pages)",
		Long: `Export stories to the Hugo site.

This command generates homepage.json and story pages for the Hugo site.

Examples:
  huddlescope export run                          # Run the export pipeline
  huddscope export run --dry-run                # Preview without committing
  huddscope export run --data-dir web/data        # Custom data directory`,
		Annotations: map[string]string{
			"commandType": "export",
		},
	}

	// Add subcommands
	cmd.AddCommand(
		NewExportRunCommand(d),
		NewExportAuditCommand(d),
	)

	return cmd
}

// NewExportRunCommand creates the export run subcommand.
func NewExportRunCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run the export pipeline",
		Long:  `Run the export pipeline to generate homepage.json, including the story page projection (issue #456).`,
		Annotations: map[string]string{
			"commandType": "export_run",
		},
	}

	// Add flags
	cmd.Flags().Bool("dry-run", false, "Run export without committing")
	cmd.Flags().String("data-dir", "", "Output directory for snapshot JSON (empty: use config DataDir)")
	cmd.Flags().String("data-file", "", "Output filename for snapshot JSON (empty: use config DataFile)")
	cmd.Flags().String("summary", "", "Optional path to write a JSON export summary (published/quarantined story counts and IDs)")
	cmd.Flags().String("media-dir", "", "Prepare images whose source permits copying into this directory (issue #322; empty: such images are omitted)")
	cmd.Flags().String("media-cache-dir", "", "Optional cache of prepared images between runs, for sources that permit caching (issue #322)")
	cmd.Flags().String("json-artifact", "", "After a successful commit, write the JSON-only v1 snapshot artifact (issue #454 / SNAP-05) to this .tar.gz path; empty disables it")

	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return runExport(cmd, d)
	}

	return cmd
}

func runExport(cmd *cobra.Command, d *Deps) error {
	// Get flags
	dryRun, _ := cmd.Flags().GetBool("dry-run")
	dataDir, _ := cmd.Flags().GetString("data-dir")
	dataFile, _ := cmd.Flags().GetString("data-file")
	summaryPath, _ := cmd.Flags().GetString("summary")
	mediaDir, _ := cmd.Flags().GetString("media-dir")
	mediaCacheDir, _ := cmd.Flags().GetString("media-cache-dir")
	jsonArtifact, _ := cmd.Flags().GetString("json-artifact")

	// Create runner
	r := runner.NewRunner(
		runner.WithOutput(cmd.OutOrStdout()),
		runner.WithErrorOutput(cmd.ErrOrStderr()),
		runner.WithLoadConfig(loadConfigFromFlags(cmd, d)),
		runner.WithNewRepository(d.NewRepository),
		runner.WithNewApp(d.NewApp),
		runner.WithNewPublisher(d.NewPublisher),
		runner.WithNewFetcher(d.NewFetcher),
		runner.WithNow(d.Now),
		runner.WithLoadHeartbeat(d.LoadHeartbeat),
	)

	// Run export
	result := r.RunExportWithMedia(cmd.Context(), dryRun, dataDir, dataFile, runner.MediaOptions{Dir: mediaDir, CacheDir: mediaCacheDir}, jsonArtifact)

	// Issue #262: write the summary even when the export failed, so the
	// workflow can report which stories were quarantined.
	if summaryPath != "" {
		if err := writeExportSummary(summaryPath, buildExportSummary(result)); err != nil {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: %v\n", err)
		}
	}

	if result.Error != nil {
		return result.Error
	}

	// Return error with exit code
	if result.ExitCode != 0 {
		return NewExitError(result.ExitCode, fmt.Errorf("export failed"))
	}

	return nil
}
