// Package snapshotv1 builds, validates and restores the immutable,
// versioned, JSON-only snapshot artifact (issue #454 / SNAP-05).
//
// The artifact is a deterministic .tar.gz whose members are exactly the
// presentation-independent JSON contract files of schema/snapshot/v1
// (issue #450 / SNAP-01), plus manifest.json and — since issue #457 /
// SNAP-08 — the content-addressed prepared image variants a story image
// references (media/<sha256 prefix>.<ext>): never Markdown, front matter,
// HTML, RSS, Hugo page definitions or anything executable. The prepared
// variants travel with the state so a read-only publication consumer can
// render the pages exactly as the producer did, without re-fetching or
// re-deciding anything. The reusable archive primitives of internal/snapshot
// (deterministic tar headers, sorted members, fixed modTime, atomic
// finalization, post-write validation) are the pattern; this package is a
// separate implementation pinned to the contract whitelist so the legacy
// reader stays isolated during migration.
//
// Determinism and content identity: every document is canonically
// serialized (struct field order, sorted slices, encoding/json's sorted map
// keys), the manifest carries per-file size + SHA-256, and the logical
// content identity (snapshotcontract.GenerationID) is derived from the file
// list alone — the same dataset always yields the same generation ID,
// wherever and whenever it is built. Volatile operational facts (the build
// timestamp, the revision, the expiry) live in the manifest only, which is
// outside the identity hash: repackaging the same committed state
// reproduces byte-identical documents and the same identity, while real
// freshness, expiry, health, decay and policy changes change the documents
// and therefore the identity. Documents that describe the state (heartbeat,
// feed health) are stamped with the committed as-of, never the build time.
package snapshotv1

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotcontract"
)

// ManifestMember is the archive's self-describing header.
const ManifestMember = "manifest.json"

// dataMembers is the exact whitelist of JSON documents an artifact may hold,
// in canonical order. Anything else — any extension, any directory, any
// nested path — fails closed on both write and read.
var dataMembers = []string{
	"articles.json",
	"competitions.json",
	"entities.json",
	"feed-health.json",
	"heartbeat.json",
	"rankings.json",
	"sources.json",
	"stories.json",
	"teams.json",
}

var memberWhitelist = func() map[string]bool {
	m := map[string]bool{ManifestMember: true}
	for _, name := range dataMembers {
		m[name] = true
	}
	return m
}()

// mediaMemberRe is the whitelist of prepared image variant members
// (issue #457 / SNAP-08): content-addressed names only, the same shape the
// domain validates for site variant paths. Anything else under media/ — or
// any other directory — fails closed on both write and read.
var mediaMemberRe = regexp.MustCompile(`^media/[0-9a-f]{32}\.(jpg|png)$`)

// isMediaMember reports whether name is an allowed prepared-variant member.
func isMediaMember(name string) bool { return mediaMemberRe.MatchString(name) }

// allowedMember reports whether an archive member path is inside the
// whitelist.
func allowedMember(name string) bool {
	return memberWhitelist[name] || isMediaMember(name)
}

// Limits (archive-bomb protection). MaxArchiveBytes caps the total
// uncompressed size; MaxMemberBytes caps a single member; MaxMembers caps
// the member count. They are vars so tests can lower them.
var (
	MaxArchiveBytes int64 = 64 << 20
	MaxMemberBytes  int64 = 32 << 20
	MaxMembers      int   = 64
)

// Generation carries the committed-generation metadata the manifest
// records: the exact revision and as-of of the state the documents were
// projected from, plus freshness and policy compatibility fields.
type Generation struct {
	GeneratedAt            string            // RFC3339 UTC of this build
	DataAsOf               string            // RFC3339 UTC of the committed state
	LastSuccessfulIngestAt string            // RFC3339 UTC or "" (unknown)
	ExpiresAt              string            // RFC3339 UTC; must postdate GeneratedAt
	StateRevision          string            // the committed generation's revision
	Rules                  map[string]string // policy/revision compatibility markers
	EmptyReason            string            // why the state is empty (optional)
}

// State is the complete input of Build: the contract documents plus the
// generation metadata. Build serializes, checks, archives and validates.
type State struct {
	Generation   Generation
	Articles     snapshotcontract.Articles
	Stories      snapshotcontract.Stories
	Rankings     snapshotcontract.Rankings
	Competitions snapshotcontract.Competitions
	Teams        snapshotcontract.Teams
	Entities     snapshotcontract.Entities
	Sources      snapshotcontract.Sources
	FeedHealth   snapshotcontract.FeedHealthFile
	Heartbeat    snapshotcontract.Heartbeat
	// Media carries the prepared image variant bytes (issue #457 / SNAP-08),
	// keyed by their content-addressed archive path (media/<sha256 prefix>.
	// <ext>). Every path must appear in some story image's variants; every
	// variant of a local-delivery image must be present here.
	Media map[string][]byte
}

