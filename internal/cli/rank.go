package cli

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/rankeval"
)

// defaultRankFixtures are the editorial ranking fixtures committed with the
// code (issue #30), relative to the repository root.
const defaultRankFixtures = "internal/rankeval/testdata/fixtures.yaml"

// NewRankCommand creates the `rank` command group (issue #30 / HS-030).
func NewRankCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "rank",
		Short: "Evaluate homepage ranking",
	}
	cmd.AddCommand(newRankEvalCommand(d))
	return cmd
}

// newRankEvalCommand creates `rank eval`: an offline check of the configured
// homepage ranking against the editorial fixtures, optionally compared with
// a candidate scoring file.
func newRankEvalCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "eval",
		Short: "Check homepage ranking against the editorial fixtures (offline, read-only)",
		Long: `Rank every case of the editorial fixtures with the configured scorer
(conf/scoring.yaml via HSC_SCORING_FILE, conf/evidence.yaml, outlets from
conf/sources.yaml, teams from conf/teams.yaml) and check each case's
expectations: which story ranks above which, rumor (unverified) labels,
independent origins, and team diversity at the top of the homepage.

With --candidate, the same fixtures are also ranked with a candidate scoring
file and the report compares the two: checks the candidate fixes or breaks,
and every story's score and rank before and after.

Offline and read-only: no database, no network, nothing written.
With --gate the command exits 1 when any check fails (the candidate's checks
when --candidate is given). CI runs it with --gate.`,
		Annotations: map[string]string{"commandType": "rank_eval"},
	}
	cmd.Flags().String("fixtures", defaultRankFixtures, "Editorial fixture file (YAML)")
	cmd.Flags().String("candidate", "", "Candidate scoring file to compare with the configured one")
	cmd.Flags().StringP("output", "o", "text", "Output format: text|json")
	cmd.Flags().BoolP("verbose", "v", false, "List every case and story, not only failures and changes")
	cmd.Flags().Bool("gate", false, "Exit 1 if any check fails")

	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		fixturesPath, _ := cmd.Flags().GetString("fixtures")
		candidate, _ := cmd.Flags().GetString("candidate")
		output, _ := cmd.Flags().GetString("output")
		verbose, _ := cmd.Flags().GetBool("verbose")
		gate, _ := cmd.Flags().GetBool("gate")
		if output != "text" && output != "json" {
			return fmt.Errorf("--output must be text or json")
		}

		cfg, err := loadConfigFromFlags(cmd, d)("", config.Overrides{})
		if err != nil {
			return NewExitError(1, fmt.Errorf("load config: %w", err))
		}
		teams, err := cfg.TeamRegistry()
		if err != nil {
			return NewExitError(1, err)
		}
		fixtures, err := rankeval.LoadFixtures(fixturesPath)
		if err != nil {
			return NewExitError(1, err)
		}
		evaluate := func(c config.Config) (rankeval.Report, error) {
			scorer, err := rankeval.NewScorer(c)
			if err != nil {
				return rankeval.Report{}, err
			}
			return rankeval.Evaluate(scorer, teams, fixtures)
		}
		current, err := evaluate(cfg)
		if err != nil {
			return NewExitError(1, err)
		}

		out := cmd.OutOrStdout()
		gated := current
		if candidate == "" {
			if output == "json" {
				if err := writeJSON(out, struct {
					Fixtures string          `json:"fixtures"`
					Report   rankeval.Report `json:"report"`
				}{fixturesPath, current}); err != nil {
					return err
				}
			} else if err := current.WriteText(out, verbose); err != nil {
				return err
			}
		} else {
			candCfg, err := cfg.WithScoringFile(candidate)
			if err != nil {
				return NewExitError(1, err)
			}
			cand, err := evaluate(candCfg)
			if err != nil {
				return NewExitError(1, err)
			}
			gated = cand
			cmp := rankeval.Compare(current, cand)
			if output == "json" {
				if err := writeJSON(out, struct {
					Fixtures   string              `json:"fixtures"`
					Configured string              `json:"configured"`
					Candidate  string              `json:"candidate"`
					Comparison rankeval.Comparison `json:"comparison"`
				}{fixturesPath, cfg.ScoringFile, candidate, cmp}); err != nil {
					return err
				}
			} else if err := cmp.WriteText(out, verbose); err != nil {
				return err
			}
		}
		if gate && gated.Failed > 0 {
			return NewExitError(1, fmt.Errorf("%d of %d ranking checks failed", gated.Failed, gated.Checks))
		}
		return nil
	}
	return cmd
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
