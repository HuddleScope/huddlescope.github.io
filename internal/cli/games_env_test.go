package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/games"
)

// The publication `publish` job runs with HSC_ENV=production and, by design
// (issue #457 / SNAP-08), without any storage backend or Turso credential.
// `games fetch` opens no storage backend either — it reads the conf/ files and
// ESPN's scoreboard only — so its Offline override must survive config loading
// exactly like `snapshot project`'s does.
// Regression (issue #675): loadConfigFromFlags discarded the caller's
// Overrides, so publish-site run 53278704385 failed with "production requires
// StorageBackend to be non-memory (turso or sqlite-file)" and every production
// build rendered the league pages without the scoreboard strip (#640 / HS-045).

// productionWithoutStorage pins the publish job's environment: production
// env, no storage backend, no Turso credential.
func productionWithoutStorage(t *testing.T) {
	t.Helper()
	t.Chdir("../..")
	t.Setenv("HSC_ENV", "production")
	t.Setenv("HSC_STORAGE_BACKEND", "")
	t.Setenv("TURSO_DATABASE_URL", "")
	t.Setenv("TURSO_AUTH_TOKEN", "")
}

func runGamesCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	cmd := NewGamesCommand(NewDeps())
	cmd.SetArgs(args)
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	err := cmd.Execute()
	return buf.String(), err
}

func TestGamesFetch_ProductionNeedsNoStorageOrCredentials(t *testing.T) {
	productionWithoutStorage(t)

	// A disabled games config keeps the test offline: the regression is in
	// config loading, which runs before the enabled check and before any
	// scoreboard request.
	gamesFile := filepath.Join(t.TempDir(), "games.yaml")
	if err := os.WriteFile(gamesFile, []byte("enabled: false\nleagues: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(t.TempDir(), "data")
	out, err := runGamesCLI(t, "fetch", "--data-dir", dataDir, "--games-file", gamesFile)
	if err != nil {
		t.Fatalf("games fetch in production without credentials: %v\n%s", err, out)
	}
	if !strings.Contains(out, "games: disabled") {
		t.Fatalf("output = %q", out)
	}
}

// testScoreboardJSON is one finished Week 16 game (the shape internal/games
// tests use): with --now pinned inside the matchday it resolves to Week 16.
const testScoreboardJSON = `{"events":[{"id":"401","date":"2026-12-20T18:00Z","season":{"year":2026,"type":2},"week":{"number":16},
  "competitions":[{"competitors":[
      {"homeAway":"home","score":"24","winner":true,"team":{"displayName":"Kansas City Chiefs","shortDisplayName":"Chiefs","abbreviation":"KC"}},
      {"homeAway":"away","score":"17","winner":false,"team":{"displayName":"Las Vegas Raiders","shortDisplayName":"Raiders","abbreviation":"LV"}}],
    "status":{"type":{"state":"post","completed":true,"detail":"Final"}}}]}]}`

func TestGamesFetch_ProductionProjectsMatchdayOffline(t *testing.T) {
	productionWithoutStorage(t)

	// The whole command path under the publish job's environment, offline:
	// the games config points the fetcher at a local scoreboard server.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(testScoreboardJSON))
	}))
	t.Cleanup(srv.Close)

	gamesFile := filepath.Join(t.TempDir(), "games.yaml")
	cfgYAML := "enabled: true\n" +
		"source:\n  name: Test strip\n  base_url: " + srv.URL + "\n  timeout_seconds: 5\n" +
		"leagues:\n  - league: nfl\n    espn_slug: nfl\n"
	if err := os.WriteFile(gamesFile, []byte(cfgYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(t.TempDir(), "data")
	out, err := runGamesCLI(t, "fetch", "--data-dir", dataDir, "--games-file", gamesFile,
		"--now", "2026-12-20T12:00:00Z")
	if err != nil {
		t.Fatalf("games fetch in production without credentials: %v\n%s", err, out)
	}

	path := filepath.Join(dataDir, "games.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v\n%s", path, err, out)
	}
	var proj games.Projection
	if err := json.Unmarshal(raw, &proj); err != nil {
		t.Fatalf("decoding games.json: %v", err)
	}
	if len(proj.Leagues) != 1 || proj.Leagues[0].ID != "nfl" {
		t.Fatalf("want only the nfl league, got %+v", proj.Leagues)
	}
	m := proj.Leagues[0].Matchday
	if m.Week != 16 || m.Label != "Week 16" || m.Phase != "regular" || len(m.Games) != 1 {
		t.Fatalf("want Week 16 with one game, got %+v", m)
	}
}

// TestLoadConfigFromFlags_PreservesCallerOverrides pins the merge contract of
// the flag closure (issue #675): the caller's Overrides form the base (so
// command-level overrides like Offline survive) and explicitly-set flags are
// applied on top (so they still win for the fields they control).
func TestLoadConfigFromFlags_PreservesCallerOverrides(t *testing.T) {
	var got config.Overrides
	d := NewDeps(WithLoadConfig(func(_ string, o config.Overrides) (config.Config, error) {
		got = o
		return config.Config{}, nil
	}))
	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().String("log-level", "", "")
	if err := cmd.Flags().Set("log-level", "debug"); err != nil {
		t.Fatal(err)
	}

	fn := loadConfigFromFlags(cmd, d)
	if _, err := fn("", config.Overrides{Offline: true}); err != nil {
		t.Fatal(err)
	}
	if !got.Offline {
		t.Fatal("the caller's Overrides were dropped by the flag closure")
	}
	if got.LogLevel != "debug" {
		t.Fatalf("the explicitly-set flag override was lost: %+v", got)
	}
}
