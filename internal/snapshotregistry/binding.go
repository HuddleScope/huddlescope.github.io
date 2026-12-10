package snapshotregistry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// The durable last-deployed binding (issue #457 / SNAP-08) is the one record
// that survives any storage outage: it names the exact snapshot that is live,
// independently of Turso or any database. It lives in the dedicated snapshot
// package as a single dedicated OCI metadata record, so it shares the
// registry's immutability, authentication and audit trail with the artifacts
// it describes, and it needs no second host or second credential.
//
// Design rules (issue #457):
//
//   - One record, one ref. The binding is a single-layer OCI manifest stored
//     under BindingRef whose layer carries the record bytes with the binding
//     media type; the registry's own manifest semantics give the write a
//     compare point. Registries validate manifest documents, so the record
//     lives in a blob, exactly like the snapshot artifact's archive layer
//     (GHCR rejects a bare JSON document PUT as a manifest with 400).
//   - Monotonic. A put refuses a candidate whose (data-as-of, generation)
//     order key is older than the stored binding, so a delayed writer from a
//     superseded lease can never rewrite history backwards. Same data from a
//     newer site revision is allowed (the frontend-only merge case): the
//     order key ties and the binding simply re-records with the newer commit.
//   - Fail closed. A corrupt or unreadable stored binding is an error, never
//     an empty one: the publication path treats an unknown deployed state as
//     "deny", never as "never deployed".
//   - Recovery. A deploy that succeeded but failed to record leaves the
//     binding older than what is live; the next run's re-check sees the tie
//     or the gap and re-deploys or re-records. No path infers success from an
//     upload alone.

// BindingRef is the manifest reference (tag) of the deployed binding record.
const BindingRef = "deploy-binding"

// BindingMediaType is the OCI media type of the deployed binding record.
const BindingMediaType = "application/vnd.huddlescope.deploy-binding.v1+json"

// DeployBinding is the durable record of what is live. It is deliberately
// small: the identities needed to prove that the live site came from one
// exact artifact built from one exact site revision.
type DeployBinding struct {
	// SchemaVersion pins the record layout; only 1 exists.
	SchemaVersion int `json:"schemaVersion"`
	// SnapshotDigest is the pinned OCI digest of the deployed artifact.
	SnapshotDigest string `json:"snapshotDigest"`
	// GenerationID is the committed snapshot generation the digest carries.
	GenerationID string `json:"generationId"`
	// DataAsOf is the generation's data-as-of timestamp (monotonic order key).
	DataAsOf time.Time `json:"dataAsOf"`
	// SourceCommit is the site source revision the live site was built from.
	SourceCommit string `json:"sourceCommit"`
	// RunID is the GitHub Actions run that performed the deploy (execution
	// identity: which run is accountable for this binding).
	RunID int64 `json:"runId"`
	// RecordedAt is when the binding was written.
	RecordedAt time.Time `json:"recordedAt"`
}

// ErrInvalidBinding is returned when a binding record cannot be trusted:
// missing identity fields, an unparseable timestamp or a schema the code does
// not know. Callers fail closed on it.
var ErrInvalidBinding = errors.New("snapshotregistry: invalid deploy binding")

// OrderKey is the monotonic ordering of deployments: (data-as-of, generation).
// Same key means the same data; the order within a tie is decided by the site
// revision and the run identity, never by this key.
func (b DeployBinding) OrderKey() [2]string {
	return [2]string{b.DataAsOf.UTC().Format(time.RFC3339), b.GenerationID}
}

// Compare orders two bindings by their monotonic order key. It returns a
// negative number when other is older, positive when other is newer and zero
// when both carry the same data (same generation of the same as-of).
func (b DeployBinding) Compare(other DeployBinding) int {
	bo, oo := b.OrderKey(), other.OrderKey()
	if bo[0] != oo[0] {
		if bo[0] < oo[0] {
			return -1
		}
		return 1
	}
	if bo[1] != oo[1] {
		if bo[1] < oo[1] {
			return -1
		}
		return 1
	}
	return 0
}

// validate rejects a record that cannot be trusted as the deployed identity.
func (b DeployBinding) validate() error {
	if b.SchemaVersion != 1 {
		return fmt.Errorf("%w: unsupported schemaVersion %d", ErrInvalidBinding, b.SchemaVersion)
	}
	if strings.TrimSpace(b.SnapshotDigest) == "" {
		return fmt.Errorf("%w: missing snapshotDigest", ErrInvalidBinding)
	}
	if strings.TrimSpace(b.GenerationID) == "" {
		return fmt.Errorf("%w: missing generationId", ErrInvalidBinding)
	}
	if b.DataAsOf.IsZero() {
		return fmt.Errorf("%w: missing dataAsOf", ErrInvalidBinding)
	}
	if strings.TrimSpace(b.SourceCommit) == "" {
		return fmt.Errorf("%w: missing sourceCommit", ErrInvalidBinding)
	}
	if b.RunID <= 0 {
		return fmt.Errorf("%w: missing runId", ErrInvalidBinding)
	}
	return nil
}

// bindingManifest renders the single-layer OCI manifest that stores a
// binding record. The record bytes are the layer; the config stays the fixed
// empty `{}` blob the snapshot artifacts share.
func bindingManifest(record []byte, layerDigest string) ([]byte, error) {
	m := ociManifest{
		SchemaVersion: 2,
		MediaType:     ManifestMediaType,
		Config: ociDescriptor{
			MediaType: ConfigMediaType,
			Digest:    emptyConfigDigest,
			Size:      2, // "{}"
		},
		Layers: []ociDescriptor{{
			MediaType: BindingMediaType,
			Digest:    layerDigest,
			Size:      int64(len(record)),
		}},
	}
	out, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("snapshotregistry: marshal binding manifest: %w", err)
	}
	return out, nil
}

