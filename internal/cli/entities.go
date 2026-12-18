package cli

// Consumer side of the reference catalogs (issue #377, ML-03c): `entities`
// pulls the published catalog releases into a local cache, verifies them and
// reports their state. Pulling is the only network step; everything after
// it (validate, status, and any runtime loading) works fully offline, and
// runs the same on the primary and the backup runner.

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/HuddleScope/huddlescope.github.io/internal/catalog"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
)

// Environment fallbacks for the pull defaults, so runners can set the cache
// and repository once instead of repeating flags.
const (
	catalogCacheEnv = "HSC_CATALOG_CACHE"
	catalogRepoEnv  = "HSC_CATALOG_REPO"
)

// defaultCatalogCache is the cache directory when neither flag nor env set one.
const defaultCatalogCache = "dist/catalog-cache"

// NewEntitiesCommand creates the `entities` command group.
func NewEntitiesCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "entities",
		Short: "Pull, verify and inspect the league reference catalog cache",
		Long: `Reference catalogs (teams.json, manifest.json, SHA256SUMS per league) are
published as GitHub Release assets and pulled with this command group into a
local cache. A league whose pull fails keeps its last known good catalog; a
missing catalog never blocks the other leagues. See docs/reference-catalogs.md.`,
	}
	cmd.AddCommand(newEntitiesPullCommand(d), newEntitiesValidateCommand(), newEntitiesStatusCommand())
	return cmd
}

func catalogCacheDir(flag string) string {
	if flag != "" {
		return flag
	}
	if env := os.Getenv(catalogCacheEnv); env != "" {
		return env
	}
	return defaultCatalogCache
}

func catalogRepo(flag string) string {
	if flag != "" {
		return flag
	}
	if env := os.Getenv(catalogRepoEnv); env != "" {
		return env
	}
	return catalog.DefaultRepo
}

func newEntitiesPullCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "pull",
		Short: "Pull the latest catalog releases into the local cache",
		Long: `Pull the newest published catalog release of each league into the cache
(one verified directory per league plus index.json). Each release is
downloaded, verified (checksums, schema, licenses, no secrets) and swapped
in place atomically, so a failed pull never removes or corrupts the last
known good catalog.

Leagues are independent: a league with no release or a failed pull keeps its
cached catalog (if any) and is reported; the command exits 1 only when a
league ended with no valid catalog at all.

Without --league, the active leagues of conf/leagues.yaml are pulled.
The cache directory defaults to HSC_CATALOG_CACHE or dist/catalog-cache;
the repository defaults to HSC_CATALOG_REPO or ` + catalog.DefaultRepo + `.`,
		Annotations: map[string]string{"commandType": "entities_pull"},
	}
	cmd.Flags().StringSlice("league", nil, "League to pull (repeatable; default: the active leagues)")
	cmd.Flags().String("season", "", "Pin the season to pull (default: the newest published release)")
	cmd.Flags().String("cache", "", "Cache directory (default: HSC_CATALOG_CACHE or dist/catalog-cache)")
	cmd.Flags().String("repo", "", "GitHub repository owner/name (default: HSC_CATALOG_REPO or "+catalog.DefaultRepo+")")
	cmd.Flags().String("api-base", catalog.DefaultAPIBase, "GitHub REST API base (override for a mirror or enterprise)")
	cmd.Flags().StringP("output", "o", "text", "Output format: text|json")

	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		leagues, _ := cmd.Flags().GetStringSlice("league")
		season, _ := cmd.Flags().GetString("season")
		cache := catalogCacheDir(mustFlag(cmd, "cache"))
		repo := catalogRepo(mustFlag(cmd, "repo"))
		apiBase, _ := cmd.Flags().GetString("api-base")
		output, _ := cmd.Flags().GetString("output")
		if output != "text" && output != "json" {
			return fmt.Errorf("--output must be text or json")
		}
		cmd.SilenceUsage = true
		if len(leagues) == 0 {
			cfg, err := loadConfigFromFlags(cmd, d)("", config.Overrides{})
			if err != nil {
				return NewExitError(1, fmt.Errorf("load config: %w", err))
			}
			if cfg.Competitions == nil {
				return NewExitError(1, fmt.Errorf("catalog pulls need the competition registry (%s); pass --league", cfg.LeaguesFile))
			}
			leagues = cfg.Competitions.Active()
		}
		f := catalog.NewFetcher()
		f.Repo = repo
		f.APIBase = apiBase
		results := catalog.Fetch(cmd.Context(), f, catalog.FetchOptions{
			Leagues:  leagues,
			Season:   season,
			CacheDir: cache,
		})
		if err := writePullResults(cmd.OutOrStdout(), output, cache, results); err != nil {
			return err
		}
		var missing []string
		for _, r := range results {
			if !r.Kept {
				missing = append(missing, r.League)
			}
		}
		if len(missing) > 0 {
			return NewExitError(1, fmt.Errorf("no valid catalog for %v; other leagues were pulled", missing))
		}
		return nil
	}
	return cmd
}

