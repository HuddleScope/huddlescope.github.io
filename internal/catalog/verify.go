package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Report describes a verified catalog directory.
type Report struct {
	Dir           string      `json:"dir"`
	League        string      `json:"league"`
	Season        string      `json:"season"`
	Tag           string      `json:"tag"`
	ContentDigest string      `json:"content_digest"`
	SchemaVersion int         `json:"schema_version"`
	Teams         int         `json:"teams"`
	Bytes         int64       `json:"bytes"`
	Files         []FileEntry `json:"files"`
	Sources       []Source    `json:"sources"`
}

// Verify checks a catalog directory offline: the manifest's kind and schema
// version, that every listed file exists with the recorded size and
// SHA-256, that SHA256SUMS matches, that the tag matches the content
// digest, that the records are valid and every source names a license, and
// that no file contains secret-like content.
func Verify(dir string) (Report, error) {
	return verify(dir, DefaultMaxFileBytes)
}

func verify(dir string, maxBytes int64) (Report, error) {
	rep := Report{Dir: dir}
	manifestJSON, err := readLimited(filepath.Join(dir, ManifestFile), maxBytes)
	if err != nil {
		return rep, err
	}
	var m Manifest
	if err := decodeStrict(manifestJSON, &m); err != nil {
		return rep, fmt.Errorf("%s: %w", ManifestFile, err)
	}
	if m.Kind != Kind {
		return rep, fmt.Errorf("%s: kind %q, want %q", ManifestFile, m.Kind, Kind)
	}
	if m.SchemaVersion != SchemaVersion {
		return rep, fmt.Errorf("%s: unsupported schema version %d (this build reads %d)", ManifestFile, m.SchemaVersion, SchemaVersion)
	}
	rep.League, rep.Season, rep.Tag, rep.ContentDigest = m.League, m.Season, m.Tag, m.ContentDigest
	rep.SchemaVersion, rep.Files, rep.Sources = m.SchemaVersion, m.Files, m.Sources
	if err := validateSources(m.Sources); err != nil {
		return rep, fmt.Errorf("%s: %w", ManifestFile, err)
	}
	if err := scanSecrets(ManifestFile, manifestJSON); err != nil {
		return rep, err
	}
	rep.Bytes = int64(len(manifestJSON))

	contents := map[string][]byte{}
	for _, f := range m.Files {
		if f.Name != filepath.Base(f.Name) || f.Name == ManifestFile || f.Name == ChecksumsFile || strings.HasPrefix(f.Name, ".") {
			return rep, fmt.Errorf("%s: invalid file name %q", ManifestFile, f.Name)
		}
		b, err := readLimited(filepath.Join(dir, f.Name), maxBytes)
		if err != nil {
			return rep, err
		}
		if int64(len(b)) != f.Bytes {
			return rep, fmt.Errorf("%s: %d bytes, manifest records %d", f.Name, len(b), f.Bytes)
		}
		if got := sha256Hex(b); got != f.SHA256 {
			return rep, fmt.Errorf("%s: checksum mismatch (got %s, manifest records %s)", f.Name, got, f.SHA256)
		}
		if err := scanSecrets(f.Name, b); err != nil {
			return rep, err
		}
		contents[f.Name] = b
		rep.Bytes += int64(len(b))
	}
	if got := ContentDigest(m.Files); got != m.ContentDigest {
		return rep, fmt.Errorf("%s: content digest %s does not match the files (%s)", ManifestFile, m.ContentDigest, got)
	}
	if want := ReleaseTag(m.League, m.Season, m.ContentDigest); m.Tag != want {
		return rep, fmt.Errorf("%s: tag %q, want %q", ManifestFile, m.Tag, want)
	}

	sums, err := readLimited(filepath.Join(dir, ChecksumsFile), maxBytes)
	if err != nil {
		return rep, err
	}
	wantSums := checksumLines(append(append([]FileEntry(nil), m.Files...), FileEntry{Name: ManifestFile, SHA256: sha256Hex(manifestJSON)}))
	if string(sums) != wantSums {
		return rep, fmt.Errorf("%s does not match the manifest and data files", ChecksumsFile)
	}
	rep.Bytes += int64(len(sums))

	teamsJSON, ok := contents[TeamsFile]
	if !ok {
		return rep, fmt.Errorf("%s: %s is not listed", ManifestFile, TeamsFile)
	}
	var data TeamsData
	if err := decodeStrict(teamsJSON, &data); err != nil {
		return rep, fmt.Errorf("%s: %w", TeamsFile, err)
	}
	switch {
	case data.SchemaVersion != m.SchemaVersion:
		return rep, fmt.Errorf("%s: schema version %d, manifest %d", TeamsFile, data.SchemaVersion, m.SchemaVersion)
	case data.League != m.League || data.Season != m.Season:
		return rep, fmt.Errorf("%s: league/season %s/%s, manifest %s/%s", TeamsFile, data.League, data.Season, m.League, m.Season)
	case data.Competition.ID != m.League:
		return rep, fmt.Errorf("%s: competition %q, manifest league %q", TeamsFile, data.Competition.ID, m.League)
	case len(data.Teams) != m.Records.Teams:
		return rep, fmt.Errorf("%s: %d teams, manifest records %d", TeamsFile, len(data.Teams), m.Records.Teams)
	}
	if err := validateTeams(m.League, data.Teams); err != nil {
		return rep, fmt.Errorf("%s: %w", TeamsFile, err)
	}
	rep.Teams = len(data.Teams)
	return rep, nil
}

// readLimited reads a regular file, refusing one larger than maxBytes so a
// corrupt or hostile asset cannot exhaust memory on a small runner.
func readLimited(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path) // #nosec G304: catalog directory chosen by the operator
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: not a regular file", filepath.Base(path))
	}
	if st.Size() > maxBytes {
		return nil, fmt.Errorf("%s: %d bytes exceeds the %d-byte limit", filepath.Base(path), st.Size(), maxBytes)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > maxBytes {
		return nil, fmt.Errorf("%s: exceeds the %d-byte limit", filepath.Base(path), maxBytes)
	}
	return b, nil
}

// decodeStrict decodes one JSON value, rejecting unknown fields and
// trailing data.
func decodeStrict(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("trailing data after JSON value")
	}
	return nil
}
