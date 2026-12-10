package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotcontract"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotv1"
)

func projectTestState() snapshotv1.State {
	return snapshotv1.State{
		Generation: snapshotv1.Generation{
			GeneratedAt:            "2026-06-01T12:00:00Z",
			DataAsOf:               "2026-06-01T11:00:00Z",
			LastSuccessfulIngestAt: "2026-06-01T11:00:00Z",
			StateRevision:          "rev-1",
		},
		Sources: snapshotcontract.Sources{Sources: []snapshotcontract.Source{
			{ID: "espn-nfl", Name: "ESPN NFL", URL: "https://www.espn.com/nfl/rss"},
			{ID: "nf", Name: "NFL.com", URL: "https://www.nfl.com/feeds/rss"},
		}},
		FeedHealth: snapshotcontract.FeedHealthFile{
			GeneratedAt: "2026-06-01T12:00:00Z",
			Sources: []snapshotcontract.FeedHealth{
				{SourceID: "espn-nfl", Status: "ok", Items: 15, LastFetchAt: "2026-06-01T11:00:00Z"},
				{SourceID: "nf", Status: "error", LastError: "timeout"},
			},
		},
		Heartbeat: snapshotcontract.Heartbeat{
			GeneratedAt:            "2026-06-01T12:00:00Z",
			LastSuccessfulIngestAt: "2026-06-01T11:00:00Z",
			DataAsOf:               "2026-06-01T11:00:00Z",
			Stories:                1,
			Articles:               2,
		},
	}
}

// TestFeedHealthFromState (issue #457 / SNAP-08): the committed feed-health
// document maps onto the site's feeds.json shape, with names and URLs from
// the committed source directory.
func TestFeedHealthFromState(t *testing.T) {
	st := projectTestState()
	st.FeedHealth.Sources = append(st.FeedHealth.Sources, snapshotcontract.FeedHealth{
		SourceID: "unknown", Status: "ok",
	})
	if _, err := feedHealthFromState(st); err == nil {
		t.Fatal("feed health accepted a row without a source in sources.json")
	}

	st = projectTestState()
	fh, err := feedHealthFromState(st)
	if err != nil {
		t.Fatalf("feedHealthFromState: %v", err)
	}
	if fh.RunID != "rev-1" || fh.GeneratedAt != "2026-06-01T12:00:00Z" || fh.RunStatus != domain.RunStatusOK {
		t.Fatalf("feed health envelope = %+v", fh)
	}
	if len(fh.Sources) != 2 {
		t.Fatalf("feeds = %+v", fh.Sources)
	}
	ok, failed := fh.Sources[0], fh.Sources[1]
	if ok.SourceID != "espn-nfl" || ok.Name != "ESPN NFL" || ok.Status != domain.FeedStatusHealthy ||
		ok.EntriesTotal != 15 || ok.LastChecked == nil || ok.LastSucceeded == nil {
		t.Fatalf("healthy row = %+v", ok)
	}
	if failed.Status != domain.FeedStatusFailed || failed.Error != "timeout" || failed.LastSucceeded != nil {
		t.Fatalf("failed row = %+v", failed)
	}
	if fh.Summary.Healthy != 1 || fh.Summary.Failed != 1 || fh.Summary.Processed != 2 || fh.Summary.Entries != 15 {
		t.Fatalf("summary = %+v", fh.Summary)
	}
}

// TestFeedStatusFromCommittedRejectsUnknown: an unknown committed status
// fails closed instead of rendering a wrong dashboard row.
func TestFeedStatusFromCommittedRejectsUnknown(t *testing.T) {
	for _, status := range []string{"ok", "stale", "error", "disabled"} {
		if _, err := feedStatusFromCommitted(status); err != nil {
			t.Fatalf("status %q: %v", status, err)
		}
	}
	if _, err := feedStatusFromCommitted("weird"); err == nil {
		t.Fatal("unknown committed status accepted")
	}
}

// TestWriteHeartbeatFromState: the committed heartbeat document maps onto
// the site's liveness record, and a failing source downgrades it to partial.
func TestWriteHeartbeatFromState(t *testing.T) {
	dir := t.TempDir()
	st := projectTestState()
	if err := writeHeartbeat(nil, dir, st); err != nil {
		t.Fatalf("writeHeartbeat: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "heartbeat.json"))
	if err != nil {
		t.Fatalf("read heartbeat: %v", err)
	}
	var hb domain.Heartbeat
	if err := json.Unmarshal(data, &hb); err != nil {
		t.Fatalf("unmarshal heartbeat: %v", err)
	}
	if hb.RunID != "rev-1" || hb.AttemptedAt != "2026-06-01T12:00:00Z" || hb.Status != domain.HeartbeatStatusPartial {
		t.Fatalf("heartbeat = %+v", hb)
	}
	if hb.IngestedAt == nil || *hb.IngestedAt != "2026-06-01T11:00:00Z" {
		t.Fatalf("ingestedAt = %v", hb.IngestedAt)
	}
	if hb.SourcesChecked != 2 || hb.SourcesFailed != 1 || len(hb.Errors) != 1 {
		t.Fatalf("heartbeat sources = %+v", hb)
	}
}

// TestWriteSourceDirectoryFromState: the committed health state re-projects
// into sources.json without touching storage.
func TestWriteSourceDirectoryFromState(t *testing.T) {
	dir := t.TempDir()
	st := projectTestState()
	cfg := config.Config{Sources: []config.Source{{ID: "espn-nfl", Name: "ESPN NFL", URL: "https://www.espn.com/nfl/rss", Enabled: true}}}
	if err := writeSourceDirectory(nil, cfg, dir, st, time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("writeSourceDirectory: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "sources.json"))
	if err != nil {
		t.Fatalf("read sources: %v", err)
	}
	if !strings.Contains(string(data), "espn-nfl") {
		t.Fatalf("sources.json missing the committed source: %s", data)
	}
}

// Artifacts published before the producer fix carry the legacy "failing"
// status (publish-site run 48582682047). They stay projectable for the
// 14-day GHCR retention window, as a failed feed.
func TestFeedStatusFromCommittedAcceptsLegacyFailing(t *testing.T) {
	got, err := feedStatusFromCommitted("failing")
	if err != nil {
		t.Fatalf("legacy failing: %v", err)
	}
	if got != domain.FeedStatusFailed {
		t.Fatalf("legacy failing = %v, want failed", got)
	}
}
