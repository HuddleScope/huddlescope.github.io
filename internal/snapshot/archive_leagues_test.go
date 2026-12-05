package snapshot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #313 (ML-08): the site-snapshot manifest records the story count of
// every league section, and an archive whose manifest disagrees with its
// data file is rejected.

// leagueArchive packages a workspace whose snapshot has an NFL section with
// both stories and a CFL section with one of them.
func leagueArchive(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	dataDir, storiesDir := writeWorkspace(t, root, "2026-11-26T12:00:00Z", nil)
	var s domain.Snapshot
	require.NoError(t, json.Unmarshal(validSnapshotJSON(t, "2026-11-26T12:00:00Z"), &s))
	s.Stories[0].Leagues = []string{"nfl", "cfl"}
	s.Stories[1].Leagues = []string{"nfl"}
	s.Leagues = []domain.SnapshotLeague{
		{ID: "cfl", Stories: []string{"s1"}, Latest: []domain.SnapshotArticle{}},
		{ID: "nfl", Stories: []string{"s1", "s2"}, Latest: []domain.SnapshotArticle{}},
	}
	b, err := s.Render()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "homepage.json"), b, 0o644))
	out := filepath.Join(t.TempDir(), "site-snapshot")
	m, _, err := Package(dataDir, storiesDir, out, PackageMeta{})
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"cfl": 1, "nfl": 2}, m.Leagues)
	return out + ".tar.gz"
}

func TestValidate_LeagueCounts(t *testing.T) {
	archive := leagueArchive(t)
	m, _, err := Validate(archive)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"cfl": 1, "nfl": 2}, m.Leagues)

	members := readMembers(t, archive)
	var manifest domain.SnapshotManifest
	require.NoError(t, json.Unmarshal(members["manifest.json"], &manifest))
	manifest.Leagues["cfl"] = 0 // the data file has one CFL story
	b, err := json.Marshal(manifest)
	require.NoError(t, err)
	members["manifest.json"] = b
	buildArchive(t, archive, members, nil)
	_, _, err = Validate(archive)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "league count mismatch")
}

func TestSnapshotManifest_ValidateLeagueCounts(t *testing.T) {
	archive := validArchive(t)
	var manifest domain.SnapshotManifest
	require.NoError(t, json.Unmarshal(readMembers(t, archive)["manifest.json"], &manifest))
	require.NoError(t, manifest.Validate())
	for name, leagues := range map[string]map[string]int{
		"more stories than the snapshot": {"nfl": manifest.Stories + 1},
		"negative count":                 {"nfl": -1},
		"invalid ID":                     {"NFL": 1},
	} {
		manifest.Leagues = leagues
		assert.Error(t, manifest.Validate(), name)
	}
}
