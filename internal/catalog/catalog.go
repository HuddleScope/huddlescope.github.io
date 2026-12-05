// Package catalog generates and verifies league-aware reference catalogs
// (issue #312, ML-07).
//
// A catalog is a small, self-describing set of files for one league and
// season: the data file (teams.json), a manifest with schema version,
// provenance, licenses and checksums (manifest.json), and a SHA256SUMS file
// that `sha256sum -c` can check without HuddleScope. Catalogs are built from
// providers (see Provider), verified, and published as GitHub Release assets
// under catalog tags that never match the software release tags. They are
// never committed to Git and never loaded into Turso.
//
// Publication is content-addressed: the release tag carries the digest of
// the data files, so an unchanged catalog maps to an existing tag and is not
// published again, and a consumer can pin an exact version by tag.
package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// SchemaVersion is the version of the catalog file format. Bump it when a
// field changes meaning or is removed; consumers reject unknown versions.
const SchemaVersion = 1

// Kind identifies a HuddleScope reference catalog manifest.
const Kind = "huddlescope-reference-catalog"

// File names inside a catalog directory.
const (
	TeamsFile     = "teams.json"
	ManifestFile  = "manifest.json"
	ChecksumsFile = "SHA256SUMS"
)

// TagPrefix starts every catalog release tag. Software releases use "v*"
// tags, so a catalog release never triggers the binary release workflow.
const TagPrefix = "catalog-"

// DefaultMaxFileBytes caps one catalog file. A league's teams catalog is a
// few kilobytes; anything near this limit means a provider returned
// something it should not have.
const DefaultMaxFileBytes int64 = 8 << 20

// Source records where catalog records come from and under which terms
// they may be redistributed. Every source must name its license.
type Source struct {
	Name        string `json:"name"`
	URL         string `json:"url,omitempty"`
	License     string `json:"license"`
	Attribution string `json:"attribution,omitempty"`
}

// Provider supplies the records of one league and season. A provider is
// called once per league; an error or an empty result never replaces a
// previously built catalog (see Build).
type Provider interface {
	// Name is the short provider name shown in reports.
	Name() string
	// Source describes the provenance and license of the records.
	Source() Source
	// Competition describes the league (name, parent, conferences).
	Competition(league string) (Competition, error)
	// Seasons lists the seasons the provider covers for league, oldest
	// first; the last one is the default.
	Seasons(league string) []string
	// Teams returns the league's teams for season.
	Teams(ctx context.Context, league, season string) ([]Team, error)
}

// Competition is the league a catalog describes.
type Competition struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	ShortName   string       `json:"short_name,omitempty"`
	Parent      string       `json:"parent,omitempty"`
	Conferences []Conference `json:"conferences,omitempty"`
}

// Conference is a conference of the league, with its divisions.
type Conference struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Divisions []Division `json:"divisions,omitempty"`
}

// Division is a division of a conference.
type Division struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Team is one team record. ID is the stable namespaced identity
// ("nfl:detroit-lions"); Conference and Division are the team's membership
// in the catalog season, as IDs of the competition's conferences.
type Team struct {
	ID           string        `json:"id"`
	Slug         string        `json:"slug"`
	Name         string        `json:"name"`
	ShortName    string        `json:"short_name,omitempty"`
	Abbreviation string        `json:"abbreviation,omitempty"`
	Aliases      []string      `json:"aliases,omitempty"`
	League       string        `json:"league"`
	Conference   string        `json:"conference,omitempty"`
	Division     string        `json:"division,omitempty"`
	Affiliations []Affiliation `json:"affiliations,omitempty"`
}

// Affiliation is a team's membership in one season, so conference moves and
// FBS/FCS reclassification are visible without changing the team's ID.
type Affiliation struct {
	Season     string `json:"season"`
	League     string `json:"league"`
	Conference string `json:"conference,omitempty"`
	Division   string `json:"division,omitempty"`
}

// TeamsData is the content of teams.json.
type TeamsData struct {
	SchemaVersion int         `json:"schema_version"`
	League        string      `json:"league"`
	Season        string      `json:"season"`
	Competition   Competition `json:"competition"`
	Teams         []Team      `json:"teams"`
}

// FileEntry is one data file listed in the manifest.
type FileEntry struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// Records counts the records of each kind in the catalog.
type Records struct {
	Teams int `json:"teams"`
}

// Manifest is the content of manifest.json.
type Manifest struct {
	Kind          string `json:"kind"`
	SchemaVersion int    `json:"schema_version"`
	League        string `json:"league"`
	Season        string `json:"season"`
	// Tag is the release tag the catalog is published under, derived from
	// the league, the season and ContentDigest (see ReleaseTag).
	Tag string `json:"tag"`
	// ContentDigest is the SHA-256 of the data files' checksum lines; it
	// changes exactly when a data file changes.
	ContentDigest string      `json:"content_digest"`
	Records       Records     `json:"records"`
	Files         []FileEntry `json:"files"`
	Sources       []Source    `json:"sources"`
	// Generator is the HuddleScope version that built the catalog and
	// SourceRevision the commit of the curated configuration (optional).
	// Neither is part of ContentDigest.
	Generator      string `json:"generator,omitempty"`
	SourceRevision string `json:"source_revision,omitempty"`
}

// ReleaseTag returns the release tag of a catalog:
// "catalog-<league>-<season>-<first 12 hex of the content digest>".
func ReleaseTag(league, season, contentDigest string) string {
	d := contentDigest
	if len(d) > 12 {
		d = d[:12]
	}
	return TagPrefix + league + "-" + season + "-" + d
}

// checksumLines renders entries as sha256sum lines ("<hex>  <name>\n"),
// sorted by name.
func checksumLines(entries []FileEntry) string {
	sorted := append([]FileEntry(nil), entries...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	var b strings.Builder
	for _, e := range sorted {
		_, _ = fmt.Fprintf(&b, "%s  %s\n", e.SHA256, e.Name)
	}
	return b.String()
}

// ContentDigest returns the digest of the data files: the SHA-256 of their
// sorted checksum lines.
func ContentDigest(entries []FileEntry) string {
	sum := sha256.Sum256([]byte(checksumLines(entries)))
	return hex.EncodeToString(sum[:])
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
