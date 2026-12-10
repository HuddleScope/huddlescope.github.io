package cli

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/HuddleScope/huddlescope.github.io/internal/application"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/runner"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotregistry"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotv1"
)

// NewSnapshotCommand returns the `snapshot` command (issue #454 / SNAP-05):
// offline operations on the JSON-only v1 artifact. Building the artifact is
// part of `export run --json-artifact`; validate, inspect and restore never
// touch a database, Turso or credentials — they read one file.
func NewSnapshotCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "snapshot",
		Short: "Offline operations on JSON-only v1 snapshot artifacts",
		Long: "Validate, inspect, restore and re-project the immutable, versioned,\n" +
			"JSON-only snapshot artifact (schema/snapshot/v1). These operations need no\n" +
			"storage backend and no credentials: they read exactly one .tar.gz file.",
	}
	cmd.AddCommand(newSnapshotValidateCmd(), newSnapshotInspectCmd(), newSnapshotRestoreCmd(),
		newSnapshotPublishCmd(), newSnapshotResolveCmd(), newSnapshotFetchCmd(), newSnapshotCleanupCmd(), newSnapshotBindingCmd(),
		newSnapshotProjectCmd())
	return cmd
}

func newSnapshotValidateCmd() *cobra.Command {
	var admission bool
	cmd := &cobra.Command{
		Use:   "validate <artifact.tar.gz>",
		Short: "Validate a JSON snapshot artifact (fail closed)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			manifest, err := snapshotv1.Validate(args[0])
			if err != nil {
				return err
			}
			if admission {
				if err := revalidateArtifactAdmission(cmd, args[0]); err != nil {
					return err
				}
			}
			out, _ := json.MarshalIndent(manifest, "", "  ")
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "valid: %s\n%s\n", args[0], out)
			return nil
		},
	}
	cmd.Flags().BoolVar(&admission, "admission", false,
		"re-check the committed state against the current admission gate (offline; reads the config files only)")
	return cmd
}

// revalidateArtifactAdmission fails when the committed state holds an item
// the current admission gate does not admit (issue #337; ported to the v1
// artifact with the retirement of `export validate --admission`, issue
// #459). It is offline: only the config files are read.
func revalidateArtifactAdmission(cmd *cobra.Command, artifact string) error {
	cfg, err := loadConfigFromFlags(cmd, NewDeps())("", config.Overrides{})
	if err != nil {
		return NewExitError(1, fmt.Errorf("load config: %w", err))
	}
	classifier, err := cfg.RelevanceClassifier()
	if err != nil {
		return NewExitError(1, fmt.Errorf("build relevance classifier: %w", err))
	}
	if classifier == nil {
		return NewExitError(1, fmt.Errorf("--admission: no NFL relevance ruleset loaded (%s)", cfg.RelevanceFile))
	}
	state, err := snapshotv1.ReadState(artifact)
	if err != nil {
		return NewExitError(1, fmt.Errorf("read snapshot: %w", err))
	}
	now, err := time.Parse(time.RFC3339, state.Generation.GeneratedAt)
	if err != nil {
		return NewExitError(1, fmt.Errorf("generation timestamp: %w", err))
	}
	teamRegistry, err := cfg.TeamRegistry()
	if err != nil {
		return NewExitError(1, fmt.Errorf("team registry: %w", err))
	}
	scorer, err := runner.ExportScorer(cfg, domain.NewScorer(), func(format string, a ...any) {})
	if err != nil {
		return NewExitError(1, fmt.Errorf("scorer: %w", err))
	}
	app := application.New(
		application.WithScorer(scorer),
		application.WithCompetitionRegistry(cfg.Competitions),
		application.WithRegistry(cfg.SourceRegistry()),
		application.WithTopicExtractor(cfg.TopicExtractor(teamRegistry)),
		application.WithTeamRegistry(teamRegistry),
	)
	snap, err := app.RestoreSiteSnapshot(state, now)
	if err != nil {
		return NewExitError(1, fmt.Errorf("restore snapshot: %w", err))
	}
	registry := cfg.SourceRegistry()
	violations := domain.RevalidateSnapshotAdmission(snap, classifier, func(id string) (domain.AdmissionPolicy, bool) {
		src, ok := registry.Get(id)
		if !ok {
			return domain.AdmissionStrict, false
		}
		return src.EffectiveAdmission(), true
	})
	// Image rights (issue #322): an artifact made before a publisher's
	// permission was revoked must not republish its photographs.
	imageViolations := domain.ImageDeliveryViolations(snap, func(id string) (domain.ImagePolicy, bool) {
		src, ok := registry.Get(id)
		if !ok {
			return domain.ImagePolicy{}, false
		}
		return src.Images, true
	})
	if len(violations) == 0 && len(imageViolations) == 0 {
		return nil
	}
	w := cmd.ErrOrStderr()
	for _, v := range violations {
		_, _ = fmt.Fprintf(w, "not admitted (%s, ruleset %s): %s %s %s [%s]\n",
			v.Decision, classifier.Version(), v.Kind, v.SourceID, v.URL, strings.Join(v.Reasons, " "))
	}
	for _, v := range imageViolations {
		_, _ = fmt.Fprintf(w, "image no longer permitted: story %s source %s delivery %s\n", v.StoryID, v.SourceID, v.Delivery)
	}
	if len(violations) == 0 {
		return NewExitError(1, fmt.Errorf("snapshot holds %d image(s) their publisher's current policy does not permit; do not restore it", len(imageViolations)))
	}
	return NewExitError(1, fmt.Errorf("snapshot holds %d item(s) the current admission gate does not admit; do not restore it", len(violations)))
}

func newSnapshotInspectCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "inspect <artifact.tar.gz>",
		Short: "Print the manifest and document counts of a JSON snapshot artifact",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			manifest, err := snapshotv1.Inspect(args[0])
			if err != nil {
				return err
			}
			out, _ := json.MarshalIndent(manifest, "", "  ")
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(out))
			return nil
		},
	}
}

func newSnapshotRestoreCmd() *cobra.Command {
	var toDir string
	cmd := &cobra.Command{
		Use:   "restore <artifact.tar.gz>",
		Short: "Restore a JSON snapshot artifact into a directory",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if toDir == "" {
				return fmt.Errorf("--to is required")
			}
			manifest, err := snapshotv1.Restore(args[0], toDir)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "restored %s to %s (generation %s)\n", args[0], toDir, manifest.GenerationID)
			return nil
		},
	}
	cmd.Flags().StringVar(&toDir, "to", "", "Destination directory (created if missing)")
	return cmd
}

// snapshotRegistryClient builds the GHCR client for the publish/resolve/
// cleanup commands. Credentials come from the environment only (never
// echoed): HSC_GHCR_USER + HSC_GHCR_TOKEN (classic PAT with
// read:packages/write:packages, plus delete:packages for cleanup), or
// GITHUB_TOKEN in Actions with the repository owner as user.
func snapshotRegistryClient(repoFlag string) (*snapshotregistry.GHCR, error) {
	repo := repoFlag
	if repo == "" {
		repo = os.Getenv("HSC_SNAPSHOT_REPO")
	}
	if repo == "" {
		repo = snapshotregistry.DefaultRepo
	}
	user := os.Getenv("HSC_GHCR_USER")
	token := os.Getenv("HSC_GHCR_TOKEN")
	if token == "" {
		token = os.Getenv("GITHUB_TOKEN")
	}
	// The user falls back to the repository owner after the token is
	// resolved, so GITHUB_TOKEN alone authenticates in Actions.
	if user == "" && token != "" {
		user = os.Getenv("GITHUB_REPOSITORY_OWNER")
	}
	return snapshotregistry.NewGHCR(repo, user, token)
}

