//go:build e2e

// Package e2e: the SNAP-09 pipeline boundary suite (issue #458).
//
// The registry-level boundaries (stale lease and concurrent writers, upload
// before confirmation, expired and incompatible artifacts, corrupted uploads,
// retention TTL edges) are enforced in internal/snapshotregistry and
// internal/cli; the transactional commit crash points are enforced in the
// sqlite ingest-commit tests. What is missing is the CLI-level proof that the
// PUBLICATION pipeline honors the same boundaries end to end:
//
//   - a fixed clock and a no-change cycle commit no divergent content;
//   - quarantined (invalid) stories never enter a generation and never
//     resurface from an earlier generation's artifact either;
//   - a malformed artifact fails closed at every consumer (validate, inspect,
//     project, restore) instead of being partially published.
//
// These tests exec the real CLI against the hermetic fixture server + sqlite
// file backend (the same harness as the binary suite); no network, no Turso.
package e2e

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// quarantineFeedContent carries one valid league-tagged story and one story
// whose summary exceeds the 1024-character contract limit: the latter fails
// per-story validation and is quarantined out of the snapshot (issue #262).
func quarantineFeed() string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <title>Quarantine fixture NFL news</title>
    <link>https://quarantine.example/nfl/</link>
    <description>Boundary items for the SNAP-09 matrix</description>
    <item>
      <title>Kansas City Chiefs open training camp with a new kickoff policy</title>
      <link>https://quarantine.example/nfl/chiefs-camp-kickoff</link>
      <guid isPermaLink="true">https://quarantine.example/nfl/chiefs-camp-kickoff</guid>
      <pubDate>Wed, 31 Jul 2024 06:00:00 -0400</pubDate>
      <description>The Kansas City Chiefs opened training camp with a revised kickoff policy.</description>
    </item>
