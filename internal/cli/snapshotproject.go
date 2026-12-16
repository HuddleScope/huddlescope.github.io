package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/spf13/cobra"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/hugo"
	"github.com/HuddleScope/huddlescope.github.io/internal/application"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/runner"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotcontract"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotv1"
)

// newSnapshotProjectCmd re-projects a restored v1 snapshot artifact into the
// site data files Hugo reads (issue #457 / SNAP-08): homepage.json,
// feeds.json, heartbeat.json and sources.json. It is the read-only consumer
// path of publication: the artifact is the input, the storage is never
// touched and no credential is read.
func newSnapshotProjectCmd() *cobra.Command {
	var dataDir string
	var mediaDir string
	var configPath string
	cmd := &cobra.Command{
		Use:   "project <artifact.tar.gz>",
		Short: "Re-project a snapshot artifact into the site data files",
		Long: "Re-project the committed state carried by a restored JSON snapshot artifact\n" +
			"(schema/snapshot/v1) into the site data files Hugo renders: homepage.json, feeds.json,\n" +
			"heartbeat.json and sources.json. Publication is a read-only consumer of the artifact:\n" +
			"no storage backend and no credential is read. The scoring engine, the competition\n" +
			"registry and the topic extractor come from the site revision's conf/ files.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			state, err := snapshotv1.ReadState(args[0])
			if err != nil {
				return err
			}
			// Offline: the projection reads one artifact and the site
			// revision's conf/ files, never a storage backend, so the
			// production storage and credential requirements do not apply
			// (the publication `publish` job has neither, issue #457).
			cfg, err := config.LoadWith(configPath, config.Overrides{Offline: true})
			if err != nil {
				return fmt.Errorf("project: config: %w", err)
			}
			// Issue #458: a generation is immutable history. The projection
			// evaluates every clock-dependent derivation (season state, section
			// dates, lookback windows) at the generation's own time, so projecting
			// a generation later — or twice — reproduces the same publication view
			// (parity and the delayed-artifact boundary).
			now, err := time.Parse(time.RFC3339, state.Generation.GeneratedAt)
			if err != nil {
				return fmt.Errorf("project: generation timestamp: %w", err)
			}
			// The team registry is configuration: the projection resolves team
			// metadata from the configured registry exactly like the direct
			// projection (issue #458 parity matrix).
			teamRegistry, err := cfg.TeamRegistry()
			if err != nil {
				return fmt.Errorf("project: team registry: %w", err)
			}
			scorer, err := runner.ExportScorer(cfg, domain.NewScorer(), func(format string, a ...any) {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), format, a...)
			})
			if err != nil {
				return fmt.Errorf("project: %w", err)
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
				return fmt.Errorf("project: %w", err)
			}
			if _, err := hugo.NewDataPublisher(dataDir, "homepage.json").Publish(cmd.Context(), snapshot); err != nil {
				return fmt.Errorf("project: homepage.json: %w", err)
			}
			feedHealth, err := feedHealthFromState(state)
			if err != nil {
				return err
			}
			if _, err := hugo.NewFeedsDataPublisher(dataDir, "feeds.json").Publish(cmd.Context(), feedHealth); err != nil {
				return fmt.Errorf("project: feeds.json: %w", err)
			}
			if err := writeHeartbeat(cmd, dataDir, state); err != nil {
				return err
			}
			if err := writeSourceDirectory(cmd, cfg, dataDir, state, now); err != nil {
				return err
			}
			if err := writeMedia(state, mediaDir); err != nil {
				return fmt.Errorf("project: media: %w", err)
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "projected %d stories, %d pages, %d media files -> %s\n",
				len(snapshot.Stories), len(snapshot.StoryPages), len(state.Media), dataDir)
			return nil
		},
	}
	cmd.Flags().StringVar(&dataDir, "data-dir", "web/data", "Directory receiving the site data files")
	cmd.Flags().StringVar(&mediaDir, "media-dir", "", "Directory receiving the content-addressed media members (empty: skip)")
	cmd.Flags().StringVar(&configPath, "config", "", "Config file path (default: the usual discovery)")
	return cmd
}

// mediaNameRe is the content-addressed media member name: a 32-hex digest
// with a jpg/png extension, exactly the archive member layout (SNAP-08).
var mediaNameRe = regexp.MustCompile(`^[0-9a-f]{32}\.(jpg|png)$`)

