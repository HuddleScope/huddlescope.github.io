package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"sort"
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
	cmd.AddCommand(newRelevanceTraceCommand(d))
	cmd.AddCommand(newRelevanceExplainCommand(d))
	cmd.AddCommand(newRelevanceReclassifyCommand(d))
	return cmd
}

func newRelevanceTraceCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "trace",
		Short: "Trace one entry through NFL admission and team attribution",
		Long: `Reproducible trace of a single entry (issue #336): the relevance decision
with its reason codes, the admission decision under the source's policy
(--source, default strict) and the team attribution, listing every team
mention found with the matched text, alias kind, field, role, context and
whether it was attributed.

Offline: nothing is fetched, stored or published. Paste the stored title,
summary, URL and feed categories of a story to see why it reached (or did
not reach) a team page.`,
		Annotations: map[string]string{"commandType": "relevance_trace"},
	}
	cmd.Flags().String("title", "", "Entry title")
	cmd.Flags().String("summary", "", "Entry summary")
	cmd.Flags().String("url", "", "Entry URL")
	cmd.Flags().StringSlice("tag", nil, "Feed category (repeatable)")
	cmd.Flags().String("source", "", "Source ID whose admission policy applies (default: strict)")
	cmd.Flags().StringP("output", "o", "text", "Output format: text|json")

	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		title, _ := cmd.Flags().GetString("title")
		summary, _ := cmd.Flags().GetString("summary")
		rawURL, _ := cmd.Flags().GetString("url")
		tags, _ := cmd.Flags().GetStringSlice("tag")
		sourceID, _ := cmd.Flags().GetString("source")
		output, _ := cmd.Flags().GetString("output")
		if output != "text" && output != "json" {
			return NewExitError(2, fmt.Errorf("--output must be text or json"))
		}
		if strings.TrimSpace(title+summary+rawURL) == "" && len(tags) == 0 {
			return NewExitError(2, fmt.Errorf("pass at least one of --title, --summary, --url or --tag"))
		}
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
			return NewExitError(1, fmt.Errorf("no NFL relevance ruleset loaded (%s): nothing to trace", cfg.RelevanceFile))
		}
		teams, err := cfg.TeamRegistry()
		if err != nil {
			return NewExitError(1, fmt.Errorf("build team registry: %w", err))
		}
		policy := domain.AdmissionStrict
		if sourceID != "" {
			src, ok := cfg.SourceRegistry().Get(strings.TrimSpace(sourceID))
			if !ok {
				return NewExitError(2, fmt.Errorf("unknown source %q", sourceID))
			}
			policy = src.EffectiveAdmission()
		}

		tr := domain.TraceAttribution(classifier, policy, teams, domain.RelevanceInput{
			Title: title, Summary: summary, URL: rawURL, Tags: tags,
		})
		out := cmd.OutOrStdout()
		if output == "json" {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			if err := enc.Encode(tr); err != nil {
				return fmt.Errorf("encode trace: %w", err)
			}
			return nil
		}
		return writeTraceText(out, tr)
	}
	return cmd
}

func newRelevanceExplainCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "explain",
		Short: "Explain why one entry of a source would be admitted or withheld",
		Long: `Metadata-only explanation of one entry (issue #339): the source's admission
configuration (category, declared and effective policy, and why they differ),
the ruleset version, the classifier decision with its outcome and evidence
codes, and the admission decision with its basis code. Admitted content that
deserves review is flagged as an anomaly.

Offline and deterministic: nothing is fetched (not even the article), stored
or published, and the same input and configuration always print the same
explanation. It is the verdict of the current configuration, not a record of
what production stored; for stored stories, "relevance reclassify" (dry run)
reports each row's recorded decision against the current gate (history).`,
		Annotations: map[string]string{"commandType": "relevance_explain"},
	}
	cmd.Flags().String("source", "", "Source ID whose admission policy applies (unknown or empty: strict)")
	cmd.Flags().String("title", "", "Entry title")
	cmd.Flags().String("summary", "", "Entry summary (read, never printed)")
	cmd.Flags().String("url", "", "Entry URL")
	cmd.Flags().StringSlice("tag", nil, "Feed category (repeatable)")
	cmd.Flags().StringP("output", "o", "text", "Output format: text|json")

	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		title, _ := cmd.Flags().GetString("title")
		summary, _ := cmd.Flags().GetString("summary")
		rawURL, _ := cmd.Flags().GetString("url")
		tags, _ := cmd.Flags().GetStringSlice("tag")
		sourceID, _ := cmd.Flags().GetString("source")
		output, _ := cmd.Flags().GetString("output")
		if output != "text" && output != "json" {
			return NewExitError(2, fmt.Errorf("--output must be text or json"))
		}
		if strings.TrimSpace(title+summary+rawURL) == "" && len(tags) == 0 {
			return NewExitError(2, fmt.Errorf("pass at least one of --title, --summary, --url or --tag"))
		}
		cmd.SilenceUsage = true

		cfg, err := loadConfigFromFlags(cmd, d)("", config.Overrides{})
		if err != nil {
			return NewExitError(1, fmt.Errorf("load config: %w", err))
		}
		classifier, err := cfg.RelevanceClassifier()
		if err != nil {
			return NewExitError(1, fmt.Errorf("build relevance classifier: %w", err))
		}
		sourceID = strings.TrimSpace(sourceID)
		var src *domain.FeedSource
		if sourceID != "" {
			src, _ = cfg.SourceRegistry().Get(sourceID)
		}
		ex := domain.ExplainAdmission(classifier, domain.DescribeSource(sourceID, src), domain.RelevanceInput{
			Title: title, Summary: summary, URL: rawURL, Tags: tags,
		})
		out := cmd.OutOrStdout()
		if output == "json" {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			if err := enc.Encode(ex); err != nil {
				return fmt.Errorf("encode explanation: %w", err)
			}
			return nil
		}
		return writeExplainText(out, ex)
	}
	return cmd
}

func writeExplainText(w io.Writer, ex domain.AdmissionExplanation) error {
	or := func(s, alt string) string {
		if s == "" {
			return alt
		}
		return s
	}
	src := ex.Source
	_, _ = fmt.Fprintln(w, "mode        explain (current configuration; nothing fetched, stored or published)")
	_, _ = fmt.Fprintf(w, "source      %s (known %t, enabled %t, category %s, requires_nfl_filter %t)\n",
		or(src.ID, "-"), src.Known, src.Enabled, or(src.Category, "-"), src.RequiresNFLFilter)
	policy := string(src.EffectivePolicy)
	if src.PolicyOverride != "" {
		policy += fmt.Sprintf(" (declared %s, overridden: %s)", or(string(src.DeclaredPolicy), "none"), src.PolicyOverride)
	}
	_, _ = fmt.Fprintf(w, "policy      %s\n", policy)
	_, _ = fmt.Fprintf(w, "ruleset     %s\n", or(ex.RulesetVersion, "(none loaded)"))
	_, _ = fmt.Fprintf(w, "classifier  %s (%s)\n", ex.Classifier.Decision, or(ex.OutcomeReason, "-"))
	_, _ = fmt.Fprintf(w, "reasons     %s\n", or(strings.Join(ex.Classifier.Reasons, " "), "-"))
	_, _ = fmt.Fprintf(w, "evidence    %s\n", or(strings.Join(ex.Classifier.Evidence, " "), "-"))
	_, _ = fmt.Fprintf(w, "admission   %s (admitted %t, basis %s)\n", ex.Admission, ex.Admitted, ex.Basis)
	if ex.Anomaly != "" {
		_, _ = fmt.Fprintf(w, "anomaly     %s\n", ex.Anomaly)
	}
	return nil
}

