package snapshotregistry

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotv1"
)

// Receipt describes a completed (or idempotently confirmed) publication.
type Receipt struct {
	Digest        string
	GenerationID  string
	StateRevision string
	ArchiveSHA256 string
	ArchiveBytes  int64
	ManifestBytes int64
	Tags          []string
	Elapsed       time.Duration
	Idempotent    bool // the registry already held exactly this digest
	ProducerHost  string
	PublishedAt   time.Time
}

// Publish validates the artifact, pushes it to the registry under immutable
// generation/revision tags, and verifies the upload (manifest and blob read
// back, checksums re-checked) before returning a receipt. Delivery is only
// confirmed by this verified receipt; a registry outage or a corrupt upload
// never produces one.
//
// Fail-closed order:
//  1. The artifact must pass the full SNAP-05 semantic validation
//     (whitelist, traversal, symlinks, bombs, IDs, references, dates,
//     freshness, ranks) before anything is sent.
//  2. If the registry already holds a newer committed generation, the push
//     is refused with ErrStalePublish — a delayed upload from an expired or
//     superseded lease holder can never displace newer content. --force is
//     the only override.
//  3. The manifest is rendered deterministically; the same artifact always
//     yields the same digest, so retries of the same digest are no-ops.
//  4. After the put, the manifest and the blob are read back and their
//     checksums re-verified; only then is delivery confirmed.
func Publish(ctx context.Context, reg Registry, path string, now time.Time, force bool) (*Receipt, error) {
	start := time.Now()

	// 1. Full archive validation (fail closed before any upload).
	manifest, err := snapshotv1.Validate(path)
	if err != nil {
		return nil, fmt.Errorf("snapshotregistry: artifact validation failed: %w", err)
	}
	data, err := os.ReadFile(path) // #nosec G304: operator-supplied artifact path
	if err != nil {
		return nil, fmt.Errorf("snapshotregistry: read artifact: %w", err)
	}
	sha := sha256.Sum256(data)
	archiveSHA := hex.EncodeToString(sha[:])
	producer, err := ProducerFromManifest(manifest, archiveSHA, int64(len(data)))
	if err != nil {
		return nil, err
	}
	producer.ProducerHost, _ = os.Hostname()
	if producer.ProducerHost == "" {
		producer.ProducerHost = "unknown"
	}

	// The manifest is deterministic given the producer record and the
	// archive checksum (which is known before any upload): the same artifact
	// always yields the same manifest bytes — and therefore the same digest.
	manifestBytes, err := BuildManifest(producer, "sha256:"+archiveSHA)
	if err != nil {
		return nil, err
	}
	wantDigest := ManifestDigest(manifestBytes)

	// 2. Stale-writer guard: never displace newer committed content.
	best, err := Resolve(ctx, reg, now)
	if err != nil {
		return nil, fmt.Errorf("snapshotregistry: resolve current best: %w", err)
	}
	if best != nil && !force {
		cmp := producer.Compare(best.Producer)
		if cmp < 0 {
			return nil, fmt.Errorf("%w: candidate generation %s (dataAsOf %s) is older than committed generation %s (dataAsOf %s); use --force to override",
				ErrStalePublish, producer.GenerationID, producer.DataAsOf.Format(time.RFC3339),
				best.Producer.GenerationID, best.Producer.DataAsOf.Format(time.RFC3339))
		}
		if cmp == 0 && best.Digest == wantDigest {
			// Same content already published: confirm idempotently.
			return &Receipt{
				Digest:        best.Digest,
				GenerationID:  producer.GenerationID,
				StateRevision: producer.StateRevision,
				ArchiveSHA256: archiveSHA,
				ArchiveBytes:  int64(len(data)),
				ManifestBytes: int64(len(manifestBytes)),
				Tags:          best.Tags,
				Elapsed:       time.Since(start),
				Idempotent:    true,
				ProducerHost:  producer.ProducerHost,
				PublishedAt:   now.UTC(),
			}, nil
		}
	}

	// 3. Push content blobs (config first; both idempotent by digest).
	if _, err := reg.PushBlob(ctx, []byte("{}")); err != nil {
		return nil, fmt.Errorf("snapshotregistry: push config blob: %w", err)
	}
	layerDigest, err := reg.PushBlob(ctx, data)
	if err != nil {
		return nil, fmt.Errorf("snapshotregistry: push artifact blob: %w", err)
	}
	if want := "sha256:" + archiveSHA; layerDigest != want {
		return nil, fmt.Errorf("snapshotregistry: registry returned layer digest %s, want %s", layerDigest, want)
	}

	// 4. Put the deterministic manifest under the immutable generation tag,
	// the revision tag (when usable) and latest (convenience pointer only —
	// never the ordering or commit guarantee).
	tags := []string{GenerationTag(producer)}
	if revTag := RevisionTag(producer); revTag != "" {
		tags = append(tags, revTag)
	}
	tags = append(tags, "latest")
	for _, tag := range tags {
		got, err := reg.PutManifest(ctx, tag, manifestBytes, ManifestMediaType)
		if err != nil {
			return nil, fmt.Errorf("snapshotregistry: put manifest tag %s: %w", tag, err)
		}
		if got != wantDigest {
			return nil, fmt.Errorf("snapshotregistry: tag %s stored manifest digest %s, want %s", tag, got, wantDigest)
		}
	}

	// 5. Verify the upload before confirming delivery: read the manifest and
	// the blob back and re-check the checksums. A read that 404s right after
	// a successful put is GHCR replica lag (issue #655), so the lookups retry
	// with a bounded backoff before failing the run.
	var stored []byte
	if err := retryReadback(ctx, isRegistryNotFound, func() error {
		b, _, gerr := reg.GetManifest(ctx, wantDigest)
		if gerr != nil {
			return gerr
		}
		stored = b
		return nil
	}); err != nil {
		return nil, fmt.Errorf("snapshotregistry: verify manifest readback: %w", err)
	}
	if ManifestDigest(stored) != wantDigest {
		return nil, errors.New("snapshotregistry: manifest readback digest mismatch")
	}
	var blob []byte
	if err := retryReadback(ctx, isRegistryNotFound, func() error {
		b, gerr := reg.GetBlob(ctx, layerDigest)
		if gerr != nil {
			return gerr
		}
		blob = b
		return nil
	}); err != nil {
		return nil, fmt.Errorf("snapshotregistry: verify blob readback: %w", err)
	}
	blobSHA := sha256.Sum256(blob)
	if hex.EncodeToString(blobSHA[:]) != archiveSHA || int64(len(blob)) != int64(len(data)) {
		return nil, fmt.Errorf("snapshotregistry: blob readback checksum mismatch (got sha256:%s size %d)", hex.EncodeToString(blobSHA[:]), len(blob))
	}

	return &Receipt{
		Digest:        wantDigest,
		GenerationID:  producer.GenerationID,
		StateRevision: producer.StateRevision,
		ArchiveSHA256: archiveSHA,
		ArchiveBytes:  int64(len(data)),
		ManifestBytes: int64(len(manifestBytes)),
		Tags:          tags,
		Elapsed:       time.Since(start),
		Idempotent:    false,
		ProducerHost:  producer.ProducerHost,
		PublishedAt:   now.UTC(),
	}, nil
}

