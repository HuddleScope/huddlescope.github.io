package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// Status is the outcome of building one league catalog.
type Status string

const (
	// StatusBuilt means a new or changed catalog replaced the directory.
	StatusBuilt Status = "built"
	// StatusUnchanged means the directory already held a valid catalog with
	// the same content; nothing was written.
	StatusUnchanged Status = "unchanged"
	// StatusFailed means the provider failed or returned invalid data; the
	// previous catalog directory, if any, was left untouched.
	StatusFailed Status = "failed"
)

// BuildOptions configures Build.
type BuildOptions struct {
	// OutDir holds one subdirectory per league (OutDir/<league>/).
	OutDir string
	// Leagues are the leagues to build, each independently.
	Leagues []string
	// Season overrides the provider's default (latest) season.
	Season string
	// Provider supplies the records.
	Provider Provider
	// Generator and SourceRevision are recorded in the manifest.
	Generator      string
	SourceRevision string
	// MaxFileBytes caps each file (default DefaultMaxFileBytes).
	MaxFileBytes int64
}

// LeagueResult reports the build of one league.
type LeagueResult struct {
	League        string `json:"league"`
	Season        string `json:"season,omitempty"`
	Status        Status `json:"status"`
	Tag           string `json:"tag,omitempty"`
	ContentDigest string `json:"content_digest,omitempty"`
	Dir           string `json:"dir,omitempty"`
	Teams         int    `json:"teams"`
	Bytes         int64  `json:"bytes"`
	Error         string `json:"error,omitempty"`
}

// Build builds the catalog of each league in opts.Leagues. Leagues are
// independent: a failing provider fails only its league. A league's
// directory is replaced only by a catalog that was fully written and
// verified in a staging directory, so a failure never removes or corrupts
// the last good catalog.
func Build(ctx context.Context, opts BuildOptions) []LeagueResult {
	if opts.MaxFileBytes <= 0 {
		opts.MaxFileBytes = DefaultMaxFileBytes
	}
	results := make([]LeagueResult, 0, len(opts.Leagues))
	for _, league := range opts.Leagues {
		res, err := buildLeague(ctx, opts, league)
		if err != nil {
			res.Status = StatusFailed
			res.Error = err.Error()
		}
		results = append(results, res)
	}
	return results
}

func buildLeague(ctx context.Context, opts BuildOptions, league string) (LeagueResult, error) {
	res := LeagueResult{League: league}
	if opts.Provider == nil {
		return res, errors.New("no provider")
	}
	comp, err := opts.Provider.Competition(league)
	if err != nil {
		return res, err
	}
	season := opts.Season
	if season == "" {
		seasons := opts.Provider.Seasons(league)
		if len(seasons) == 0 {
			return res, fmt.Errorf("league %q has no season: set seasons in conf/leagues.yaml or pass --season", league)
		}
		season = seasons[len(seasons)-1]
	}
	res.Season = season

	teams, err := opts.Provider.Teams(ctx, league, season)
	if err != nil {
		return res, fmt.Errorf("provider %s: %w", opts.Provider.Name(), err)
	}
	teams = normalizeTeams(teams)
	if err := validateTeams(league, teams); err != nil {
		return res, fmt.Errorf("provider %s: %w", opts.Provider.Name(), err)
	}
	sources := []Source{opts.Provider.Source()}
	if err := validateSources(sources); err != nil {
		return res, err
	}

	files, manifest, err := render(TeamsData{
		SchemaVersion: SchemaVersion,
		League:        league,
		Season:        season,
		Competition:   comp,
		Teams:         teams,
	}, sources, opts)
	if err != nil {
		return res, err
	}
	res.Tag = manifest.Tag
	res.ContentDigest = manifest.ContentDigest
	res.Teams = len(teams)
	for _, b := range files {
		res.Bytes += int64(len(b))
	}

	target := filepath.Join(opts.OutDir, league)
	res.Dir = target
	if prev, err := verify(target, opts.MaxFileBytes); err == nil && prev.Tag == manifest.Tag {
		res.Status = StatusUnchanged
		return res, nil
	}
	if err := writeAtomically(opts.OutDir, league, files, opts.MaxFileBytes); err != nil {
		return res, err
	}
	res.Status = StatusBuilt
	return res, nil
}