// ErrInvalid is returned by every validation failure; the wrapped message
// says which guard fired. Validation is fail-closed: an artifact that does
// not pass Validate is never restored or published.
var ErrInvalid = errors.New("invalid snapshot artifact")

// checkImageMedia enforces the story-image/media relationship at write time
// (issue #457 / SNAP-08): a local-delivery image carries prepared variants
// whose bytes are in the state, a remote or undelivered image carries none,
// and no media member is orphaned.
func checkImageMedia(st State, media map[string][]byte) error {
	referenced := map[string]bool{}
	for _, s := range st.Stories.Stories {
		img := s.Image
		if img == nil {
			continue
		}
		switch img.Delivery {
		case "local":
			if len(img.Variants) == 0 {
				return fmt.Errorf("%w: story %s image is local-delivery but carries no variants", ErrInvalid, s.ID)
			}
			for _, v := range img.Variants {
				if !isMediaMember(v.Path) {
					return fmt.Errorf("%w: story %s image variant %q is outside the content-addressed whitelist", ErrInvalid, s.ID, v.Path)
				}
				data, ok := media[v.Path]
				if !ok {
					return fmt.Errorf("%w: story %s image variant %q has no media bytes", ErrInvalid, s.ID, v.Path)
				}
				if int64(len(data)) != v.Bytes {
					return fmt.Errorf("%w: story %s image variant %q size mismatch (state %d, variant %d)", ErrInvalid, s.ID, v.Path, len(data), v.Bytes)
				}
				referenced[v.Path] = true
			}
		case "remote", "":
			if len(img.Variants) > 0 {
				return fmt.Errorf("%w: story %s image is not local-delivery but carries variants", ErrInvalid, s.ID)
			}
		default:
			return fmt.Errorf("%w: story %s image delivery %q is unknown", ErrInvalid, s.ID, img.Delivery)
		}
	}
	for name := range media {
		if !referenced[name] {
			return fmt.Errorf("%w: media member %q is referenced by no story image", ErrInvalid, name)
		}
	}
	return nil
}

// variantMIME maps a content-addressed variant path to its media type.
func variantMIME(path string) string {
	if strings.HasSuffix(path, ".jpg") {
		return "image/jpeg"
	}
	return "image/png"
}

// Build serializes the state into a deterministic .tar.gz at outPath,
// finalizing atomically (temporary file + rename). The archive is validated
// after writing, so a writer bug is caught before the artifact is treated
// as publishable. It returns the manifest actually written.
func Build(st State, outPath string) (snapshotcontract.Manifest, error) {
	docs, err := canonicalDocuments(st)
	if err != nil {
		return snapshotcontract.Manifest{}, err
	}

	files := make([]snapshotcontract.ManifestFile, 0, len(docs))
	var manifestBytes []byte
	for _, name := range dataMembers {
		data, ok := docs[name]
		if !ok {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: missing document %s", ErrInvalid, name)
		}
		size, sum := snapshotcontract.Checksum(data)
		files = append(files, snapshotcontract.ManifestFile{Path: name, Size: size, SHA256: sum})
	}

	// Prepared image variants (issue #457 / SNAP-08): content-addressed media
	// members, validated against the whitelist and the story images that
	// reference them.
	mediaNames := make([]string, 0, len(st.Media))
	for name := range st.Media {
		mediaNames = append(mediaNames, name)
	}
	sort.Strings(mediaNames)
	mediaFiles := make([]snapshotcontract.ManifestFile, 0, len(mediaNames))
	for _, name := range mediaNames {
		if !isMediaMember(name) {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: media member %q is outside the content-addressed whitelist", ErrInvalid, name)
		}
		data := st.Media[name]
		if len(data) == 0 {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: media member %q is empty", ErrInvalid, name)
		}
		if int64(len(data)) > MaxMemberBytes {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: media member %q exceeds the per-member limit", ErrInvalid, name)
		}
		size, sum := snapshotcontract.Checksum(data)
		mediaFiles = append(mediaFiles, snapshotcontract.ManifestFile{Path: name, Size: size, SHA256: sum})
	}
	files = append(files, mediaFiles...)
	if err := checkImageMedia(st, st.Media); err != nil {
		return snapshotcontract.Manifest{}, err
	}

	gen := st.Generation
	if gen.GeneratedAt == "" {
		gen.GeneratedAt = time.Now().UTC().Format(time.RFC3339)
	}
	manifest := snapshotcontract.Manifest{
		SchemaVersion:          snapshotcontract.SchemaVersion,
		GenerationID:           snapshotcontract.GenerationID(files),
		GeneratedAt:            gen.GeneratedAt,
		DataAsOf:               gen.DataAsOf,
		LastSuccessfulIngestAt: gen.LastSuccessfulIngestAt,
		ExpiresAt:              gen.ExpiresAt,
		StateRevision:          gen.StateRevision,
		Rules:                  gen.Rules,
		Counts:                 countsOf(st),
		EmptyReason:            gen.EmptyReason,
		Files:                  files,
	}
	manifestBytes, err = canonicalJSON(manifest)
	if err != nil {
		return snapshotcontract.Manifest{}, err
	}

	members := make([]member, 0, len(dataMembers)+len(mediaFiles)+1)
	for _, name := range dataMembers {
		members = append(members, member{path: name, data: docs[name]})
	}
	for _, f := range mediaFiles {
		members = append(members, member{path: f.Path, data: st.Media[f.Path]})
	}
	members = append(members, member{path: ManifestMember, data: manifestBytes})
	sortMembers(members)

	if _, err := validateMembers(members, manifest); err != nil {
		return snapshotcontract.Manifest{}, err
	}
	if err := writeArchive(outPath, members, manifest.GeneratedAt); err != nil {
		return snapshotcontract.Manifest{}, err
	}
	// Validate what was written, not what was intended.
	if _, err := Validate(outPath); err != nil {
		return snapshotcontract.Manifest{}, err
	}
	return manifest, nil
}

