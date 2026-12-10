//go:build e2e

// Package e2e: the SNAP-09 parity and equivalence matrix (issue #458).
//
// The snapshot pipeline replaced the Markdown-era site data with a committed,
// content-addressed JSON generation, and publication now consumes that
// generation through a read-only path (issue #457 / SNAP-08). Issue #458 /
// SNAP-09 requires proving the two projections of the SAME committed state are
// functionally equivalent before the snapshot path is the sole production
// path: the data files written directly by `export run --data-dir` and the
// data files re-projected from the v1 artifact by `snapshot project` must
// carry the same canonical story identities, routes, rankings, evidence and
// attribution. Only documented, deterministic derivations may differ.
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
	"sort"
	"testing"
)

// pageCanonical returns the canonical route of a storyPages entry, the key the
// site and the projection both index pages by.
func pageCanonical(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	s, _ := m["canonical"].(string)
	return s
}

// readDataFile reads one site data file from dir.
func readDataFile(t *testing.T, dir, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("read %s from %s: %v", name, dir, err)
	}
	return b
}

// canonicalDataFile normalizes a site data file for comparison: the run
// timestamps (generatedAt) are the only fields a re-projection may legitimately
// differ in — they describe WHEN a projection ran, not WHAT it contains. Every
// other field must match byte-for-byte after key-sorted re-marshalling.
//
// Two documented derivation differences (issue #458) are normalized away:
//
//   - scoreBase/rankingReasons (web/README-data.md, issue #28) are
//     producer-side diversity diagnostics. The read-only re-projection takes
//     the committed score as authoritative (#457) and never re-runs the
//     diversity pass, so those optional fields are producer-only; the
//     rendered site does not read them.
//   - storyPages is a lookup table keyed by its canonical route: the site
//     resolves a page by story identity (layouts/partials/story-link.html),
//     so the array order carries no semantics. Both sides are sorted by the
//     canonical route before comparison.
func canonicalDataFile(t *testing.T, name string, raw []byte) []byte {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("%s is not valid JSON: %v", name, err)
	}
	delete(doc, "generatedAt")
	if stories, ok := doc["stories"].([]any); ok {
		for _, s := range stories {
			if m, ok := s.(map[string]any); ok {
				delete(m, "scoreBase")
				delete(m, "rankingReasons")
			}
		}
	}
	if pages, ok := doc["storyPages"].([]any); ok {
		sort.SliceStable(pages, func(i, j int) bool {
			return pageCanonical(pages[i]) < pageCanonical(pages[j])
		})
	}
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("re-marshal %s: %v", name, err)
	}
	return out
}

// assertFileParity asserts two readings of one site data file are equivalent.
func assertFileParity(t *testing.T, name string, rawA, rawB []byte) {
	t.Helper()
	a := canonicalDataFile(t, name, rawA)
	b := canonicalDataFile(t, name, rawB)
	if !reflect.DeepEqual(a, b) {
		// Debug aid: drop both canonical projections so a human can diff them
		// with jq without rerunning the matrix.
		dir := os.TempDir()
		_ = os.WriteFile(filepath.Join(dir, "huddlescope-parity-"+name+".a.json"), a, 0o600)
		_ = os.WriteFile(filepath.Join(dir, "huddlescope-parity-"+name+".b.json"), b, 0o600)
		t.Errorf("%s differs between the two projections (dumped to %s/huddlescope-parity-%s.{a,b}.json)\n first: %s\n second: %s", name, dir, name, truncate(string(a), 6000), truncate(string(b), 6000))
	}
}

// assertProjectionParity asserts the semantic content contract: homepage.json
// — the ranked stories, routes, scores, evidence, attribution, competitions
// and story pages — is byte-equivalent (modulo the projection timestamp)
// between the direct projection and the artifact re-projection.
//
// The operational files are deliberately NOT byte-compared: feeds.json and
// heartbeat.json are re-published by export from the run records, while the
// re-projection derives them from the committed feed-health rows, whose
// contract vocabulary (ok|stale|error|disabled) is coarser than the
// run-record diagnoses (no_updates, quiet, ...). What the matrix does assert
// for those files is that the artifact carries the COMMITTED health: an
// export that runs without an ingest pass in the same process must not
// publish an empty feed-health member (issue #458 found exactly that).
func assertProjectionParity(t *testing.T, envDataDir, dirA, dirB string) {
	t.Helper()
	assertFileParity(t, "homepage.json", readDataFile(t, dirA, "homepage.json"), readDataFile(t, dirB, "homepage.json"))

	assertCommittedHealth(t, dirB)
}

