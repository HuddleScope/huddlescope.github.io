// Package snapshotregistry distributes the immutable JSON-only v1 snapshot
// artifact (issue #455 / SNAP-06) through a registry-backed publisher:
// GHCR OCI artifacts with immutable generation/revision tags, the exact
// archive SHA-256, created/expiry timestamps and the schema identity.
//
// Design rules (issue #455):
//
//   - The logical content identity is the snapshot generation ID carried in
//     the manifest annotations; the OCI digest is the physical identity. A
//     mutable `latest` tag is never the only ordering or commit guarantee:
//     consumers resolve the highest eligible committed generation from
//     trusted producer metadata and immutable digests.
//   - Publishing is idempotent: the same artifact always produces the same
//     manifest bytes and the same digest; a retry of the same digest is a
//     no-op. A delayed upload from an expired or superseded lease holder
//     carries older producer metadata and can never displace newer content:
//     Resolve picks the highest eligible generation and Publish refuses a
//     candidate older than what the registry already holds (unless forced).
//   - Downloads are pinned to a verified digest; a tag is never substituted
//     mid-run, and the downloaded blob's SHA-256 is checked against the
//     pinned value before the artifact is used.
//   - Retention (14 days from generation) is an application policy applied
//     through the GitHub REST package-version API, scoped to this dedicated
//     package only, dry-run by default, protecting artifacts whose hard
//     expiry has not passed yet (in-flight consumers).
//
// The Registry interface is the single seam: the GHCR client implements it
// against ghcr.io (Docker Registry V2 API for content, GitHub REST API for
// version management), and tests run against an in-memory fake.
package snapshotregistry

import (
	"context"
	"errors"
	"time"
)

// ErrNotFound is returned when the registry has no such blob, manifest or
// version. Callers treat it as "nothing to do" in idempotent paths.
var ErrNotFound = errors.New("snapshotregistry: not found")

// ErrStalePublish is returned when the candidate artifact is older than a
// committed generation the registry already holds. Publishing stale content
// must never displace newer content; --force is the only override.
var ErrStalePublish = errors.New("snapshotregistry: stale artifact would displace newer committed content")

// Version is one published version of the snapshot package, mirroring the
// GitHub REST "Package Version" object (container flavour): id, the digest
// name, created/updated timestamps and the container tags.
type Version struct {
	ID        int64
	Name      string // digest label (sha256:...) for container packages
	CreatedAt time.Time
	UpdatedAt time.Time
	Tags      []string
}

// Registry is the storage interface the publisher, resolver and retention
// policy operate on. Content operations speak the Docker Registry V2 API
// (blobs, manifests, tags); version management speaks the GitHub REST
// packages API. Both are scoped to the one dedicated snapshot package —
// unrelated packages and CLI images are never touched.
type Registry interface {
	// PushBlob uploads data as a blob and returns its digest
	// ("sha256:<hex>"). Uploading the same digest again is idempotent.
	PushBlob(ctx context.Context, data []byte) (digest string, err error)
	// HasBlob reports whether the blob already exists (idempotent push).
	HasBlob(ctx context.Context, digest string) (bool, error)
	// GetBlob returns the blob bytes; the caller verifies the SHA-256
	// against the pinned digest before use.
	GetBlob(ctx context.Context, digest string) ([]byte, error)
	// PutManifest stores the manifest under ref (a tag or a digest) and
	// returns the manifest digest.
	PutManifest(ctx context.Context, ref string, manifest []byte, mediaType string) (digest string, err error)
	// GetManifest returns the manifest bytes and media type for ref.
	GetManifest(ctx context.Context, ref string) (data []byte, mediaType string, err error)
	// ListTags returns every tag on the package (paginated upstream).
	ListTags(ctx context.Context) ([]string, error)
	// ListVersions returns every package version (tagged and untagged),
	// the basis of the retention policy.
	ListVersions(ctx context.Context) ([]Version, error)
	// DeleteVersion deletes one package version (manifest + its tags);
	// shared blobs are reclaimed by the registry's asynchronous GC.
	DeleteVersion(ctx context.Context, id int64) error
}