func writePullResults(w io.Writer, output, cache string, results []catalog.PullResult) error {
	if output == "json" {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(struct {
			Cache   string               `json:"cache"`
			Leagues []catalog.PullResult `json:"leagues"`
		}{cache, results})
	}
	for _, r := range results {
		if r.Error != "" {
			_, _ = fmt.Fprintf(w, "%-9s %-10s %s%s\n", r.Status, r.League, r.Error, keptSuffix(r.Kept))
			continue
		}
		_, _ = fmt.Fprintf(w, "%-9s %-10s season=%s teams=%d tag=%s%s\n", r.Status, r.League, r.Season, r.Teams, r.Tag, keptSuffix(r.Kept))
	}
	return nil
}

func keptSuffix(kept bool) string {
	if kept {
		return " (last known good catalog kept)"
	}
	return ""
}

func newEntitiesValidateCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Verify the cached catalogs offline",
		Long: `Verify every league catalog in the cache: manifest kind and schema version,
file sizes and SHA-256 checksums, SHA256SUMS, the tag against the content
digest, valid team records and source licenses, and no secret-like content.
No network is used. Exit 1 when any cached catalog fails.`,
		Annotations: map[string]string{"commandType": "entities_validate"},
	}
	cmd.Flags().String("cache", "", "Cache directory (default: HSC_CATALOG_CACHE or dist/catalog-cache)")
	cmd.Flags().StringP("output", "o", "text", "Output format: text|json")

	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		cache := catalogCacheDir(mustFlag(cmd, "cache"))
		output, _ := cmd.Flags().GetString("output")
		if output != "text" && output != "json" {
			return fmt.Errorf("--output must be text or json")
		}
		cmd.SilenceUsage = true
		if _, err := os.ReadDir(cache); err != nil {
			return NewExitError(1, fmt.Errorf("read cache %s: %w", cache, err))
		}
		type row struct {
			catalog.CacheStatus
			OK bool `json:"ok"`
		}
		var rows []row
		failed := 0
		statuses, err := catalog.InspectCache(cache)
		if err != nil {
			return NewExitError(1, err)
		}
		for _, st := range statuses {
			if !st.Present {
				continue // index entries without a directory are handled by pull, not validate
			}
			r := row{CacheStatus: st, OK: st.Error == ""}
			if !r.OK {
				failed++
			}
			rows = append(rows, r)
		}
		if len(rows) == 0 {
			return NewExitError(1, fmt.Errorf("%s holds no cached catalogs", cache))
		}
		w := cmd.OutOrStdout()
		if output == "json" {
			enc := json.NewEncoder(w)
			enc.SetIndent("", "  ")
			return enc.Encode(struct {
				Cache    string `json:"cache"`
				Catalogs []row  `json:"catalogs"`
			}{cache, rows})
		}
		for _, r := range rows {
			if !r.OK {
				_, _ = fmt.Fprintf(w, "FAIL %s: %s\n", r.League, r.Error)
				continue
			}
			_, _ = fmt.Fprintf(w, "ok   %s league=%s season=%s teams=%d tag=%s\n", cache, r.League, r.Season, r.Teams, r.Tag)
		}
		if failed > 0 {
			return NewExitError(1, fmt.Errorf("%d of %d cached catalogs failed verification", failed, len(rows)))
		}
		return nil
	}
	return cmd
}

func newEntitiesStatusCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show the state of the local catalog cache (offline)",
		Long: `Report one row per league in the cache: the catalog tag, season, record
count, content digest and when it was last pulled. A league whose cached
catalog fails verification is reported with its error. No network is used.`,
		Annotations: map[string]string{"commandType": "entities_status"},
	}
	cmd.Flags().String("cache", "", "Cache directory (default: HSC_CATALOG_CACHE or dist/catalog-cache)")
	cmd.Flags().StringP("output", "o", "text", "Output format: text|json")

	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		cache := catalogCacheDir(mustFlag(cmd, "cache"))
		output, _ := cmd.Flags().GetString("output")
		if output != "text" && output != "json" {
			return fmt.Errorf("--output must be text or json")
		}
		cmd.SilenceUsage = true
		statuses, err := catalog.InspectCache(cache)
		if err != nil {
			return NewExitError(1, err)
		}

		w := cmd.OutOrStdout()
		if output == "json" {
			enc := json.NewEncoder(w)
			enc.SetIndent("", "  ")
			return enc.Encode(struct {
				Cache    string                `json:"cache"`
				Catalogs []catalog.CacheStatus `json:"catalogs"`
			}{cache, statuses})
		}
		for _, st := range statuses {
			if st.Error != "" && !st.Valid {
				_, _ = fmt.Fprintf(w, "INVALID %s: %s\n", st.League, st.Error)
				continue
			}
			if st.Error != "" {
				_, _ = fmt.Fprintf(w, "MISSING %s (%s)\n", st.League, st.Error)
				continue
			}
			_, _ = fmt.Fprintf(w, "ok      %s season=%s teams=%d tag=%s digest=%s pulled=%s\n", st.League, st.Season, st.Teams, st.Tag, shortDigest(st.ContentDigest), st.FetchedAt)
		}
		return nil
	}
	return cmd
}

func shortDigest(digest string) string {
	if len(digest) > 12 {
		return digest[:12]
	}
	return digest
}

// mustFlag reads a string flag that was registered above.
func mustFlag(cmd *cobra.Command, name string) string {
	f, _ := cmd.Flags().GetString(name)
	return f
}