// Best is the highest eligible committed generation the registry holds.
type Best struct {
	Tag      string
	Digest   string
	Producer Producer
	Tags     []string
}

// Resolve picks the highest eligible committed generation from trusted
// producer metadata and immutable digests. Every tag is read, its manifest
// parsed, and only eligible generations (pinned schema, coherent dates,
// unexpired) compete; the order key is (dataAsOf, generatedAt, generationID)
// — never push time, never a mutable tag. A delayed upload of older content
// simply never wins. Returns nil when the package holds nothing eligible.
func Resolve(ctx context.Context, reg Registry, now time.Time) (*Best, error) {
	tags, err := reg.ListTags(ctx)
	if err != nil {
		return nil, fmt.Errorf("snapshotregistry: list tags: %w", err)
	}
	var best *Best
	seen := map[string]bool{}
	for _, tag := range tags {
		data, mediaType, err := reg.GetManifest(ctx, tag)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				continue // tag raced away; skip
			}
			return nil, fmt.Errorf("snapshotregistry: read manifest for tag %s: %w", tag, err)
		}
		if mediaType != "" && mediaType != ManifestMediaType {
			// The package also carries non-artifact records (issue #457:
			// the deployed binding). They are metadata, never candidate
			// generations: skip them instead of failing the resolve.
			continue
		}
		if isBindingRecord(data) {
			// The deploy binding manifest (issue #498) carries the OCI
			// manifest media type like every artifact, so the check above
			// cannot tell it apart; its layer type marks it as the record.
			// Skipping keeps a recorded binding from blocking publication.
			continue
		}
		digest := ManifestDigest(data)
		if seen[digest] {
			continue // same content under several tags
		}
		producer, _, err := ParseManifest(data)
		if err != nil {
			return nil, fmt.Errorf("snapshotregistry: tag %s: %w", tag, err)
		}
		if !producer.Eligible(now) {
			continue // expired, wrong schema or incoherent dates: never publishable
		}
		seen[digest] = true
		if best == nil || producer.Compare(best.Producer) > 0 {
			best = &Best{Tag: tag, Digest: digest, Producer: producer, Tags: []string{tag}}
		} else {
			best.Tags = append(best.Tags, tag)
		}
	}
	if best != nil {
		best.Tags = SortedTags(best.Tags)
	}
	return best, nil
}

