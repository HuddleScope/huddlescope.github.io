package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/feeddiscovery"
)

// Exit codes of `ingest sources discover` (issue #538, FEEDS-15). They are
// part of the command's documented contract.
const (
	discoverExitOK     = 0 // every requested domain was probed
	discoverExitFailed = 1 // at least one request to a domain failed
	discoverExitUsage  = 2 // bad invocation: no target, bad flag
)

// NewIngestSourcesDiscoverCommand creates `ingest sources discover`
// (issue #538, FEEDS-15): a repeatable, manual audit that finds the
// official football feeds university athletics websites advertise.
func NewIngestSourcesDiscoverCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "discover",
		Short: "Find the football feeds athletics websites advertise (read-only audit)",
		Long: `Discover the feeds a university athletics website advertises: the
SIDEARM-style feed indexes (/rss_feeds, /rss_feeds.aspx) and the HTML
<link rel="alternate"> feed metadata on the homepage. The command never
guesses feed URLs from patterns; it reads what the site advertises,
resolves and deduplicates the links, classifies each by sport evidence
(title and path) and matches the domain against the team registry
(conf/teams/) so a feed is only reported for the team owning the website.

This is a manual audit tool: no network discovery ever runs during
routine ingestion.

Targets:
  --domain D      probe one domain (repeatable or comma-separated). A bare
                  host is probed as https; a full URL is used as given
                  (tests and offline replays use this).
  --all-teams     probe the website of every team in the registry.
  --league L      with --all-teams, keep only teams whose current league
                  is L (e.g. ncaa-fbs).

Respectful by design:
  - a fixed request budget per domain: /rss_feeds and /rss_feeds.aspx,
    plus the homepage only when no football feed was found yet;
  - one request per path, no retries, the default HuddleScope identity,
    a per-host delay (--host-delay, default 1s) and a per-request
    timeout (--timeout, default 15s);
  - redirects are followed at most 5 times and counted in the report;
  - responses are capped at 1 MiB;
  - domains are probed with a bounded worker pool (--concurrency, default
    2, at most 8) and reported in input order; results are deterministic
    (no timestamps), so two runs over the same sites produce the same
    document.

Reported per domain: the matched team (or the ambiguity when several
registry teams share the website), every advertised feed with its sport
classification, and every request sent (path, final URL, status,
redirects, content type, error).

Exit codes:
  0 every requested domain was probed (a domain may advertise no feed;
    404/403 answers are reported per path, not as failures)
  1 at least one request failed (transport error or 5xx; see the records)
  2 invalid invocation: no target, unknown league, bad flag`,
		Annotations:   map[string]string{"commandType": "ingest_sources_discover"},
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runIngestSourcesDiscover(cmd, d)
		},
	}
	cmd.Flags().StringSlice("domain", nil, "Domain(s) to probe (repeatable or comma-separated)")
	cmd.Flags().Bool("all-teams", false, "Probe the website of every team in the registry")
	cmd.Flags().String("league", "", "With --all-teams, keep only teams of this league (e.g. ncaa-fbs)")
	cmd.Flags().String("output", "text", "Output format (text/json)")
	cmd.Flags().Duration("timeout", feeddiscovery.DefaultTimeout, "Per-request timeout")
	cmd.Flags().Duration("host-delay", feeddiscovery.DefaultHostDelay, "Minimum interval between requests to one host")
	cmd.Flags().Int("concurrency", feeddiscovery.DefaultConcurrenc, "Domains probed in parallel (1..8)")
	return cmd
}

// discoverJSON is the stable JSON document of `ingest sources discover`.
// It carries no timestamp: the same sites and inputs must produce the same
// document (deterministic, reviewable results).
type discoverJSON struct {
	Domains  []feeddiscovery.Result `json:"domains"`
	Totals   discoverTotalsJSON     `json:"totals"`
	ExitCode int                    `json:"exit_code"`
}

type discoverTotalsJSON struct {
	Domains        int `json:"domains"`
	TeamsMatched   int `json:"teams_matched"`
	AmbiguousHosts int `json:"ambiguous_hosts"`
	FootballFeeds  int `json:"football_feeds"`
	RequestErrors  int `json:"request_errors"`
}

