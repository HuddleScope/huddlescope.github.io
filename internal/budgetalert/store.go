package budgetalert

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Store persists the alert State between runs so repeated runs do not spam
// operators (issue #533). The state file is operational data, not site
// data: it holds the deduplication counters and the burn reference only.
type Store struct {
	path string
}

// NewStore returns a store for the given path. An empty path disables
// persistence: callers then keep the state in memory for the process
// lifetime only (useful for tests and one-shot checks).
func NewStore(path string) *Store {
	return &Store{path: path}
}

// Path is the store's file path ("" when persistence is disabled).
func (s *Store) Path() string { return s.path }

// Load reads the persisted state. A missing file yields the zero state and
// no error (first run). A malformed file is an error: the caller decides
// whether to fail or start fresh, but silently discarding alert state would
// defeat deduplication.
func (s *Store) Load() (State, error) {
	if s.path == "" {
		return State{}, nil
	}
	data, err := os.ReadFile(s.path) // #nosec G304: operator-configured alert state path
	if err != nil {
		if os.IsNotExist(err) {
			return State{}, nil
		}
		return State{}, fmt.Errorf("budgetalert: read alert state %q: %w", s.path, err)
	}
	if len(data) == 0 {
		return State{}, nil
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return State{}, fmt.Errorf("budgetalert: parse alert state %q: %w", s.path, err)
	}
	return st, nil
}

// Save writes the state to the file, creating the parent directory. The
// file is operator-private (0600): it holds no secrets, but neither should
// other users read operational counters.
func (s *Store) Save(st State) error {
	if s.path == "" {
		return nil
	}
	if dir := filepath.Dir(s.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("budgetalert: create alert state dir %q: %w", dir, err)
		}
	}
	data, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("budgetalert: marshal alert state: %w", err)
	}
	if err := os.WriteFile(s.path, data, 0o600); err != nil { // #nosec G304: operator-configured alert state path
		return fmt.Errorf("budgetalert: write alert state %q: %w", s.path, err)
	}
	return nil
}