// canonicalDocuments serializes every contract document deterministically.
func canonicalDocuments(st State) (map[string][]byte, error) {
	docs := map[string][]byte{}
	enc := func(v any) ([]byte, error) { return canonicalJSON(v) }
	var err error
	if docs["articles.json"], err = enc(st.Articles); err != nil {
		return nil, fmt.Errorf("articles.json: %w", err)
	}
	if docs["stories.json"], err = enc(st.Stories); err != nil {
		return nil, fmt.Errorf("stories.json: %w", err)
	}
	if docs["rankings.json"], err = enc(st.Rankings); err != nil {
		return nil, fmt.Errorf("rankings.json: %w", err)
	}
	if docs["competitions.json"], err = enc(st.Competitions); err != nil {
		return nil, fmt.Errorf("competitions.json: %w", err)
	}
	if docs["teams.json"], err = enc(st.Teams); err != nil {
		return nil, fmt.Errorf("teams.json: %w", err)
	}
	if docs["entities.json"], err = enc(st.Entities); err != nil {
		return nil, fmt.Errorf("entities.json: %w", err)
	}
	if docs["sources.json"], err = enc(st.Sources); err != nil {
		return nil, fmt.Errorf("sources.json: %w", err)
	}
	if docs["feed-health.json"], err = enc(st.FeedHealth); err != nil {
		return nil, fmt.Errorf("feed-health.json: %w", err)
	}
	if docs["heartbeat.json"], err = enc(st.Heartbeat); err != nil {
		return nil, fmt.Errorf("heartbeat.json: %w", err)
	}
	return docs, nil
}

// canonicalJSON marshals v deterministically: encoding/json orders struct
// fields by declaration and map keys lexicographically; the output is
// appended with a trailing newline so files diff cleanly and checksums are
// stable across platforms.
func canonicalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(true)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// countsOf derives the manifest content counts. Counts are content facts,
// never volatile timing: they change only when the dataset changes.
func countsOf(st State) map[string]int {
	people, tags := 0, 0
	for _, p := range st.Entities.People {
		if p.Slug != "" {
			people++
		}
	}
	for _, t := range st.Entities.Tags {
		if t.Slug != "" {
			tags++
		}
	}
	return map[string]int{
		"articles":     len(st.Articles.Articles),
		"stories":      len(st.Stories.Stories),
		"rankings":     len(st.Rankings.Rankings),
		"competitions": len(st.Competitions.Competitions),
		"teams":        len(st.Teams.Teams),
		"people":       people,
		"tags":         tags,
		"sources":      len(st.Sources.Sources),
		"feedHealth":   len(st.FeedHealth.Sources),
	}
}

// Validate reads the artifact at archivePath and enforces every guard:
// whitelist membership, path traversal, duplicate members, symlinks,
// directories, size limits, JSON parseability, schema version, manifest
// checksums, generation-ID recomputation, content counts, unique IDs,
// reference integrity, date ordering, freshness and policy compatibility.
// It returns the manifest on success. Checksums are integrity evidence,
// never publisher authentication: the caller authenticates the artifact
// through its delivery channel, not through this function.
func Validate(archivePath string) (snapshotcontract.Manifest, error) {
	members, err := readArchive(archivePath)
	if err != nil {
		return snapshotcontract.Manifest{}, err
	}
	manifest, err := validateMembers(members, snapshotcontract.Manifest{})
	if err != nil {
		return snapshotcontract.Manifest{}, err
	}
	return manifest, nil
}

// member is one archive member (path + bytes).
type member struct {
	path string
	data []byte
}

func sortMembers(members []member) {
	sort.Slice(members, func(i, j int) bool { return members[i].path < members[j].path })
}

