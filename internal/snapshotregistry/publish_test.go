package snapshotregistry

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotcontract"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotv1"
)

// In-memory fake registry: the single seam the publisher, resolver and
// retention tests run against. No network, no GHCR, no credentials.
type fakeRegistry struct {
	mu               sync.Mutex
	blobs            map[string][]byte
	manifestsByDiges map[string][]byte
	manifestMedia    map[string]string
	tagToDigest      map[string]string
	versions         []Version
	nextID           int64
	now              time.Time

	failPushBlob     error
	failDelete       error
	failListTags     error
	failListVerAfter int // fail ListVersions from this call onwards (0 = never)
	listVerCalls     int
	failGetBlob      error
	corruptBlob      string // digest whose readback returns wrong bytes
	hideOnDelete     bool   // GHCR-like async GC: deleted versions stay listed
}

func newFakeRegistry(now time.Time) *fakeRegistry {
	return &fakeRegistry{
		blobs:            map[string][]byte{},
		manifestsByDiges: map[string][]byte{},
		manifestMedia:    map[string]string{},
		tagToDigest:      map[string]string{},
		nextID:           1,
		now:              now,
	}
}

func (f *fakeRegistry) PushBlob(_ context.Context, data []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failPushBlob != nil {
		return "", f.failPushBlob
	}
	sum := sha256.Sum256(data)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	f.blobs[digest] = append([]byte(nil), data...)
	return digest, nil
}

func (f *fakeRegistry) HasBlob(_ context.Context, digest string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.blobs[digest]
	return ok, nil
}

func (f *fakeRegistry) GetBlob(_ context.Context, digest string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failGetBlob != nil {
		return nil, f.failGetBlob
	}
	if f.corruptBlob != "" && digest == f.corruptBlob {
		return []byte("corrupted"), nil
	}
	data, ok := f.blobs[digest]
	if !ok {
		return nil, fmt.Errorf("%w: blob %s", ErrNotFound, digest)
	}
	return append([]byte(nil), data...), nil
}

func (f *fakeRegistry) PutManifest(_ context.Context, ref string, manifest []byte, mediaType string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	digest := ManifestDigest(manifest)
	f.manifestsByDiges[digest] = append([]byte(nil), manifest...)
	if _, seen := f.manifestMedia[digest]; !seen {
		f.manifestMedia[digest] = mediaType
	}
	if ref == digest {
		return digest, nil
	}
	f.tagToDigest[ref] = digest
	// A new digest creates a version; re-tagging an existing digest merges
	// into that version (registry semantics: tags live on the version).
	found := false
	for i := range f.versions {
		if f.versions[i].Name == digest {
			f.versions[i].Tags = appendUnique(f.versions[i].Tags, ref)
			found = true
		}
	}
	if !found {
		f.versions = append(f.versions, Version{
			ID:        f.nextID,
			Name:      digest,
			CreatedAt: f.now,
			UpdatedAt: f.now,
			Tags:      []string{ref},
		})
		f.nextID++
	}
	return digest, nil
}

func (f *fakeRegistry) GetManifest(_ context.Context, ref string) ([]byte, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if digest, ok := f.tagToDigest[ref]; ok {
		ref = digest
	}
	data, ok := f.manifestsByDiges[ref]
	if !ok {
		return nil, "", fmt.Errorf("%w: manifest %s", ErrNotFound, ref)
	}
	mt := f.manifestMedia[ref]
	if mt == "" {
		mt = ManifestMediaType
	}
	return append([]byte(nil), data...), mt, nil
}

func (f *fakeRegistry) ListTags(_ context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failListTags != nil {
		return nil, f.failListTags
	}
	var tags []string
	for tag := range f.tagToDigest {
		tags = append(tags, tag)
	}
	return tags, nil
}

func (f *fakeRegistry) ListVersions(_ context.Context) ([]Version, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listVerCalls++
	if f.failListVerAfter > 0 && f.listVerCalls >= f.failListVerAfter {
		return nil, errors.New("REST unavailable")
	}
	out := make([]Version, len(f.versions))
	copy(out, f.versions)
	return out, nil
}

