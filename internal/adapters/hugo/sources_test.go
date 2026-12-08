package hugo

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

func TestWriteSourceDirectory(t *testing.T) {
	dir := t.TempDir()
	srcs := []domain.FeedSource{{ID: "a", Name: "A", Publication: "A", URL: "https://a.test/feed", Enabled: true}}
	at := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	path, changed, err := WriteSourceDirectory(dir, domain.BuildSourceDirectory(srcs, nil, nil, at))
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, filepath.Join(dir, SourceDirectoryFile), path)

	// Only generatedAt differs: the file is kept.
	_, changed, err = WriteSourceDirectory(dir, domain.BuildSourceDirectory(srcs, nil, nil, at.Add(time.Hour)))
	require.NoError(t, err)
	assert.False(t, changed)

	// A removed feed disappears.
	srcs = append(srcs, domain.FeedSource{ID: "b", Name: "B", Publication: "B", URL: "https://b.test/feed"})
	_, changed, err = WriteSourceDirectory(dir, domain.BuildSourceDirectory(srcs, nil, nil, at))
	require.NoError(t, err)
	assert.True(t, changed)
	_, _, err = WriteSourceDirectory(dir, domain.BuildSourceDirectory(srcs[1:], nil, nil, at))
	require.NoError(t, err)
	data, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	assert.NotContains(t, string(data), `"id": "a"`)

	// An invalid directory is never written.
	bad := domain.BuildSourceDirectory(srcs, nil, nil, at)
	bad.Summary.Feeds = 99
	_, _, err = WriteSourceDirectory(dir, bad)
	assert.Error(t, err)
}

// The committed fixture is a valid directory covering every feed state.
func TestFixtureSourceDirectoryIsValid(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot, "web", "fixtures", "sources.json"))
	require.NoError(t, err)
	var dir domain.SourceDirectory
	require.NoError(t, json.Unmarshal(data, &dir))
	require.NoError(t, dir.Validate())
	seen := map[domain.FeedStatus]bool{}
	multi := 0
	for _, p := range dir.Publishers {
		if len(p.Items) > 1 {
			multi++
		}
		for _, f := range p.Items {
			seen[f.Health.Status] = true
		}
	}
	assert.Len(t, seen, 5, "fixture covers healthy, no_updates, failed, disabled and not_checked")
	assert.GreaterOrEqual(t, multi, 1, "fixture has a publisher with several feeds")
}
