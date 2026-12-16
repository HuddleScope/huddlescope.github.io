package snapshotregistry

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func bindingFixture(digest string, dataAsOf time.Time, generation, commit string, runID int64) DeployBinding {
	return DeployBinding{
		SnapshotDigest: digest,
		GenerationID:   generation,
		DataAsOf:       dataAsOf.UTC(),
		SourceCommit:   commit,
		RunID:          runID,
	}
}

func TestGetBindingAbsentIsNilNotError(t *testing.T) {
	reg := newFakeRegistry(time.Now())
	got, err := GetBinding(context.Background(), reg)
	if err != nil {
		t.Fatalf("GetBinding on an empty registry: %v", err)
	}
	if got != nil {
		t.Fatalf("expected no binding, got %+v", got)
	}
}

func TestPutGetBindingRoundTrip(t *testing.T) {
	reg := newFakeRegistry(time.Now())
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	want := bindingFixture("sha256:abc", now.Add(-2*time.Hour), "gen-20261210-1", "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef", 42)
	stored, err := PutBinding(context.Background(), reg, want, now, false)
	if err != nil {
		t.Fatalf("PutBinding: %v", err)
	}
	if stored.RecordedAt != now {
		t.Fatalf("recordedAt = %s, want %s", stored.RecordedAt, now)
	}
	got, err := GetBinding(context.Background(), reg)
	if err != nil {
		t.Fatalf("GetBinding: %v", err)
	}
	if got == nil {
		t.Fatal("binding missing after put")
	}
	if *got != *stored {
		t.Fatalf("readback %+v != stored %+v", *got, *stored)
	}
	if got.SchemaVersion != 1 {
		t.Fatalf("schemaVersion = %d, want 1", got.SchemaVersion)
	}
}

// TestPutBindingStoresAnOCImanifestNotABareRecord is the regression guard for
// the production deploy failure (issue #459 follow-up): GHCR validates
// manifest documents, so PUTing the bare record bytes as a manifest returns
// 400 Bad Request. The record must travel in a single-layer OCI manifest the
// way snapshot artifacts do.
func TestPutBindingStoresAnOCImanifestNotABareRecord(t *testing.T) {
	reg := newFakeRegistry(time.Now())
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	want := bindingFixture("sha256:abc", now.Add(-2*time.Hour), "gen-20261210-1", "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef", 42)
	if _, err := PutBinding(context.Background(), reg, want, now, false); err != nil {
		t.Fatalf("PutBinding: %v", err)
	}
	data, mediaType, err := reg.GetManifest(context.Background(), BindingRef)
	if err != nil {
		t.Fatalf("GetManifest: %v", err)
	}
	if mediaType != ManifestMediaType {
		t.Fatalf("binding manifest media type = %q, want %q", mediaType, ManifestMediaType)
	}
	var m ociManifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("stored binding manifest is not JSON: %v", err)
	}
	if m.SchemaVersion != 2 || len(m.Layers) != 1 {
		t.Fatalf("binding manifest schemaVersion=%d layers=%d, want 2 and one layer", m.SchemaVersion, len(m.Layers))
	}
	if m.Layers[0].MediaType != BindingMediaType {
		t.Fatalf("binding layer media type = %q, want %q", m.Layers[0].MediaType, BindingMediaType)
	}
	if m.Config.Digest != emptyConfigDigest || m.Config.Size != 2 {
		t.Fatalf("binding config = %+v, want the shared empty config blob", m.Config)
	}
	record, err := reg.GetBlob(context.Background(), m.Layers[0].Digest)
	if err != nil {
		t.Fatalf("GetBlob: %v", err)
	}
	var got DeployBinding
	if err := json.Unmarshal(record, &got); err != nil {
		t.Fatalf("binding layer is not valid JSON: %v", err)
	}
	if got.GenerationID != want.GenerationID || got.SnapshotDigest != want.SnapshotDigest {
		t.Fatalf("layer record %+v does not carry the binding identities", got)
	}
}

