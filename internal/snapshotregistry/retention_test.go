package snapshotregistry

import (
	"context"
	"errors"
	"testing"
	"time"
)

// putVersion installs a crafted manifest directly into the fake registry
// (bypassing Publish) so retention tests can pin arbitrary producer
// annotations — e.g. an old generation whose hard expiry is still in the
// future.
func putVersion(t *testing.T, reg *fakeRegistry, p Producer, tags []string) Version {
	t.Helper()
	manifest, err := BuildManifest(p, "sha256:"+p.ArchiveSHA256)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := reg.PutManifest(context.Background(), tags[0], manifest, ManifestMediaType)
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range tags[1:] {
		if _, err := reg.PutManifest(context.Background(), tag, manifest, ManifestMediaType); err != nil {
			t.Fatal(err)
		}
	}
	versions, _ := reg.ListVersions(context.Background())
	for _, v := range versions {
		if v.Name == digest {
			return v
		}
	}
	t.Fatal("version not found after put")
	return Version{}
}

func testProducer(dataAsOf time.Time, expiresAt time.Time, revision string) Producer {
	return Producer{
		GenerationID:  "gen-" + revision,
		StateRevision: revision,
		GeneratedAt:   dataAsOf.Add(5 * time.Minute),
		DataAsOf:      dataAsOf,
		ExpiresAt:     expiresAt,
		SchemaVersion: SchemaVersion1,
		ArchiveSHA256: "1111111111111111111111111111111111111111111111111111111111111111",
		ArchiveSize:   1234,
		ProducerHost:  "test",
	}
}

const SchemaVersion1 = "1"

func TestCleanupDryRunIsDefaultAndDeletesNothing(t *testing.T) {
	reg := newFakeRegistry(testNow)
	old := testProducer(testNow.AddDate(0, 0, -20), testNow.AddDate(0, 0, -6), "rev-old")
	putVersion(t, reg, old, []string{"g-old", "latest"})

	report, err := Cleanup(context.Background(), reg, testNow, DefaultRetention, false)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if !report.DryRun {
		t.Fatal("cleanup without apply must be a dry run")
	}
	if len(report.Candidates) != 1 {
		t.Fatalf("candidates = %d, want 1", len(report.Candidates))
	}
	if len(report.Deleted) != 0 {
		t.Fatalf("dry run must delete nothing, deleted %v", report.Deleted)
	}
	if reg.versionCount() != 1 {
		t.Fatalf("dry run must not remove versions, got %d", reg.versionCount())
	}
	if report.Candidates[0].GenerationID != "gen-rev-old" {
		t.Fatalf("candidate generation = %q", report.Candidates[0].GenerationID)
	}
}

func TestCleanupBoundaryAtExactly14Days(t *testing.T) {
	reg := newFakeRegistry(testNow)
	// Exactly 14 days old: kept (the window is strictly exceeded).
	edge := testProducer(testNow.Add(-DefaultRetention), testNow.Add(24*time.Hour), "rev-edge")
	putVersion(t, reg, edge, []string{"g-edge"})
	// 14 days + 1 minute, already expired: candidate.
	stale := testProducer(testNow.Add(-DefaultRetention-time.Minute), testNow.Add(-time.Minute), "rev-stale")
	putVersion(t, reg, stale, []string{"g-stale"})

	report, err := Cleanup(context.Background(), reg, testNow, DefaultRetention, false)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if len(report.Candidates) != 1 || report.Candidates[0].GenerationID != "gen-rev-stale" {
		t.Fatalf("candidates = %+v, want only rev-stale", report.Candidates)
	}
}

func TestCleanupProtectsUnexpiredGeneration(t *testing.T) {
	reg := newFakeRegistry(testNow)
	// Pushed long ago (created-at 30 days back) but the hard expiry has not
	// passed: in-flight consumers must not be cut off.
	p := testProducer(testNow.AddDate(0, 0, -30), testNow.Add(48*time.Hour), "rev-live")
	manifest, err := BuildManifest(p, "sha256:"+p.ArchiveSHA256)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := reg.PutManifest(context.Background(), "g-live", manifest, ManifestMediaType)
	if err != nil {
		t.Fatal(err)
	}
	// Version created 30 days ago (created-at fallback would flag it), but
	// the manifest pins a future expiry.
	reg.mu.Lock()
	reg.versions[0].CreatedAt = testNow.AddDate(0, 0, -30)
	reg.mu.Unlock()
	_ = digest

	report, err := Cleanup(context.Background(), reg, testNow, DefaultRetention, true)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if len(report.Candidates) != 0 {
		t.Fatalf("unexpired generation must be protected, candidates = %+v", report.Candidates)
	}
	if reg.versionCount() != 1 {
		t.Fatal("protected version must survive")
	}
}

