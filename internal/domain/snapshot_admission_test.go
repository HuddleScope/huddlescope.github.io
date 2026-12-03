package domain

import "testing"

// TestRevalidateSnapshotAdmission_LatestUsesStorySummary (issue #344): a
// valid snapshot of the Tyler Shough incident must restore. Its FOX 8 report
// names no team in the headline; ingest admitted it with its summary, so the
// restore check reads the summary of the story it belongs to. A latest item
// in no story is still checked from its title alone, and a leak still
// fails.
func TestRevalidateSnapshotAdmission_LatestUsesStorySummary(t *testing.T) {
	c := loadRelevanceTestClassifier(t)
	strict := func(string) (AdmissionPolicy, bool) { return AdmissionStrict, true }
	const fox = "https://www.fox8live.com/2026/12/01/report-shough-out-indefinitely-with-shoulder-injury/"
	title := "Report: Shough out indefinitely with shoulder injury"
	story := SnapshotStory{ID: "s", Title: title,
		Summary:    "The Saints quarterback was hurt against the Bengals, according to NFL Network's Tom Pelissero.",
		Publishers: []PublisherRef{{ID: "fox8live", URL: fox + "?utm_source=rss"}}}
	latest := SnapshotArticle{SourceID: "fox8live", Title: title, URL: fox}

	if v := RevalidateSnapshotAdmission(Snapshot{Stories: []SnapshotStory{story}, Latest: []SnapshotArticle{latest}}, c, strict); len(v) != 0 {
		t.Fatalf("valid incident snapshot rejected: %+v", v)
	}
	// Without the story, the headline alone is not NFL evidence: fail closed.
	if v := RevalidateSnapshotAdmission(Snapshot{Latest: []SnapshotArticle{latest}}, c, strict); len(v) != 1 || v[0].Kind != "latest" {
		t.Fatalf("latest item without a story = %+v, want one violation", v)
	}
	// A leak is rejected both as a story publisher and as a latest item.
	const leak = "https://www.profootballnetwork.com/nba/luka-doncic-lakers-future-fans-react/"
	nba := SnapshotStory{ID: "n", Title: "Luka Doncic sparks fan debate with stance on Lakers future",
		Summary: "Fans react to the comments.", Publishers: []PublisherRef{{ID: "pfn", URL: leak}}}
	v := RevalidateSnapshotAdmission(Snapshot{Stories: []SnapshotStory{story, nba},
		Latest: []SnapshotArticle{latest, {SourceID: "pfn", Title: nba.Title, URL: leak}}}, c, strict)
	if len(v) != 2 || v[0].URL != leak || v[1].URL != leak {
		t.Fatalf("leak violations = %+v, want the leak as latest and story", v)
	}
}
