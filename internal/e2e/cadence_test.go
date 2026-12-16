//go:build e2e

// Package e2e: the publication cadence contract (issue #580 / SNAP-11).
//
// The snapshot identity is anchored to the committed state, so a cycle that
// discovers no new news produces the SAME generation and the publish gate can
// quiesce (`skip-identical`) instead of redeploying byte-identical content.
// These tests exec the real binary against the hermetic fixture server and a
// file-backed store to prove the property across process boundaries: ingest →
// export → v1 artifact, exactly the steps the supervisor runs.
package e2e

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// cadenceArtifact is what one export published.
type cadenceArtifact struct {
	generation string
	dataAsOf   string
	generated  string
	files      map[string]string // path → sha256
	report     string            // the export's "JSON artifact:" line
	archive    string
}

// cadenceExport runs the export step at the fake clock and reads the identity
// back out of the artifact's own manifest, the way the publish gate does.
func cadenceExport(t *testing.T, env map[string]string, at time.Time, dataDir, name string) cadenceArtifact {
	t.Helper()
	env["HSC_FAKE_NOW"] = at.UTC().Format(time.RFC3339)

	archive := filepath.Join(dataDir, name)
	res := runBinary(t, env, "export", "run", "--data-dir", dataDir, "--json-artifact", archive)
	if res.exitCode != 0 {
		t.Fatalf("export run at %s exit = %d (stdout=%q stderr=%q)", at.Format(time.RFC3339), res.exitCode, res.stdout, res.stderr)
	}
	art := cadenceArtifact{archive: archive}
	for _, line := range strings.Split(res.stdout, "\n") {
		if strings.HasPrefix(line, "JSON artifact:") {
			art.report = line
		}
	}
	if art.report == "" {
		t.Fatalf("export run reported no JSON artifact line (stdout=%q)", res.stdout)
	}

	ins := runBinary(t, env, "snapshot", "inspect", archive)
	if ins.exitCode != 0 {
		t.Fatalf("snapshot inspect exit = %d (stdout=%q stderr=%q)", ins.exitCode, ins.stdout, ins.stderr)
	}
	var manifest struct {
		GenerationID string `json:"generationId"`
		DataAsOf     string `json:"dataAsOf"`
		GeneratedAt  string `json:"generatedAt"`
		Files        []struct {
			Path   string `json:"path"`
			SHA256 string `json:"sha256"`
		} `json:"files"`
	}
	if err := json.Unmarshal([]byte(ins.stdout), &manifest); err != nil {
		t.Fatalf("decode inspect output: %v (stdout=%q)", err, ins.stdout)
	}
	art.generation, art.dataAsOf, art.generated = manifest.GenerationID, manifest.DataAsOf, manifest.GeneratedAt
	art.files = map[string]string{}
	for _, f := range manifest.Files {
		art.files[f.Path] = f.SHA256
	}
	if art.generation == "" || art.dataAsOf == "" {
		t.Fatalf("artifact identity incomplete: generation %q dataAsOf %q", art.generation, art.dataAsOf)
	}
	return art
}

// cadenceIngest runs the supervisor's ingest step at the fake clock. The
// supervisor only gets here when `ingest should-run` says the state is stale,
// so a caller that wants a quiet cycle skips it instead.
func cadenceIngest(t *testing.T, env map[string]string, at time.Time) {
	t.Helper()
	env["HSC_FAKE_NOW"] = at.UTC().Format(time.RFC3339)
	res := runBinary(t, env, "ingest", "run", "--mode", "primary")
	if res.exitCode != 0 {
		t.Fatalf("ingest run at %s exit = %d (stdout=%q stderr=%q)", at.Format(time.RFC3339), res.exitCode, res.stdout, res.stderr)
	}
}

// cadenceBreakingNews is parityFixtures with one extra league-tagged item: the
// news that must move the committed state.
func cadenceBreakingNews() []FixtureFeed {
	feeds := append([]FixtureFeed(nil), parityFixtures...)
	for i := range feeds {
		if feeds[i].SourceID == "parity-espn" {
			feeds[i].Content = strings.Replace(feeds[i].Content, "</channel>", `    <item>
      <title>Arizona Cardinals promote their defensive coordinator to interim head coach</title>
      <link>https://parity.example/nfl/cardinals-interim-coach</link>
      <guid isPermaLink="true">https://parity.example/nfl/cardinals-interim-coach</guid>
      <pubDate>Wed, 31 Jul 2024 09:20:00 -0400</pubDate>
      <description>The Arizona Cardinals promoted their defensive coordinator after the coaching change.</description>
    </item>
</channel>`, 1)
		}
	}
	return feeds
}