func (f *fakeRegistry) DeleteVersion(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failDelete != nil {
		return f.failDelete
	}
	for i, v := range f.versions {
		if v.ID == id {
			// Remove the tags pointing at this version's manifest.
			for tag, digest := range f.tagToDigest {
				if digest == v.Name {
					delete(f.tagToDigest, tag)
				}
			}
			if f.hideOnDelete {
				f.versions = append(f.versions[:i], f.versions[i+1:]...)
			}
			// Otherwise the version stays listed (deletion accepted, GC
			// pending) — mirrors GHCR's asynchronous blob/manifest GC.
			return nil
		}
	}
	return fmt.Errorf("%w: version %d", ErrNotFound, id)
}

func (f *fakeRegistry) versionCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.versions)
}

func appendUnique(tags []string, tag string) []string {
	for _, t := range tags {
		if t == tag {
			return tags
		}
	}
	return append(tags, tag)
}

// fixtureArtifact builds a valid SNAP-05 artifact with caller-chosen
// committed timestamps. Rankings/heartbeat/feed-health are stamped with the
// same data-as-of so the archive passes full semantic validation.
func fixtureArtifact(t *testing.T, dataAsOf, generatedAt, expiresAt, revision string) string {
	t.Helper()
	st := snapshotv1.State{
		Generation: snapshotv1.Generation{
			GeneratedAt:   generatedAt,
			DataAsOf:      dataAsOf,
			ExpiresAt:     expiresAt,
			StateRevision: revision,
			Rules:         map[string]string{"snapshot-contract": "1"},
		},
		Sources:      snapshotcontract.Sources{Sources: []snapshotcontract.Source{{ID: "espn-nfl", Name: "ESPN NFL", URL: "https://www.espn.com/nfl/rss"}}},
		Articles:     snapshotcontract.Articles{Articles: []snapshotcontract.Article{{ID: "a1", SourceID: "espn-nfl", URL: "https://www.espn.com/x/1", Title: "Giants sign a kicker", PublishedAt: "2026-06-01T08:00:00Z"}}},
		Stories:      snapshotcontract.Stories{Stories: []snapshotcontract.Story{{ID: "s1", Headline: "Giants sign a kicker", FirstPublishedAt: "2026-06-01T08:00:00Z", LastPublishedAt: "2026-06-01T09:00:00Z", ArticleIDs: []string{"a1"}, CompetitionID: "nfl", Evidence: "confirmed"}}},
		Rankings:     snapshotcontract.Rankings{DataAsOf: dataAsOf, Rankings: []snapshotcontract.RankedStory{{StoryID: "s1", Rank: 1, Score: 0.5}}},
		Competitions: snapshotcontract.Competitions{Competitions: []snapshotcontract.Competition{{ID: "nfl", Name: "NFL"}}},
		Teams:        snapshotcontract.Teams{Teams: []snapshotcontract.Team{{Slug: "nyg", Name: "New York Giants", ShortName: "Giants", Abbreviation: "NYG", CompetitionID: "nfl"}}},
		Entities:     snapshotcontract.Entities{},
		FeedHealth:   snapshotcontract.FeedHealthFile{GeneratedAt: dataAsOf},
		Heartbeat:    snapshotcontract.Heartbeat{GeneratedAt: dataAsOf, DataAsOf: dataAsOf, Stories: 1, Articles: 1},
	}
	path := filepath.Join(t.TempDir(), "snapshot.tar.gz")
	if _, err := snapshotv1.Build(st, path); err != nil {
		t.Fatal(err)
	}
	return path
}

var testNow = time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)