func runIngestSourcesDiscover(cmd *cobra.Command, d *Deps) error {
	domains, _ := cmd.Flags().GetStringSlice("domain")
	allTeams, _ := cmd.Flags().GetBool("all-teams")
	league, _ := cmd.Flags().GetString("league")
	output, _ := cmd.Flags().GetString("output")
	timeout, _ := cmd.Flags().GetDuration("timeout")
	hostDelay, _ := cmd.Flags().GetDuration("host-delay")
	concurrency, _ := cmd.Flags().GetInt("concurrency")

	if output != "text" && output != "json" {
		return NewExitError(discoverExitUsage, fmt.Errorf("invalid --output %q; must be text or json", output))
	}
	if concurrency < 1 || concurrency > feeddiscovery.MaxConcurrency {
		return NewExitError(discoverExitUsage, fmt.Errorf("--concurrency must be 1..%d", feeddiscovery.MaxConcurrency))
	}
	if hostDelay < 0 {
		return NewExitError(discoverExitUsage, errors.New("--host-delay must not be negative"))
	}

	var teamInfos []feeddiscovery.TeamInfo
	// The registry is always loaded so --domain results are matched
	// against team websites too. A missing or invalid registry only
	// disables matching (warned on stderr), it never blocks an audit.
	if cfg, err := loadConfigFromFlags(cmd, d)("", config.Overrides{}); err != nil {
		if d.ErrorOutput != nil {
			_, _ = fmt.Fprintf(d.ErrorOutput, "warning: team registry unavailable (%v); results are not matched to teams\n", err)
		}
	} else {
		for _, t := range cfg.ToDomainTeams() {
			if strings.TrimSpace(t.Website) == "" {
				continue
			}
			teamInfos = append(teamInfos, feeddiscovery.TeamInfo{
				Slug: t.Slug, ID: t.Identity(), Name: t.Name, League: t.League, Website: t.Website,
			})
		}
	}
	cleaned := make([]string, 0, len(domains))
	seenDomain := map[string]bool{}
	for _, raw := range domains {
		domain := strings.TrimSpace(raw)
		if domain == "" || seenDomain[domain] {
			continue
		}
		seenDomain[domain] = true
		cleaned = append(cleaned, domain)
	}
	if allTeams {
		for _, ti := range teamInfos {
			if league != "" && ti.League != league {
				continue
			}
			host := feeddiscovery.NormalizeHost(ti.Website)
			if !seenDomain[host] {
				seenDomain[host] = true
				cleaned = append(cleaned, host)
			}
		}
	}
	if len(cleaned) == 0 {
		return NewExitError(discoverExitUsage, errors.New("no target: pass --domain D or --all-teams"))
	}
	if allTeams && len(teamInfos) == 0 {
		return NewExitError(discoverExitUsage, fmt.Errorf("no teams with a website in the registry%s", leagueNote(league)))
	}

	opts := feeddiscovery.Options{
		Timeout:     timeout,
		HostDelay:   hostDelay,
		Concurrency: concurrency,
	}
	results := feeddiscovery.Discover(cmd.Context(), opts, cleaned, teamInfos)

	report := discoverJSON{Domains: results}
	code := discoverExitOK
	for _, r := range results {
		report.Totals.Domains++
		switch {
		case r.Team != nil:
			report.Totals.TeamsMatched++
		case len(r.Ambiguous) > 0:
			report.Totals.AmbiguousHosts++
		}
		report.Totals.FootballFeeds += len(r.FootballFeeds())
		// A request failure is a transport error or a server-side status
		// (5xx); a 404/403 on a feed index is a normal "no feed" outcome.
		for _, rec := range r.Requests {
			if rec.Error != "" || rec.Status >= 500 {
				report.Totals.RequestErrors++
				code = discoverExitFailed
			}
		}
		if r.Error != "" {
			report.Totals.RequestErrors++
			code = discoverExitFailed
		}
	}

	if output == "json" {
		report.ExitCode = code
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			return NewExitError(discoverExitUsage, fmt.Errorf("encode discovery report: %w", err))
		}
	} else {
		printDiscover(cmd, results, report.Totals)
	}
	if code != discoverExitOK {
		return NewExitError(discoverExitFailed, fmt.Errorf("%d request(s) failed across %d domain(s)",
			report.Totals.RequestErrors, report.Totals.Domains))
	}
	return nil
}

func leagueNote(league string) string {
	if league == "" {
		return ""
	}
	return fmt.Sprintf(" for league %q", league)
}

func printDiscover(cmd *cobra.Command, results []feeddiscovery.Result, totals discoverTotalsJSON) {
	tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "DOMAIN\tTEAM\tSPORT\tFEED\tTITLE")
	for _, r := range results {
		team := "-"
		switch {
		case r.Team != nil:
			team = r.Team.Slug
		case len(r.Ambiguous) > 0:
			team = "ambiguous: " + strings.Join(teamSlugs(r.Ambiguous), ", ")
		}
		if len(r.Feeds) == 0 {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t-\t(no feed advertised)\t\n", r.Domain, team)
		}
		for _, f := range r.Feeds {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.Domain, team, f.Sport, f.URL, f.Title)
		}
		for _, rec := range r.Requests {
			if rec.Error != "" {
				_, _ = fmt.Fprintf(tw, "%s\t-\t-\t%s\trequest failed: %s\n", r.Domain, rec.Path, rec.Error)
			}
		}
		if r.Error != "" {
			_, _ = fmt.Fprintf(tw, "%s\t-\t-\t-\tdiscovery error: %s\n", r.Domain, r.Error)
		}
	}
	if err := tw.Flush(); err != nil {
		return
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "\n%d domain(s): %d team(s) matched, %d ambiguous host(s), %d football feed(s), %d request error(s)\n",
		totals.Domains, totals.TeamsMatched, totals.AmbiguousHosts, totals.FootballFeeds, totals.RequestErrors)
}

func teamSlugs(matches []feeddiscovery.TeamMatch) []string {
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		out = append(out, m.Slug)
	}
	return out
}
