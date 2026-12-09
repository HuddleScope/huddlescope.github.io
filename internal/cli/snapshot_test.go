package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotcontract"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotv1"
)

// Issue #454 / SNAP-05: the snapshot command operates on one file — no
// storage backend, no Turso, no credentials.

func cliFixtureArtifact(t *testing.T) string {
	t.Helper()
	st := snapshotv1.State{
		Generation: snapshotv1.Generation{
			GeneratedAt:   "2026-06-01T12:00:00Z",
			DataAsOf:      "2026-06-01T11:55:00Z",
			ExpiresAt:     "2026-06-15T12:00:00Z",
			StateRevision: "rev-cli",
			Rules:         map[string]string{"snapshot-contract": "1"},
		},
		Sources:      snapshotcontract.Sources{Sources: []snapshotcontract.Source{{ID: "espn-nfl", Name: "ESPN NFL", URL: "https://www.espn.com/nfl/rss"}}},
		Articles:     snapshotcontract.Articles{Articles: []snapshotcontract.Article{{ID: "a1", SourceID: "espn-nfl", URL: "https://www.espn.com/x/1", Title: "T", PublishedAt: "2026-06-01T10:00:00Z"}}},
		Stories:      snapshotcontract.Stories{Stories: []snapshotcontract.Story{{ID: "s1", Headline: "T", FirstPublishedAt: "2026-06-01T09:00:00Z", LastPublishedAt: "2026-06-01T11:00:00Z", ArticleIDs: []string{"a1"}, CompetitionID: "nfl", Evidence: "confirmed"}}},
		Rankings:     snapshotcontract.Rankings{DataAsOf: "2026-06-01T11:55:00Z", Rankings: []snapshotcontract.RankedStory{{StoryID: "s1", Rank: 1, Score: 0.5}}},
		Competitions: snapshotcontract.Competitions{Competitions: []snapshotcontract.Competition{{ID: "nfl", Name: "NFL"}}},
		Teams:        snapshotcontract.Teams{Teams: []snapshotcontract.Team{{Slug: "nyg", Name: "New York Giants", ShortName: "Giants", Abbreviation: "NYG", CompetitionID: "nfl"}}},
		Entities:     snapshotcontract.Entities{},
		FeedHealth:   snapshotcontract.FeedHealthFile{GeneratedAt: "2026-06-01T11:55:00Z"},
		Heartbeat:    snapshotcontract.Heartbeat{GeneratedAt: "2026-06-01T11:55:00Z", DataAsOf: "2026-06-01T11:55:00Z", Stories: 1, Articles: 1},
	}
	path := filepath.Join(t.TempDir(), "snapshot.tar.gz")
	if _, err := snapshotv1.Build(st, path); err != nil {
		t.Fatal(err)
	}
	return path
}

func runSnapshotCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	cmd := NewSnapshotCommand()
	cmd.SetArgs(args)
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	err := cmd.Execute()
	return buf.String(), err
}

func TestSnapshotCLIValidateInspectRestore(t *testing.T) {
	path := cliFixtureArtifact(t)

	out, err := runSnapshotCLI(t, "validate", path)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	if !strings.Contains(out, "valid:") || !strings.Contains(out, "rev-cli") {
		t.Fatalf("validate output = %q", out)
	}

	out, err = runSnapshotCLI(t, "inspect", path)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if !strings.Contains(out, "generationId") {
		t.Fatalf("inspect output = %q", out)
	}

	dir := filepath.Join(t.TempDir(), "out")
	out, err = runSnapshotCLI(t, "restore", path, "--to", dir)
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if !strings.Contains(out, "restored") {
		t.Fatalf("restore output = %q", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err != nil {
		t.Fatalf("restored manifest: %v", err)
	}
}

func TestSnapshotCLIRejectsMissingAndInvalid(t *testing.T) {
	if _, err := runSnapshotCLI(t, "validate", filepath.Join(t.TempDir(), "missing.tar.gz")); err == nil {
		t.Fatal("validate of a missing file must fail")
	}
	path := cliFixtureArtifact(t)
	if _, err := runSnapshotCLI(t, "restore", path); err == nil {
		t.Fatal("restore without --to must fail")
	}
}