func TestPublishVerifyRoundTrip(t *testing.T) {
	reg := newFakeRegistry(testNow)
	path := fixtureArtifact(t, "2026-06-10T11:00:00Z", "2026-06-10T11:05:00Z", "2026-06-24T11:05:00Z", "rev-1")

	receipt, err := Publish(context.Background(), reg, path, testNow, false)
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if receipt.Idempotent {
		t.Fatal("first publish must not be idempotent")
	}
	if receipt.Digest == "" || receipt.GenerationID == "" || receipt.ArchiveSHA256 == "" {
		t.Fatalf("receipt incomplete: %+v", receipt)
	}
	if len(receipt.Tags) != 3 { // g-*, r-*, latest
		t.Fatalf("tags = %v", receipt.Tags)
	}

	best, err := Resolve(context.Background(), reg, testNow)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if best == nil || best.Digest != receipt.Digest {
		t.Fatalf("resolve best = %+v, want digest %s", best, receipt.Digest)
	}
	if best.Producer.GenerationID != receipt.GenerationID {
		t.Fatalf("resolved generation %s, want %s", best.Producer.GenerationID, receipt.GenerationID)
	}

	blob, err := Pull(context.Background(), reg, receipt.Digest, receipt.ArchiveSHA256)
	if err != nil {
		t.Fatalf("pull: %v", err)
	}
	if len(blob) != int(receipt.ArchiveBytes) {
		t.Fatalf("blob size %d, want %d", len(blob), receipt.ArchiveBytes)
	}
}

func TestPublishIdempotentRetry(t *testing.T) {
	reg := newFakeRegistry(testNow)
	path := fixtureArtifact(t, "2026-06-10T11:00:00Z", "2026-06-10T11:05:00Z", "2026-06-24T11:05:00Z", "rev-1")

	first, err := Publish(context.Background(), reg, path, testNow, false)
	if err != nil {
		t.Fatalf("first publish: %v", err)
	}
	second, err := Publish(context.Background(), reg, path, testNow.Add(time.Hour), false)
	if err != nil {
		t.Fatalf("retry publish: %v", err)
	}
	if !second.Idempotent {
		t.Fatal("retry of the same digest must be idempotent")
	}
	if second.Digest != first.Digest {
		t.Fatalf("retry digest %s != first %s", second.Digest, first.Digest)
	}
	if reg.versionCount() != 1 {
		t.Fatalf("versions = %d, want 1 (retry must not create a version)", reg.versionCount())
	}
}

func TestPublishRejectsStaleThenForce(t *testing.T) {
	reg := newFakeRegistry(testNow)
	newer := fixtureArtifact(t, "2026-06-10T11:00:00Z", "2026-06-10T11:05:00Z", "2026-06-24T11:05:00Z", "rev-new")
	older := fixtureArtifact(t, "2026-06-09T11:00:00Z", "2026-06-09T11:05:00Z", "2026-06-23T11:05:00Z", "rev-old")

	if _, err := Publish(context.Background(), reg, newer, testNow, false); err != nil {
		t.Fatalf("publish newer: %v", err)
	}
	// A delayed upload from an expired/superseded lease holder: older data
	// must never displace the committed generation.
	if _, err := Publish(context.Background(), reg, older, testNow.Add(time.Hour), false); !errors.Is(err, ErrStalePublish) {
		t.Fatalf("stale publish err = %v, want ErrStalePublish", err)
	}
	// Force is the only override and must succeed.
	if _, err := Publish(context.Background(), reg, older, testNow.Add(2*time.Hour), true); err != nil {
		t.Fatalf("forced publish: %v", err)
	}
}

