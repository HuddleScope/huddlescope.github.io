package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

const (
	cliName = "huddlescope"
)

// cliVersion is a package-level variable (not a const) so that build-time
// stamping via `go build -ldflags "-X .../internal/cli.cliVersion=X.Y.Z"`
// can override the default. The default below is the source-of-truth version
// for builds that do not pass a stamp (e.g., local `make build`).
//
// Issue #161 (reproducible builds & version stamping) / #203 (release
// binaries) depend on this being a `var`: the Go linker's `-X` flag cannot
// override a constant.
var cliVersion = "0.3.0"

// cliCommit is a package-level variable (not a const) so that build-time
// stamping via `go build -ldflags "-X .../internal/cli.cliCommit=<sha>"`
// can override the default. The default is "unknown" so unstamped local
// builds report a clearly-non-release revision rather than a stale value.
var cliCommit = "unknown"

// cliBuiltAt is a package-level variable (not a const) so that build-time
// stamping via `go build -ldflags "-X .../internal/cli.cliBuiltAt=<stamp>"`
// can override the default. It holds a deterministic build-time stamp (see
// Makefile / scripts/resolve-version.sh); the default is "dev" for local
// builds without a stamp. A deterministic stamp (sourced from
// SOURCE_DATE_EPOCH or the commit timestamp) is what makes release builds
// byte-reproducible across identical toolchain + flags (issue #161 AC-3).
var cliBuiltAt = "dev"

// NewRootCommand creates the root Cobra command.
func NewRootCommand(opts ...Option) *cobra.Command {
	d := NewDeps(opts...)
	if err := d.Validate(); err != nil {
		panic(fmt.Sprintf("CLI dependency configuration error: %v", err))
	}

	rootCmd := &cobra.Command{
		Use:   cliName,
		Short: "HuddleScope unified CLI for ingest, export, and heartbeat operations",
		Long: `HuddleScope CLI - Unified tool for news aggregation, homepage generation, and system health monitoring.

Usage:
  huddlescope [command] [flags]

Available Commands:
  ingest      Run the ingestion pipeline (fetch feeds, group stories, score and rank)
  export      Export stories to Hugo site (generate homepage.json and story pages)
  heartbeat   Check heartbeat health and staleness
  retention   Run retention: export expiring rows to a package, archive, restore
  publish     Publish gate and manifest operations (offline, no DB)
  config      Validate and display configuration
  relevance   Shadow-run the NFL relevance gate on mixed-sport feeds (read-only)
  games       League scoreboard strip data (ESPN's unofficial API)
  catalog     Build and verify league reference catalogs (release assets)
  version     Show CLI version information

Global Flags:
      --config PATH           Path to config file (.env format)
      --sources-file PATH     Absolute path to a YAML sources file or directory
      --teams-file PATH       Absolute path to a YAML teams file or directory
      --log-level LEVEL       Log level: debug, info, warn, error (default: info)
      --timeout DUR           Request timeout (e.g., 30s, 1m)

Configuration precedence (highest wins):
  1. CLI flags (--config, --sources-file, --teams-file, --log-level, --timeout)
  2. Environment variables (HSC_*, TURSO_*)
  3. --config file values (KEY=VALUE lines)
  4. Built-in defaults

Sources/teams files are expected to be ABSOLUTE paths when set explicitly
(e.g., /etc/huddlescope/sources.yaml). Relative paths are rejected for input
files in all envs and for output paths in production (see docs/portable-deployment.md).

For more information, visit https://huddlescope.github.io/
`,
		Annotations: map[string]string{
			"commandType": "root",
		},
	}

	// Add persistent flags
	rootCmd.PersistentFlags().String("config", "", "Path to config file (.env format)")
	rootCmd.PersistentFlags().String("sources-file", "", "Absolute path to a YAML sources file or directory (issue #400; wins over HSC_SOURCES_FILE and --config file)")
	rootCmd.PersistentFlags().String("teams-file", "", "Absolute path to a YAML teams file or directory (issue #515; wins over HSC_TEAMS_FILE and --config file)")
	rootCmd.PersistentFlags().String("log-level", "info", "Log level: debug, info, warn, error")
	rootCmd.PersistentFlags().String("timeout", "", "Request timeout (e.g., 30s, 1m)")

	// Add commands
	rootCmd.AddCommand(NewIngestCommand(d))
	rootCmd.AddCommand(NewExportCommand(d))
	rootCmd.AddCommand(NewSnapshotCommand())
	rootCmd.AddCommand(NewHeartbeatCommand(d))
	rootCmd.AddCommand(NewRetentionCommand(d))
	rootCmd.AddCommand(NewConfigCommand(d))
	rootCmd.AddCommand(NewPublishCommand(d))
	rootCmd.AddCommand(NewPeopleCommand(d))
	rootCmd.AddCommand(NewTagsCommand(d))
	rootCmd.AddCommand(NewClusterCommand(d))
	rootCmd.AddCommand(NewGamesCommand(d))
	rootCmd.AddCommand(NewRankCommand(d))
	rootCmd.AddCommand(NewRelevanceCommand(d))
	rootCmd.AddCommand(NewStorageCommand(d))
	rootCmd.AddCommand(NewCatalogCommand(d))
	rootCmd.AddCommand(NewEntitiesCommand(d))
	rootCmd.AddCommand(NewVersionCommand(d))
	rootCmd.AddCommand(NewUsageCommand(d))

	return rootCmd
}

// Execute executes the root command.
func Execute(opts ...Option) error {
	rootCmd := NewRootCommand(opts...)
	return rootCmd.Execute()
}

// ExecuteC executes the root command with arguments.
func ExecuteC(args []string, opts ...Option) error {
	rootCmd := NewRootCommand(opts...)
	rootCmd.SetArgs(args)
	return rootCmd.Execute()
}