// Pull downloads the artifact pinned to the verified manifest digest and
// returns the archive bytes. The layer digest is checked against the pinned
// archive SHA-256 and the blob bytes are re-hashed: a tag is never
// substituted mid-run, and a corrupted upload fails closed instead of
// entering use. expectedSHA256 may be empty, in which case the manifest's
// own pinned checksum is the authority.
func Pull(ctx context.Context, reg Registry, digest string, expectedSHA256 string) ([]byte, error) {
	data, _, err := reg.GetManifest(ctx, digest)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, fmt.Errorf("%w: manifest %s", ErrNotFound, digest)
		}
		return nil, fmt.Errorf("snapshotregistry: get manifest %s: %w", digest, err)
	}
	if got := ManifestDigest(data); got != digest {
		return nil, fmt.Errorf("snapshotregistry: manifest %s does not hash to itself (got %s)", digest, got)
	}
	producer, layer, err := ParseManifest(data)
	if err != nil {
		return nil, err
	}
	pinned := expectedSHA256
	if pinned == "" {
		pinned = producer.ArchiveSHA256
	}
	if layer.Digest != "sha256:"+pinned {
		return nil, fmt.Errorf("snapshotregistry: layer digest %s does not match pinned archive sha256:%s", layer.Digest, pinned)
	}
	blob, err := reg.GetBlob(ctx, layer.Digest)
	if err != nil {
		return nil, fmt.Errorf("snapshotregistry: get blob %s: %w", layer.Digest, err)
	}
	got := sha256.Sum256(blob)
	if hex.EncodeToString(got[:]) != pinned {
		return nil, fmt.Errorf("snapshotregistry: blob %s hashes to sha256:%s, want sha256:%s", layer.Digest, hex.EncodeToString(got[:]), pinned)
	}
	if int64(len(blob)) != producer.ArchiveSize {
		return nil, fmt.Errorf("snapshotregistry: blob size %d, manifest pins %d", len(blob), producer.ArchiveSize)
	}
	return blob, nil
}
