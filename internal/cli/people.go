package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// NewPeopleCommand creates the `people` command group (issue #264 / NEWS-03).
func NewPeopleCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "people",
		Short: "Inspect dynamic people extraction",
	}
	cmd.AddCommand(newPeopleReportCommand(d))
	return cmd
}

// newPeopleReportCommand creates `people report`: a read-only diagnostic that
// runs people extraction over the stored stories and lists every candidate
// with its evidence and whether it is published. Use it to tune
// conf/entities.yaml.
func newPeopleReportCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "report",
		Short: "List extracted people candidates and why they are (not) published (read-only)",
		Long: `Run dynamic people extraction (issue #264) over the stored stories and list
the candidates, most mentioned first: the number of stories and distinct
sources that mention them, whether a strong signal (role, team possessive,
quote attribution) was found, and whether they are published.

Read-only: nothing is written to the database or the site. Tune the
heuristics in conf/entities.yaml (HSC_ENTITIES_FILE).`,
		Annotations: map[string]string{"commandType": "people_report"},
	}
	cmd.Flags().Int("limit", 50, "Maximum number of candidates to list (0: all)")
	cmd.Flags().Bool("rejected", false, "List only candidates that are not published")
	cmd.Flags().StringP("output", "o", "text", "Output format: text|json")

	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		limit, _ := cmd.Flags().GetInt("limit")
		onlyRejected, _ := cmd.Flags().GetBool("rejected")
		output, _ := cmd.Flags().GetString("output")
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
		repo, err := d.NewRepository(cfg.Storage())
		if err != nil {
			return NewExitError(1, fmt.Errorf("open repository: %w", err))
		}
		stories, err := repo.List()
		if err != nil {
			return NewExitError(1, fmt.Errorf("list stories: %w", err))
		}

		_, decisions := cfg.PersonExtractor(teams).AssignPeople(stories)
		// Issue #32: a malformed controlled entity registry fails the command
		// instead of silently losing disambiguation.
		if _, err := cfg.EntityRegistry(teams); err != nil {
			return err
		}
		var rows []domain.PersonDecision
		for _, dec := range decisions {
			if onlyRejected && dec.Published {
				continue
			}
			rows = append(rows, dec)
			if limit > 0 && len(rows) >= limit {
				break
			}
		}

		out := cmd.OutOrStdout()
		if output == "json" {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			return enc.Encode(struct {
				Stories    int                     `json:"stories"`
				Candidates int                     `json:"candidates"`
				Published  int                     `json:"published"`
				Rows       []domain.PersonDecision `json:"rows"`
			}{len(stories), len(decisions), countPublished(decisions), rows})
		}
		_, _ = fmt.Fprintf(out, "stories=%d candidates=%d published=%d\n", len(stories), len(decisions), countPublished(decisions))
		for _, r := range rows {
			state := "rejected"
			if r.Published {
				state = "published"
			}
			signal := ""
			if r.Registry {
				signal = " registry"
			} else if r.Strong {
				signal = " strong"
			}
			_, _ = fmt.Fprintf(out, "%-9s stories=%-4d sources=%-3d%s  %s\n", state, r.Stories, r.Sources, signal, r.Ref.Name)
		}
		return nil
	}
	return cmd
}

func countPublished(decisions []domain.PersonDecision) int {
	n := 0
	for _, d := range decisions {
		if d.Published {
			n++
		}
	}
	return n
}