// isBindingRecord reports whether stored manifest bytes are the durable
// deploy-binding record manifest (issue #498): a single-layer OCI manifest
// whose layer carries BindingMediaType. It shares the OCI manifest media
// type with snapshot artifacts, so callers that walk every tag must
// recognise it by layer type: the binding is metadata, never a candidate
// generation.
func isBindingRecord(data []byte) bool {
	var m ociManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return false
	}
	return len(m.Layers) == 1 && m.Layers[0].MediaType == BindingMediaType
}

// readBindingManifest fetches the binding manifest under BindingRef and
// returns its record blob bytes. A missing manifest returns (nil, nil):
// never deployed yet. Anything else malformed fails closed.
func readBindingManifest(ctx context.Context, reg Registry) ([]byte, error) {
	data, _, err := reg.GetManifest(ctx, BindingRef)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read deploy binding: %w", err)
	}
	var m ociManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%w: stored binding manifest is not valid JSON: %v", ErrInvalidBinding, err)
	}
	if m.SchemaVersion != 2 || len(m.Layers) != 1 {
		return nil, fmt.Errorf("%w: binding manifest schemaVersion=%d layers=%d is not a single-layer OCI manifest",
			ErrInvalidBinding, m.SchemaVersion, len(m.Layers))
	}
	layer := m.Layers[0]
	if layer.MediaType != BindingMediaType {
		return nil, fmt.Errorf("%w: binding layer media type %q is not the deploy binding type", ErrInvalidBinding, layer.MediaType)
	}
	record, err := reg.GetBlob(ctx, layer.Digest)
	if err != nil {
		return nil, fmt.Errorf("%w: binding record blob: %w", ErrInvalidBinding, err)
	}
	if ManifestDigest(record) != layer.Digest {
		return nil, fmt.Errorf("%w: binding record blob does not match its pinned digest", ErrInvalidBinding)
	}
	return record, nil
}

// GetBinding reads the stored deployed binding. A missing record returns
// (nil, nil): never deployed yet. A corrupt or unreadable record is an
// error: callers fail closed instead of treating the site as undeployed.
func GetBinding(ctx context.Context, reg Registry) (*DeployBinding, error) {
	record, err := readBindingManifest(ctx, reg)
	if err != nil || record == nil {
		return nil, err
	}
	var b DeployBinding
	if err := json.Unmarshal(record, &b); err != nil {
		return nil, fmt.Errorf("%w: stored record is not valid JSON: %v", ErrInvalidBinding, err)
	}
	if err := b.validate(); err != nil {
		return nil, err
	}
	return &b, nil
}

// PutBinding stores the deployed binding monotonically. A candidate older
// than the stored one is refused with ErrStalePublish unless force is set
// (the explicit operator recovery path). Equal data is re-recorded: the
// binding then carries the newer site revision and run identity. The write
// is verified by reading the record back and comparing identities, so a
// partial or corrupted store never reports success.
func PutBinding(ctx context.Context, reg Registry, b DeployBinding, now time.Time, force bool) (*DeployBinding, error) {
	b.SchemaVersion = 1
	b.SnapshotDigest = strings.TrimSpace(b.SnapshotDigest)
	b.GenerationID = strings.TrimSpace(b.GenerationID)
	b.SourceCommit = strings.TrimSpace(b.SourceCommit)
	b.DataAsOf = b.DataAsOf.UTC()
	b.RecordedAt = now.UTC()
	if err := b.validate(); err != nil {
		return nil, err
	}
	current, err := GetBinding(ctx, reg)
	if err != nil {
		return nil, err
	}
	if current != nil && !force && b.Compare(*current) < 0 {
		return nil, fmt.Errorf("%w: stored binding carries generation %s (data-as-of %s), candidate carries generation %s (data-as-of %s)",
			ErrStalePublish, current.GenerationID, current.DataAsOf.Format(time.RFC3339),
			b.GenerationID, b.DataAsOf.Format(time.RFC3339))
	}
	data, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	// The shared empty config blob and the record blob are uploaded first;
	// both are idempotent pushes.
	if _, err := reg.PushBlob(ctx, []byte("{}")); err != nil {
		return nil, fmt.Errorf("write deploy binding: %w", err)
	}
	layerDigest, err := reg.PushBlob(ctx, data)
	if err != nil {
		return nil, fmt.Errorf("write deploy binding: %w", err)
	}
	manifest, err := bindingManifest(data, layerDigest)
	if err != nil {
		return nil, err
	}
	got, err := reg.PutManifest(ctx, BindingRef, manifest, ManifestMediaType)
	if err != nil {
		return nil, fmt.Errorf("write deploy binding: %w", err)
	}
	if want := ManifestDigest(manifest); got != want {
		return nil, fmt.Errorf("snapshotregistry: binding manifest tag %s stored digest %s, want %s", BindingRef, got, want)
	}
	stored, err := GetBinding(ctx, reg)
	if err != nil {
		return nil, err
	}
	if stored == nil || *stored != b {
		return nil, fmt.Errorf("%w: readback of the deploy binding does not match the written record", ErrInvalidBinding)
	}
	return stored, nil
}
