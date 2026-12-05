package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"github.com/spf13/cobra"

	"github.com/HuddleScope/huddlescope.github.io/internal/catalog"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
)

// curatedConfigSource is the provenance of catalogs built from the curated
// configuration tracked in this repository (MIT, see LICENSE).
var curatedConfigSource = catalog.Source{
	Name:        "HuddleScope curated configuration",
	URL:         "https://github.com/HuddleScope/huddlescope.github.io",
	License:     "MIT",
	Attribution: "HuddleScope contributors (conf/leagues.yaml, conf/teams.yaml)",
}

// NewCatalogCommand creates the `catalog` command group (issue #312, ML-07).
func NewCatalogCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "catalog",
		Short: "Build and verify league reference catalogs (release assets, never Git or Turso)",
		Long: `Reference catalogs are small per-league files (teams.json, manifest.json,
SHA256SUMS) published as GitHub Release assets under catalog-* tags, separate
from software releases. See docs/reference-catalogs.md.`,
	}
	cmd.AddCommand(newCatalogBuildCommand(d), newCatalogVerifyCommand())
	return cmd
}

func newCatalogBuildCommand(d *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "build",
		Short: "Build verified per-league catalogs into --out/<league>/",
		Long: `Build one catalog per league from the curated configuration
(conf/leagues.yaml, conf/teams.yaml). Offline: no database, no network.

Each league is built independently into a staging directory, verified, and
only then swapped in place of --out/<league>/. A league whose provider fails
or returns no valid teams keeps its previous catalog and is reported as
failed (exit 1); the other leagues are still written. A league whose content
did not change is reported as unchanged and left as is.

Without --league, the active leagues of conf/leagues.yaml are built.`,
		Annotations: map[string]string{"commandType": "catalog_build"},
	}
	cmd.Flags().StringSlice("league", nil, "League to build (repeatable; default: the active leagues)")
	cmd.Flags().String("season", "", "Season label (default: the league's latest configured season)")
	cmd.Flags().String("out", filepath.Join("dist", "catalog"), "Output directory (one subdirectory per league)")
	cmd.Flags().String("revision", "", "Source commit recorded in the manifest (optional)")
	cmd.Flags().StringP("output", "o", "text", "Output format: text|json")

	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		leagues, _ := cmd.Flags().GetStringSlice("league")
		season, _ := cmd.Flags().GetString("season")
		out, _ := cmd.Flags().GetString("out")
		revision, _ := cmd.Flags().GetString("revision")
		output, _ := cmd.Flags().GetString("output")
		if output != "text" && output != "json" {
			return fmt.Errorf("--output must be text or json")
		}
		// Past flag validation a failure is about the catalogs, not usage.
		cmd.SilenceUsage = true
		cfg, err := loadConfigFromFlags(cmd, d)("", config.Overrides{})
		if err != nil {
			return NewExitError(1, fmt.Errorf("load config: %w", err))
		}
		if cfg.Competitions == nil {
			return NewExitError(1, fmt.Errorf("reference catalogs need the competition registry (%s)", cfg.LeaguesFile))
		}
		if len(leagues) == 0 {
			leagues = cfg.Competitions.Active()
		}
		results := catalog.Build(cmd.Context(), catalog.BuildOptions{
			OutDir:  out,
			Leagues: leagues,
			Season:  season,
			Provider: catalog.ConfigProvider{
				Registry: cfg.Competitions,
				TeamList: cfg.ToDomainTeams(),
				Src:      curatedConfigSource,
			},
			Generator:      cliName + " " + cliVersion,
			SourceRevision: revision,
		})

		if err := writeBuildResults(cmd.OutOrStdout(), output, results); err != nil {
			return err
		}
		var failed []string
		for _, r := range results {
			if r.Status == catalog.StatusFailed {
				failed = append(failed, r.League)
			}
		}
		if len(failed) > 0 {
			return NewExitError(1, fmt.Errorf("catalog build failed for %v; their previous catalogs were kept", failed))
		}
		return nil
	}
	return cmd
}

