package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshot"
)

// NewExportAuditCommand creates `export audit` (issue #343 / EVID-04).
func NewExportAuditCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "audit",
		Short: "Compare a recomputed export with the deployed snapshot (read-only)",
		Long: `Compare a candidate export with a baseline snapshot (issue #343 / EVID-04).

Story evidence and story teams are derived on every export from the stored
articles with the current rules, so correcting published stories is a
re-export. This command shows what the re-export changes before it is
published. It reads two documents and writes nothing: no database, no
network, no article is fetched.

For every story on both sides it reports the old and new evidence state
(unverified, unknown, reported, corroborated, confirmed) and teams, with the
source IDs and article URLs; the clusters that split or merge; and the
stories that disappear or appear. --candidate-content also checks that every
candidate homepage story has exactly one story page with the same teams
(the team listings) and the same evidence state.

--baseline and --candidate take a homepage.json or a site-snapshot .tar.gz
artifact (validated first). Older snapshots without the evidence detail
fields decode leniently.

Exit 0 when the audit ran; 1 when a page disagrees with the homepage, or a
--check-url story fails --expect-evidence or --expect-teams.

Example:
  huddlescope export audit --baseline deployed/homepage.json \
    --candidate web/data/homepage.json --candidate-content web/content/stories \
    --since 336h --check-url https://www.cbssports.com/nfl/news/... \
    --expect-evidence reported,corroborated,confirmed --expect-teams new-orleans-saints`,
		Annotations: map[string]string{"commandType": "export_audit"},
	}
	cmd.Flags().String("baseline", "", "Deployed snapshot: homepage.json or site-snapshot .tar.gz (required)")
	cmd.Flags().String("candidate", "", "Recomputed snapshot: homepage.json or site-snapshot .tar.gz (required)")
	cmd.Flags().String("candidate-content", "", "Candidate story pages directory; checks homepage/page/team-listing agreement")
	cmd.Flags().Duration("since", 0, "Bounded lookback: only stories last published within this window (default: all)")
	cmd.Flags().StringSlice("check-url", nil, "Article URL whose story is reported on both sides (repeatable)")
	cmd.Flags().StringSlice("expect-evidence", nil, "Allowed candidate evidence states for every --check-url story")
	cmd.Flags().StringSlice("expect-teams", nil, "Exact candidate teams for every --check-url story")
	cmd.Flags().StringP("output", "o", "text", "Output format: text|json")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return runExportAudit(cmd, d)
	}
	return cmd
}

func runExportAudit(cmd *cobra.Command, d *Deps) error {
	baselinePath, _ := cmd.Flags().GetString("baseline")
	candidatePath, _ := cmd.Flags().GetString("candidate")
	contentDir, _ := cmd.Flags().GetString("candidate-content")
	since, _ := cmd.Flags().GetDuration("since")
	checkURLs, _ := cmd.Flags().GetStringSlice("check-url")
	expectEvidence, _ := cmd.Flags().GetStringSlice("expect-evidence")
	expectTeams, _ := cmd.Flags().GetStringSlice("expect-teams")
	output, _ := cmd.Flags().GetString("output")

	if output != "text" && output != "json" {
		return NewExitError(2, fmt.Errorf("--output must be text or json"))
	}
	if baselinePath == "" || candidatePath == "" {
		return NewExitError(2, fmt.Errorf("--baseline and --candidate are required"))
	}
	if since < 0 {
		return NewExitError(2, fmt.Errorf("--since must not be negative"))
	}
	if (len(expectEvidence) > 0 || len(expectTeams) > 0) && len(checkURLs) == 0 {
		return NewExitError(2, fmt.Errorf("--expect-evidence and --expect-teams need at least one --check-url"))
	}
	for _, s := range expectEvidence {
		if _, ok := domain.ParseEvidenceLevel(s); !ok {
			return NewExitError(2, fmt.Errorf("unknown evidence state %q", s))
		}
	}
	cmd.SilenceUsage = true

	baseline, err := loadAuditSnapshot(baselinePath)
	if err != nil {
		return NewExitError(1, fmt.Errorf("baseline: %w", err))
	}
	candidate, err := loadAuditSnapshot(candidatePath)
	if err != nil {
		return NewExitError(1, fmt.Errorf("candidate: %w", err))
	}
	opts := domain.SnapshotAuditOptions{CheckURLs: checkURLs}
	if since > 0 {
		now := time.Now
		if d != nil && d.Now != nil {
			now = d.Now
		}
		opts.Since = now().UTC().Add(-since)
	}
	if contentDir != "" {
		if opts.Pages, err = snapshot.ReadStoryPages(contentDir); err != nil {
			return NewExitError(1, err)
		}
	}
	audit := domain.AuditSnapshots(baseline, candidate, opts)
	failures := auditFailures(audit, expectEvidence, expectTeams)

	if output == "json" {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		if err := enc.Encode(audit); err != nil {
			return fmt.Errorf("encode audit: %w", err)
		}
	} else {
		writeAuditText(cmd.OutOrStdout(), audit, failures)
	}
	if len(failures) > 0 {
		return NewExitError(1, fmt.Errorf("export audit: %s", strings.Join(failures, "; ")))
	}
	return nil
}