// TestBinaryPublicationIdentityQuiescesOnUnchangedState walks three cycles of
// the production cadence against one store: news, then a cycle whose ingest
// step is not due, then news again.
//
// Before issue #580 the export clock stamped every time-derived value in the
// projection — the anchor in rankings.json and the scores themselves — so each
// cycle minted a new generation and the publish gate's `skip-identical` branch
// was unreachable: identical content was rebuilt and redeployed every 30
// minutes. Anchored to the committed state, the quiet cycle must reproduce the
// very same identity.
func TestBinaryPublicationIdentityQuiescesOnUnchangedState(t *testing.T) {
	t.Parallel()
	server := NewFixtureServer(parityFixtures...)
	ts := httptest.NewServer(server.Handler())
	defer ts.Close()

	env, _, _ := binaryEnvWithFixtures(t, ts, parityFixtures, false)
	work := t.TempDir()
	base := time.Date(2024, 7, 31, 13, 30, 0, 0, time.UTC)

	// Cycle 1 ingests the fixture news and exports it.
	cadenceIngest(t, env, base)
	first := cadenceExport(t, env, base, filepath.Join(work, "cycle1"), "cycle1.tar.gz")
	if !strings.Contains(first.report, "[committed state]") {
		t.Errorf("cycle 1 export report = %q, want an anchor sourced from the committed state", first.report)
	}
	if first.dataAsOf != base.Format(time.RFC3339) {
		t.Errorf("data anchor = %s, want the committed ingest's as-of %s", first.dataAsOf, base.Format(time.RFC3339))
	}
	if first.generated != base.Format(time.RFC3339) {
		t.Errorf("generatedAt = %s, want the packaging instant %s", first.generated, base.Format(time.RFC3339))
	}

	// Cycle 2, 30 minutes later. The supervisor only ingests when the state is
	// stale, so a cycle half an hour after a successful one runs the export
	// alone: that is the whole of a quiet cycle in production. The staleness
	// verdict itself is TestBinaryIngestRunStaleAfter's contract.
	quiet := cadenceExport(t, env, base.Add(30*time.Minute), filepath.Join(work, "cycle2"), "cycle2.tar.gz")
	if !strings.Contains(quiet.report, "[committed state]") {
		t.Errorf("cycle 2 export report = %q, want an anchor sourced from the committed state", quiet.report)
	}
	if quiet.dataAsOf != first.dataAsOf {
		t.Errorf("a quiet cycle moved the data anchor: %s then %s", first.dataAsOf, quiet.dataAsOf)
	}
	if quiet.generation != first.generation {
		t.Errorf("a quiet cycle advanced the identity: %s then %s", first.generation, quiet.generation)
	}
	// The packaging clock did move: the artifact is newer, its content is not.
	if quiet.generated == first.generated {
		t.Error("the packaging instant did not move; the clock is not being honoured")
	}
	for path, want := range first.files {
		if got := quiet.files[path]; got != want {
			t.Errorf("quiet cycle changed member %s: %s then %s", path, want, got)
		}
	}

	// Cycle 3 brings real news 90 minutes later — past the staleness window,
	// so the supervisor ingests again — and the anchor and the identity must
	// both move.
	breaking := cadenceBreakingNews()
	ts2 := httptest.NewServer(NewFixtureServer(breaking...).Handler())
	defer ts2.Close()
	env2, _, _ := binaryEnvWithFixtures(t, ts2, breaking, false)
	env2["HSC_STORAGE_PATH"] = env["HSC_STORAGE_PATH"] // same store: the state advances, it does not restart

	next := base.Add(90 * time.Minute)
	cadenceIngest(t, env2, next)
	fresh := cadenceExport(t, env2, next, filepath.Join(work, "cycle3"), "cycle3.tar.gz")
	if !strings.Contains(fresh.report, "[committed state]") {
		t.Errorf("cycle 3 export report = %q, want an anchor sourced from the committed state", fresh.report)
	}
	if fresh.generation == quiet.generation {
		t.Error("new news did not advance the identity: the anchor froze")
	}
	if fresh.dataAsOf != next.Format(time.RFC3339) {
		t.Errorf("data anchor after new news = %s, want the new committed as-of %s", fresh.dataAsOf, next.Format(time.RFC3339))
	}
}
