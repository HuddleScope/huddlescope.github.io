package hugo

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// SourceDirectoryFile is the Hugo data file of the source directory
// (issue #408 / UX-07), next to homepage.json.
const SourceDirectoryFile = "sources.json"

// WriteSourceDirectory validates the source directory and writes it to
// dataDir/sources.json atomically (temp file + rename). When only
// generatedAt would change, the existing file is kept and changed is false.
func WriteSourceDirectory(dataDir string, dir domain.SourceDirectory) (path string, changed bool, err error) {
	if err := dir.Validate(); err != nil {
		return "", false, fmt.Errorf("source directory validation failed: %w", err)
	}
	rendered, err := dir.Render()
	if err != nil {
		return "", false, err
	}
	path = filepath.Join(dataDir, SourceDirectoryFile)
	// #nosec G304: path is the operator-controlled data dir + a fixed file name
	if existing, rerr := os.ReadFile(path); rerr == nil {
		var prev domain.SourceDirectory
		if json.Unmarshal(existing, &prev) == nil && prev.ContentEqual(dir) {
			return path, false, nil
		}
	}
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		return "", false, fmt.Errorf("mkdir %s: %w", dataDir, err)
	}
	tmp := path + ".tmp"
	// #nosec G306: the source directory is public static site data and must stay world-readable
	if err := os.WriteFile(tmp, rendered, 0o644); err != nil {
		return "", false, fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return "", false, fmt.Errorf("rename %s: %w", tmp, err)
	}
	return path, true, nil
}