func writeTraceText(w io.Writer, tr domain.AttributionTrace) error {
	_, _ = fmt.Fprintf(w, "relevance  %s (ruleset %s)\n", tr.Relevance.Decision, tr.Relevance.RulesetVersion)
	_, _ = fmt.Fprintf(w, "reasons    %s\n", strings.Join(tr.Relevance.Reasons, " "))
	_, _ = fmt.Fprintf(w, "evidence   %s\n", strings.Join(tr.Relevance.Evidence, " "))
	_, _ = fmt.Fprintf(w, "admission  %s (policy %s)\n", tr.Admission, tr.Policy)
	teams := "(none)"
	if len(tr.Teams) > 0 {
		teams = strings.Join(tr.Teams, " ")
	}
	_, _ = fmt.Fprintf(w, "teams      %s\n", teams)
	event := string(tr.Event)
	if tr.EventCue != "" {
		event += " (cue " + tr.EventCue + ")"
	}
	_, _ = fmt.Fprintf(w, "event      %s\n", event)
	if len(tr.Mentions) == 0 {
		_, _ = fmt.Fprintln(w, "\nno team mentions")
		return nil
	}
	_, _ = fmt.Fprintln(w)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TEAM\tFIELD\tMATCHED\tKIND\tROLE\tCUE\tATTRIBUTED\tREASON\tCONTEXT")
	for _, m := range tr.Mentions {
		cue := m.Cue
		if cue == "" {
			cue = "-"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%t\t%s\t%s\n",
			m.Slug, m.Field, m.Matched, m.Kind, m.Role, cue, m.Attributed, m.Reason, m.Context)
	}
	return tw.Flush()
}

// shadowReportJSON is the stable JSON document of `relevance shadow`.
type shadowReportJSON struct {
	// Mode is always "shadow" and ProductionWrite always false (issue
	// #339): the verdicts are what production would decide for the
	// entries fetched now, never a record of what production admitted.
	Mode            string                      `json:"mode"`
	ProductionWrite bool                        `json:"production_write"`
	RulesetVersion  string                      `json:"ruleset_version"`
	MaxEntries      int                         `json:"max_entries"`
	Sources         []domain.ShadowSourceReport `json:"sources"`
}

func newRelevanceShadowCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "shadow",
		Short: "Classify the live entries of feeds without storing or publishing them",
		Long: `Shadow-mode run of the NFL admission gate (issues #178, #334): fetch each
source once (by default every source under the strict admission policy,
enabled or not; --source picks any source), classify up to --max-entries
entries with conf/nfl_relevance.yaml and report, per publisher, how many
entries production would admit (accepted) or withhold (rejected/ambiguous)
under the source's effective admission policy.

Nothing is written: no database, no site data, no feed-health state. Use it to
review false positives before enabling a publisher in conf/sources.yaml, and
after a ruleset change. --items lists every decision with its reason codes.

Fetch failures (HTTP, parse) are reported per source, separately from the
gate counters, and make the command exit 1 after printing the report.`,
		Annotations: map[string]string{"commandType": "relevance_shadow"},
	}
	cmd.Flags().StringSlice("source", nil, "Source ID from the sources file to evaluate (repeatable; default: every strict-policy source)")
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
		// Issue #309: per-source competition counters when a competition
		// ruleset is loaded.
		competitions, err := cfg.CompetitionClassifier()
		if err != nil {
			return NewExitError(1, fmt.Errorf("build competition classifier: %w", err))
		}
		sources, err := shadowSources(cfg.SourceRegistry(), ids, urls)
		if err != nil {
			return NewExitError(2, err)
		}
		if len(sources) == 0 {
			return NewExitError(2, fmt.Errorf("no strict-policy source configured: pass --source or --url"))
		}

		doc := shadowReportJSON{Mode: "shadow", RulesetVersion: classifier.Version(), MaxEntries: maxEntries}
		failed := 0
		for _, src := range sources {
			rep := shadowSource(cmd, d, classifier, competitions, src, maxEntries, withItems)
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
// source under the strict admission policy (issue #334) when none is named,
// followed by the ad-hoc URLs, which are always evaluated strictly.
func shadowSources(reg *domain.FeedRegistry, ids, urls []string) ([]domain.FeedSource, error) {
	var out []domain.FeedSource
	seen := map[string]bool{}
	if len(ids) == 0 {
		for _, src := range reg.All() {
			if src.EffectiveAdmission() == domain.AdmissionStrict {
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
func shadowSource(cmd *cobra.Command, d *Deps, c *domain.RelevanceClassifier, comp *domain.CompetitionClassifier, src domain.FeedSource, maxEntries int, withItems bool) domain.ShadowSourceReport {
	fetcher := d.NewFetcher(src)
	entries, err := fetcher.Fetch(cmd.Context(), src.ID)
	var rep domain.ShadowSourceReport
	if err == nil {
		rep = domain.ShadowClassifyPolicy(c, src.EffectiveAdmission(), entries, maxEntries, withItems)
		rep.Competitions = domain.ShadowCompetitions(comp, src.EffectiveAdmission(), src.Leagues, entries, maxEntries)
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
	rep.Category = src.Category
	rep.DeclaredPolicy = src.Admission
	return rep
}

func writeShadowText(w io.Writer, doc shadowReportJSON, withItems bool) error {
	_, _ = fmt.Fprintf(w, "NFL relevance shadow run: ruleset %s, up to %d entries per feed. Nothing is stored or published; these are shadow verdicts, not production admissions.\n\n", doc.RulesetVersion, doc.MaxEntries)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "SOURCE\tCATEGORY\tPOLICY\tENABLED\tFETCH\tFETCHED\tCLASSIFIED\tACCEPTED\tREJECTED\tAMBIGUOUS\tWITHHELD\tANOMALIES")
	for _, r := range doc.Sources {
		fetch := "ok"
		if r.Error != "" {
			fetch = "failed"
		}
		if r.HTTPStatus != 0 {
			fetch = fmt.Sprintf("%s (%d)", fetch, r.HTTPStatus)
		}
		category := r.Category
		if category == "" {
			category = "-"
		}
		anomalies := 0
		for _, n := range r.Anomalies {
			anomalies += n
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%t\t%s\t%d\t%d\t%d\t%d\t%d\t%d\t%d\n",
			r.SourceID, category, r.Policy, r.Enabled, fetch, r.Fetched, r.Classified, r.Accepted, r.Rejected, r.Ambiguous, r.Withheld, anomalies)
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
		for _, code := range sortedKeys(r.Anomalies) {
			_, _ = fmt.Fprintf(w, "  anomaly %-18s %d\n", code, r.Anomalies[code])
		}
		if c := r.Competitions; c != nil {
			// Issue #309: competition outcomes, accepted per league and
			// withheld in the grouping-only (college-only) state.
			_, _ = fmt.Fprintf(w, "  competitions (ruleset %s, catalog %s): accepted %d, ambiguous %d, unsupported %d\n",
				c.RulesetVersion, c.CatalogDigest, c.Accepted, c.Ambiguous, c.Unsupported)
			for _, l := range sortedKeys(c.Leagues) {
				_, _ = fmt.Fprintf(w, "    league %-19s %d\n", l, c.Leagues[l])
			}
			for _, g := range sortedKeys(c.Groupings) {
				_, _ = fmt.Fprintf(w, "    grouping-only %-12s %d\n", g, c.Groupings[g])
			}
		}
		items := r.Items
		if !withItems && len(r.Samples) > 0 {
			_, _ = fmt.Fprintln(w, "  samples (bounded; --items lists every entry):")
			items = r.Samples
		}
		for _, it := range items {
			basis := it.Basis
			if it.Anomaly != "" {
				basis += " !" + it.Anomaly
			}
			_, _ = fmt.Fprintf(w, "  %-14s %s\n  %14s %s [%s] (%s)\n", shadowItemLabel(it), it.Title, "", it.URL, strings.Join(it.Evidence, " "), basis)
		}
	}
	return nil
}

func sortedKeys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// shadowItemLabel is the classifier decision, followed by the admission
// outcome when the source's policy changes it (issue #334).
func shadowItemLabel(it domain.ShadowItem) string {
	if it.Admission == "" || it.Admission == it.Decision {
		return string(it.Decision)
	}
	return string(it.Decision) + " -> " + string(it.Admission)
}