// newSnapshotFetchCmd downloads the artifact behind an immutable manifest
// digest (issue #457 / SNAP-08): the publication consumer path pins resolve's
// digest for the whole build and downloads exactly those bytes, never a
// mutable tag.
func newSnapshotFetchCmd() *cobra.Command {
	var (
		repoFlag string
		output   string
		expected string
	)
	cmd := &cobra.Command{
		Use:   "fetch <digest>",
		Short: "Download a snapshot artifact pinned to its verified OCI digest",
		Long: "Pull the artifact behind an immutable manifest digest from the snapshot package, " +
			"verify that the manifest hashes to the requested digest and (with --expected-sha256) " +
			"that the archive checksum matches, and write the bytes to --output. The consumer path of " +
			"publication downloads exactly the bytes `snapshot resolve` selected: never a mutable tag.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			reg, err := snapshotRegistryClient(repoFlag)
			if err != nil {
				return err
			}
			blob, err := snapshotregistry.Pull(cmd.Context(), reg, args[0], expected)
			if err != nil {
				return err
			}
			path := output
			if path == "" {
				path = filepath.Join(".", "snapshot-"+strings.ReplaceAll(args[0], ":", "-")+".tar.gz")
			}
			// #nosec G306: the fetched artifact is a build input owned by the runner
			if err := os.WriteFile(path, blob, 0o600); err != nil {
				return err
			}
			sum := sha256.Sum256(blob)
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "fetched %s -> %s (%d bytes, sha256 %x)\n",
				args[0], path, len(blob), sum)
			return nil
		},
	}
	cmd.Flags().StringVar(&repoFlag, "repo", "", "Package reference (default $HSC_SNAPSHOT_REPO or "+snapshotregistry.DefaultRepo+")")
	cmd.Flags().StringVar(&output, "output", "", "File to write the artifact into (default ./snapshot-<digest>.tar.gz)")
	cmd.Flags().StringVar(&expected, "expected-sha256", "", "Refuse the artifact unless its sha256 matches")
	return cmd
}

func newSnapshotPublishCmd() *cobra.Command {
	var repoFlag string
	var force bool
	cmd := &cobra.Command{
		Use:   "publish <artifact.tar.gz>",
		Short: "Publish a validated snapshot artifact to GHCR (verified, idempotent)",
		Long: "Validate the artifact (SNAP-05 rules), push it to the GHCR package under immutable " +
			"generation/revision tags, verify the upload (manifest + blob readback) and print the " +
			"delivery receipt. Requires HSC_GHCR_USER + HSC_GHCR_TOKEN (classic PAT, write:packages) " +
			"or GITHUB_TOKEN in Actions. A candidate older than the committed generation is refused " +
			"unless --force is set.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			reg, err := snapshotRegistryClient(repoFlag)
			if err != nil {
				return err
			}
			receipt, err := snapshotregistry.Publish(cmd.Context(), reg, args[0], time.Now().UTC(), force)
			if err != nil {
				return err
			}
			out, _ := json.MarshalIndent(receipt, "", "  ")
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "published %s\n%s\n", args[0], out)
			return nil
		},
	}
	cmd.Flags().StringVar(&repoFlag, "repo", "", "Package reference (default $HSC_SNAPSHOT_REPO or "+snapshotregistry.DefaultRepo+")")
	cmd.Flags().BoolVar(&force, "force", false, "Publish even when the candidate is older than the committed generation")
	return cmd
}