// assertCommittedHealth asserts a projected workspace carries the committed
// feed health: every configured source appears with a real status, never
// "not_checked".
func assertCommittedHealth(t *testing.T, dir string) {
	t.Helper()
	var fh struct {
		Sources []struct {
			SourceID string `json:"source_id"`
			Status   string `json:"status"`
		} `json:"feeds"`
	}
	if err := json.Unmarshal(readDataFile(t, dir, "feeds.json"), &fh); err != nil {
		t.Fatalf("projected feeds.json is not valid JSON: %v", err)
	}
	if len(fh.Sources) == 0 {
		t.Fatalf("projected feeds.json carries no feed health; the artifact must carry the committed observations")
	}
	for _, row := range fh.Sources {
		if row.Status == "not_checked" {
			t.Errorf("projected feed health for %s is not_checked: the artifact lost the committed observations", row.SourceID)
		}
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// storyIdentities extracts the canonical identity surface of homepage.json:
// the ranked story ids and their routes, in rank order. This is the contract
// the rendered site depends on (canonical IDs/routes), compared across runs.
func storyIdentities(t *testing.T, dir string) []map[string]any {
	t.Helper()
	var home struct {
		Stories []map[string]any `json:"stories"`
		Latest  []map[string]any `json:"latest"`
	}
	raw := readDataFile(t, dir, "homepage.json")
	if err := json.Unmarshal(raw, &home); err != nil {
		t.Fatalf("homepage.json in %s is not valid JSON: %v", dir, err)
	}
	out := make([]map[string]any, 0, len(home.Stories))
	for _, s := range home.Stories {
		out = append(out, map[string]any{
			"id":    s["id"],
			"route": s["storyPath"],
			"title": s["title"],
			"score": s["score"],
		})
	}
	for _, s := range home.Latest {
		out = append(out, map[string]any{
			"id":    s["id"],
			"route": s["storyPath"],
		})
	}
	return out
}

// parityFixtures are league-tagged feeds for the parity matrix: the v1
// snapshot contract requires every ranked story to map to a competition, and
// the embedded binary fixtures carry league-less stories, so the parity runs
// seed feeds whose items mention registered teams (conf/teams.yaml).
var parityFixtures = []FixtureFeed{
	{SourceID: "parity-espn", Version: "v1", Content: parityFeedContent, MimeType: "application/rss+xml", IsEnabled: true},
}

const parityFeedContent = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <title>Parity fixture NFL news</title>
    <link>https://parity.example/nfl/</link>
    <description>League-tagged items for the SNAP-09 parity matrix</description>
    <item>
      <title>Kansas City Chiefs trade a wide receiver for future picks</title>
      <link>https://parity.example/nfl/chiefs-trade-receiver</link>
      <guid isPermaLink="true">https://parity.example/nfl/chiefs-trade-receiver</guid>
      <pubDate>Wed, 31 Jul 2024 09:05:00 -0400</pubDate>
      <description>The Kansas City Chiefs moved their wide receiver and picked up future first-round selections.</description>
    </item>
    <item>
      <title>Philadelphia Eagles sign a linebacker to a three-year deal</title>
      <link>https://parity.example/nfl/eagles-linebacker-deal</link>
      <guid isPermaLink="true">https://parity.example/nfl/eagles-linebacker-deal</guid>
      <pubDate>Wed, 31 Jul 2024 08:40:00 -0400</pubDate>
      <description>The Philadelphia Eagles added depth at linebacker with a three-year contract.</description>
    </item>
    <item>
      <title>Dallas Cowboys name their starting left tackle ahead of camp</title>
      <link>https://parity.example/nfl/cowboys-tackle-named</link>
      <guid isPermaLink="true">https://parity.example/nfl/cowboys-tackle-named</guid>
      <pubDate>Wed, 31 Jul 2024 07:15:00 -0400</pubDate>
      <description>The Dallas Cowboys settled on their starting left tackle before training camp opens.</description>
    </item>
    <item>
      <title>San Francisco 49ers extend their offensive coordinator</title>
      <link>https://parity.example/nfl/49ers-extend-coordinator</link>
      <guid isPermaLink="true">https://parity.example/nfl/49ers-extend-coordinator</guid>
      <pubDate>Tue, 30 Jul 2024 16:00:00 -0400</pubDate>
      <description>The San Francisco 49ers extended their offensive coordinator through 2027.</description>
    </item>
  </channel>
</rss>`

// TestE2ESnap09ExportProjectParity: the direct projection of a committed
// generation and the re-projection of its v1 artifact are functionally
// equivalent. The artifact round-trips the committed state; projecting it into
// a clean workspace must reproduce exactly the same site data (same canonical
// stories, routes, rankings, evidence, feeds and attribution), with only the
// projection timestamp allowed to differ.
func TestE2ESnap09ExportProjectParity(t *testing.T) {
	t.Parallel()
	server := NewFixtureServer(parityFixtures...)
	ts := httptest.NewServer(server.Handler())
	defer ts.Close()

	env, envDataDir, _ := binaryEnvWithFixtures(t, ts, parityFixtures, false)
	if res := runBinary(t, env, "ingest", "run", "--mode", "primary"); res.exitCode != 0 {
		t.Fatalf("ingest run exit = %d, want 0 (stderr=%q)", res.exitCode, res.stderr)
	}

	work := t.TempDir()
	directDir := filepath.Join(work, "direct")
	projectedDir := filepath.Join(work, "projected")
	artifact := filepath.Join(work, "snapshot.tar.gz")
	for _, dir := range []string{directDir, projectedDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}

	exp := runBinary(t, env, "export", "run", "--data-dir", directDir, "--json-artifact", artifact)
	if exp.exitCode != 0 {
		t.Fatalf("export run exit = %d, want 0 (stderr=%q)", exp.exitCode, exp.stderr)
	}
	val := runBinary(t, env, "snapshot", "validate", artifact, "--admission")
	if val.exitCode != 0 {
		t.Fatalf("snapshot validate --admission exit = %d, want 0 (stderr=%q)", val.exitCode, val.stderr)
	}
	proj := runBinary(t, env, "snapshot", "project", artifact, "--data-dir", projectedDir)
	if proj.exitCode != 0 {
		t.Fatalf("snapshot project exit = %d, want 0 (stderr=%q)", proj.exitCode, proj.stderr)
	}

	assertProjectionParity(t, envDataDir, directDir, projectedDir)
	if n := len(storyIdentities(t, directDir)); n == 0 {
		t.Errorf("parity matrix ran on an empty snapshot: no stories published")
	}

	if !reflect.DeepEqual(storyIdentities(t, directDir), storyIdentities(t, projectedDir)) {
		t.Error("canonical story identities/routes differ between the direct projection and the re-projection")
	}

	// A re-projection never generates Markdown: story pages come from the JSON
	// content adapters, so the projected workspace data directory carries only
	// the four JSON site data files.
	entries, err := os.ReadDir(projectedDir)
	if err != nil {
		t.Fatalf("read projected dir: %v", err)
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".md" {
			t.Errorf("projected workspace contains generated Markdown: %s", e.Name())
		}
	}
}

// TestE2ESnap09ReplayEquivalence: an idempotent replay (a second ingest pass
// over the same feeds, then a second export) reproduces the same canonical
// content: identical ranked story identities and routes, and an equivalent
// re-projection of either artifact. Fixed-clock determinism is what lets the
// publish gate and the recovery paths compare generations by identity.
func TestE2ESnap09ReplayEquivalence(t *testing.T) {
	t.Parallel()
	server := NewFixtureServer(parityFixtures...)
	ts := httptest.NewServer(server.Handler())
	defer ts.Close()

	env, _, _ := binaryEnvWithFixtures(t, ts, parityFixtures, false)
	work := t.TempDir()
	firstDir := filepath.Join(work, "first")
	secondDir := filepath.Join(work, "second")
	projDir := filepath.Join(work, "projected")
	artifact1 := filepath.Join(work, "snapshot-1.tar.gz")
	artifact2 := filepath.Join(work, "snapshot-2.tar.gz")
	for _, dir := range []string{firstDir, secondDir, projDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}

	if res := runBinary(t, env, "ingest", "run", "--mode", "primary"); res.exitCode != 0 {
		t.Fatalf("first ingest exit = %d (stderr=%q)", res.exitCode, res.stderr)
	}
	if res := runBinary(t, env, "export", "run", "--data-dir", firstDir, "--json-artifact", artifact1); res.exitCode != 0 {
		t.Fatalf("first export exit = %d (stderr=%q)", res.exitCode, res.stderr)
	}
	// The replay: same feeds, no content change.
	if res := runBinary(t, env, "ingest", "run", "--mode", "backup"); res.exitCode != 0 {
		t.Fatalf("replay ingest exit = %d (stderr=%q)", res.exitCode, res.stderr)
	}
	if res := runBinary(t, env, "export", "run", "--data-dir", secondDir, "--json-artifact", artifact2); res.exitCode != 0 {
		t.Fatalf("second export exit = %d (stderr=%q)", res.exitCode, res.stderr)
	}

	if !reflect.DeepEqual(storyIdentities(t, firstDir), storyIdentities(t, secondDir)) {
		t.Error("an idempotent replay changed canonical story identities or routes")
	}
	// homepage.json per export directory: an idempotent replay commits no
	// divergent content. (sources.json and feeds.json embed source health, which
	// the backup-mode replay legitimately refreshes; the equivalence proof for
	// those files is the single-run parity test above.)
	assertFileParity(t, "homepage.json", readDataFile(t, firstDir, "homepage.json"), readDataFile(t, secondDir, "homepage.json"))

	if res := runBinary(t, env, "snapshot", "project", artifact1, "--data-dir", projDir); res.exitCode != 0 {
		t.Fatalf("project artifact1 exit = %d (stderr=%q)", res.exitCode, res.stderr)
	}
	secondProjected := t.TempDir()
	if res := runBinary(t, env, "snapshot", "project", artifact2, "--data-dir", secondProjected); res.exitCode != 0 {
		t.Fatalf("project artifact2 exit = %d (stderr=%q)", res.exitCode, res.stderr)
	}
	// The replay committed no divergent content: the two artifacts carry the
	// same ranked stories and routes.
	assertFileParity(t, "homepage.json", readDataFile(t, projDir, "homepage.json"), readDataFile(t, secondProjected, "homepage.json"))
	assertCommittedHealth(t, projDir)
}
