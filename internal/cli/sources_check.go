package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/rss"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Exit codes of `ingest sources check` (issue #329). They are part of the
// command's documented contract.
const (
	checkExitOK          = 0 // request sent; the feed is reachable and parseable
	checkExitFailed      = 1 // request sent; the source failed (see reason)
	checkExitUsage       = 2 // bad invocation: unknown or disabled source, bad flag
	checkExitCooldown    = 3 // no request sent: the source or its host is cooling down
	checkExitStateFailed = 4 // cooldown state could not be read, or recording failed
)

// NewIngestSourcesCheckCommand creates `ingest sources check` (issue #329,
// RSS-ACCESS-04): a read-only, reproducible access diagnostic for one
// selected source.
func NewIngestSourcesCheckCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "check --source ID",
		Short: "Send one diagnostic request to a selected source (read-only)",
		Long: `Reproduce how ingestion reaches one source: a single GET with the
source's configured request profile, the same redirect policy, timeout and
body cap, and no retries. Nothing is stored, published or inserted.

Reported: requested and final URL (credentials and sensitive query values
redacted), HTTP status, content type, parser outcome, item count, freshness,
latency, request profile, reason code and Retry-After. Bodies, cookies and
response headers are never printed.

--all-disabled probes every source disabled in the sources file in one
run: one request each, in registry order, with the same cooldown rules.
Failures and cooldown skips do not stop the batch; the report lists
every source and the batch exits non-zero unless all were reachable and
parseable.

Respectful by design:
  - a disabled source is only checked with --include-disabled, or under
    --all-disabled (which selects disabled sources by definition);
  - no request is sent while the source is cooling down, either in the
    shared source health (backoff or Retry-After recorded by ingestion) or
    in the local cooldown file (Retry-After or denial seen by an earlier
    check, per source and per host);
  - a 429/503 Retry-After, a 429 without one, and an explicit denial
    (401, 402, 403, challenge page) start a local cooldown;
  - denials are reported, never retried with another identity or location.

--record also folds the result into the shared source health, like an
ingest attempt (requires a turso or sqlite-file backend).

Exit codes (single source):
  0  request sent; the feed is reachable and parseable (fresh, quiet, stale or empty-dated)
  1  request sent; the source failed (see "reason")
  2  invalid invocation: unknown source, disabled source without --include-disabled, bad flag
  3  no request sent: the source or its host is cooling down (see "cooldown_until")
  4  cooldown state could not be read, or --record could not save the result

Exit codes (--all-disabled):
  0  every disabled source was checked and is reachable and parseable
  1  at least one disabled source failed or was skipped for a cooldown
  2  invalid invocation: --source together with --all-disabled, bad flag
  4  cooldown state could not be read, or --record could not save a result`,
		Annotations:   map[string]string{"commandType": "ingest_sources_check"},
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runIngestSourcesCheck(cmd, d)
		},
	}
	cmd.Flags().String("source", "", "ID of the source to check (required unless --all-disabled)")
	cmd.Flags().Bool("all-disabled", false, "Check every disabled source in one run (mutually exclusive with --source)")
	cmd.Flags().Bool("include-disabled", false, "Allow checking a source that is disabled in the sources file")
	cmd.Flags().String("output", "text", "Output format (text/json)")
	cmd.Flags().Bool("record", false, "Record the result in the shared source health (DB backend required)")
	cmd.Flags().String("cooldown-file", "", "Local cooldown file (default: <user cache dir>/huddlescope/feed-cooldowns.json)")
	return cmd
}

