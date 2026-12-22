package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/games"
)

// NewGamesCommand creates the games command: the build-time scoreboard strip
// data (issue #640 / HS-045). The command is offline apart from the ESPN
// scoreboard fetches it is built around; it opens no storage backend.
func NewGamesCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "games",
		Short: "League scoreboard strip data (ESPN's unofficial API)",
		Long: `Build the league pages' scoreboard strip data (web/data/games.json).

The strip is optional display data: a league with no resolvable matchday
gets no entry, and the site hides the strip. Fetch failures degrade
silently (the command warns and keeps going). See docs/games-strip.md.`,
		Annotations: map[string]string{
			"commandType": "games",
		},
	}
	cmd.AddCommand(newGamesFetchCommand(d))
	return cmd
}

func newGamesFetchCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "fetch",
		Short: "Fetch the current/upcoming matchday per enabled league into games.json",
		Long: `Fetch each active league's scoreboard from ESPN's unofficial site API,
resolve the matchday to show (the 24 h week-completion grace period) and
write games.json into --data-dir.

Examples:
  huddlescope games fetch --data-dir web/data
  huddlescope games fetch --data-dir web/data --now 2026-12-22T14:00:00Z`,
		Annotations: map[string]string{
			"commandType": "games_fetch",
		},
	}
	cmd.Flags().String("data-dir", "", "Directory games.json is written into (required)")
	cmd.Flags().String("games-file", "conf/games.yaml", "Path to the games configuration (absolute path when set)")
	cmd.Flags().String("now", "", "Resolve matchdays as of this RFC3339 instant (default: time.Now; tests pin it)")

	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return runGamesFetch(cmd, d)
	}
	return cmd
}

func runGamesFetch(cmd *cobra.Command, d *Deps) error {
	dataDir, _ := cmd.Flags().GetString("data-dir")
	gamesFile, _ := cmd.Flags().GetString("games-file")
	nowFlag, _ := cmd.Flags().GetString("now")
	if dataDir == "" {
		return NewExitError(2, fmt.Errorf("games fetch: --data-dir is required"))
	}
	if !filepath.IsAbs(gamesFile) {
		// Input files follow the repository rule: explicit paths are absolute
		// (docs/portable-deployment.md); the default is repo-relative.
		if gamesFile != "conf/games.yaml" {
			return NewExitError(2, fmt.Errorf("games fetch: --games-file must be an absolute path: %s", gamesFile))
		}
	}
	now := time.Now().UTC()
	if nowFlag != "" {
		parsed, err := time.Parse(time.RFC3339, nowFlag)
		if err != nil {
			return NewExitError(2, fmt.Errorf("games fetch: --now: %w", err))
		}
		now = parsed.UTC()
	}

	// Load the league registry and the team identities through the standard
	// config loader (Offline: no storage, no credentials — like
	// `snapshot project`, issue #457).
	cfg, err := loadConfigFromFlags(cmd, d)("", config.Overrides{Offline: true})
	if err != nil {
		return NewExitError(1, fmt.Errorf("games fetch: loading configuration: %w", err))
	}
	gamesCfg, err := games.LoadGamesConfig(gamesFile)
	if err != nil {
		return NewExitError(1, err)
	}
	if !gamesCfg.Enabled {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), "games: disabled in", gamesFile)
		return nil
	}

	// Only active leagues get a strip (a disabled league's pages show
	// "Coverage paused", not a scoreboard).
	active := map[string]bool{}
	if cfg.Competitions != nil {
		for _, id := range cfg.Competitions.Active() {
			active[id] = true
		}
	}
	var selected []games.LeagueConfig
	for _, l := range gamesCfg.Leagues {
		if len(active) > 0 && !active[l.League] {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "games: skipping %s (league not active)\n", l.League)
			continue
		}
		selected = append(selected, l)
	}
	gamesCfg.Leagues = selected

	teams := make([]games.TeamIdentity, 0, len(cfg.Teams))
	for _, t := range cfg.Teams {
		teams = append(teams, games.TeamIdentity{Name: t.Name, Slug: t.Slug, League: t.League})
	}

	// 0750: the data dir holds only the public games.json projection.
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		return NewExitError(1, fmt.Errorf("games fetch: creating %s: %w", dataDir, err))
	}
	out, warns := games.Build(cmd.Context(), gamesCfg, teams, now)
	for _, w := range warns {
		// Silent degradation, loud in the build log only.
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "games: warning: %v\n", w)
	}
	if err := games.WriteGamesJSON(filepath.Join(dataDir, "games.json"), out); err != nil {
		return NewExitError(1, err)
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "games: wrote %s (%d leagues)\n", filepath.Join(dataDir, "games.json"), len(out.Leagues))
	return nil
}
