package cli

import (
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/hugo"
	"github.com/HuddleScope/huddlescope.github.io/internal/application"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/fixturegen"
	"github.com/HuddleScope/huddlescope.github.io/internal/runner"
	"github.com/spf13/cobra"
)

// updateFixtures refreshes the committed visual fixture documents from the
// projection of the committed artifact. The documents are derived data (the
// artifact is the source of truth); refreshing them is a reviewed change,
// never a way to silence an unexplained diff.
var updateFixtures = flag.Bool("update-fixtures", false, "refresh the committed visual fixture documents from the projection")

// TestVisualFixtureProjectionParity (issue #459 / SNAP-10): the committed
// visual fixture documents ARE the projection of the committed visual
// artifact through the production publication path. The fixture corpus is
// therefore self-consistent by construction: regenerating the artifact from
// the documents and projecting it again must reproduce the same documents
// byte for byte. Any drift fails here, not in the visual suite.
func TestVisualFixtureProjectionParity(t *testing.T) {
	dataDir, err := filepath.Abs("../../web/fixtures/visual/data")
	if err != nil {
		t.Fatal(err)
	}
	mediaDir, err := filepath.Abs("../../web/fixtures/visual/media")
	if err != nil {
		t.Fatal(err)
	}
	sourcesFile, err := filepath.Abs("../../web/fixtures/visual/sources.yaml")
	if err != nil {
		t.Fatal(err)
	}
	// The projection reads the repository configuration by relative path,
	// exactly like the published site-build scripts do from the repo root.
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	t.Setenv("HSC_SOURCES_FILE", sourcesFile)

	state, err := fixturegen.FromProjection(dataDir, mediaDir, fixturegen.Options{})
	if err != nil {
		t.Fatalf("synthesize visual fixture state: %v", err)
	}
	cfg, err := config.LoadWith("", config.Overrides{})
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	now, err := time.Parse(time.RFC3339, state.Generation.GeneratedAt)
	if err != nil {
		t.Fatalf("generatedAt: %v", err)
	}
	teamRegistry, err := cfg.TeamRegistry()
	if err != nil {
		t.Fatalf("team registry: %v", err)
	}
	scorer, err := runner.ExportScorer(cfg, domain.NewScorer(), func(format string, a ...any) {})
	if err != nil {
		t.Fatalf("scorer: %v", err)
	}
	app := application.New(
		application.WithScorer(scorer),
		application.WithCompetitionRegistry(cfg.Competitions),
		application.WithRegistry(cfg.SourceRegistry()),
		application.WithTopicExtractor(cfg.TopicExtractor(teamRegistry)),
		application.WithTeamRegistry(teamRegistry),
	)
	snapshot, err := app.RestoreSiteSnapshot(state, now)
	if err != nil {
		t.Fatalf("restore: %v", err)
	}

	out := t.TempDir()
	if _, err := hugo.NewDataPublisher(out, "homepage.json").Publish(t.Context(), snapshot); err != nil {
		t.Fatalf("homepage.json: %v", err)
	}
	feedHealth, err := feedHealthFromState(state)
	if err != nil {
		t.Fatalf("feedHealthFromState: %v", err)
	}
	if _, err := hugo.NewFeedsDataPublisher(out, "feeds.json").Publish(t.Context(), feedHealth); err != nil {
		t.Fatalf("feeds.json: %v", err)
	}
	cmd := &cobra.Command{}
	if err := writeHeartbeat(cmd, out, state); err != nil {
		t.Fatalf("heartbeat.json: %v", err)
	}
	if err := writeSourceDirectory(cmd, cfg, out, state, now); err != nil {
		t.Fatalf("sources.json: %v", err)
	}

	for _, name := range []string{"homepage.json", "feeds.json", "heartbeat.json", "sources.json"} {
		want, err := os.ReadFile(filepath.Join(dataDir, name))
		if err != nil {
			t.Fatalf("read committed %s: %v", name, err)
		}
		got, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatalf("projected %s missing: %v", name, err)
		}
		if string(want) != string(got) {
			if !*updateFixtures {
				t.Errorf("%s: committed fixture drifts from the projection of the committed artifact", name)
				continue
			}
			// #nosec G306: committed fixture documents are public fixtures
			if err := os.WriteFile(filepath.Join(dataDir, name), got, 0o644); err != nil {
				t.Fatalf("write %s: %v", name, err)
			}
		}
	}
}