// sourceCheckJSON is the stable JSON document of `ingest sources check`.
type sourceCheckJSON struct {
	SourceID     string `json:"source_id"`
	Enabled      bool   `json:"enabled"`
	RequestSent  bool   `json:"request_sent"`
	RequestedURL string `json:"requested_url"`
	FinalURL     string `json:"final_url,omitempty"`
	Redirects    int    `json:"redirects"`
	HTTPStatus   int    `json:"http_status"`
	ContentType  string `json:"content_type,omitempty"`
	Reason       string `json:"reason"`
	Verdict      string `json:"verdict"`
	Parseable    bool   `json:"parseable"`
	ItemCount    int    `json:"item_count"`
	Freshness    string `json:"freshness,omitempty"`
	// NewestEntryAt and NewestEntryAgeSeconds describe the newest dated item.
	NewestEntryAt         *string `json:"newest_entry_at"`
	NewestEntryAgeSeconds *int64  `json:"newest_entry_age_seconds"`
	LatencyMS             int64   `json:"latency_ms"`
	ProfileID             string  `json:"profile_id,omitempty"`
	UserAgent             string  `json:"user_agent,omitempty"`
	Accept                string  `json:"accept,omitempty"`
	RetryAfterAt          *string `json:"retry_after_at"`
	CooldownUntil         *string `json:"cooldown_until"`
	// CooldownScope says where the cooldown applies: "health" (shared
	// source health), "source" or "host" (local cooldown file).
	CooldownScope string `json:"cooldown_scope,omitempty"`
	Recorded      bool   `json:"recorded"`
	// Images is the article image coverage of the feed (issue #320).
	Images *imageCoverageJSON `json:"images,omitempty"`
	// Logo is the feed-level publisher logo selection (issue #407).
	Logo     *logoCheckJSON `json:"logo,omitempty"`
	Error    string         `json:"error,omitempty"`
	ExitCode int            `json:"exit_code"`
}

// imageCoverageJSON reports image metadata found in the feed and how many
// images the source's image policy admits (issue #320).
type imageCoverageJSON struct {
	Policy              string         `json:"policy"`
	Items               int            `json:"items"`
	ItemsWithCandidates int            `json:"items_with_candidates"`
	Candidates          int            `json:"candidates"`
	ItemsWithEligible   int            `json:"items_with_eligible"`
	Eligible            int            `json:"eligible"`
	ByProvenance        map[string]int `json:"by_provenance,omitempty"`
	Rejected            map[string]int `json:"rejected,omitempty"`
}

func newImageCoverageJSON(policy domain.ImagePolicy, c domain.ImageCoverage) *imageCoverageJSON {
	out := &imageCoverageJSON{
		Policy:              string(policy.EffectiveStatus()),
		Items:               c.Items,
		ItemsWithCandidates: c.ItemsWithCandidates,
		Candidates:          c.Candidates,
		ItemsWithEligible:   c.ItemsWithEligible,
		Eligible:            c.Eligible,
		Rejected:            c.Rejected,
	}
	if len(c.ByProvenance) > 0 {
		out.ByProvenance = make(map[string]int, len(c.ByProvenance))
		for p, n := range c.ByProvenance {
			out.ByProvenance[string(p)] = n
		}
	}
	return out
}

// logoCheckJSON reports the feed-level publisher logo found in the feed and
// whether the source's logo policy admits it (issue #407).
type logoCheckJSON struct {
	Policy     string         `json:"policy"`
	Delivery   string         `json:"delivery"`
	Candidates int            `json:"candidates"`
	URL        string         `json:"url,omitempty"`
	Provenance string         `json:"provenance,omitempty"`
	Rejected   map[string]int `json:"rejected,omitempty"`
}

func newLogoCheckJSON(policy domain.LogoPolicy, r domain.LogoReport) *logoCheckJSON {
	out := &logoCheckJSON{
		Policy:     string(policy.EffectiveStatus()),
		Delivery:   string(policy.EffectiveDelivery()),
		Candidates: r.Candidates,
		Rejected:   r.Rejected,
	}
	if r.Selected != nil {
		out.URL = r.Selected.URL
		out.Provenance = string(r.Selected.Provenance)
	}
	return out
}

// formatLogoCheck is the one-line text form of the logo selection.
func formatLogoCheck(c *logoCheckJSON) string {
	s := fmt.Sprintf("%d feed-level candidate(s), none admitted (policy %s)", c.Candidates, c.Policy)
	if c.URL != "" {
		s = fmt.Sprintf("%s from %s (policy %s, delivery %s)", c.URL, c.Provenance, c.Policy, c.Delivery)
	}
	if parts := sortedCounts(c.Rejected); parts != "" {
		s += "; rejected " + parts
	}
	return s
}

