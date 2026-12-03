package domain

import "sort"

// SnapshotAdmissionViolation is one item of an exported site snapshot that
// the current admission gate does not admit (issue #337).
type SnapshotAdmissionViolation struct {
	Kind     string            `json:"kind"` // "story" or "latest"
	ID       string            `json:"id,omitempty"`
	SourceID string            `json:"source_id"`
	Title    string            `json:"title"`
	URL      string            `json:"url"`
	Decision RelevanceDecision `json:"decision"`
	Policy   AdmissionPolicy   `json:"policy"`
	Reasons  []string          `json:"reasons"`
}

// RevalidateSnapshotAdmission re-runs the current admission gate over an
// exported snapshot (issue #337): every latest article, and every publisher
// link of every story (with the story's title and summary). It is the check
// a restore of an older site-snapshot artifact must pass, so a snapshot taken
// before a remediation cannot republish quarantined content. Unknown sources
// are classified strictly. The result is sorted and deterministic.
func RevalidateSnapshotAdmission(s Snapshot, c *RelevanceClassifier, policyFor func(sourceID string) (AdmissionPolicy, bool)) []SnapshotAdmissionViolation {
	policy := func(id string) AdmissionPolicy {
		if policyFor != nil {
			if p, ok := policyFor(id); ok {
				return p
			}
		}
		return AdmissionStrict
	}
	var out []SnapshotAdmissionViolation
	check := func(kind, id, source, title, summary, url string) {
		p := policy(source)
		res := c.Classify(RelevanceInput{Title: title, Summary: summary, URL: url})
		if d := p.Admit(res); d != RelevanceAcceptNFL {
			out = append(out, SnapshotAdmissionViolation{Kind: kind, ID: id, SourceID: source, Title: title,
				URL: url, Decision: d, Policy: p, Reasons: res.Reasons})
		}
	}
	// A latest article carries no summary in the snapshot, but ingest
	// admitted it with its feed summary. When it is also a publisher link of
	// a story, it is checked with that story's summary, as the story check
	// below does (issue #344: a valid snapshot of the Tyler Shough incident
	// could not be restored because "Report: Shough out indefinitely with
	// shoulder injury" names no team in its headline). A latest article in
	// no story is still checked from its title and URL alone.
	summaryByURL := map[string]string{}
	for _, st := range s.Stories {
		for _, pub := range st.Publishers {
			if k := CanonicalURL(pub.URL); k != "" {
				if _, ok := summaryByURL[k]; !ok {
					summaryByURL[k] = st.Summary
				}
			}
		}
	}
	for _, a := range s.Latest {
		check("latest", "", a.SourceID, a.Title, summaryByURL[CanonicalURL(a.URL)], a.URL)
	}
	for _, st := range s.Stories {
		for _, pub := range st.Publishers {
			check("story", st.ID, pub.ID, st.Title, st.Summary, pub.URL)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].URL != out[j].URL {
			return out[i].URL < out[j].URL
		}
		return out[i].Kind < out[j].Kind
	})
	return out
}
