package snapshotv1

import (
	"errors"
	"path/filepath"
	"testing"
)

// feed-health.json statuses are the schema enum (schema/snapshot/v1,
// ok|stale|error|disabled). An artifact carrying any other value must fail
// validation in the producer's own `snapshot validate`, not later in the
// publication consumer (publish-site run 48582682047 failed in `snapshot
// project` on "failing").
func TestValidateFeedHealthStatus(t *testing.T) {
	for _, status := range []string{"ok", "stale", "error", "disabled", "failing"} {
		st := validState()
		st.FeedHealth.Sources[0].Status = status
		path := filepath.Join(t.TempDir(), "snapshot.tar.gz")
		if _, err := Build(st, path); err != nil {
			t.Fatalf("status %q: Build: %v", status, err)
		}
		if _, err := Validate(path); err != nil {
			t.Fatalf("status %q: Validate: %v", status, err)
		}
	}
	for _, status := range []string{"", "weird", "OK"} {
		st := validState()
		st.FeedHealth.Sources[0].Status = status
		path := filepath.Join(t.TempDir(), "snapshot.tar.gz")
		_, err := Build(st, path)
		if err == nil {
			_, err = Validate(path)
		}
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("status %q: want ErrInvalid, got %v", status, err)
		}
	}
}