func TestPutBindingRefusesOlderGeneration(t *testing.T) {
	reg := newFakeRegistry(time.Now())
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	fresh := bindingFixture("sha256:new", now, "gen-20261210-2", "commit-new", 7)
	if _, err := PutBinding(context.Background(), reg, fresh, now, false); err != nil {
		t.Fatalf("PutBinding(fresh): %v", err)
	}
	stale := bindingFixture("sha256:old", now.Add(-48*time.Hour), "gen-20261208-1", "commit-old", 3)
	_, err := PutBinding(context.Background(), reg, stale, now.Add(time.Hour), false)
	if !errors.Is(err, ErrStalePublish) {
		t.Fatalf("stale put: err = %v, want ErrStalePublish", err)
	}
	got, _ := GetBinding(context.Background(), reg)
	if got.GenerationID != "gen-20261210-2" {
		t.Fatalf("stale put overwrote the binding: %+v", got)
	}
}

func TestPutBindingSameDataNewerSiteRevisionAllowed(t *testing.T) {
	reg := newFakeRegistry(time.Now())
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	first := bindingFixture("sha256:same", now, "gen-20261210-1", "commit-old", 1)
	if _, err := PutBinding(context.Background(), reg, first, now, false); err != nil {
		t.Fatalf("PutBinding(first): %v", err)
	}
	// Frontend-only merge: identical data, newer site revision, new run.
	next := bindingFixture("sha256:same", now, "gen-20261210-1", "commit-new", 2)
	stored, err := PutBinding(context.Background(), reg, next, now.Add(time.Minute), false)
	if err != nil {
		t.Fatalf("same-data put: %v", err)
	}
	if stored.SourceCommit != "commit-new" || stored.RunID != 2 {
		t.Fatalf("binding not re-recorded: %+v", stored)
	}
}

func TestPutBindingDifferentGenerationSameTimestamp(t *testing.T) {
	reg := newFakeRegistry(time.Now())
	now := time.Date(2026, 12, 16, 19, 31, 42, 0, time.UTC)
	first := bindingFixture("sha256:first", now, "ffec141a9aa2f0d6cd3297a816c375df", "commit", 1)
	if _, err := PutBinding(context.Background(), reg, first, now, false); err != nil {
		t.Fatal(err)
	}
	// Content IDs have no chronological ordering, even when they sort lower.
	next := bindingFixture("sha256:next", now, "4dd3000c50ddbfa4147d634c93c5810c", "commit", 2)
	stored, err := PutBinding(context.Background(), reg, next, now.Add(time.Minute), false)
	if err != nil {
		t.Fatalf("same timestamp put: %v", err)
	}
	if stored.GenerationID != next.GenerationID || stored.SnapshotDigest != next.SnapshotDigest || stored.RunID != next.RunID {
		t.Fatalf("binding does not identify deployed artifact: %+v", stored)
	}
	older := bindingFixture("sha256:old", now.Add(-time.Nanosecond), "zzz", "commit", 3)
	if _, err := PutBinding(context.Background(), reg, older, now.Add(time.Minute), false); !errors.Is(err, ErrStalePublish) {
		t.Fatalf("older timestamp put: err = %v, want ErrStalePublish", err)
	}
}

func TestPutBindingForceOverridesMonotonicity(t *testing.T) {
	reg := newFakeRegistry(time.Now())
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	fresh := bindingFixture("sha256:new", now, "gen-20261210-2", "commit-new", 7)
	if _, err := PutBinding(context.Background(), reg, fresh, now, false); err != nil {
		t.Fatalf("PutBinding(fresh): %v", err)
	}
	stale := bindingFixture("sha256:old", now.Add(-48*time.Hour), "gen-20261208-1", "commit-old", 3)
	stored, err := PutBinding(context.Background(), reg, stale, now.Add(time.Hour), true)
	if err != nil {
		t.Fatalf("forced put: %v", err)
	}
	if stored.GenerationID != "gen-20261208-1" {
		t.Fatalf("forced put did not take: %+v", stored)
	}
}