// writeArchive writes a deterministic tar.gz: members sorted, fixed ModTime
// (the generatedAt timestamp), zero uid/gid, empty user/group names, and an
// atomic temporary-file + rename finalization.
func writeArchive(outPath string, members []member, generatedAt string) error {
	modTime := tarModTime(generatedAt)
	dir := filepath.Dir(outPath)
	tmp, err := os.CreateTemp(dir, ".snapshotv1-*.tar.gz")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }() // no-op once renamed

	gz := gzip.NewWriter(tmp)
	tw := tar.NewWriter(gz)
	for _, m := range members {
		hdr := &tar.Header{
			Name:     m.path,
			Mode:     0o444,
			Size:     int64(len(m.data)),
			ModTime:  modTime,
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			_ = tmp.Close()
			return err
		}
		if _, err := tw.Write(m.data); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	if err := tw.Close(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := gz.Close(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, outPath)
}

func tarModTime(generatedAt string) time.Time {
	if t, err := time.Parse(time.RFC3339, generatedAt); err == nil {
		return t.UTC()
	}
	return time.Unix(0, 0).UTC()
}

// readArchive reads and structurally validates an artifact: whitelist,
// traversal, duplicates, symlinks, directories and size limits. It returns
// the members in archive order plus the parsed manifest.
func readArchive(archivePath string) ([]member, error) {
	f, err := os.Open(archivePath) // #nosec G304: operator-supplied artifact path
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("%w: gzip: %v", ErrInvalid, err)
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(gz)
	var members []member
	seen := map[string]bool{}
	var total int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: tar: %v", ErrInvalid, err)
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("%w: member %q is not a regular file (symlinks, directories and special files are refused)", ErrInvalid, hdr.Name)
		}
		name := path.Clean(hdr.Name)
		if name != hdr.Name || strings.HasPrefix(name, "/") || name == ".." || strings.Contains(name, "../") {
			return nil, fmt.Errorf("%w: unsafe member path %q", ErrInvalid, hdr.Name)
		}
		if !allowedMember(name) {
			return nil, fmt.Errorf("%w: member %q is outside the contract whitelist", ErrInvalid, name)
		}
		if seen[name] {
			return nil, fmt.Errorf("%w: duplicate member %q", ErrInvalid, name)
		}
		seen[name] = true
		if hdr.Size > MaxMemberBytes {
			return nil, fmt.Errorf("%w: member %q exceeds the per-member limit", ErrInvalid, name)
		}
		total += hdr.Size
		if total > MaxArchiveBytes {
			return nil, fmt.Errorf("%w: archive exceeds the total uncompressed limit", ErrInvalid)
		}
		if len(members) >= MaxMembers {
			return nil, fmt.Errorf("%w: archive exceeds the member limit", ErrInvalid)
		}
		data, err := io.ReadAll(io.LimitReader(tr, hdr.Size+1))
		if err != nil {
			return nil, fmt.Errorf("%w: read %q: %v", ErrInvalid, name, err)
		}
		if int64(len(data)) != hdr.Size {
			return nil, fmt.Errorf("%w: member %q is truncated", ErrInvalid, name)
		}
		members = append(members, member{path: name, data: data})
	}
	if len(members) == 0 {
		return nil, fmt.Errorf("%w: archive is empty", ErrInvalid)
	}
	return members, nil
}

