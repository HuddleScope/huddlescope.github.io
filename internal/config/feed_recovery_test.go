package config

import (
	"path/filepath"
	"testing"
	"time"
)

// TestRepoEnabledSourcesAreNotRestricted guards RSS-ACCESS-05 (#330): a feed
// the access audit found restricted or retired stays disabled, so no explicit
// publisher restriction is bypassed by flipping `enabled` alone. Re-enabling
// one needs new evidence and a changed disposition (docs/feed-recovery.md).
func TestRepoEnabledSourcesAreNotRestricted(t *testing.T) {
	c := Config{SourcesFile: filepath.Join("..", "..", "conf", "sources")}
	sources, err := c.loadSourcesFromYAML()
	if err != nil {
		t.Fatalf("conf/sources/: %v", err)
	}
	for _, s := range sources {
		if !s.Enabled {
			continue
		}
		if s.AcceptableUse == "restricted" {
			t.Errorf("%s: enabled but acceptable_use is restricted", s.ID)
		}
		if s.Verification == "restricted" || s.Verification == "retired" {
			t.Errorf("%s: enabled but verification is %q", s.ID, s.Verification)
		}
	}
}

// TestRepoRecoveredFeedsArePolledConservatively pins the wave-1 settings of
// the feeds re-enabled by #330: at most hourly, with license notes recorded.
// espn-nfl was rolled back on 2026-12-13 and re-enabled on 2026-12-15 in the
// bulk wave (docs/feed-recovery.md); it remains bound by these limits.
func TestRepoRecoveredFeedsArePolledConservatively(t *testing.T) {
	c := Config{SourcesFile: filepath.Join("..", "..", "conf", "sources")}
	sources, err := c.loadSourcesFromYAML()
	if err != nil {
		t.Fatalf("conf/sources/: %v", err)
	}
	byID := map[string]Source{}
	for _, s := range sources {
		byID[s.ID] = s
	}
	for _, id := range []string{"espn-nfl", "awfulannouncing"} {
		s, ok := byID[id]
		if !ok {
			t.Fatalf("%s missing from conf/sources/", id)
		}
		if !s.Enabled {
			continue // rolled back: disabling is always allowed
		}
		if s.PollInterval < time.Hour {
			t.Errorf("%s: poll_interval %s; recovered feeds poll at most hourly", id, s.PollInterval)
		}
		if s.License == "" || s.AcceptableUse != "allowed" {
			t.Errorf("%s: needs license notes and acceptable_use: allowed", id)
		}
	}
}