// formatImageCoverage is the one-line text form of the image coverage.
func formatImageCoverage(c *imageCoverageJSON) string {
	s := fmt.Sprintf("%d/%d items with image metadata, %d eligible (policy %s)",
		c.ItemsWithCandidates, c.Items, c.ItemsWithEligible, c.Policy)
	if parts := sortedCounts(c.ByProvenance); parts != "" {
		s += "; found " + parts
	}
	if parts := sortedCounts(c.Rejected); parts != "" {
		s += "; rejected " + parts
	}
	return s
}

func sortedCounts(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s %d", k, m[k]))
	}
	return strings.Join(parts, ", ")
}

func runIngestSourcesCheck(cmd *cobra.Command, d *Deps) error {
	sourceID, _ := cmd.Flags().GetString("source")
	allDisabled, _ := cmd.Flags().GetBool("all-disabled")
	includeDisabled, _ := cmd.Flags().GetBool("include-disabled")
	output, _ := cmd.Flags().GetString("output")
	record, _ := cmd.Flags().GetBool("record")
	cooldownPath, _ := cmd.Flags().GetString("cooldown-file")

	if output != "text" && output != "json" {
		return NewExitError(checkExitUsage, fmt.Errorf("invalid --output %q; must be text or json", output))
	}
	if allDisabled && strings.TrimSpace(sourceID) != "" {
		return NewExitError(checkExitUsage, errors.New("--source and --all-disabled are mutually exclusive"))
	}
	if !allDisabled && strings.TrimSpace(sourceID) == "" {
		return NewExitError(checkExitUsage, errors.New("--source is required (or --all-disabled to check every disabled source)"))
	}
	cfg, err := loadConfigFromFlags(cmd, d)("", config.Overrides{})
	if err != nil {
		return NewExitError(checkExitUsage, fmt.Errorf("load config: %w", err))
	}
	dbBacked := cfg.StorageBackend != "" && cfg.StorageBackend != "memory"
	if record && !dbBacked {
		return NewExitError(checkExitUsage, fmt.Errorf("--record needs a turso or sqlite-file backend, got %q", cfg.StorageBackend))
	}
	if cooldownPath == "" {
		if cooldownPath, err = rss.DefaultCooldownFile(); err != nil {
			return NewExitError(checkExitStateFailed, err)
		}
	}
	cooldowns := rss.CooldownFile{Path: cooldownPath}
	now := d.Now().UTC()

	// Shared source health: opened once for the whole run, single or batch.
	var (
		store     domain.SourceHealthStore
		states    map[string]domain.SourceHealthState
		closeRepo = func() {}
	)
	if dbBacked {
		repo, _, err := openIngestRuns(cmd, d)
		if err != nil {
			return NewExitError(checkExitStateFailed, err)
		}
		closeRepo = func() { _ = repo.Close() }
		hs, ok := repo.(domain.SourceHealthStore)
		if !ok {
			return NewExitError(checkExitStateFailed, fmt.Errorf("storage backend %q does not record source health", cfg.StorageBackend))
		}
		loaded, err := hs.LoadSourceHealth(cmd.Context())
		if err != nil {
			return NewExitError(checkExitStateFailed, fmt.Errorf("load source health: %w", err))
		}
		store, states = hs, loaded
	}
	defer closeRepo()

	if !allDisabled {
		src, ok := findSource(cfg, sourceID)
		if !ok {
			return NewExitError(checkExitUsage, fmt.Errorf("unknown source %q", sourceID))
		}
		if !src.Enabled && !includeDisabled {
			return NewExitError(checkExitUsage, fmt.Errorf("source %q is disabled; pass --include-disabled to check it", sourceID))
		}
		out, code, err := checkSource(cmd, cfg, src, &cooldowns, store, states[src.ID], now, record)
		return finishCheck(cmd, out, output, code, err)
	}

	// --all-disabled: probe every disabled source in registry order, one
	// request each. Failures and cooldown skips do not stop the batch.
	report := sourcesCheckAllJSON{GeneratedAt: now.Format(time.RFC3339)}
	for _, src := range cfg.SourceRegistry().All() {
		if src.Enabled {
			continue
		}
		out, code, _ := checkSource(cmd, cfg, src, &cooldowns, store, states[src.ID], now, record)
		out.ExitCode = code
		switch code {
		case checkExitStateFailed:
			return NewExitError(checkExitStateFailed, fmt.Errorf("source %q: cooldown state could not be saved", src.ID))
		case checkExitOK:
			report.OK++
		case checkExitCooldown:
			report.SkippedCooldown++
		default:
			report.Failed++
		}
		report.Sources = append(report.Sources, out)
	}
	report.Total = len(report.Sources)
	code := checkExitOK
	if report.Failed+report.SkippedCooldown > 0 {
		code = checkExitFailed
	}
	return finishAllCheck(cmd, report, output, code)
}