// validateMembers enforces the semantic guards over already-read members:
// whitelist completeness, manifest checksums, generation ID, counts, unique
// IDs, reference integrity, dates and freshness. The manifest argument is
// only used by Build (empty there; members carry their own manifest).
func validateMembers(members []member, _ snapshotcontract.Manifest) (snapshotcontract.Manifest, error) {
	byName := map[string][]byte{}
	for _, m := range members {
		byName[m.path] = m.data
	}
	for _, name := range []string{ManifestMember} {
		if _, ok := byName[name]; !ok {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: archive is missing %s", ErrInvalid, name)
		}
	}
	for _, name := range dataMembers {
		if _, ok := byName[name]; !ok {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: archive is missing %s", ErrInvalid, name)
		}
	}

	var manifest snapshotcontract.Manifest
	if err := json.Unmarshal(byName[ManifestMember], &manifest); err != nil {
		return snapshotcontract.Manifest{}, fmt.Errorf("%w: manifest.json: %v", ErrInvalid, err)
	}
	if manifest.SchemaVersion != snapshotcontract.SchemaVersion {
		return snapshotcontract.Manifest{}, fmt.Errorf("%w: schemaVersion %q; this reader pins %q", ErrInvalid, manifest.SchemaVersion, snapshotcontract.SchemaVersion)
	}
	if manifest.GenerationID == "" {
		return snapshotcontract.Manifest{}, fmt.Errorf("%w: manifest has no generationId", ErrInvalid)
	}
	if len(manifest.Files) < len(dataMembers) {
		return snapshotcontract.Manifest{}, fmt.Errorf("%w: manifest lists %d files; the contract has at least %d", ErrInvalid, len(manifest.Files), len(dataMembers))
	}

	// Checksums + size against the exact member bytes.
	listed := map[string]snapshotcontract.ManifestFile{}
	for _, f := range manifest.Files {
		if !allowedMember(f.Path) || f.Path == ManifestMember {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: manifest file %q is outside the whitelist", ErrInvalid, f.Path)
		}
		if listed[f.Path] != (snapshotcontract.ManifestFile{}) {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: duplicate manifest entry %q", ErrInvalid, f.Path)
		}
		listed[f.Path] = f
		data, ok := byName[f.Path]
		if !ok {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: manifest file %q is missing from the archive", ErrInvalid, f.Path)
		}
		size, sum := snapshotcontract.Checksum(data)
		if size != f.Size || sum != f.SHA256 {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: %s checksum mismatch (manifest %s/%d, actual %s/%d)", ErrInvalid, f.Path, f.SHA256, f.Size, sum, size)
		}
	}
	// Every contract document and every media member in the archive must be
	// listed, and nothing else: the manifest is the complete member index.
	for _, name := range dataMembers {
		if _, ok := listed[name]; !ok {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: manifest has no entry for %s", ErrInvalid, name)
		}
	}
	for name := range byName {
		if name == ManifestMember {
			continue
		}
		if _, ok := listed[name]; !ok {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: member %q is not listed in the manifest", ErrInvalid, name)
		}
	}
	// The logical content identity must recompute from the file list.
	if got := snapshotcontract.GenerationID(manifest.Files); got != manifest.GenerationID {
		return snapshotcontract.Manifest{}, fmt.Errorf("%w: generationId %s does not recompute from the file list (%s)", ErrInvalid, manifest.GenerationID, got)
	}

	// Demo-marker scan (mirrors the workflow grep and the rendered-site
	// gate): a production artifact never carries fixture or demo content.
	// The gate moved here from the legacy workspace archive when SNAP-10
	// removed it (issue #459), so the fail-fast survives the cutover.
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if name == ManifestMember || isMediaMember(name) {
			continue
		}
		text := string(byName[name])
		for _, marker := range domain.DemoMarkers {
			if strings.Contains(text, marker) {
				return snapshotcontract.Manifest{}, fmt.Errorf("%w: member %s contains demo marker %q", ErrInvalid, name, marker)
			}
		}
	}

	// Parse every document and run the content guards.
	var articles snapshotcontract.Articles
	var stories snapshotcontract.Stories
	var rankings snapshotcontract.Rankings
	var competitions snapshotcontract.Competitions
	var teams snapshotcontract.Teams
	var entities snapshotcontract.Entities
	var sources snapshotcontract.Sources
	var feedHealth snapshotcontract.FeedHealthFile
	var heartbeat snapshotcontract.Heartbeat
	parse := func(name string, v any) error {
		if err := json.Unmarshal(byName[name], v); err != nil {
			return fmt.Errorf("%w: %s: %v", ErrInvalid, name, err)
		}
		if !json.Valid(byName[name]) {
			return fmt.Errorf("%w: %s is not valid JSON", ErrInvalid, name)
		}
		return checkStrings(name, byName[name])
	}
	if err := parse("articles.json", &articles); err != nil {
		return snapshotcontract.Manifest{}, err
	}
	if err := parse("stories.json", &stories); err != nil {
		return snapshotcontract.Manifest{}, err
	}
	if err := parse("rankings.json", &rankings); err != nil {
		return snapshotcontract.Manifest{}, err
	}
	if err := parse("competitions.json", &competitions); err != nil {
		return snapshotcontract.Manifest{}, err
	}
	if err := parse("teams.json", &teams); err != nil {
		return snapshotcontract.Manifest{}, err
	}
	if err := parse("entities.json", &entities); err != nil {
		return snapshotcontract.Manifest{}, err
	}
	if err := parse("sources.json", &sources); err != nil {
		return snapshotcontract.Manifest{}, err
	}
	if err := parse("feed-health.json", &feedHealth); err != nil {
		return snapshotcontract.Manifest{}, err
	}
	if err := parse("heartbeat.json", &heartbeat); err != nil {
		return snapshotcontract.Manifest{}, err
	}

	// Content counts must match the documents.
	want := map[string]int{
		"articles":     len(articles.Articles),
		"stories":      len(stories.Stories),
		"rankings":     len(rankings.Rankings),
		"competitions": len(competitions.Competitions),
		"teams":        len(teams.Teams),
		"people":       len(entities.People),
		"tags":         len(entities.Tags),
		"sources":      len(sources.Sources),
		"feedHealth":   len(feedHealth.Sources),
	}
	for key, n := range want {
		if manifest.Counts[key] != n {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: count %s: manifest %d, content %d", ErrInvalid, key, manifest.Counts[key], n)
		}
	}

	// Unique identities.
	unique := func(label string, ids ...string) error {
		seen := map[string]bool{}
		for _, id := range ids {
			if id == "" {
				return fmt.Errorf("%w: %s contains an empty id", ErrInvalid, label)
			}
			if seen[id] {
				return fmt.Errorf("%w: duplicate %s id %q", ErrInvalid, label, id)
			}
			seen[id] = true
		}
		return nil
	}
	articleIDs := make([]string, 0, len(articles.Articles))
	for _, a := range articles.Articles {
		articleIDs = append(articleIDs, a.ID)
	}
	if err := unique("articles", articleIDs...); err != nil {
		return snapshotcontract.Manifest{}, err
	}
	storyIDs := make([]string, 0, len(stories.Stories))
	for _, s := range stories.Stories {
		storyIDs = append(storyIDs, s.ID)
	}
	if err := unique("stories", storyIDs...); err != nil {
		return snapshotcontract.Manifest{}, err
	}
	teamIDs := make([]string, 0, len(teams.Teams))
	for _, t := range teams.Teams {
		teamIDs = append(teamIDs, t.Slug)
	}
	if err := unique("teams", teamIDs...); err != nil {
		return snapshotcontract.Manifest{}, err
	}
	personIDs := make([]string, 0, len(entities.People))
	for _, p := range entities.People {
		personIDs = append(personIDs, p.Slug)
	}
	if err := unique("people", personIDs...); err != nil {
		return snapshotcontract.Manifest{}, err
	}
	tagIDs := make([]string, 0, len(entities.Tags))
	for _, t := range entities.Tags {
		tagIDs = append(tagIDs, t.Slug)
	}
	if err := unique("tags", tagIDs...); err != nil {
		return snapshotcontract.Manifest{}, err
	}
	sourceIDs := make([]string, 0, len(sources.Sources))
	for _, s := range sources.Sources {
		sourceIDs = append(sourceIDs, s.ID)
	}
	if err := unique("sources", sourceIDs...); err != nil {
		return snapshotcontract.Manifest{}, err
	}
	// Logo references carry the same bounded checks as any other image the
	// pipeline stores: absolute https URL, DNS host, bounded dimensions.
	for _, s := range sources.Sources {
		if s.Logo == nil {
			continue
		}
		width, height := "", ""
		if s.Logo.Width > 0 {
			width = strconv.Itoa(s.Logo.Width)
		}
		if s.Logo.Height > 0 {
			height = strconv.Itoa(s.Logo.Height)
		}
		if _, reject := domain.CheckLogoCandidate(domain.LogoCandidate{
			URL: s.Logo.URL, Provenance: domain.LogoFromRSSImage, Width: width, Height: height,
		}, ""); reject != "" {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: source %s logo: %s", ErrInvalid, s.ID, reject)
		}
	}
	competitionIDs := make([]string, 0, len(competitions.Competitions))
	for _, c := range competitions.Competitions {
		competitionIDs = append(competitionIDs, c.ID)
	}
	if err := unique("competitions", competitionIDs...); err != nil {
		return snapshotcontract.Manifest{}, err
	}

	// Reference integrity: every cross-reference resolves.
	articleSet := setOf(articleIDs)
	storySet := setOf(storyIDs)
	teamSet := setOf(teamIDs)
	entitySet := setOf(append(append([]string{}, personIDs...), tagIDs...))
	competitionSet := setOf(competitionIDs)
	sourceSet := setOf(sourceIDs)
	for _, s := range stories.Stories {
		for _, id := range s.ArticleIDs {
			if !articleSet[id] {
				return snapshotcontract.Manifest{}, fmt.Errorf("%w: story %s references missing article %s", ErrInvalid, s.ID, id)
			}
		}
		for _, id := range s.TeamIDs {
			if !teamSet[id] {
				return snapshotcontract.Manifest{}, fmt.Errorf("%w: story %s references missing team %s", ErrInvalid, s.ID, id)
			}
		}
		for _, id := range s.EntityIDs {
			if !entitySet[id] {
				return snapshotcontract.Manifest{}, fmt.Errorf("%w: story %s references missing entity %s", ErrInvalid, s.ID, id)
			}
		}
		if s.CompetitionID != "" && !competitionSet[s.CompetitionID] {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: story %s references missing competition %s", ErrInvalid, s.ID, s.CompetitionID)
		}
	}
	for _, r := range rankings.Rankings {
		if !storySet[r.StoryID] {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: ranking references missing story %s", ErrInvalid, r.StoryID)
		}
	}
	for _, a := range articles.Articles {
		if !sourceSet[a.SourceID] {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: article %s references missing source %s", ErrInvalid, a.ID, a.SourceID)
		}
	}

	// Story images and their prepared media (issue #457 / SNAP-08): the
	// manifest already pins every member's bytes; here the reference shape is
	// enforced and orphaned media is refused.
	referencedMedia := map[string]bool{}
	for _, s := range stories.Stories {
		img := s.Image
		if img == nil {
			continue
		}
		if img.Delivery != "local" {
			if len(img.Variants) > 0 {
				return snapshotcontract.Manifest{}, fmt.Errorf("%w: story %s image is not local-delivery but carries variants", ErrInvalid, s.ID)
			}
			continue
		}
		for _, v := range img.Variants {
			if !isMediaMember(v.Path) {
				return snapshotcontract.Manifest{}, fmt.Errorf("%w: story %s image variant %q is outside the content-addressed whitelist", ErrInvalid, s.ID, v.Path)
			}
			if v.MIMEType != variantMIME(v.Path) {
				return snapshotcontract.Manifest{}, fmt.Errorf("%w: story %s image variant %q declares media type %q", ErrInvalid, s.ID, v.Path, v.MIMEType)
			}
			data, ok := byName[v.Path]
			if !ok {
				return snapshotcontract.Manifest{}, fmt.Errorf("%w: story %s image variant %q is missing from the archive", ErrInvalid, s.ID, v.Path)
			}
			if int64(len(data)) != v.Bytes {
				return snapshotcontract.Manifest{}, fmt.Errorf("%w: story %s image variant %q size mismatch (archive %d, variant %d)", ErrInvalid, s.ID, v.Path, len(data), v.Bytes)
			}
			referencedMedia[v.Path] = true
		}
	}
	for name := range byName {
		if isMediaMember(name) && !referencedMedia[name] {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: media member %q is referenced by no story image", ErrInvalid, name)
		}
	}
	for _, h := range feedHealth.Sources {
		if !sourceSet[h.SourceID] {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: feed-health references missing source %s", ErrInvalid, h.SourceID)
		}
		if !snapshotcontract.ValidFeedStatus(h.Status) {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: feed-health source %s has status %q; the schema allows %v", ErrInvalid, h.SourceID, h.Status, snapshotcontract.FeedStatuses)
		}
	}

	// Date ordering and freshness.
	generatedAt, err := parseRFC3339("generatedAt", manifest.GeneratedAt)
	if err != nil {
		return snapshotcontract.Manifest{}, err
	}
	dataAsOf, err := parseRFC3339("dataAsOf", manifest.DataAsOf)
	if err != nil {
		return snapshotcontract.Manifest{}, err
	}
	expiresAt, err := parseRFC3339("expiresAt", manifest.ExpiresAt)
	if err != nil {
		return snapshotcontract.Manifest{}, err
	}
	if manifest.LastSuccessfulIngestAt != "" {
		if _, err := parseRFC3339("lastSuccessfulIngestAt", manifest.LastSuccessfulIngestAt); err != nil {
			return snapshotcontract.Manifest{}, err
		}
	}
	if dataAsOf.After(generatedAt) {
		return snapshotcontract.Manifest{}, fmt.Errorf("%w: dataAsOf postdates generatedAt", ErrInvalid)
	}
	if !expiresAt.After(generatedAt) {
		return snapshotcontract.Manifest{}, fmt.Errorf("%w: expiresAt does not postdate generatedAt (a stale artifact is never publishable)", ErrInvalid)
	}
	for _, s := range stories.Stories {
		first, err := parseRFC3339("firstPublishedAt", s.FirstPublishedAt)
		if err != nil {
			return snapshotcontract.Manifest{}, err
		}
		last, err := parseRFC3339("lastPublishedAt", s.LastPublishedAt)
		if err != nil {
			return snapshotcontract.Manifest{}, err
		}
		if first.After(last) {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: story %s firstPublishedAt postdates lastPublishedAt", ErrInvalid, s.ID)
		}
		if last.After(generatedAt) {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: story %s published after the snapshot was generated", ErrInvalid, s.ID)
		}
	}
	for _, a := range articles.Articles {
		pub, err := parseRFC3339("publishedAt", a.PublishedAt)
		if err != nil {
			return snapshotcontract.Manifest{}, err
		}
		if pub.After(generatedAt) {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: article %s published after the snapshot was generated", ErrInvalid, a.ID)
		}
	}
	if rankings.DataAsOf != manifest.DataAsOf {
		return snapshotcontract.Manifest{}, fmt.Errorf("%w: rankings dataAsOf %q disagrees with the manifest %q", ErrInvalid, rankings.DataAsOf, manifest.DataAsOf)
	}
	// Ranks are 1..n with no gaps or duplicates.
	rankSeen := map[int]bool{}
	for _, r := range rankings.Rankings {
		if r.Rank < 1 || r.Rank > len(rankings.Rankings) || rankSeen[r.Rank] {
			return snapshotcontract.Manifest{}, fmt.Errorf("%w: ranking rank %d out of range", ErrInvalid, r.Rank)
		}
		rankSeen[r.Rank] = true
	}

	return manifest, nil
}

