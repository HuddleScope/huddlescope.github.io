package domain

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

const (
	auditShough = "https://www.cbssports.com/nfl/news/breaking-saints-qb-tyler-shough-out-indefinitely-due-to-ac-joint-injury/"
	auditRecap  = "https://www.cbssports.com/nfl/news/saints-beat-bengals-rattler/"
)

// legacyBaseline is a homepage.json as deployed before EVID-01..03: a
// legacy integer evidence level (1 = unverified), no evidence reasons,
// claims or ruleset, and the Bengals on the Shough story.
const legacyBaseline = `{
  "version": "2",
  "generatedAt": "2026-12-02T12:00:00Z",
  "stories": [
    {"id": "g-shough", "title": "Saints QB Tyler Shough out indefinitely", "summary": "",
     "firstPublishedAt": "2026-12-02T10:00:00Z", "lastPublishedAt": "2026-12-02T10:00:00Z",
     "score": 80, "evidenceLevel": 1,
     "publishers": [{"id": "cbs-nfl", "name": "CBS Sports", "url": "` + auditShough + `?utm_source=rss"}],
     "teams": ["new-orleans-saints", "cincinnati-bengals"]},
    {"id": "g-pair", "title": "Falcons fire Raheem Morris", "summary": "",
     "firstPublishedAt": "2026-12-02T09:00:00Z", "lastPublishedAt": "2026-12-02T09:30:00Z",
     "score": 70, "evidenceLevel": "reported", "evidenceLevelCSS": "reported",
     "publishers": [{"id": "pfn", "name": "PFN", "url": "https://a.example/falcons"},
                    {"id": "pft-nbc", "name": "PFT", "url": "https://b.example/bears"}],
     "teams": ["atlanta-falcons"]},
    {"id": "g-gone", "title": "Old story", "summary": "",
     "firstPublishedAt": "2026-11-01T09:00:00Z", "lastPublishedAt": "2026-11-01T09:00:00Z",
     "score": 10, "evidenceLevel": 0, "publishers": [{"id": "pfn", "name": "PFN", "url": "https://a.example/old"}]}
  ],
  "latest": [], "teams": []
}`

func auditCandidate() Snapshot {
	return Snapshot{GeneratedAt: "2026-12-03T12:00:00Z", Stories: []SnapshotStory{
		{ID: "n-shough", Title: "Saints QB Tyler Shough out indefinitely", LastPublishedAt: "2026-12-02T10:00:00Z",
			EvidenceLevel: EvidenceReported, EvidenceLevelCSS: "reported",
			Publishers: []PublisherRef{{ID: "cbs-nfl", URL: auditShough}}, Teams: []string{"new-orleans-saints"}},
		{ID: "n-falcons", Title: "Falcons fire Raheem Morris", LastPublishedAt: "2026-12-02T09:00:00Z",
			EvidenceLevel: EvidenceReported, EvidenceLevelCSS: "reported",
			Publishers: []PublisherRef{{ID: "pfn", URL: "https://a.example/falcons"}}, Teams: []string{"atlanta-falcons"}},
		{ID: "n-bears", Title: "Bears hire coordinator", LastPublishedAt: "2026-12-02T09:30:00Z",
			Publishers: []PublisherRef{{ID: "pft-nbc", URL: "https://b.example/bears"}}, Teams: []string{"chicago-bears"}},
		{ID: "n-recap", Title: "Saints beat Bengals 24-17", LastPublishedAt: "2026-12-01T09:00:00Z",
			Publishers: []PublisherRef{{ID: "cbs-nfl", URL: auditRecap}}, Teams: []string{"cincinnati-bengals", "new-orleans-saints"}},
	}}
}