func newSnapshotResolveCmd() *cobra.Command {
	var repoFlag string
	var outDir string
	cmd := &cobra.Command{
		Use:   "resolve",
		Short: "Resolve the highest eligible committed generation (never a mutable tag)",
		Long: "List tags, parse producer metadata and select the highest eligible generation by " +
			"(dataAsOf, generatedAt, generationId). With --out, the artifact is pulled pinned to the " +
			"verified digest, validated and restored into the directory.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			reg, err := snapshotRegistryClient(repoFlag)
			if err != nil {
				return err
			}
			best, err := snapshotregistry.Resolve(cmd.Context(), reg, time.Now().UTC())
			if err != nil {
				return err
			}
			if best == nil {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "no eligible committed generation")
				return nil
			}
			out, _ := json.MarshalIndent(best, "", "  ")
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(out))
			if outDir == "" {
				return nil
			}
			blob, err := snapshotregistry.Pull(cmd.Context(), reg, best.Digest, best.Producer.ArchiveSHA256)
			if err != nil {
				return err
			}
			tmp, err := os.CreateTemp("", "snapshot-*.tar.gz")
			if err != nil {
				return err
			}
			tmpName := tmp.Name()
			defer func() { _ = os.Remove(tmpName) }()
			if _, err := tmp.Write(blob); err != nil {
				_ = tmp.Close()
				return err
			}
			if err := tmp.Close(); err != nil {
				return err
			}
			manifest, err := snapshotv1.Validate(tmpName)
			if err != nil {
				return fmt.Errorf("pulled artifact failed validation: %w", err)
			}
			if _, err := snapshotv1.Restore(tmpName, outDir); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "restored generation %s to %s\n", manifest.GenerationID, outDir)
			return nil
		},
	}
	cmd.Flags().StringVar(&repoFlag, "repo", "", "Package reference (default $HSC_SNAPSHOT_REPO or "+snapshotregistry.DefaultRepo+")")
	cmd.Flags().StringVar(&outDir, "out", "", "Optional directory to restore the resolved artifact into")
	return cmd
}

// newSnapshotBindingCmd returns the `snapshot binding` command group
// (issue #457 / SNAP-08): the durable, storage-independent record of what
// is live. The publication path reads it before deploying (fail closed on an
// unreadable record) and writes it after a verified deploy (monotonic: a
// delayed writer can never rewrite history backwards).
func newSnapshotBindingCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "binding",
		Short: "Read and write the durable last-deployed binding record",
		Long: "The binding is a dedicated OCI metadata record in the dedicated snapshot " +
			"package: the exact snapshot digest, committed generation, data-as-of, site source " +
			"commit and run identity of the live site. It needs no database: publication works " +
			"with Turso blocked. Puts are monotonic; --force is the only override.",
	}
	cmd.AddCommand(newSnapshotBindingGetCmd(), newSnapshotBindingPutCmd())
	return cmd
}

func newSnapshotBindingGetCmd() *cobra.Command {
	var repoFlag string
	var outFile string
	cmd := &cobra.Command{
		Use:   "get",
		Short: "Read the stored last-deployed binding (fail closed on a corrupt record)",
		Long: "Print the stored binding as JSON. A missing record prints null and exits 0 " +
			"(never deployed); a corrupt or unreadable record is an error: the publication path " +
			"must never treat an unknown deployed state as 'never deployed'. --output writes the " +
			"JSON to a file instead of stdout.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			reg, err := snapshotRegistryClient(repoFlag)
			if err != nil {
				return err
			}
			binding, err := snapshotregistry.GetBinding(cmd.Context(), reg)
			if err != nil {
				return err
			}
			out := []byte("null")
			if binding != nil {
				out, err = json.MarshalIndent(binding, "", "  ")
				if err != nil {
					return err
				}
			}
			if outFile == "" {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(out))
				return nil
			}
			if err := os.WriteFile(outFile, append(out, '\n'), 0o600); err != nil { // #nosec G306: operator-supplied path, binding record carries no secrets
				return err
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&repoFlag, "repo", "", "Package reference (default $HSC_SNAPSHOT_REPO or "+snapshotregistry.DefaultRepo+")")
	cmd.Flags().StringVar(&outFile, "output", "", "Optional file to write the JSON record into")
	return cmd
}