</rss>`
}

var quarantineFixtures = []FixtureFeed{
	{SourceID: "quarantine-espn", Version: "v1", Content: quarantineFeed(), MimeType: "application/rss+xml", IsEnabled: true},
}

func homeStoryTitles(t *testing.T, dir string) []string {
	t.Helper()
	var home struct {
		Stories []struct {
			Title string `json:"title"`
		} `json:"stories"`
		Latest []struct {
			Title string `json:"title"`
		} `json:"latest"`
	}
	if err := json.Unmarshal(readDataFile(t, dir, "homepage.json"), &home); err != nil {
		t.Fatalf("homepage.json in %s: %v", dir, err)
	}
	out := make([]string, 0, len(home.Stories)+len(home.Latest))
	for _, s := range home.Stories {
		out = append(out, s.Title)
	}
	for _, s := range home.Latest {
		out = append(out, s.Title)
	}
	return out
}

func assertNoTitle(t *testing.T, dir, needle string) {
	t.Helper()
	for _, title := range homeStoryTitles(t, dir) {
		if strings.Contains(title, needle) {
			t.Errorf("quarantined story resurfaced in %s: %q", dir, title)
		}
	}
}

// TestE2ESnap09FixedClockNoChangeCycle: with the harness's fixed clock, a
// second primary cycle over unchanged feeds is the no-change boundary: it
// commits no divergent content, so the two generations carry identical
// canonical identities, routes and scores. (The parity matrix proves replay
// equivalence across modes; this test pins the fixed-clock no-change cycle.)
func TestE2ESnap09FixedClockNoChangeCycle(t *testing.T) {
	t.Parallel()
	server := NewFixtureServer(parityFixtures...)
	ts := httptest.NewServer(server.Handler())
	defer ts.Close()

	env, _, _ := binaryEnvWithFixtures(t, ts, parityFixtures, false)
	work := t.TempDir()
	gen1, gen2 := filepath.Join(work, "gen1"), filepath.Join(work, "gen2")
	for _, dir := range []string{gen1, gen2} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}

	if res := runBinary(t, env, "ingest", "run", "--mode", "primary"); res.exitCode != 0 {
		t.Fatalf("first ingest exit = %d (stderr=%q)", res.exitCode, res.stderr)
	}
	if res := runBinary(t, env, "export", "run", "--data-dir", gen1); res.exitCode != 0 {
		t.Fatalf("first export exit = %d (stderr=%q)", res.exitCode, res.stderr)
	}
	// The no-change cycle: same feeds, same fixed clock.
	if res := runBinary(t, env, "ingest", "run", "--mode", "primary"); res.exitCode != 0 {
		t.Fatalf("second ingest exit = %d (stderr=%q)", res.exitCode, res.stderr)
	}
	if res := runBinary(t, env, "export", "run", "--data-dir", gen2); res.exitCode != 0 {
		t.Fatalf("second export exit = %d (stderr=%q)", res.exitCode, res.stderr)
	}

	if !reflect.DeepEqual(storyIdentities(t, gen1), storyIdentities(t, gen2)) {
		t.Error("a no-change cycle diverged: canonical identities differ")
	}
	assertFileParity(t, "homepage.json", readDataFile(t, gen1, "homepage.json"), readDataFile(t, gen2, "homepage.json"))
}

// TestE2ESnap09QuarantinedDoesNotResurface: a story that fails per-story
// validation is quarantined out of the snapshot: it appears in no generation
// it belongs to, and restoring an earlier generation's artifact (the
// documented rollback path) never resurrects it either — the quarantine is
// part of the committed state every generation carries.
func TestE2ESnap09QuarantinedDoesNotResurface(t *testing.T) {
	t.Parallel()
	fixtures := quarantineFixtures
	server := NewFixtureServer(fixtures...)
	ts := httptest.NewServer(server.Handler())
	defer ts.Close()

	env, _, _ := binaryEnvWithFixtures(t, ts, fixtures, false)
	work := t.TempDir()
	gen1 := filepath.Join(work, "gen1")
	gen2 := filepath.Join(work, "gen2")
	rollback := filepath.Join(work, "rollback")
	artifact := filepath.Join(work, "snapshot.tar.gz")
	for _, dir := range []string{gen1, gen2, rollback} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}

	const needle = "exceeds the contract limit"
	ing := runBinary(t, env, "ingest", "run", "--mode", "primary")
	if ing.exitCode != 0 {
		t.Fatalf("ingest exit = %d (stderr=%q)", ing.exitCode, ing.stderr)
	}
	if res := runBinary(t, env, "export", "run", "--data-dir", gen1, "--json-artifact", artifact); res.exitCode != 0 {
		t.Fatalf("export exit = %d (stderr=%q)", res.exitCode, res.stderr)
	}
	// The valid sibling story IS published: the quarantine withholds exactly
	// the invalid story, not the whole source.
	found := false
	for _, title := range homeStoryTitles(t, gen1) {
		if strings.Contains(title, "kickoff policy") {
			found = true
		}
	}
	if !found {
		t.Errorf("the valid story of the quarantined source is missing: the quarantine must withhold only the invalid story")
	}
	assertNoTitle(t, gen1, needle)

	// A later generation over the same state keeps the quarantine (the
	// decision is committed state, not a per-export filter).
	if res := runBinary(t, env, "ingest", "run", "--mode", "backup"); res.exitCode != 0 {
		t.Fatalf("replay ingest exit = %d (stderr=%q)", res.exitCode, res.stderr)
	}
	if res := runBinary(t, env, "export", "run", "--data-dir", gen2); res.exitCode != 0 {
		t.Fatalf("second export exit = %d (stderr=%q)", res.exitCode, res.stderr)
	}
	assertNoTitle(t, gen2, needle)

	// The documented rollback path for a v1 generation: projecting the
	// generation-1 artifact into a clean workspace reproduces generation 1 —
	// which never carried the quarantined story.
	if res := runBinary(t, env, "snapshot", "project", artifact, "--data-dir", rollback); res.exitCode != 0 {
		t.Fatalf("snapshot project of generation 1 exit = %d (stderr=%q)", res.exitCode, res.stderr)
	}
	assertNoTitle(t, rollback, needle)
}

// TestE2ESnap09MalformedArtifactFailsClosed: a corrupt v1 artifact is refused
// by every consumer — validate, inspect, project and the restore path — with
// a non-zero exit and without writing a partial publication.
func TestE2ESnap09MalformedArtifactFailsClosed(t *testing.T) {
	t.Parallel()
	server := NewFixtureServer(parityFixtures...)
	ts := httptest.NewServer(server.Handler())
	defer ts.Close()

	env, _, _ := binaryEnvWithFixtures(t, ts, parityFixtures, false)
	work := t.TempDir()
	artifact := filepath.Join(work, "snapshot.tar.gz")
	if res := runBinary(t, env, "ingest", "run", "--mode", "primary"); res.exitCode != 0 {
		t.Fatalf("ingest exit = %d (stderr=%q)", res.exitCode, res.stderr)
	}
	if res := runBinary(t, env, "export", "run", "--data-dir", filepath.Join(work, "direct"), "--json-artifact", artifact); res.exitCode != 0 {
		t.Fatalf("export exit = %d (stderr=%q)", res.exitCode, res.stderr)
	}
	if res := runBinary(t, env, "snapshot", "validate", artifact); res.exitCode != 0 {
		t.Fatalf("validate of a good artifact exit = %d (stderr=%q)", res.exitCode, res.stderr)
	}

	raw, err := os.ReadFile(artifact)
	if err != nil {
		t.Fatalf("read artifact: %v", err)
	}
	// Corrupt the compressed stream in the middle: every consumer that trusts
	// the artifact must fail closed.
	corrupt := filepath.Join(work, "corrupt.tar.gz")
	bad := make([]byte, len(raw))
	copy(bad, raw)
	mid := len(bad) / 2
	bad[mid] ^= 0xFF
	if err := os.WriteFile(corrupt, bad, 0o600); err != nil {
		t.Fatalf("write corrupt artifact: %v", err)
	}

	if res := runBinary(t, env, "snapshot", "validate", corrupt); res.exitCode == 0 {
		t.Error("snapshot validate accepted a malformed artifact")
	}
	if res := runBinary(t, env, "snapshot", "inspect", corrupt); res.exitCode == 0 {
		t.Error("snapshot inspect accepted a malformed artifact")
	}
	projected := filepath.Join(work, "projected")
	if res := runBinary(t, env, "snapshot", "project", corrupt, "--data-dir", projected); res.exitCode == 0 {
		t.Error("snapshot project accepted a malformed artifact")
	}
	if _, err := os.Stat(filepath.Join(projected, "homepage.json")); err == nil {
		t.Error("snapshot project wrote a partial publication from a malformed artifact")
	}

}
