package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/HuddleScope/huddlescope.github.io/internal/clustereval"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// defaultClusterCorpus is the labelled corpus committed with the code
// (issue #268), relative to the repository root.
const defaultClusterCorpus = "internal/clustereval/testdata/corpus.json"

// NewClusterCommand creates the `cluster` command group (issue #268 / NEWS-07).
func NewClusterCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cluster",
		Short: "Measure story clustering",
	}
	cmd.AddCommand(newClusterEvalCommand(d))
	return cmd
}

// newClusterEvalCommand creates `cluster eval`: an offline measurement of the
// configured clusterer against the labelled corpus, side by side with the
// pre-#268 baseline.
func newClusterEvalCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "eval",
		Short: "Score story clustering against the labelled corpus (offline, read-only)",
		Long: `Cluster every case of the labelled corpus with the configured clusterer
(conf/clustering.yaml, HSC_CLUSTERING_FILE) and report pairwise precision,
recall and F1, next to the pre-#268 baseline clusterer. Error pairs (wrong and
missed merges) are listed with the clusterer's scores for the pair and the
JoinDecision that placed the newer article.

Teams and people are attached with the configured extractors
(conf/teams.yaml, conf/entities.yaml), as in production.

Offline and read-only: no database, no network, nothing written.
With --gate the command fails when the configured clusterer has a lower F1
or a lower precision than the baseline (used by CI).`,
		Annotations: map[string]string{"commandType": "cluster_eval"},
	}
	cmd.Flags().String("corpus", defaultClusterCorpus, "Labelled corpus file (JSON)")
	cmd.Flags().Int("errors", 20, "Maximum number of error pairs to list (-1: all)")
	cmd.Flags().StringP("output", "o", "text", "Output format: text|json")
	cmd.Flags().Bool("gate", false, "Exit 1 if F1 or precision is below the baseline")

	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		corpusPath, _ := cmd.Flags().GetString("corpus")
		maxErrors, _ := cmd.Flags().GetInt("errors")
		output, _ := cmd.Flags().GetString("output")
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
		corpus, err := clustereval.LoadCorpus(corpusPath)
		if err != nil {
			return NewExitError(1, err)
		}

		articles := clustereval.Enricher{Teams: teams, People: cfg.PersonExtractor(teams)}.Articles(corpus)
		tuned := cfg.ClustererSettings()
		baseline := domain.NewClusterer()
		baseline.TemporalWindow = tuned.TemporalWindow
		baseline.EntityAffinityMin = tuned.EntityAffinityMin

		cur := clustereval.Evaluate(tuned, corpus, articles)
		base := clustereval.Evaluate(baseline, corpus, articles)
		regressed := cur.F1 < base.F1 || cur.Precision < base.Precision

		out := cmd.OutOrStdout()
		if output == "json" {
			if maxErrors >= 0 && maxErrors < len(cur.Errors) {
				cur.Errors = cur.Errors[:maxErrors]
			}
			base.Errors = nil
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			if err := enc.Encode(struct {
				Corpus    string             `json:"corpus"`
				Baseline  clustereval.Report `json:"baseline"`
				Current   clustereval.Report `json:"current"`
				Regressed bool               `json:"regressed"`
			}{corpusPath, base, cur, regressed}); err != nil {
				return err
			}
		} else {
			_, _ = fmt.Fprintf(out, "Baseline (pre-#268): precision=%.4f recall=%.4f F1=%.4f\n", base.Precision, base.Recall, base.F1)
			_, _ = fmt.Fprintf(out, "Delta vs baseline:   precision=%+.4f recall=%+.4f F1=%+.4f\n\n",
				cur.Precision-base.Precision, cur.Recall-base.Recall, cur.F1-base.F1)
			if err := cur.WriteText(out, maxErrors); err != nil {
				return err
			}
		}
		if gate && regressed {
			return NewExitError(1, fmt.Errorf("clustering regressed against the baseline: F1 %.4f vs %.4f, precision %.4f vs %.4f",
				cur.F1, base.F1, cur.Precision, base.Precision))
		}
		return nil
	}
	return cmd
}