// checkSource runs the full single-source diagnostic: the cooldown gates,
// one request built exactly like an ingestion request, local cooldown
// recording and optional health recording. It returns the report, the exit
// code of a single check and the error to surface with it.
func checkSource(cmd *cobra.Command, cfg config.Config, src domain.FeedSource, cooldowns *rss.CooldownFile,
	store domain.SourceHealthStore, state domain.SourceHealthState, now time.Time, record bool) (sourceCheckJSON, int, error) {
	host := hostOf(src.URL)
	out := sourceCheckJSON{SourceID: src.ID, Enabled: src.Enabled, RequestedURL: domain.RedactURL(src.URL)}

	// 1. Cooldowns: never send a request while one is running.
	if store != nil && state.InBackoff(now) {
		out.CooldownUntil = rfc3339(state.BackoffUntil)
		out.CooldownScope = "health"
		out.Reason = string(domain.ReasonCooldown)
		return out, checkExitCooldown,
			fmt.Errorf("source %q is cooling down until %s (source health); no request sent", src.ID, *out.CooldownUntil)
	}
	if e, scope, ok, err := cooldowns.Active(src.ID, host, now); err != nil {
		return out, checkExitStateFailed, err
	} else if ok {
		out.CooldownUntil = rfc3339(&e.Until)
		out.CooldownScope = scope
		out.Reason = string(domain.ReasonCooldown)
		return out, checkExitCooldown,
			fmt.Errorf("source %q is cooling down until %s (%s %s, local cooldown file); no request sent",
				src.ID, *out.CooldownUntil, scope, e.Reason)
	}

	// 2. One request, built exactly like an ingestion request.
	defaults := cfg.HTTPDefaults()
	v := rss.NewValidator(nil, rss.SourceCheckOptions{
		UserAgent:      defaults.UserAgent,
		Accept:         defaults.Accept,
		DefaultTimeout: cfg.RequestTimeout,
		Now:            func() time.Time { return now },
	})
	res, _ := v.Check(cmd.Context(), src)
	out.RequestSent = res.Outcome != rss.OutcomeInvalidURL
	fillCheckResult(&out, res, src.URL)
	if res.Parseable {
		out.Images = newImageCoverageJSON(src.Images, res.Images)
		out.Logo = newLogoCheckJSON(src.Logo, res.Logo)
	}

	code := checkExitOK
	if res.Verdict == rss.VerdictFailed {
		code = checkExitFailed
	}

	// 3. Remember cooldowns so a repeated check stays respectful.
	if until, hostWide, ok := checkCooldown(res, cfg.HealthPolicyFor(src.ID), now); ok {
		if err := cooldowns.Record(src.ID, host, rss.CooldownEntry{Until: until, Reason: res.Outcome}, hostWide, now); err != nil {
			return out, checkExitStateFailed, fmt.Errorf("save local cooldown: %w", err)
		}
		out.CooldownUntil = rfc3339(&until)
		out.CooldownScope = rss.CooldownScopeSource
		if hostWide {
			out.CooldownScope = rss.CooldownScopeHost
		}
	}

	// 4. Optional health recording (the only database write).
	if record {
		next := state.Apply(checkObservation(src.ID, res, now), cfg.HealthPolicyFor(src.ID))
		if err := store.SaveSourceHealth(cmd.Context(), []domain.SourceHealthState{next}); err != nil {
			return out, checkExitStateFailed, fmt.Errorf("record source health: %w", err)
		}
		out.Recorded = true
	}

	var resultErr error
	if code != checkExitOK {
		resultErr = fmt.Errorf("source %q failed: %s", src.ID, out.Reason)
	}
	return out, code, resultErr
}