func TestResolveNeverTrustsMutableTags(t *testing.T) {
	reg := newFakeRegistry(testNow)
	newer := fixtureArtifact(t, "2026-06-10T11:00:00Z", "2026-06-10T11:05:00Z", "2026-06-24T11:05:00Z", "rev-new")
	older := fixtureArtifact(t, "2026-06-09T11:00:00Z", "2026-06-09T11:05:00Z", "2026-06-23T11:05:00Z", "rev-old")

	if _, err := Publish(context.Background(), reg, newer, testNow, false); err != nil {
		t.Fatalf("publish newer: %v", err)
	}
	// Simulate a rogue/delayed writer force-pushing older content under
	// `latest` (bypassing the stale guard, as an expired lease holder with
	// force could). Resolution must still pick the higher eligible
	// generation from producer metadata + digests, not the tag.
	olderPath := older
	olderBytes := readAll(t, olderPath)
	sum := sha256.Sum256(olderBytes)
	olderSHA := hex.EncodeToString(sum[:])
	manifestOld, err := snapshotv1.Validate(olderPath)
	if err != nil {
		t.Fatal(err)
	}
	producerOld, err := ProducerFromManifest(manifestOld, olderSHA, int64(len(olderBytes)))
	if err != nil {
		t.Fatal(err)
	}
	producerOld.ProducerHost = "rogue"
	manifestBytes, err := BuildManifest(producerOld, "sha256:"+olderSHA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.PushBlob(context.Background(), olderBytes); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.PutManifest(context.Background(), "latest", manifestBytes, ManifestMediaType); err != nil {
		t.Fatal(err)
	}

	best, err := Resolve(context.Background(), reg, testNow)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if best.Producer.StateRevision != "rev-new" {
		t.Fatalf("resolve picked %s (%s), want rev-new", best.Producer.GenerationID, best.Tag)
	}
	// Pulling the rogue digest still verifies against its own pinned sha.
	if _, err := Pull(context.Background(), reg, ManifestDigest(manifestBytes), olderSHA); err != nil {
		t.Fatalf("pull rogue digest: %v", err)
	}
}

func TestResolveSkipsExpiredAndIncompatible(t *testing.T) {
	reg := newFakeRegistry(testNow)
	path := fixtureArtifact(t, "2026-06-10T11:00:00Z", "2026-06-10T11:05:00Z", "2026-06-12T11:05:00Z", "rev-1")
	if _, err := Publish(context.Background(), reg, path, testNow, false); err != nil {
		t.Fatalf("publish: %v", err)
	}
	// Before expiry: eligible.
	if best, err := Resolve(context.Background(), reg, testNow); err != nil || best == nil {
		t.Fatalf("resolve before expiry: best=%+v err=%v", best, err)
	}
	// After the hard expiry: never eligible, whatever the tag says.
	after := testNow.Add(72 * time.Hour)
	best, err := Resolve(context.Background(), reg, after)
	if err != nil {
		t.Fatalf("resolve after expiry: %v", err)
	}
	if best != nil {
		t.Fatalf("expired artifact must not resolve, got %+v", best)
	}
}

// A recorded deploy binding lives under its own tag but carries the OCI
// manifest media type like every artifact (issue #498). Resolve must skip
// the record instead of failing: production showed every publication after
// the first recorded binding dying on "resolve current best".
func TestResolveSkipsTheDeployBindingRecord(t *testing.T) {
	reg := newFakeRegistry(testNow)
	path := fixtureArtifact(t, "2026-06-10T11:00:00Z", "2026-06-10T11:05:00Z", "2026-06-24T11:05:00Z", "rev-1")
	receipt, err := Publish(context.Background(), reg, path, testNow, false)
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	after := testNow.Add(30 * time.Minute)
	want := bindingFixture(receipt.Digest, after.Add(-2*time.Hour), receipt.GenerationID, "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef", 42)
	if _, err := PutBinding(context.Background(), reg, want, after, false); err != nil {
		t.Fatalf("PutBinding: %v", err)
	}
	best, err := Resolve(context.Background(), reg, after)
	if err != nil {
		t.Fatalf("resolve with a recorded binding: %v", err)
	}
	if best == nil {
		t.Fatal("the recorded binding displaced the only artifact generation")
	}
	if best.Digest != receipt.Digest || best.Producer.StateRevision != "rev-1" {
		t.Fatalf("resolved %+v, want digest %s rev-1", best, receipt.Digest)
	}
	// The binding is still readable: skipping it is not deleting it.
	stored, err := GetBinding(context.Background(), reg)
	if err != nil || stored == nil {
		t.Fatalf("binding after resolve: %+v err=%v", stored, err)
	}
}

func TestPullRejectsCorruptedUpload(t *testing.T) {
	reg := newFakeRegistry(testNow)
	path := fixtureArtifact(t, "2026-06-10T11:00:00Z", "2026-06-10T11:05:00Z", "2026-06-24T11:05:00Z", "rev-1")
	receipt, err := Publish(context.Background(), reg, path, testNow, false)
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	reg.mu.Lock()
	reg.corruptBlob = "sha256:" + receipt.ArchiveSHA256
	reg.mu.Unlock()
	if _, err := Pull(context.Background(), reg, receipt.Digest, receipt.ArchiveSHA256); err == nil {
		t.Fatal("corrupted blob must fail closed")
	}
}

func TestPullPinsDigestNotTag(t *testing.T) {
	reg := newFakeRegistry(testNow)
	old := fixtureArtifact(t, "2026-06-09T11:00:00Z", "2026-06-09T11:05:00Z", "2026-06-23T11:05:00Z", "rev-old")
	new := fixtureArtifact(t, "2026-06-10T11:00:00Z", "2026-06-10T11:05:00Z", "2026-06-24T11:05:00Z", "rev-new")

	oldReceipt, err := Publish(context.Background(), reg, old, testNow, false)
	if err != nil {
		t.Fatalf("publish old: %v", err)
	}
	if _, err := Publish(context.Background(), reg, new, testNow.Add(time.Hour), false); err != nil {
		t.Fatalf("publish new: %v", err)
	}
	// `latest` now points at the new generation, but the old digest is
	// immutable and still pullable with its pinned checksum.
	blob, err := Pull(context.Background(), reg, oldReceipt.Digest, oldReceipt.ArchiveSHA256)
	if err != nil {
		t.Fatalf("pull old by digest: %v", err)
	}
	if len(blob) != int(oldReceipt.ArchiveBytes) {
		t.Fatalf("old blob size %d, want %d", len(blob), oldReceipt.ArchiveBytes)
	}
	// Pulling with a mismatched expected checksum fails closed.
	if _, err := Pull(context.Background(), reg, oldReceipt.Digest, "0000000000000000000000000000000000000000000000000000000000000000"); err == nil {
		t.Fatal("mismatched pinned checksum must fail")
	}
}

func readAll(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304: test fixture path
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeBytes(path string, data []byte) error {
	return os.WriteFile(path, data, 0o600)
}

func TestPublishRegistryOutageNeverConfirms(t *testing.T) {
	reg := newFakeRegistry(testNow)
	path := fixtureArtifact(t, "2026-06-10T11:00:00Z", "2026-06-10T11:05:00Z", "2026-06-24T11:05:00Z", "rev-1")
	reg.mu.Lock()
	reg.failPushBlob = errors.New("registry unreachable")
	reg.mu.Unlock()

	if _, err := Publish(context.Background(), reg, path, testNow, false); err == nil {
		t.Fatal("outage must not produce a receipt")
	}
	if reg.versionCount() != 0 {
		t.Fatalf("outage must not create versions, got %d", reg.versionCount())
	}
}

func TestPublishRejectsInvalidArtifact(t *testing.T) {
	reg := newFakeRegistry(testNow)
	// Not a snapshot artifact at all.
	notAnArtifact := filepath.Join(t.TempDir(), "junk.tar.gz")
	if err := writeBytes(notAnArtifact, []byte("not an artifact")); err != nil {
		t.Fatal(err)
	}
	if _, err := Publish(context.Background(), reg, notAnArtifact, testNow, false); err == nil {
		t.Fatal("invalid artifact must fail closed")
	}
	if reg.versionCount() != 0 {
		t.Fatal("invalid artifact must not reach the registry")
	}
}
