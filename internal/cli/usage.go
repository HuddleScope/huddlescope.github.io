package cli

import (
	"github.com/spf13/cobra"

	"github.com/HuddleScope/huddlescope.github.io/internal/runner"
)

// NewUsageCommand creates the usage command (issue #533, DB-PERF-07c): the
// operator-facing verification surface for the read-consumption budget.
//
// It renders the configured budget policy (quota, target, reserve, cadence,
// cycle allowance, thresholds, window and reset instant) and, when a usage
// source file is available, the computed budget status: remaining
// allowance, burn rate, projection, predicted exhaustion and the metric's
// source, observation time and confidence. The command is read-only: it
// never reads or writes the alert state, so verifying the budget never
// perturbs the run alerts.
func NewUsageCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "usage",
		Short: "Show read-consumption budget policy and status",
		Long: `Show the configured read-consumption budget policy and, when a usage
source file is available, the computed budget status.

The status carries the remaining allowance, the billing-window reset time,
the burn rate and projection, the predicted exhaustion and the metric's
source, observation time and confidence. Only budget numbers, times and
telemetry provenance are rendered — never credentials.

Examples:
  huddlescope usage                              # policy + configured usage source
  huddlescope usage --usage-file usage.json      # verify a specific usage file`,
		Annotations: map[string]string{
			"commandType": "usage",
		},
	}
	cmd.Flags().String("usage-file", "", "Path to an operator-provided usage JSON file (overrides HSC_USAGE_OPERATOR_FILE)")

	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		usageFile, _ := cmd.Flags().GetString("usage-file")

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

		return r.ShowUsage(cmd.Context(), usageFile, cmd.OutOrStdout())
	}

	return cmd
}