// sourcesCheckAllJSON is the stable JSON document of
// `ingest sources check --all-disabled`.
type sourcesCheckAllJSON struct {
	GeneratedAt     string            `json:"generated_at"`
	Total           int               `json:"total"`
	OK              int               `json:"ok"`
	Failed          int               `json:"failed"`
	SkippedCooldown int               `json:"skipped_cooldown"`
	Sources         []sourceCheckJSON `json:"sources"`
	ExitCode        int               `json:"exit_code"`
}

func finishAllCheck(cmd *cobra.Command, report sourcesCheckAllJSON, output string, code int) error {
	report.ExitCode = code
	if output == "json" {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			return NewExitError(checkExitStateFailed, fmt.Errorf("encode disabled-sources check: %w", err))
		}
	} else {
		tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "SOURCE\tSENT\tHTTP\tITEMS\tFRESHNESS\tREASON\tVERDICT\tEXIT")
		for _, s := range report.Sources {
			sent, verdict := "no", "-"
			if s.RequestSent {
				sent = "yes"
				verdict = s.Verdict
			}
			fresh := s.Freshness
			if fresh == "" {
				fresh = "-"
			}
			reason := s.Reason
			if reason == "" {
				reason = "-"
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%s\t%s\t%s\t%d\n",
				s.SourceID, sent, s.HTTPStatus, s.ItemCount, fresh, reason, verdict, s.ExitCode)
		}
		if err := tw.Flush(); err != nil {
			return NewExitError(checkExitStateFailed, err)
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "\n%d disabled source(s): %d ok, %d failed, %d skipped (cooldown)\n",
			report.Total, report.OK, report.Failed, report.SkippedCooldown)
	}
	if code == checkExitOK {
		return nil
	}
	return NewExitError(code, fmt.Errorf("%d of %d disabled sources are not ingestible",
		report.Failed+report.SkippedCooldown, report.Total))
}

func findSource(cfg config.Config, id string) (domain.FeedSource, bool) {
	for _, s := range cfg.SourceRegistry().All() {
		if s.ID == id {
			return s, true
		}
	}
	return domain.FeedSource{}, false
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Host)
}

func fillCheckResult(out *sourceCheckJSON, res rss.SourceCheck, rawURL string) {
	if res.FinalURL != "" {
		out.FinalURL = domain.RedactURL(res.FinalURL)
	}
	out.Redirects = res.Redirects
	out.HTTPStatus = res.HTTPStatus
	out.ContentType = res.ContentType
	out.Reason = string(res.Outcome)
	out.Verdict = string(res.Verdict)
	out.Parseable = res.Parseable
	out.ItemCount = res.ItemCount
	out.Freshness = string(res.Freshness)
	if !res.NewestEntry.IsZero() {
		out.NewestEntryAt = rfc3339(&res.NewestEntry)
		age := int64(res.NewestEntryAge / time.Second)
		out.NewestEntryAgeSeconds = &age
	}
	out.LatencyMS = res.Latency.Milliseconds()
	out.ProfileID = res.ProfileID
	out.UserAgent = res.Profile.UserAgent
	out.Accept = res.Profile.Accept
	if !res.RetryAt.IsZero() {
		out.RetryAfterAt = rfc3339(&res.RetryAt)
	}
	out.Error = redactCheckError(res.Error, rawURL, res.FinalURL)
}

// redactCheckError strips the raw URLs (which may carry credentials) from
// a transport error before it is sanitized for display.
func redactCheckError(msg string, urls ...string) string {
	if msg == "" {
		return ""
	}
	for _, u := range urls {
		if u != "" {
			msg = strings.ReplaceAll(msg, u, domain.RedactURL(u))
		}
	}
	return domain.SanitizeFeedError(errors.New(msg))
}