// loadAuditSnapshot reads a homepage.json, or the homepage of a validated
// site-snapshot archive.
func loadAuditSnapshot(path string) (domain.Snapshot, error) {
	if strings.HasSuffix(path, ".tar.gz") || strings.HasSuffix(path, ".tgz") {
		return snapshot.ReadSnapshot(path)
	}
	data, err := os.ReadFile(path) // #nosec G304 -- operator-supplied snapshot path
	if err != nil {
		return domain.Snapshot{}, err
	}
	var s domain.Snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return domain.Snapshot{}, fmt.Errorf("parse %s: %w", path, err)
	}
	return s, nil
}

// auditFailures lists what makes the audit fail: page disagreements and
// checked stories outside the expected evidence or teams.
func auditFailures(a domain.SnapshotAudit, expectEvidence, expectTeams []string) []string {
	var out []string
	if n := len(a.PageMismatches); n > 0 {
		out = append(out, fmt.Sprintf("%d story page(s) disagree with the homepage", n))
	}
	allowed := map[string]bool{}
	for _, s := range expectEvidence {
		l, _ := domain.ParseEvidenceLevel(s)
		allowed[l.String()] = true
	}
	want := strings.Join(normalizeSlugs(expectTeams), ",")
	for _, c := range a.URLChecks {
		if len(expectEvidence) == 0 && len(expectTeams) == 0 {
			continue
		}
		if c.After == nil {
			out = append(out, "not in the candidate: "+c.URL)
			continue
		}
		if len(allowed) > 0 && !allowed[c.After.Evidence] {
			out = append(out, fmt.Sprintf("%s evidence %s", c.URL, c.After.Evidence))
		}
		if len(expectTeams) > 0 && strings.Join(c.After.Teams, ",") != want {
			out = append(out, fmt.Sprintf("%s teams %s, want %s", c.URL, strings.Join(c.After.Teams, ","), want))
		}
	}
	return out
}

func normalizeSlugs(in []string) []string {
	return domain.MergeTeamSlugs(nil, in)
}

func writeAuditText(w io.Writer, a domain.SnapshotAudit, failures []string) {
	_, _ = fmt.Fprintf(w, "export audit: baseline %s (%d stories) -> candidate %s (%d stories)\n",
		auditDash(a.BaselineGeneratedAt), a.BaselineStories, auditDash(a.CandidateGeneratedAt), a.CandidateStories)
	if a.Since != "" {
		_, _ = fmt.Fprintf(w, "lookback: stories last published since %s\n", a.Since)
	}
	_, _ = fmt.Fprintf(w, "unchanged %d, evidence changed %d, teams changed %d, split %d, merged %d, removed %d, added %d\n",
		a.Counts[domain.AuditUnchanged], a.Counts[domain.AuditEvidenceChanged], a.Counts[domain.AuditTeamsChanged],
		a.Counts[domain.AuditSplit], a.Counts[domain.AuditMerge], a.Counts[domain.AuditRemoved], a.Counts[domain.AuditAdded])
	_, _ = fmt.Fprintln(w, "read-only: nothing was written")
	for _, c := range a.Changes {
		_, _ = fmt.Fprintf(w, "\n%s\n  story %s -> %s  sources %s\n", c.Title, c.StoryIDBefore, c.StoryIDAfter, strings.Join(c.SourceIDs, ","))
		if c.EvidenceBefore != c.EvidenceAfter {
			_, _ = fmt.Fprintf(w, "  evidence %s -> %s\n", c.EvidenceBefore, c.EvidenceAfter)
		}
		if len(c.TeamsRemoved)+len(c.TeamsAdded) > 0 {
			_, _ = fmt.Fprintf(w, "  teams %s -> %s\n", auditDash(strings.Join(c.TeamsBefore, ",")), auditDash(strings.Join(c.TeamsAfter, ",")))
		}
		for _, u := range c.URLs {
			_, _ = fmt.Fprintf(w, "  %s\n", u)
		}
	}
	for _, c := range a.ClusterChanges {
		_, _ = fmt.Fprintf(w, "\n%s: %s -> %s  %s\n", c.Kind, strings.Join(c.Before, ","), strings.Join(c.After, ","), c.Title)
	}
	for _, s := range a.Removed {
		_, _ = fmt.Fprintf(w, "removed: %s  %s\n", s.StoryID, s.Title)
	}
	for _, s := range a.Added {
		_, _ = fmt.Fprintf(w, "added:   %s  %s\n", s.StoryID, s.Title)
	}
	if a.PagesChecked > 0 {
		_, _ = fmt.Fprintf(w, "\nstory pages checked: %d, disagreeing: %d\n", a.PagesChecked, len(a.PageMismatches))
		for _, m := range a.PageMismatches {
			_, _ = fmt.Fprintf(w, "  %s %s: homepage %q, page %q (%s)\n", m.StoryID, m.Field, m.Homepage, m.Page, auditDash(m.Path))
		}
	}
	for _, c := range a.URLChecks {
		_, _ = fmt.Fprintf(w, "\ncheck %s\n  before: %s\n  after:  %s\n", c.URL, auditStateText(c.Before), auditStateText(c.After))
	}
	for _, f := range failures {
		_, _ = fmt.Fprintf(w, "FAIL: %s\n", f)
	}
}

func auditStateText(s *domain.AuditStoryState) string {
	if s == nil {
		return "not published"
	}
	return fmt.Sprintf("%s, teams %s (%s)", s.Evidence, auditDash(strings.Join(s.Teams, ",")), s.StoryID)
}

func auditDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