// checkStrings refuses malicious strings: invalid UTF-8 and raw C0 control
// characters (other than tab/newline/carriage-return, which JSON documents
// may use between tokens). JSON string values may never contain raw C0
// controls; the parser rejects escaped ones semantically.
func checkStrings(name string, data []byte) error {
	if !utf8.Valid(data) {
		return fmt.Errorf("%w: %s is not valid UTF-8", ErrInvalid, name)
	}
	for _, b := range data {
		if b < 0x20 && b != '\t' && b != '\n' && b != '\r' {
			return fmt.Errorf("%w: %s contains a raw control character", ErrInvalid, name)
		}
	}
	return nil
}

func parseRFC3339(label, value string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: %s %q is not RFC3339", ErrInvalid, label, value)
	}
	return t.UTC(), nil
}

func setOf(ids []string) map[string]bool {
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}

// Restore validates the artifact and extracts its JSON members into dir.
// No database, no credentials, no network: compatible artifacts are read
// fully offline (AC-3).
func Restore(archivePath, dir string) (snapshotcontract.Manifest, error) {
	manifest, err := Validate(archivePath)
	if err != nil {
		return snapshotcontract.Manifest{}, err
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return snapshotcontract.Manifest{}, err
	}
	members, err := readArchive(archivePath)
	if err != nil {
		return snapshotcontract.Manifest{}, err
	}
	for _, m := range members {
		target := filepath.Join(dir, m.path) // names are whitelist-clean; media lives under media/
		if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
			return snapshotcontract.Manifest{}, fmt.Errorf("mkdir %s: %w", filepath.Dir(target), err)
		}
		// The restored documents are operator-owned inputs for downstream
		// tooling; owner-only permissions keep gosec G306 happy without
		// exposing world-readable copies of the committed state.
		if err := os.WriteFile(target, m.data, 0o600); err != nil {
			return snapshotcontract.Manifest{}, fmt.Errorf("write %s: %w", m.path, err)
		}
	}
	return manifest, nil
}