func TestPutBindingRejectsIncompleteRecords(t *testing.T) {
	reg := newFakeRegistry(time.Now())
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	for name, b := range map[string]DeployBinding{
		"no digest":     bindingFixture("", now, "gen-1", "commit", 1),
		"no generation": bindingFixture("sha256:a", now, "", "commit", 1),
		"no as-of":      bindingFixture("sha256:a", time.Time{}, "gen-1", "commit", 1),
		"no commit":     bindingFixture("sha256:a", now, "gen-1", "", 1),
		"no run":        bindingFixture("sha256:a", now, "gen-1", "commit", 0),
	} {
		if _, err := PutBinding(context.Background(), reg, b, now, false); !errors.Is(err, ErrInvalidBinding) {
			t.Fatalf("%s: err = %v, want ErrInvalidBinding", name, err)
		}
	}
	if got, err := GetBinding(context.Background(), reg); got != nil || err != nil {
		t.Fatalf("invalid puts must not store anything: got %+v err %v", got, err)
	}
}

func TestGetBindingCorruptRecordFailsClosed(t *testing.T) {
	reg := newFakeRegistry(time.Now())
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	// A record the code does not know: corrupt store, never "never deployed".
	if _, err := reg.PutManifest(context.Background(), BindingRef, []byte(`{"schemaVersion":99}`), BindingMediaType); err != nil {
		t.Fatalf("seeding corrupt binding: %v", err)
	}
	if _, err := GetBinding(context.Background(), reg); !errors.Is(err, ErrInvalidBinding) {
		t.Fatalf("corrupt binding: err = %v, want ErrInvalidBinding", err)
	}
	// A corrupt store also blocks a put: fail closed, no silent overwrite.
	fresh := bindingFixture("sha256:a", now, "gen-1", "commit", 1)
	if _, err := PutBinding(context.Background(), reg, fresh, now, false); !errors.Is(err, ErrInvalidBinding) {
		t.Fatalf("put over corrupt binding: err = %v, want ErrInvalidBinding", err)
	}
}

func TestBindingRecordIsNotAnArtifactGeneration(t *testing.T) {
	// The binding lives in the same package: Resolve and retention must not
	// mistake it for an artifact, and retention must never prune it.
	reg := newFakeRegistry(time.Now())
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	producer := Producer{
		GenerationID:  "gen-20261101-1",
		StateRevision: "rev-1",
		GeneratedAt:   now.Add(-40 * 24 * time.Hour),
		DataAsOf:      now.Add(-40 * 24 * time.Hour),
		ExpiresAt:     now.Add(-26 * 24 * time.Hour),
		SchemaVersion: "snapshot/v1",
		ArchiveSHA256: "aa",
		ArchiveSize:   1,
	}
	artifactManifest, err := BuildManifest(producer, "sha256:"+producer.ArchiveSHA256)
	if err != nil {
		t.Fatalf("build artifact manifest: %v", err)
	}
	if _, err := reg.PutManifest(context.Background(), GenerationTag(producer), artifactManifest, ManifestMediaType); err != nil {
		t.Fatalf("seeding artifact tag: %v", err)
	}
	binding := bindingFixture("sha256:live", now, "gen-20261210-1", "commit", 9)
	data, err := json.Marshal(binding)
	if err != nil {
		t.Fatalf("marshal binding: %v", err)
	}
	if _, err := reg.PutManifest(context.Background(), BindingRef, data, BindingMediaType); err != nil {
		t.Fatalf("seeding binding tag: %v", err)
	}
	// Resolve must ignore the binding tag entirely (its manifest is not
	// parseable as a producer manifest; without the media-type filter the
	// resolve would fail closed on the whole package).
	best, err := Resolve(context.Background(), reg, now)
	if err != nil {
		t.Fatalf("Resolve with a binding record present: %v", err)
	}
	if best != nil {
		t.Fatalf("Resolve picked the expired artifact or the binding record: %+v", best)
	}
	// Retention must keep the binding version even far past the window.
	report, err := Cleanup(context.Background(), reg, now, 24*time.Hour, false)
	if err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	for _, item := range report.Candidates {
		for _, tag := range item.Tags {
			if tag == BindingRef {
				t.Fatalf("retention pruned the deployed binding: %+v", item)
			}
		}
	}
}