// writeMedia writes the artifact's content-addressed media members into the
// site workspace media directory so Hugo serves them under /media/. Media is
// optional: a story whose image failed preparation carries none and the
// template renders no photograph.
func writeMedia(state snapshotv1.State, dir string) error {
	if dir == "" {
		return nil
	}
	if len(state.Media) == 0 {
		return nil
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	for path, data := range state.Media {
		name := filepath.Base(path)
		if !mediaNameRe.MatchString(name) {
			return fmt.Errorf("unexpected media member %q", path)
		}
		// #nosec G306: prepared article photographs are public site assets
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// feedHealthFromState maps the committed feed-health document into the site's
// feeds.json shape: one row per committed source, names and URLs from the
// committed source directory, category from the site revision's conf.
func feedHealthFromState(state snapshotv1.State) (domain.FeedHealth, error) {
	names := make(map[string]snapshotcontract.Source, len(state.Sources.Sources))
	for _, sd := range state.Sources.Sources {
		names[sd.ID] = sd
	}
	feedHealth := domain.FeedHealth{
		Version:     "1",
		GeneratedAt: state.FeedHealth.GeneratedAt,
		RunID:       state.Generation.StateRevision,
		RunStatus:   domain.RunStatusOK,
		Sources:     make([]domain.FeedHealthFeed, 0, len(state.FeedHealth.Sources)),
	}
	for _, row := range state.FeedHealth.Sources {
		source, ok := names[row.SourceID]
		if !ok {
			return domain.FeedHealth{}, fmt.Errorf("project: feed-health row %s has no source in sources.json", row.SourceID)
		}
		status, err := feedStatusFromCommitted(row.Status)
		if err != nil {
			return domain.FeedHealth{}, err
		}
		feed := domain.FeedHealthFeed{
			SourceID:     row.SourceID,
			Name:         source.Name,
			URL:          source.URL,
			Status:       status,
			EntriesTotal: row.Items,
			Error:        row.LastError,
		}
		if row.LastFetchAt != "" {
			at, err := time.Parse(time.RFC3339, row.LastFetchAt)
			if err != nil {
				return domain.FeedHealth{}, fmt.Errorf("project: feed-health row %s lastFetchAt: %w", row.SourceID, err)
			}
			feed.LastChecked = &at
			if status == domain.FeedStatusHealthy {
				feed.LastSucceeded = &at
			}
		}
		feedHealth.Sources = append(feedHealth.Sources, feed)
		feedHealth.Summary.Entries += row.Items
		switch status {
		case domain.FeedStatusHealthy:
			feedHealth.Summary.Healthy++
		case domain.FeedStatusNoUpdates:
			feedHealth.Summary.NoUpdates++
		case domain.FeedStatusFailed:
			feedHealth.Summary.Failed++
		}
		feedHealth.Summary.Processed++
	}
	feedHealth.Summary.Configured = len(state.Sources.Sources)
	feedHealth.Summary.Enabled = len(feedHealth.Sources)
	return feedHealth, nil
}

// lastFetch returns the committed fetch time of a source, zero when the
// source carries no health row.
func lastFetch(state snapshotv1.State, sourceID string) time.Time {
	for _, row := range state.FeedHealth.Sources {
		if row.SourceID == sourceID && row.LastFetchAt != "" {
			if at, err := time.Parse(time.RFC3339, row.LastFetchAt); err == nil {
				return at
			}
		}
	}
	return time.Time{}
}

func feedStatusFromCommitted(status string) (domain.FeedStatus, error) {
	switch status {
	case "ok":
		return domain.FeedStatusHealthy, nil
	case "stale":
		return domain.FeedStatusNoUpdates, nil
	case "error", snapshotcontract.LegacyFeedStatusFailing:
		return domain.FeedStatusFailed, nil
	case "disabled":
		return domain.FeedStatusDisabled, nil
	default:
		return 0, fmt.Errorf("project: unknown committed feed status %q", status)
	}
}

// writeHeartbeat maps the committed heartbeat document into the site's
// heartbeat.json shape (the operational liveness record).
//
// Issue #580 / SNAP-11: every stamp comes from the artifact, never from the
// projection's clock:
//
//   - attempted_at / ingested_at carry the committed state anchor, so the
//     published site answers "how fresh is the data behind me?";
//   - published_at carries the packaging instant of the generation this site
//     was built from, so re-projecting a generation reproduces the same
//     document byte for byte (issue #458 determinism, and the visual fixture
//     parity gate) instead of stamping the moment of the build.
func writeHeartbeat(cmd *cobra.Command, dataDir string, state snapshotv1.State) error {
	hb := domain.NewHeartbeat(state.Generation.StateRevision)
	if hb == nil {
		return fmt.Errorf("project: empty run identity")
	}
	hb.AttemptedAt = state.Heartbeat.GeneratedAt
	if state.Heartbeat.LastSuccessfulIngestAt != "" {
		at := state.Heartbeat.LastSuccessfulIngestAt
		hb.IngestedAt = &at
	}
	// A generation always carries its packaging instant; an unparseable one is
	// reported by the projection's own validation, never silently dropped here.
	if state.Generation.GeneratedAt != "" {
		at := state.Generation.GeneratedAt
		hb.PublishedAt = &at
	}
	for _, row := range state.FeedHealth.Sources {
		hb.SourcesChecked++
		if row.Status == "error" {
			hb.SourcesFailed++
			hb.Errors = append(hb.Errors, row.SourceID)
		}
	}
	if hb.SourcesFailed > 0 {
		hb.Status = domain.HeartbeatStatusPartial
	}
	return writeJSONFile(dataDir, "heartbeat.json", hb)
}

// writeSourceDirectory re-projects the committed source directory with the
// committed health state, exactly like the export path does from storage.
func writeSourceDirectory(cmd *cobra.Command, cfg config.Config, dataDir string, state snapshotv1.State, now time.Time) error {
	// The committed logo metadata (issue #407) re-enters the directory here:
	// whether the published site may show it is decided by the source's
	// policy, exactly like the export path does from storage.
	logos := make(map[string]*domain.PublisherLogo, len(state.Sources.Sources))
	for _, s := range state.Sources.Sources {
		if s.Logo == nil {
			continue
		}
		logo := domain.PublisherLogo{URL: s.Logo.URL, Provenance: domain.LogoFromRSSImage, Width: s.Logo.Width, Height: s.Logo.Height}
		if row := lastFetch(state, s.ID); !row.IsZero() {
			logo.ObservedAt = row
		}
		logos[s.ID] = &logo
	}
	states := make(map[string]domain.SourceHealthState, len(state.FeedHealth.Sources))
	for _, row := range state.FeedHealth.Sources {
		st := domain.SourceHealthState{SourceID: row.SourceID, Recent: "o", Logo: logos[row.SourceID]}
		if row.LastFetchAt != "" {
			if at, err := time.Parse(time.RFC3339, row.LastFetchAt); err == nil {
				st.LastAttemptAt = &at
				if row.Status == "ok" {
					st.LastSuccessAt = &at
					// A committed ok row carrying items means the last fetch
					// delivered items: the directory's healthy status needs the
					// last new item to coincide with the last attempt (the v1
					// contract carries no finer health history, issue #459).
					if row.Items > 0 {
						st.LastNewItemsAt = &at
					}
				}
			}
		}
		if row.Status == "error" {
			st.Recent = "f"
			st.ConsecutiveFailures = 1
		}
		states[row.SourceID] = st
	}
	dir := domain.BuildSourceDirectory(cfg.ToDomain(), states, cfg.HealthPolicyFor, now)
	_, _, err := hugo.WriteSourceDirectory(dataDir, dir)
	if err != nil {
		return fmt.Errorf("project: sources.json: %w", err)
	}
	return nil
}

// writeJSONFile writes one site data file atomically: the bytes land in a
// sibling temp file first, so a failed write never leaves a half-written
// data file for Hugo to render.
func writeJSONFile(dir, name string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("project: %s: %w", name, err)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("project: %s: %w", name, err)
	}
	tmp := filepath.Join(dir, name+".tmp")
	// #nosec G306: the projected site data is public static site data and must stay world-readable
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("project: %s: %w", name, err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		return fmt.Errorf("project: %s: %w", name, err)
	}
	return nil
}
