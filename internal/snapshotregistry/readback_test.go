package snapshotregistry

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// noWait makes the readback retries instant for the duration of a test.
func noWait(t *testing.T) {
	t.Helper()
	original := sleepReadback
	sleepReadback = func(time.Duration) {}
	t.Cleanup(func() { sleepReadback = original })
}

// laggyDigestRegistry 404s the first N digest lookups, mimicking a GHCR read
// replica that has not converged after a successful PUT (issue #655).
type laggyDigestRegistry struct {
	*fakeRegistry
	lagDigest   int
	digestReads int
}

func (l *laggyDigestRegistry) GetManifest(ctx context.Context, ref string) ([]byte, string, error) {
	if strings.HasPrefix(ref, "sha256:") {
		l.digestReads++
		if l.lagDigest > 0 {
			l.lagDigest--
			return nil, "", fmt.Errorf("%w: manifest %s", ErrNotFound, ref)
		}
	}
	return l.fakeRegistry.GetManifest(ctx, ref)
}

// staleBindingRegistry serves the tag's previous record for the first N reads
// of BindingRef, mimicking the tag-replica lag that made the deploy-binding
// readback compare against an older binding (issue #655, runs of 12-28/29).
type staleBindingRegistry struct {
	*fakeRegistry
	old       []byte
	readsLeft int
}

func (s *staleBindingRegistry) GetManifest(ctx context.Context, ref string) ([]byte, string, error) {
	if ref == BindingRef && s.readsLeft > 0 {
		s.readsLeft--
		return append([]byte(nil), s.old...), ManifestMediaType, nil
	}
	return s.fakeRegistry.GetManifest(ctx, ref)
}

func TestRetryReadbackRetriesThenSucceeds(t *testing.T) {
	noWait(t)
	calls := 0
	err := retryReadback(context.Background(), isRegistryNotFound, func() error {
		calls++
		if calls < 3 {
			return fmt.Errorf("%w: manifest sha256:x", ErrNotFound)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("retryReadback: %v", err)
	}
	if calls != 3 {
		t.Fatalf("calls = %d, want 3", calls)
	}
}

func TestRetryReadbackAbortsOnNonRetryable(t *testing.T) {
	noWait(t)
	calls := 0
	boom := errors.New("boom")
	err := retryReadback(context.Background(), isRegistryNotFound, func() error {
		calls++
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1 (non-retryable must not retry)", calls)
	}
}

func TestRetryReadbackGivesUpAfterBoundedAttempts(t *testing.T) {
	noWait(t)
	calls := 0
	err := retryReadback(context.Background(), isRegistryNotFound, func() error {
		calls++
		return fmt.Errorf("%w: manifest sha256:x", ErrNotFound)
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if calls != readbackAttempts {
		t.Fatalf("calls = %d, want %d", calls, readbackAttempts)
	}
}

func TestPublishReadbackSurvivesReplicaLag(t *testing.T) {
	noWait(t)
	reg := &laggyDigestRegistry{fakeRegistry: newFakeRegistry(testNow), lagDigest: 2}
	path := fixtureArtifact(t, "2026-06-10T11:00:00Z", "2026-06-10T11:05:00Z", "2026-06-24T11:05:00Z", "rev-lag")

	receipt, err := Publish(context.Background(), reg, path, testNow, false)
	if err != nil {
		t.Fatalf("publish with lagging read replica: %v", err)
	}
	if receipt.Digest == "" {
		t.Fatal("empty receipt digest")
	}
}

func TestPublishReadbackLagBeyondBudgetFails(t *testing.T) {
	noWait(t)
	reg := &laggyDigestRegistry{fakeRegistry: newFakeRegistry(testNow), lagDigest: readbackAttempts + 5}
	path := fixtureArtifact(t, "2026-06-10T11:00:00Z", "2026-06-10T11:05:00Z", "2026-06-24T11:05:00Z", "rev-lag2")

	_, err := Publish(context.Background(), reg, path, testNow, false)
	if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "verify manifest readback") {
		t.Fatalf("err = %v, want manifest readback not found", err)
	}
}

func TestPutBindingReadbackSurvivesStaleReplica(t *testing.T) {
	noWait(t)
	base := newFakeRegistry(testNow)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	old := bindingFixture("sha256:old", now.Add(-48*time.Hour), "gen-old", "aaaaaaacafebabecafebabecafebabecafebabecafecab", 1)
	if _, err := PutBinding(context.Background(), base, old, now.Add(-48*time.Hour), false); err != nil {
		t.Fatalf("seed binding: %v", err)
	}
	oldManifest, _, err := base.GetManifest(context.Background(), BindingRef)
	if err != nil {
		t.Fatalf("seed manifest: %v", err)
	}

	// Two stale reads: one before the put (the compare point) and one on the
	// first readback, which must retry until the replica converges.
	reg := &staleBindingRegistry{fakeRegistry: base, old: oldManifest, readsLeft: 2}
	fresh := bindingFixture("sha256:new", now, "gen-new", "bbbbbbbbcafebabecafebabecafebabecafebabecafebd", 2)
	stored, err := PutBinding(context.Background(), reg, fresh, now, false)
	if err != nil {
		t.Fatalf("PutBinding with stale replica: %v", err)
	}
	if stored.GenerationID != "gen-new" {
		t.Fatalf("stored %+v, want the fresh record", stored)
	}
}

func TestPutBindingStaleReplicaBeyondBudgetFails(t *testing.T) {
	noWait(t)
	base := newFakeRegistry(testNow)
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	old := bindingFixture("sha256:old", now.Add(-48*time.Hour), "gen-old", "aaaaaaacafebabecafebabecafebabecafebabecafecab", 1)
	if _, err := PutBinding(context.Background(), base, old, now.Add(-48*time.Hour), false); err != nil {
		t.Fatalf("seed binding: %v", err)
	}
	oldManifest, _, err := base.GetManifest(context.Background(), BindingRef)
	if err != nil {
		t.Fatalf("seed manifest: %v", err)
	}

	reg := &staleBindingRegistry{fakeRegistry: base, old: oldManifest, readsLeft: readbackAttempts + 5}
	fresh := bindingFixture("sha256:new", now, "gen-new", "bbbbbbbbcafebabecafebabecafebabecafebabecafebd", 2)
	_, err = PutBinding(context.Background(), reg, fresh, now, false)
	if !errors.Is(err, ErrInvalidBinding) || !strings.Contains(err.Error(), "does not match the written record") {
		t.Fatalf("err = %v, want binding readback mismatch", err)
	}
}