func writeBuildResults(w io.Writer, output string, results []catalog.LeagueResult) error {
	if output == "json" {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(struct {
			Leagues []catalog.LeagueResult `json:"leagues"`
		}{results})
	}
	for _, r := range results {
		if r.Status == catalog.StatusFailed {
			_, _ = fmt.Fprintf(w, "%-9s %-10s season=%s  %s\n", r.Status, r.League, r.Season, r.Error)
			continue
		}
		_, _ = fmt.Fprintf(w, "%-9s %-10s season=%s teams=%d bytes=%d tag=%s\n", r.Status, r.League, r.Season, r.Teams, r.Bytes, r.Tag)
	}
	return nil
}

func newCatalogVerifyCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "verify DIR...",
		Short: "Verify catalog directories offline (checksums, schema, licenses, no secrets)",
		Long: `Verify each catalog directory: manifest kind and schema version, file sizes
and SHA-256 checksums, SHA256SUMS, the tag against the content digest, valid
and unique team IDs, a license for every source, and no secret-like content.

A DIR without manifest.json is treated as a build output directory and each
of its league subdirectories is verified. Exit 1 when any catalog fails.`,
		Args:        cobra.MinimumNArgs(1),
		Annotations: map[string]string{"commandType": "catalog_verify"},
	}
	cmd.Flags().StringP("output", "o", "text", "Output format: text|json")

	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		output, _ := cmd.Flags().GetString("output")
		if output != "text" && output != "json" {
			return fmt.Errorf("--output must be text or json")
		}
		// Past flag validation a failure is about the catalogs, not usage.
		cmd.SilenceUsage = true
		dirs, err := catalogDirs(args)
		if err != nil {
			return NewExitError(1, err)
		}
		type row struct {
			catalog.Report
			OK    bool   `json:"ok"`
			Error string `json:"error,omitempty"`
		}
		var rows []row
		failed := 0
		for _, dir := range dirs {
			rep, err := catalog.Verify(dir)
			r := row{Report: rep, OK: err == nil}
			if err != nil {
				r.Error = err.Error()
				failed++
			}
			rows = append(rows, r)
		}

		w := cmd.OutOrStdout()
		if output == "json" {
			enc := json.NewEncoder(w)
			enc.SetIndent("", "  ")
			if err := enc.Encode(struct {
				Catalogs []row `json:"catalogs"`
			}{rows}); err != nil {
				return err
			}
		} else {
			for _, r := range rows {
				if !r.OK {
					_, _ = fmt.Fprintf(w, "FAIL %s: %s\n", r.Dir, r.Error)
					continue
				}
				_, _ = fmt.Fprintf(w, "ok   %s league=%s season=%s teams=%d bytes=%d tag=%s\n", r.Dir, r.League, r.Season, r.Teams, r.Bytes, r.Tag)
			}
		}
		if failed > 0 {
			return NewExitError(1, fmt.Errorf("%d of %d catalogs failed verification", failed, len(rows)))
		}
		return nil
	}
	return cmd
}

// catalogDirs expands the arguments: a directory with a manifest is a
// catalog; otherwise its subdirectories (except hidden staging ones) are.
func catalogDirs(args []string) ([]string, error) {
	var dirs []string
	for _, arg := range args {
		if _, err := os.Stat(filepath.Join(arg, catalog.ManifestFile)); err == nil {
			dirs = append(dirs, arg)
			continue
		}
		entries, err := os.ReadDir(arg)
		if err != nil {
			return nil, err
		}
		var found []string
		for _, e := range entries {
			if e.IsDir() && e.Name()[0] != '.' {
				found = append(found, filepath.Join(arg, e.Name()))
			}
		}
		if len(found) == 0 {
			return nil, errors.New(arg + ": no catalog found (no manifest.json and no league subdirectories)")
		}
		sort.Strings(found)
		dirs = append(dirs, found...)
	}
	return dirs, nil
}