// normalizeTeams returns the teams in a deterministic order: by ID, with
// sorted, de-duplicated aliases and affiliations sorted by season.
func normalizeTeams(in []Team) []Team {
	out := make([]Team, len(in))
	for i, t := range in {
		t.Aliases = sortedUnique(t.Aliases)
		t.Affiliations = append([]Affiliation(nil), t.Affiliations...)
		sort.SliceStable(t.Affiliations, func(a, b int) bool { return t.Affiliations[a].Season < t.Affiliations[b].Season })
		out[i] = t
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out
}

func sortedUnique(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// render serializes the catalog files: the data file, the manifest that
// lists it and the SHA256SUMS that covers both.
func render(data TeamsData, sources []Source, opts BuildOptions) (map[string][]byte, Manifest, error) {
	teamsJSON, err := marshal(data)
	if err != nil {
		return nil, Manifest{}, err
	}
	entries := []FileEntry{{Name: TeamsFile, SHA256: sha256Hex(teamsJSON), Bytes: int64(len(teamsJSON))}}
	digest := ContentDigest(entries)
	manifest := Manifest{
		Kind:           Kind,
		SchemaVersion:  SchemaVersion,
		League:         data.League,
		Season:         data.Season,
		Tag:            ReleaseTag(data.League, data.Season, digest),
		ContentDigest:  digest,
		Records:        Records{Teams: len(data.Teams)},
		Files:          entries,
		Sources:        sources,
		Generator:      opts.Generator,
		SourceRevision: opts.SourceRevision,
	}
	manifestJSON, err := marshal(manifest)
	if err != nil {
		return nil, Manifest{}, err
	}
	sums := checksumLines(append(entries, FileEntry{Name: ManifestFile, SHA256: sha256Hex(manifestJSON)}))
	files := map[string][]byte{
		TeamsFile:     teamsJSON,
		ManifestFile:  manifestJSON,
		ChecksumsFile: []byte(sums),
	}
	for name, b := range files {
		if int64(len(b)) > opts.MaxFileBytes {
			return nil, Manifest{}, fmt.Errorf("%s: %d bytes exceeds the %d-byte limit", name, len(b), opts.MaxFileBytes)
		}
		if err := scanSecrets(name, b); err != nil {
			return nil, Manifest{}, err
		}
	}
	return files, manifest, nil
}

func marshal(v any) ([]byte, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// writeAtomically writes files to a staging directory next to the target,
// verifies the result and only then swaps it in place of outDir/league. Any
// failure removes the staging directory and leaves the target untouched.
func writeAtomically(outDir, league string, files map[string][]byte, maxBytes int64) (err error) {
	if err := os.MkdirAll(outDir, 0o750); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(outDir, "."+league+"-staging-")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(stage)
		}
	}()
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(stage, name), b, 0o600); err != nil {
			return err
		}
	}
	if _, err := verify(stage, maxBytes); err != nil {
		return fmt.Errorf("staged catalog failed verification: %w", err)
	}

	target := filepath.Join(outDir, league)
	var old string
	if _, statErr := os.Stat(target); statErr == nil {
		old = filepath.Join(outDir, "."+league+"-previous")
		_ = os.RemoveAll(old)
		if err := os.Rename(target, old); err != nil {
			return err
		}
	}
	if err := os.Rename(stage, target); err != nil {
		if old != "" {
			_ = os.Rename(old, target)
		}
		return err
	}
	if old != "" {
		_ = os.RemoveAll(old)
	}
	return nil
}
