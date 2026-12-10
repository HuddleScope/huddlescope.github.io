package cli

import (
	"path/filepath"
	"strings"
	"testing"
)

// The publication `publish` job runs with HSC_ENV=production and, by design
// (issue #457 / SNAP-08), without any storage backend or Turso credential.
// `snapshot project` reads exactly one artifact plus the site revision's
// conf/ files, so the production storage requirements must not apply to it.
// Regression: publish-site run 48574781454 failed with "production requires
// StorageBackend to be non-memory".
func TestSnapshotProject_ProductionNeedsNoStorageOrCredentials(t *testing.T) {
	path := cliFixtureArtifact(t)
	t.Chdir("../..")
	t.Setenv("HSC_ENV", "production")
	t.Setenv("HSC_STORAGE_BACKEND", "")
	t.Setenv("TURSO_DATABASE_URL", "")
	t.Setenv("TURSO_AUTH_TOKEN", "")

	dataDir := filepath.Join(t.TempDir(), "data")
	out, err := runSnapshotCLI(t, "project", path, "--data-dir", dataDir)
	if err != nil {
		t.Fatalf("project in production without credentials: %v\n%s", err, out)
	}
	if !strings.Contains(out, "projected") {
		t.Fatalf("project output = %q", out)
	}
}