func TestAuditSnapshots_LegacyBaseline(t *testing.T) {
	var base Snapshot
	if err := json.Unmarshal([]byte(legacyBaseline), &base); err != nil {
		t.Fatalf("a pre-EVID homepage.json must still decode: %v", err)
	}
	a := AuditSnapshots(base, auditCandidate(), SnapshotAuditOptions{CheckURLs: []string{auditShough}})

	if len(a.Changes) != 1 {
		t.Fatalf("changes = %+v, want the Shough story only", a.Changes)
	}
	ch := a.Changes[0]
	if ch.EvidenceBefore != "unverified" || ch.EvidenceAfter != "reported" {
		t.Errorf("evidence %s -> %s, want unverified -> reported", ch.EvidenceBefore, ch.EvidenceAfter)
	}
	if !reflect.DeepEqual(ch.TeamsRemoved, []string{"cincinnati-bengals"}) || ch.TeamsAdded != nil {
		t.Errorf("teams removed %v added %v", ch.TeamsRemoved, ch.TeamsAdded)
	}
	if !reflect.DeepEqual(ch.Kinds, []string{AuditEvidenceChanged, AuditTeamsChanged}) {
		t.Errorf("kinds = %v", ch.Kinds)
	}
	if !reflect.DeepEqual(ch.SourceIDs, []string{"cbs-nfl"}) || !reflect.DeepEqual(ch.URLs, []string{auditShough}) {
		t.Errorf("identity = %v %v", ch.SourceIDs, ch.URLs)
	}
	if a.EvidenceTransitions["unverified->reported"] != 1 {
		t.Errorf("transitions = %v", a.EvidenceTransitions)
	}
	if len(a.ClusterChanges) != 1 || a.ClusterChanges[0].Kind != AuditSplit ||
		!reflect.DeepEqual(a.ClusterChanges[0].After, []string{"n-falcons", "n-bears"}) {
		t.Errorf("cluster changes = %+v, want g-pair split", a.ClusterChanges)
	}
	if len(a.Removed) != 1 || a.Removed[0].StoryID != "g-gone" {
		t.Errorf("removed = %+v", a.Removed)
	}
	if len(a.Added) != 1 || a.Added[0].StoryID != "n-recap" {
		t.Errorf("added = %+v", a.Added)
	}
	if len(a.URLChecks) != 1 || a.URLChecks[0].Before == nil || a.URLChecks[0].After == nil ||
		a.URLChecks[0].After.Evidence != "reported" ||
		!reflect.DeepEqual(a.URLChecks[0].After.Teams, []string{"new-orleans-saints"}) {
		t.Errorf("url check = %+v", a.URLChecks)
	}
	// Determinism: the same inputs give the same document.
	b, _ := json.Marshal(a)
	c, _ := json.Marshal(AuditSnapshots(base, auditCandidate(), SnapshotAuditOptions{CheckURLs: []string{auditShough}}))
	if string(b) != string(c) {
		t.Error("audit is not deterministic")
	}
}

func TestAuditSnapshots_MergeAndWindow(t *testing.T) {
	base := Snapshot{Stories: []SnapshotStory{
		{ID: "a", LastPublishedAt: "2026-12-02T09:00:00Z", Publishers: []PublisherRef{{URL: "https://x.example/1"}}},
		{ID: "b", LastPublishedAt: "2026-12-02T09:00:00Z", Publishers: []PublisherRef{{URL: "https://x.example/2"}}},
		{ID: "old", LastPublishedAt: "2026-10-01T09:00:00Z", Publishers: []PublisherRef{{URL: "https://x.example/3"}}},
	}}
	cand := Snapshot{Stories: []SnapshotStory{
		{ID: "ab", LastPublishedAt: "2026-12-02T09:00:00Z", Publishers: []PublisherRef{{URL: "https://x.example/1"}, {URL: "https://x.example/2"}}},
	}}
	a := AuditSnapshots(base, cand, SnapshotAuditOptions{Since: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)})
	if len(a.ClusterChanges) != 1 || a.ClusterChanges[0].Kind != AuditMerge ||
		!reflect.DeepEqual(a.ClusterChanges[0].Before, []string{"a", "b"}) {
		t.Errorf("cluster changes = %+v, want a+b merged", a.ClusterChanges)
	}
	if len(a.Removed) != 0 {
		t.Errorf("a story outside the lookback must not be reported: %+v", a.Removed)
	}
	if a.Since != "2026-12-01T00:00:00Z" {
		t.Errorf("since = %q", a.Since)
	}
}

