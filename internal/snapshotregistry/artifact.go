package snapshotregistry

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotcontract"
)

// Media types. The artifact layer is a plain tar.gz of JSON documents (the
// SNAP-05 whitelist); the manifest is a standard OCI image manifest so GHCR
// stores it with first-class support (annotations, digest pulls).
const (
	ManifestMediaType = "application/vnd.oci.image.manifest.v1+json"
	ConfigMediaType   = "application/vnd.oci.image.config.v1+json"
	LayerMediaType    = "application/vnd.huddlescope.snapshot.v1.tar+gzip"

	// AnnotationPrefix namespaces the trusted producer metadata. Consumers
	// treat these annotations as the publication record: ordering, expiry
	// and schema identity come from here and from the immutable digest,
	// never from a mutable tag.
	AnnotationPrefix = "com.huddlescope.snapshot."

	AnnGenerationID  = AnnotationPrefix + "generation-id"
	AnnStateRevision = AnnotationPrefix + "state-revision"
	AnnGeneratedAt   = AnnotationPrefix + "generated-at"
	AnnDataAsOf      = AnnotationPrefix + "data-as-of"
	AnnExpiresAt     = AnnotationPrefix + "expires-at"
	AnnSchemaVersion = AnnotationPrefix + "schema-version"
	AnnArchiveSHA256 = AnnotationPrefix + "archive-sha256"
	AnnArchiveSize   = AnnotationPrefix + "archive-size"
	AnnEmptyReason   = AnnotationPrefix + "empty-reason"
	AnnProducerHost  = AnnotationPrefix + "producer-host"

	// OCI standard annotations. `created` carries the committed generation
	// time (not the wall-clock push time) so republishing the same committed
	// state reproduces byte-identical manifest bytes — and therefore the
	// same digest — on any host.
	AnnOCIcreated     = "org.opencontainers.image.created"
	AnnOCISource      = "org.opencontainers.image.source"
	AnnOCIDescription = "org.opencontainers.image.description"
	AnnOCILicenses    = "org.opencontainers.image.licenses"
)

// DefaultRepo is the proposed dedicated package (issue #455). Package naming
// follows GHCR rules: lowercase namespace/name, derived from the image
// reference ghcr.io/huddlescope/site-snapshot.
const DefaultRepo = "ghcr.io/huddlescope/site-snapshot"

// DefaultSourceURL is the provenance annotation for the package.
const DefaultSourceURL = "https://github.com/HuddleScope/huddlescope.github.io"

// Producer is the trusted publication record of one artifact: the logical
// content identity (generation ID), the committed state revision, the
// committed timestamps and the exact archive checksum/size.
type Producer struct {
	GenerationID  string
	StateRevision string
	GeneratedAt   time.Time
	DataAsOf      time.Time
	ExpiresAt     time.Time
	SchemaVersion string
	ArchiveSHA256 string
	ArchiveSize   int64
	EmptyReason   string
	ProducerHost  string
	SourceURL     string
}

// ProducerFromManifest derives the publication record from a SNAP-05
// artifact manifest, pinning the schema identity and the exact archive
// checksum. It fails closed on a manifest that cannot express a valid,
// eligible generation.
func ProducerFromManifest(m snapshotcontract.Manifest, archiveSHA256 string, archiveSize int64) (Producer, error) {
	p := Producer{
		GenerationID:  strings.TrimSpace(m.GenerationID),
		StateRevision: strings.TrimSpace(m.StateRevision),
		SchemaVersion: strings.TrimSpace(m.SchemaVersion),
		ArchiveSHA256: strings.ToLower(strings.TrimSpace(archiveSHA256)),
		ArchiveSize:   archiveSize,
		EmptyReason:   m.EmptyReason,
		SourceURL:     DefaultSourceURL,
	}
	if p.SchemaVersion != snapshotcontract.SchemaVersion {
		return p, fmt.Errorf("snapshotregistry: artifact schema %q is not the pinned contract version %q", m.SchemaVersion, snapshotcontract.SchemaVersion)
	}
	if p.GenerationID == "" {
		return p, fmt.Errorf("snapshotregistry: artifact manifest has no generation id")
	}
	var err error
	if p.GeneratedAt, err = parseTimestamp("generatedAt", m.GeneratedAt); err != nil {
		return p, err
	}
	if p.DataAsOf, err = parseTimestamp("dataAsOf", m.DataAsOf); err != nil {
		return p, err
	}
	if p.ExpiresAt, err = parseTimestamp("expiresAt", m.ExpiresAt); err != nil {
		return p, err
	}
	if p.DataAsOf.After(p.GeneratedAt) {
		return p, fmt.Errorf("snapshotregistry: dataAsOf %s postdates generatedAt %s", m.DataAsOf, m.GeneratedAt)
	}
	if !p.ExpiresAt.After(p.GeneratedAt) {
		return p, fmt.Errorf("snapshotregistry: expiresAt %s does not postdate generatedAt %s", m.ExpiresAt, m.GeneratedAt)
	}
	if p.ArchiveSize <= 0 {
		return p, fmt.Errorf("snapshotregistry: archive size %d is not positive", archiveSize)
	}
	if len(p.ArchiveSHA256) != 64 {
		return p, fmt.Errorf("snapshotregistry: archive sha256 %q is not a 64-char hex digest", p.ArchiveSHA256)
	}
	return p, nil
}

