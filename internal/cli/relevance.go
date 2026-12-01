package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// NewRelevanceCommand creates the `relevance` command group (issue #178 /
// FEEDS-11): tooling around the deterministic NFL relevance gate.
func NewRelevanceCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "relevance",
		Short: "Inspect the NFL relevance gate for mixed-sport feeds",
	}
	cmd.AddCommand(newRelevanceShadowCommand(d))
	return cmd
}

// shadowReportJSON is the stable JSON document of `relevance shadow`.
type shadowReportJSON struct {
	RulesetVersion string                      `json:"ruleset_version"`
	MaxEntries     int                         `json:"max_entries"`
	Sources        []domain.ShadowSourceReport `json:"sources"`
}

func newRelevanceShadowCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "shadow",
		Short: "Classify the live entries of gated feeds without storing or publishing them",
		Long: `Shadow-mode run of the NFL relevance gate (issue #178): fetch each gated
source once (category all-sports or verification requires_nfl_filter, enabled
or not), classify up to --max-entries entries with conf/nfl_relevance.yaml and
report accepted/rejected/ambiguous counts per publisher.

Nothing is written: no database, no site data, no feed-health state. Use it to
review false positives before enabling a publisher in conf/sources.yaml, and
after a ruleset change. --items lists every decision with its reason codes.

Fetch failures (HTTP, parse) are reported per source, separately from the
gate counters, and make the command exit 1 after printing the report.`,
		Annotations: map[string]string{"commandType": "relevance_shadow"},
	}
	cmd.Flags().StringSlice("source", nil, "Source ID from the sources file to evaluate (repeatable; default: every gated source)")
	cmd.Flags().StringSlice("url", nil, "Extra feed URL to evaluate, e.g. a publisher not yet in the sources file (repeatable)")
	cmd.Flags().Int("max-entries", domain.DefaultShadowMaxEntries, "Maximum entries classified per feed")
	cmd.Flags().Bool("items", false, "List each classified entry with its decision and reason codes")
	cmd.Flags().StringP("output", "o", "text", "Output format: text|json")

	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		ids, _ := cmd.Flags().GetStringSlice("source")
		urls, _ := cmd.Flags().GetStringSlice("url")
		maxEntries, _ := cmd.Flags().GetInt("max-entries")
		withItems, _ := cmd.Flags().GetBool("items")
		output, _ := cmd.Flags().GetString("output")
		if output != "text" && output != "json" {
			return NewExitError(2, fmt.Errorf("--output must be text or json"))
		}
		if maxEntries <= 0 {
			return NewExitError(2, fmt.Errorf("--max-entries must be > 0"))
		}
		// From here on, errors are runtime failures, not usage mistakes.
		cmd.SilenceUsage = true

		cfg, err := loadConfigFromFlags(cmd, d)("", config.Overrides{})
		if err != nil {
			return NewExitError(1, fmt.Errorf("load config: %w", err))
		}
		classifier, err := cfg.RelevanceClassifier()
		if err != nil {
			return NewExitError(1, fmt.Errorf("build relevance classifier: %w", err))
		}
		if classifier == nil {
			return NewExitError(1, fmt.Errorf("no NFL relevance ruleset loaded (%s): nothing to evaluate", cfg.RelevanceFile))
		}
		sources, err := shadowSources(cfg.SourceRegistry(), ids, urls)
		if err != nil {
			return NewExitError(2, err)
		}
		if len(sources) == 0 {
			return NewExitError(2, fmt.Errorf("no gated source configured: pass --source or --url"))
		}

		doc := shadowReportJSON{RulesetVersion: classifier.Version(), MaxEntries: maxEntries}
		failed := 0
		for _, src := range sources {
			rep := shadowSource(cmd, d, classifier, src, maxEntries, withItems)
			if rep.Error != "" {
				failed++
			}
			doc.Sources = append(doc.Sources, rep)
		}

		out := cmd.OutOrStdout()
		if output == "json" {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			if err := enc.Encode(doc); err != nil {
				return fmt.Errorf("encode shadow report: %w", err)
			}
		} else if err := writeShadowText(out, doc, withItems); err != nil {
			return err
		}
		if failed > 0 {
			return NewExitError(1, fmt.Errorf("%d of %d feeds could not be fetched", failed, len(doc.Sources)))
		}
		return nil
	}
	return cmd
}