// checkCooldown decides whether a check result starts a local cooldown: a
// Retry-After (host-wide), a 429 without one (host-wide, policy backoff
// base) or an explicit denial (this source, policy backoff base).
func checkCooldown(res rss.SourceCheck, p domain.SourceHealthPolicy, now time.Time) (time.Time, bool, bool) {
	base := p.BackoffBase
	if base <= 0 {
		base = domain.DefaultSourceHealthPolicy().BackoffBase
	}
	switch {
	case !res.RetryAt.IsZero() && (res.Outcome == rss.OutcomeRateLimited || res.Outcome == rss.OutcomeUnavailable):
		return res.RetryAt, true, true
	case res.Outcome == rss.OutcomeRateLimited:
		return now.Add(base), true, true
	case res.Outcome.IsAccessDenial():
		return now.Add(base), false, true
	}
	return time.Time{}, false, false
}

// checkObservation converts a check into a source health observation. An
// empty feed is reachable and parseable: ingestion counts it as a success.
func checkObservation(sourceID string, res rss.SourceCheck, now time.Time) domain.SourceFetchObservation {
	obs := domain.SourceFetchObservation{
		SourceID:   sourceID,
		RunID:      "diagnostic-" + now.Format("20060102T150405.000000000Z"),
		At:         now,
		HTTPStatus: res.HTTPStatus,
	}
	switch {
	case res.Outcome == rss.OutcomeNotModified:
		obs.Outcome = domain.FetchOutcomeNotModified
	case res.Verdict != rss.VerdictFailed || res.Outcome == rss.OutcomeEmpty:
		obs.Outcome = domain.FetchOutcomeOK
	default:
		obs.Outcome = domain.FetchOutcomeFailed
		obs.Reason = res.Outcome
		obs.RetryAt = res.RetryAt
		obs.Error = redactCheckError(res.Error)
	}
	return obs
}

func finishCheck(cmd *cobra.Command, out sourceCheckJSON, output string, code int, err error) error {
	out.ExitCode = code
	if perr := printCheck(cmd, out, output); perr != nil {
		return NewExitError(checkExitStateFailed, perr)
	}
	if code == checkExitOK {
		return nil
	}
	if err == nil {
		err = fmt.Errorf("source check exited with code %d", code)
	}
	return NewExitError(code, err)
}

func printCheck(cmd *cobra.Command, out sourceCheckJSON, output string) error {
	if output == "json" {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		if err := enc.Encode(out); err != nil {
			return fmt.Errorf("encode source check: %w", err)
		}
		return nil
	}
	tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
	row := func(k, v string) { _, _ = fmt.Fprintf(tw, "%s\t%s\n", k, v) }
	num := func(n int) string { return fmt.Sprintf("%d", n) }
	row("source", out.SourceID)
	row("enabled", fmt.Sprintf("%t", out.Enabled))
	row("request sent", fmt.Sprintf("%t", out.RequestSent))
	row("requested url", out.RequestedURL)
	if out.RequestSent {
		row("final url", orDash(nonEmpty(out.FinalURL)))
		row("redirects", num(out.Redirects))
		row("http status", num(out.HTTPStatus))
		row("content type", orDash(nonEmpty(out.ContentType)))
		row("items", num(out.ItemCount))
		row("freshness", orDash(nonEmpty(out.Freshness)))
		row("newest entry", orDash(out.NewestEntryAt))
		row("latency", fmt.Sprintf("%d ms", out.LatencyMS))
		row("profile", fmt.Sprintf("%s (User-Agent %q)", out.ProfileID, out.UserAgent))
		if out.Images != nil {
			row("images", formatImageCoverage(out.Images))
		}
		if out.Logo != nil {
			row("logo", formatLogoCheck(out.Logo))
		}
		row("verdict", out.Verdict)
	}
	row("reason", orDash(nonEmpty(out.Reason)))
	row("retry after", orDash(out.RetryAfterAt))
	cooldown := orDash(out.CooldownUntil)
	if out.CooldownScope != "" {
		cooldown += " (" + out.CooldownScope + ")"
	}
	row("cooldown until", cooldown)
	row("recorded", fmt.Sprintf("%t", out.Recorded))
	if out.Error != "" {
		row("error", out.Error)
	}
	row("exit code", num(out.ExitCode))
	return tw.Flush()
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