func TestCleanupApplyDeletesAndVerifies(t *testing.T) {
	reg := newFakeRegistry(testNow)
	reg.hideOnDelete = true // deletion becomes visible immediately
	fresh := testProducer(testNow.Add(-24*time.Hour), testNow.Add(336*time.Hour), "rev-fresh")
	putVersion(t, reg, fresh, []string{"g-fresh", "latest"})
	stale := testProducer(testNow.AddDate(0, 0, -20), testNow.AddDate(0, 0, -6), "rev-stale")
	putVersion(t, reg, stale, []string{"g-stale"})

	report, err := Cleanup(context.Background(), reg, testNow, DefaultRetention, true)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if len(report.Deleted) != 1 || len(report.VerifiedGone) != 1 {
		t.Fatalf("report = %+v, want one deleted+verified version", report)
	}
	if reg.versionCount() != 1 {
		t.Fatalf("versions = %d, want 1 (fresh kept)", reg.versionCount())
	}
	if !report.OK() {
		t.Fatalf("failures = %+v", report.Failures)
	}
}

func TestCleanupPendingDeletionReported(t *testing.T) {
	reg := newFakeRegistry(testNow)
	// hideOnDelete=false: deletion accepted but the version stays listed
	// (GHCR-style async GC). The run must report it as pending, not silent.
	stale := testProducer(testNow.AddDate(0, 0, -20), testNow.AddDate(0, 0, -6), "rev-stale")
	putVersion(t, reg, stale, []string{"g-stale"})

	report, err := Cleanup(context.Background(), reg, testNow, DefaultRetention, true)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if len(report.Deleted) != 1 || len(report.Pending) != 1 {
		t.Fatalf("report = %+v, want one deleted + one pending", report)
	}
}

func TestCleanupUntaggedVersionsConsidered(t *testing.T) {
	reg := newFakeRegistry(testNow)
	reg.hideOnDelete = true
	// A version whose tags were all removed still carries its manifest under
	// the digest; retention must consider it too.
	stale := testProducer(testNow.AddDate(0, 0, -20), testNow.AddDate(0, 0, -6), "rev-stale")
	manifest, err := BuildManifest(stale, "sha256:"+stale.ArchiveSHA256)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.PutManifest(context.Background(), "tmp-tag", manifest, ManifestMediaType); err != nil {
		t.Fatal(err)
	}
	reg.mu.Lock()
	reg.versions[0].Tags = nil
	reg.tagToDigest = map[string]string{}
	reg.mu.Unlock()

	report, err := Cleanup(context.Background(), reg, testNow, DefaultRetention, true)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if len(report.Candidates) != 1 {
		t.Fatalf("untagged stale version must be a candidate, got %+v", report.Candidates)
	}
}

func TestCleanupDeleteFailureAlerts(t *testing.T) {
	reg := newFakeRegistry(testNow)
	stale := testProducer(testNow.AddDate(0, 0, -20), testNow.AddDate(0, 0, -6), "rev-stale")
	putVersion(t, reg, stale, []string{"g-stale"})
	reg.mu.Lock()
	reg.failDelete = errors.New("forbidden: token lacks packages admin")
	reg.mu.Unlock()

	report, err := Cleanup(context.Background(), reg, testNow, DefaultRetention, true)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if report.OK() {
		t.Fatal("delete failure must make the run report failure (alert)")
	}
	if len(report.Failures) != 1 {
		t.Fatalf("failures = %+v", report.Failures)
	}
}

func TestCleanupVerifyFailureIsReported(t *testing.T) {
	reg := newFakeRegistry(testNow)
	stale := testProducer(testNow.AddDate(0, 0, -20), testNow.AddDate(0, 0, -6), "rev-stale")
	putVersion(t, reg, stale, []string{"g-stale"})
	// Delete succeeds, but the verification listing (second ListVersions
	// call) fails: the run must report failure rather than claim success.
	reg.mu.Lock()
	reg.listVerCalls = 0 // putVersion consumed one listing; count fresh
	reg.failListVerAfter = 2
	reg.mu.Unlock()

	report, err := Cleanup(context.Background(), reg, testNow, DefaultRetention, true)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if report.OK() || len(report.Failures) != 1 {
		t.Fatalf("verify failure must be reported: %+v", report)
	}
}

func TestCleanupScopedToOnePackage(t *testing.T) {
	// The cleanup client is constructed for exactly one package; the REST
	// paths it uses must stay inside that package's namespace.
	c := &GHCR{apiBase: "https://api.github.com", name: "huddlescope/site-snapshot", user: "u", token: "t"}
	if got, want := c.RESTPath("versions"), "/orgs/huddlescope/packages/container/site-snapshot/versions"; got != want {
		t.Fatalf("RESTPath = %s, want %s", got, want)
	}
	if got, want := c.RESTPath("versions/42"), "/orgs/huddlescope/packages/container/site-snapshot/versions/42"; got != want {
		t.Fatalf("RESTPath = %s, want %s", got, want)
	}
	// A user-scoped package resolves under /users/... instead.
	u := &GHCR{name: "someuser/site-snapshot", userScoped: true}
	if got := u.RESTPath("versions"); got != "/users/someuser/packages/container/site-snapshot/versions" {
		t.Fatalf("user RESTPath = %s", got)
	}
}