func newSnapshotBindingPutCmd() *cobra.Command {
	var (
		repoFlag   string
		digest     string
		generation string
		dataAsOf   string
		commit     string
		runID      int64
		force      bool
	)
	cmd := &cobra.Command{
		Use:   "put",
		Short: "Record the last deployment monotonically (refuses an older generation)",
		Long: "Write the deployed binding after a verified deployment. The put refuses a " +
			"candidate older than the stored binding (data-as-of, generation) unless --force; " +
			"the same data from a newer site revision re-records with the newer commit and run. " +
			"The write is verified by readback before success is reported.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			reg, err := snapshotRegistryClient(repoFlag)
			if err != nil {
				return err
			}
			asOf, err := time.Parse(time.RFC3339, dataAsOf)
			if err != nil {
				return fmt.Errorf("--data-as-of: %w", err)
			}
			binding := snapshotregistry.DeployBinding{
				SnapshotDigest: digest,
				GenerationID:   generation,
				DataAsOf:       asOf.UTC(),
				SourceCommit:   commit,
				RunID:          runID,
			}
			stored, err := snapshotregistry.PutBinding(cmd.Context(), reg, binding, time.Now().UTC(), force)
			if err != nil {
				return err
			}
			out, _ := json.MarshalIndent(stored, "", "  ")
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "deployed binding recorded\n%s\n", out)
			return nil
		},
	}
	cmd.Flags().StringVar(&repoFlag, "repo", "", "Package reference (default $HSC_SNAPSHOT_REPO or "+snapshotregistry.DefaultRepo+")")
	cmd.Flags().StringVar(&digest, "digest", "", "Pinned OCI digest of the deployed artifact (sha256:...)")
	cmd.Flags().StringVar(&generation, "generation", "", "Committed snapshot generation id")
	cmd.Flags().StringVar(&dataAsOf, "data-as-of", "", "Generation data-as-of timestamp (RFC3339)")
	cmd.Flags().StringVar(&commit, "source-commit", "", "Site source commit the live site was built from")
	cmd.Flags().Int64Var(&runID, "run-id", 0, "GitHub Actions run identity that performed the deploy")
	cmd.Flags().BoolVar(&force, "force", false, "Override the monotonic gate (explicit operator recovery only)")
	return cmd
}

func newSnapshotCleanupCmd() *cobra.Command {
	var repoFlag string
	var olderThan time.Duration
	var apply bool
	cmd := &cobra.Command{
		Use:   "cleanup",
		Short: "Prune package versions older than the retention window (dry-run by default)",
		Long: "Apply the 14-day retention policy to the dedicated snapshot package only: age is " +
			"measured from the generation (data-as-of), artifacts whose hard expiry has not passed are " +
			"protected, and deletions are verified against a fresh version listing. Dry-run is the " +
			"default; --apply is the only path that deletes. Requires delete:packages (PAT) or a " +
			"repo-linked GITHUB_TOKEN with package admin.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			reg, err := snapshotRegistryClient(repoFlag)
			if err != nil {
				return err
			}
			report, err := snapshotregistry.Cleanup(cmd.Context(), reg, time.Now().UTC(), olderThan, apply)
			if err != nil {
				return err
			}
			out, _ := json.MarshalIndent(report, "", "  ")
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(out))
			if !apply {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "dry-run: no versions deleted (use --apply)")
			}
			if !report.OK() {
				return fmt.Errorf("cleanup reported %d unconfirmed deletion(s)", len(report.Failures))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&repoFlag, "repo", "", "Package reference (default $HSC_SNAPSHOT_REPO or "+snapshotregistry.DefaultRepo+")")
	cmd.Flags().DurationVar(&olderThan, "older-than", snapshotregistry.DefaultRetention, "Retention window (default 14d)")
	cmd.Flags().BoolVar(&apply, "apply", false, "Delete the candidate versions (default false = dry-run)")
	return cmd
}
