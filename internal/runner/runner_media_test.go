package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestRunExportWithMedia (issue #322): a media directory enables image
// preparation and its report; the export itself is unaffected, a dry run
// never prepares (or downloads) anything, and variants of an earlier export
// that this one does not reference are removed.
func TestRunExportWithMedia(t *testing.T) {
	cfg := exportTestConfig(t, "true", "dev")
	cfg.Media = domain.DefaultMediaPolicy()
	mediaDir := filepath.Join(t.TempDir(), "media")
	require.NoError(t, os.MkdirAll(mediaDir, 0o750))
	stale := filepath.Join(mediaDir, strings.Repeat("c", 32)+".jpg")
	require.NoError(t, os.WriteFile(stale, []byte("old"), 0o600))

	dry := exportTestRunner(t, cfg, &exportFakeIngestRunRepo{}).
		RunExportWithMedia(context.Background(), true, cfg.DataDir, "homepage.json", cfg.HugoContentDir, MediaOptions{Dir: mediaDir}, "")
	assert.NoError(t, dry.Error)
	assert.False(t, dry.Media.Enabled, "a dry run must not prepare media")
	assert.FileExists(t, stale)

	res := exportTestRunner(t, cfg, &exportFakeIngestRunRepo{}).
		RunExportWithMedia(context.Background(), false, cfg.DataDir, "homepage.json", cfg.HugoContentDir, MediaOptions{Dir: mediaDir, CacheDir: filepath.Join(t.TempDir(), "cache")}, "")
	require.NoError(t, res.Error)
	assert.Equal(t, 0, res.ExitCode)
	assert.True(t, res.Media.Enabled)
	assert.Equal(t, cfg.Media.BudgetBytes, res.Media.BudgetBytes)
	assert.Equal(t, 0, res.Media.Prepared)
	assert.NoFileExists(t, stale, "variants this export does not reference must be removed")

	// An invalid media policy disables preparation; the export still runs.
	bad := cfg
	bad.Media.Widths = nil
	res = exportTestRunner(t, bad, &exportFakeIngestRunRepo{}).
		RunExportWithMedia(context.Background(), false, cfg.DataDir, "homepage.json", cfg.HugoContentDir, MediaOptions{Dir: mediaDir}, "")
	require.NoError(t, res.Error)
	assert.False(t, res.Media.Enabled)
}
