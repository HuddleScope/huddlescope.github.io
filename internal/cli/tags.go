package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// NewTagsCommand creates the `tags` command group (issue #265 / NEWS-04).
func NewTagsCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tags",
		Short: "Inspect dynamic topic tags",
	}
	cmd.AddCommand(newTagsReportCommand(d))
	return cmd
}

// newTagsReportCommand creates `tags report`: a read-only diagnostic listing
// topic candidates with their story/source counts and publication state. Use
// it to tune the tags section of conf/entities.yaml.
func newTagsReportCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "report",
		Short: "List topic tag candidates and why they are (not) published (read-only)",
		Long: `Run dynamic topic extraction (issue #265) over the stored stories (after
people extraction, as the export does) and list the terms, most used first:
the number of stories and distinct sources that use them, and whether they
are published as topic tags.

Read-only: nothing is written to the database or the site. Tune the tags
section of conf/entities.yaml (HSC_ENTITIES_FILE).`,
		Annotations: map[string]string{"commandType": "tags_report"},
	}
	cmd.Flags().Int("limit", 50, "Maximum number of terms to list (0: all)")
	cmd.Flags().Bool("published", false, "List only published topics")
	cmd.Flags().StringP("output", "o", "text", "Output format: text|json")

	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		limit, _ := cmd.Flags().GetInt("limit")
		onlyPublished, _ := cmd.Flags().GetBool("published")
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
		people, _ := cfg.PersonExtractor(teams).AssignPeople(stories)
		for i := range stories {
			stories[i].People = domain.MergeEntityRefs(stories[i].People, people[stories[i].ID])
		}
		_, decisions := cfg.TopicExtractor(teams).AssignTopics(stories)

		published := 0
		var rows []domain.TopicDecision
		for _, dec := range decisions {
			if dec.Published {
				published++
			}
			if onlyPublished && !dec.Published {
				continue
			}
			if limit <= 0 || len(rows) < limit {
				rows = append(rows, dec)
			}
		}
		out := cmd.OutOrStdout()
		if output == "json" {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			return enc.Encode(struct {
				Stories   int                    `json:"stories"`
				Terms     int                    `json:"terms"`
				Published int                    `json:"published"`
				Rows      []domain.TopicDecision `json:"rows"`
			}{len(stories), len(decisions), published, rows})
		}
		_, _ = fmt.Fprintf(out, "stories=%d terms=%d published=%d\n", len(stories), len(decisions), published)
		for _, r := range rows {
			state := "rejected"
			if r.Published {
				state = "published"
			}
			_, _ = fmt.Fprintf(out, "%-9s stories=%-4d sources=%-3d %s\n", state, r.Stories, r.Sources, r.Ref.Name)
		}
		return nil
	}
	return cmd
}