func parseTimestamp(field, value string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("snapshotregistry: manifest %s %q is not RFC3339: %w", field, value, err)
	}
	return t.UTC(), nil
}

// OrderKey compares two generations: the committed data time first, then
// the generation time, then the content identity as the final tie-break.
// This is the ordering consumers resolve by — never a tag, never push time.
func (p Producer) OrderKey() [3]string {
	return [3]string{
		p.DataAsOf.UTC().Format(time.RFC3339Nano),
		p.GeneratedAt.UTC().Format(time.RFC3339Nano),
		p.GenerationID,
	}
}

// Compare orders two producers by their order keys (-1, 0, +1).
func (p Producer) Compare(other Producer) int {
	a, b := p.OrderKey(), other.OrderKey()
	for i := range a {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	return 0
}

// Eligible reports whether the generation may be selected for normal
// publication now: pinned schema, a content identity, a coherent date
// ordering, and a hard expiry still in the future. An expired artifact is
// never publishable, whatever its tag says.
func (p Producer) Eligible(now time.Time) bool {
	if p.SchemaVersion != snapshotcontract.SchemaVersion || p.GenerationID == "" {
		return false
	}
	if p.DataAsOf.After(p.GeneratedAt) || !p.ExpiresAt.After(now) {
		return false
	}
	return true
}

// ociDescriptor is one OCI content descriptor (config or layer).
type ociDescriptor struct {
	MediaType   string            `json:"mediaType"`
	Digest      string            `json:"digest"`
	Size        int64             `json:"size"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

// ociManifest is the OCI image manifest v1 stored in GHCR.
type ociManifest struct {
	SchemaVersion int               `json:"schemaVersion"`
	MediaType     string            `json:"mediaType,omitempty"`
	Config        ociDescriptor     `json:"config"`
	Layers        []ociDescriptor   `json:"layers"`
	Annotations   map[string]string `json:"annotations,omitempty"`
}

// emptyConfigDigest is the digest of the fixed empty config blob (`{}`),
// computed once so manifest bytes are deterministic across hosts.
var emptyConfigDigest = func() string {
	sum := sha256.Sum256([]byte("{}"))
	return "sha256:" + hex.EncodeToString(sum[:])
}()

// Annotations renders the trusted producer metadata as OCI annotations.
// The map is deterministic (Go sorts map keys when marshalling JSON), so
// the same producer always yields the same manifest bytes.
func (p Producer) Annotations() map[string]string {
	return map[string]string{
		AnnGenerationID:   p.GenerationID,
		AnnStateRevision:  p.StateRevision,
		AnnGeneratedAt:    p.GeneratedAt.UTC().Format(time.RFC3339),
		AnnDataAsOf:       p.DataAsOf.UTC().Format(time.RFC3339),
		AnnExpiresAt:      p.ExpiresAt.UTC().Format(time.RFC3339),
		AnnSchemaVersion:  p.SchemaVersion,
		AnnArchiveSHA256:  p.ArchiveSHA256,
		AnnArchiveSize:    fmt.Sprintf("%d", p.ArchiveSize),
		AnnEmptyReason:    p.EmptyReason,
		AnnProducerHost:   p.ProducerHost,
		AnnOCIcreated:     p.GeneratedAt.UTC().Format(time.RFC3339),
		AnnOCISource:      p.SourceURL,
		AnnOCIDescription: "HuddleScope JSON-only v1 snapshot artifact (schema/snapshot/v1). Public data only; no news data is committed to Git.",
		AnnOCILicenses:    "MIT",
	}
}

// BuildManifest renders the deterministic OCI manifest for the artifact.
// Volatile facts (wall-clock push time) are deliberately absent: republishing
// the same committed state reproduces byte-identical manifests — and
// therefore the same digest — on any host.
func BuildManifest(p Producer, layerDigest string) ([]byte, error) {
	if p.ArchiveSHA256 == "" || layerDigest == "" {
		return nil, fmt.Errorf("snapshotregistry: manifest needs an archive checksum and a layer digest")
	}
	m := ociManifest{
		SchemaVersion: 2,
		MediaType:     ManifestMediaType,
		Config: ociDescriptor{
			MediaType: ConfigMediaType,
			Digest:    emptyConfigDigest,
			Size:      2, // "{}"
		},
		Layers: []ociDescriptor{{
			MediaType:   LayerMediaType,
			Digest:      layerDigest,
			Size:        p.ArchiveSize,
			Annotations: map[string]string{AnnArchiveSHA256: p.ArchiveSHA256},
		}},
		Annotations: p.Annotations(),
	}
	out, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("snapshotregistry: marshal manifest: %w", err)
	}
	return out, nil
}

// ParseManifest extracts the producer record and the layer descriptor from
// stored manifest bytes, failing closed on anything that is not a well-formed
// HuddleScope snapshot manifest.
func ParseManifest(data []byte) (Producer, ociDescriptor, error) {
	var m ociManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return Producer{}, ociDescriptor{}, fmt.Errorf("snapshotregistry: parse manifest: %w", err)
	}
	if m.SchemaVersion != 2 || len(m.Layers) != 1 {
		return Producer{}, ociDescriptor{}, fmt.Errorf("snapshotregistry: manifest schemaVersion=%d layers=%d is not a single-layer OCI manifest", m.SchemaVersion, len(m.Layers))
	}
	layer := m.Layers[0]
	if layer.MediaType != LayerMediaType {
		return Producer{}, ociDescriptor{}, fmt.Errorf("snapshotregistry: layer media type %q is not the snapshot layer type", layer.MediaType)
	}
	ann := m.Annotations
	p := Producer{
		GenerationID:  ann[AnnGenerationID],
		StateRevision: ann[AnnStateRevision],
		SchemaVersion: ann[AnnSchemaVersion],
		ArchiveSHA256: ann[AnnArchiveSHA256],
		EmptyReason:   ann[AnnEmptyReason],
		ProducerHost:  ann[AnnProducerHost],
		SourceURL:     ann[AnnOCISource],
	}
	var err error
	if p.GeneratedAt, err = parseTimestamp("generated-at", ann[AnnGeneratedAt]); err != nil {
		return Producer{}, ociDescriptor{}, err
	}
	if p.DataAsOf, err = parseTimestamp("data-as-of", ann[AnnDataAsOf]); err != nil {
		return Producer{}, ociDescriptor{}, err
	}
	if p.ExpiresAt, err = parseTimestamp("expires-at", ann[AnnExpiresAt]); err != nil {
		return Producer{}, ociDescriptor{}, err
	}
	if p.ArchiveSize, err = parseInt64("archive-size", ann[AnnArchiveSize]); err != nil {
		return Producer{}, ociDescriptor{}, err
	}
	if p.GenerationID == "" || p.ArchiveSHA256 == "" {
		return Producer{}, ociDescriptor{}, fmt.Errorf("snapshotregistry: manifest lacks generation id or archive checksum")
	}
	return p, layer, nil
}

func parseInt64(field, value string) (int64, error) {
	var n int64
	if _, err := fmt.Sscanf(value, "%d", &n); err != nil || n <= 0 {
		return 0, fmt.Errorf("snapshotregistry: manifest %s %q is not a positive integer", field, value)
	}
	return n, nil
}

// ManifestDigest is the physical identity of manifest bytes: their SHA-256,
// exactly as the registry reports it in Docker-Content-Digest.
func ManifestDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

var tagSanitizer = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// GenerationTag is the immutable per-generation tag: g-<first 16 hex chars
// of the generation id>. Tags are convenience pointers only; resolution
// never trusts them as the ordering or commit guarantee.
func GenerationTag(producer Producer) string {
	id := tagSanitizer.ReplaceAllString(producer.GenerationID, "-")
	if len(id) > 24 {
		id = id[:24]
	}
	return "g-" + id
}

// RevisionTag is the immutable per-revision tag (r-<revision>), used when
// the state revision is a usable tag string.
func RevisionTag(producer Producer) string {
	rev := tagSanitizer.ReplaceAllString(producer.StateRevision, "-")
	if rev == "" || rev == "-" || rev == "unknown" {
		return ""
	}
	if len(rev) > 24 {
		rev = rev[:24]
	}
	return "r-" + rev
}

// SortedTags orders tags deterministically for reproducible reporting.
func SortedTags(tags []string) []string {
	out := append([]string(nil), tags...)
	sort.Strings(out)
	return out
}