func TestAuditSnapshots_PageConsistency(t *testing.T) {
	cand := auditCandidate()
	pages := []StoryPageView{
		{Path: "shough.md", URLs: []string{auditShough}, Teams: []string{"new-orleans-saints"}, Evidence: "reported"},
		{Path: "falcons.md", URLs: []string{"https://a.example/falcons"}, Teams: []string{"atlanta-falcons"}, Evidence: "unverified"},
		{Path: "bears.md", URLs: []string{"https://b.example/bears"}, Teams: []string{"chicago-bears", "cincinnati-bengals"}},
	}
	a := AuditSnapshots(Snapshot{}, cand, SnapshotAuditOptions{Pages: pages})
	if a.PagesChecked != 4 {
		t.Errorf("pages checked = %d", a.PagesChecked)
	}
	got := map[string]string{}
	for _, m := range a.PageMismatches {
		got[m.StoryID] = m.Field
	}
	want := map[string]string{"n-falcons": "evidence", "n-bears": "teams", "n-recap": "page"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("mismatches = %+v, want %v", a.PageMismatches, want)
	}
}

// TestAuditSnapshots_DiagnosticReview (issue #344): every change carries
// the members, before/after scores and claims, the review counts rumor
// labels and team links on both sides, the remaining unverified stories are
// listed for review, and --limit bounds the lists but never the counts.
func TestAuditSnapshots_DiagnosticReview(t *testing.T) {
	var base Snapshot
	if err := json.Unmarshal([]byte(legacyBaseline), &base); err != nil {
		t.Fatal(err)
	}
	cand := auditCandidate()
	cand.Stories[0].Score = 75
	cand.Stories[0].EvidenceReasons = []string{"unknown_origin", "single_origin"}
	cand.Stories[0].EvidenceClaims = []ClaimEvidence{{Claim: "injury", State: EvidenceReported, Reports: 2, Origins: 1}}
	cand.Stories[0].EvidenceReports, cand.Stories[0].EvidenceOrigins = 2, 1
	rumor := SnapshotStory{ID: "n-rumor", Title: "Trade rumors: Saints linked to QB", LastPublishedAt: "2026-12-02T11:00:00Z",
		EvidenceLevel: EvidenceUnverified, EvidenceLevelCSS: "unverified", EvidenceReasons: []string{"speculation"},
		Publishers: []PublisherRef{{ID: "nfltr", URL: "https://c.example/rumor"}}}
	cand.Stories = append(cand.Stories, rumor)

	a := AuditSnapshots(base, cand, SnapshotAuditOptions{})
	ch := a.Changes[0]
	if ch.ScoreBefore != 80 || ch.ScoreAfter != 75 || ch.ReportsAfter != 2 || ch.OriginsAfter != 1 {
		t.Errorf("scores/counts = %+v", ch)
	}
	if !reflect.DeepEqual(ch.ClaimsAfter, []string{"injury=reported"}) || ch.ClaimsBefore != nil ||
		!reflect.DeepEqual(ch.ReasonsAfter, []string{"single_origin", "unknown_origin"}) {
		t.Errorf("claims %v -> %v reasons %v", ch.ClaimsBefore, ch.ClaimsAfter, ch.ReasonsAfter)
	}
	want := AuditReview{RumorLabelsBefore: 1, RumorLabelsAfter: 1, RumorLabelsRemoved: 1, TeamLinksRemoved: 1, Splits: 1}
	if a.Review != want {
		t.Errorf("review = %+v, want %+v", a.Review, want)
	}
	if len(a.Unverified) != 1 || a.Unverified[0].StoryID != "n-rumor" ||
		!reflect.DeepEqual(a.Unverified[0].SourceIDs, []string{"nfltr"}) || a.Unverified[0].URLs[0] != "https://c.example/rumor" {
		t.Errorf("unverified = %+v", a.Unverified)
	}
	if a.Truncated {
		t.Error("no limit, nothing truncated")
	}

	limited := AuditSnapshots(base, cand, SnapshotAuditOptions{Limit: 1})
	if !limited.Truncated || len(limited.Added) != 1 || limited.Counts[AuditAdded] != 2 || limited.Review != want {
		t.Errorf("limit 1: truncated %v added %d (count %d) review %+v", limited.Truncated, len(limited.Added), limited.Counts[AuditAdded], limited.Review)
	}
}