// shadowSources resolves the feeds to evaluate: the named sources, or every
// gated source when none is named, followed by the ad-hoc URLs.
func shadowSources(reg *domain.FeedRegistry, ids, urls []string) ([]domain.FeedSource, error) {
	var out []domain.FeedSource
	seen := map[string]bool{}
	if len(ids) == 0 {
		for _, src := range reg.All() {
			if src.NFLGated() {
				out = append(out, src)
				seen[src.ID] = true
			}
		}
	}
	for _, id := range ids {
		src, ok := reg.Get(strings.TrimSpace(id))
		if !ok {
			return nil, fmt.Errorf("unknown source %q", id)
		}
		if !seen[src.ID] {
			out = append(out, *src)
			seen[src.ID] = true
		}
	}
	for _, raw := range urls {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("invalid --url %q: want an absolute http(s) URL", raw)
		}
		id := "url:" + u.Host + strings.TrimRight(u.Path, "/")
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, domain.FeedSource{ID: id, URL: u.String(), Publication: u.Host, Category: domain.CategoryAllSports})
	}
	return out, nil
}

// shadowSource fetches one feed once and classifies its entries. Nothing is
// stored; a fetch failure is reported in the result, not as gate counts.
func shadowSource(cmd *cobra.Command, d *Deps, c *domain.RelevanceClassifier, src domain.FeedSource, maxEntries int, withItems bool) domain.ShadowSourceReport {
	fetcher := d.NewFetcher(src)
	entries, err := fetcher.Fetch(cmd.Context(), src.ID)
	var rep domain.ShadowSourceReport
	if err == nil {
		rep = domain.ShadowClassify(c, entries, maxEntries, withItems)
	} else {
		rep = domain.ShadowSourceReport{RelevanceCounts: domain.RelevanceCounts{RulesetVersion: c.Version()}}
		rep.Error = domain.SanitizeFeedError(err)
	}
	if s, ok := fetcher.(domain.HTTPStatuser); ok {
		rep.HTTPStatus = s.LastHTTPStatus()
	}
	rep.SourceID = src.ID
	rep.Publication = src.Publication
	rep.URL = domain.SanitizeURL(src.URL)
	rep.Enabled = src.Enabled
	return rep
}

func writeShadowText(w io.Writer, doc shadowReportJSON, withItems bool) error {
	_, _ = fmt.Fprintf(w, "NFL relevance shadow run: ruleset %s, up to %d entries per feed. Nothing is stored or published.\n\n", doc.RulesetVersion, doc.MaxEntries)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "SOURCE\tENABLED\tFETCH\tFETCHED\tCLASSIFIED\tACCEPTED\tREJECTED\tAMBIGUOUS")
	for _, r := range doc.Sources {
		fetch := "ok"
		if r.Error != "" {
			fetch = "failed"
		}
		if r.HTTPStatus != 0 {
			fetch = fmt.Sprintf("%s (%d)", fetch, r.HTTPStatus)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%t\t%s\t%d\t%d\t%d\t%d\t%d\n",
			r.SourceID, r.Enabled, fetch, r.Fetched, r.Classified, r.Accepted, r.Rejected, r.Ambiguous)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, r := range doc.Sources {
		_, _ = fmt.Fprintf(w, "\n%s (%s)\n", r.SourceID, r.URL)
		if r.Error != "" {
			_, _ = fmt.Fprintf(w, "  fetch error: %s\n", r.Error)
			continue
		}
		for _, code := range r.SortedOutcomes() {
			_, _ = fmt.Fprintf(w, "  %-26s %d\n", code, r.Outcomes[code])
		}
		if withItems {
			for _, it := range r.Items {
				_, _ = fmt.Fprintf(w, "  %-14s %s\n  %14s %s [%s]\n", it.Decision, it.Title, "", it.URL, strings.Join(it.Evidence, " "))
			}
		}
	}
	return nil
}