// ReadState validates the artifact and returns its documents, media and
// generation metadata as a State, so a read-only consumer can re-project the
// site without touching storage or credentials (issue #457 / SNAP-08).
func ReadState(archivePath string) (State, error) {
	members, err := readArchive(archivePath)
	if err != nil {
		return State{}, err
	}
	if _, err := validateMembers(members, snapshotcontract.Manifest{}); err != nil {
		return State{}, err
	}
	st := State{Media: map[string][]byte{}}
	byName := map[string][]byte{}
	for _, m := range members {
		if isMediaMember(m.path) {
			st.Media[m.path] = m.data
			continue
		}
		byName[m.path] = m.data
	}
	var rawManifest snapshotcontract.Manifest
	if err := json.Unmarshal(byName[ManifestMember], &rawManifest); err != nil {
		return State{}, fmt.Errorf("%w: manifest.json: %v", ErrInvalid, err)
	}
	st.Generation = Generation{
		GeneratedAt:            rawManifest.GeneratedAt,
		DataAsOf:               rawManifest.DataAsOf,
		LastSuccessfulIngestAt: rawManifest.LastSuccessfulIngestAt,
		ExpiresAt:              rawManifest.ExpiresAt,
		StateRevision:          rawManifest.StateRevision,
		Rules:                  rawManifest.Rules,
		EmptyReason:            rawManifest.EmptyReason,
	}
	parse := func(name string, v any) error {
		if err := json.Unmarshal(byName[name], v); err != nil {
			return fmt.Errorf("%w: %s: %v", ErrInvalid, name, err)
		}
		return nil
	}
	if err := parse("articles.json", &st.Articles); err != nil {
		return State{}, err
	}
	if err := parse("stories.json", &st.Stories); err != nil {
		return State{}, err
	}
	if err := parse("rankings.json", &st.Rankings); err != nil {
		return State{}, err
	}
	if err := parse("competitions.json", &st.Competitions); err != nil {
		return State{}, err
	}
	if err := parse("teams.json", &st.Teams); err != nil {
		return State{}, err
	}
	if err := parse("entities.json", &st.Entities); err != nil {
		return State{}, err
	}
	if err := parse("sources.json", &st.Sources); err != nil {
		return State{}, err
	}
	if err := parse("feed-health.json", &st.FeedHealth); err != nil {
		return State{}, err
	}
	if err := parse("heartbeat.json", &st.Heartbeat); err != nil {
		return State{}, err
	}
	return st, nil
}

// Inspect returns the manifest without extracting anything.
func Inspect(archivePath string) (snapshotcontract.Manifest, error) {
	return Validate(archivePath)
}
