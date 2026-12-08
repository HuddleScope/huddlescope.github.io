package config

import (
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #408 (UX-07): the source directory projected from the committed
// registry lists every configured feed exactly once, groups feeds by their
// configured publication only, and publishes no credential-bearing URL.
func TestSourceDirectory_CommittedRegistry(t *testing.T) {
	cfg := loadCommittedConfig(t)
	sources := cfg.ToDomain()
	dir := domain.BuildSourceDirectory(sources, nil, cfg.HealthPolicyFor, time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC))
	if err := dir.Validate(); err != nil {
		t.Fatalf("directory of the committed registry is invalid: %v", err)
	}
	if dir.Summary.Feeds != len(cfg.Sources) {
		t.Fatalf("directory lists %d feeds, registry configures %d", dir.Summary.Feeds, len(cfg.Sources))
	}
	t.Logf("committed registry: %d publishers, %d feeds (%d enabled, %d disabled), leagues %v, withheld URLs %v",
		dir.Summary.Publishers, dir.Summary.Feeds, dir.Summary.Enabled, dir.Summary.Disabled, dir.Summary.Leagues, withheldURLs(dir))
	enabled := 0
	for _, s := range sources {
		if s.Enabled {
			enabled++
		}
	}
	if dir.Summary.Enabled != enabled {
		t.Errorf("directory has %d enabled feeds, registry %d", dir.Summary.Enabled, enabled)
	}

	// Publisher identity drift guard: two publications that differ only in
	// case or punctuation are almost certainly one outlet spelt two ways
	// (e.g. "PFF" vs "Pro Football Focus" is caught by review, this catches
	// "NFL.com" vs "NFL com"). Unify the `publication:` values instead.
	seen := map[string]string{}
	for _, p := range dir.Publishers {
		key := strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				return unicode.ToLower(r)
			}
			return -1
		}, p.Name)
		if other, ok := seen[key]; ok {
			t.Errorf("publications %q and %q look like one publisher; use one spelling", other, p.Name)
		}
		seen[key] = p.Name
	}

	for _, p := range dir.Publishers {
		for _, f := range p.Items {
			if f.URL != "" && strings.Contains(strings.ToLower(f.URL), "key=") {
				t.Errorf("feed %s publishes a keyed URL", f.ID)
			}
		}
	}
}

func withheldURLs(dir domain.SourceDirectory) []string {
	var ids []string
	for _, p := range dir.Publishers {
		for _, f := range p.Items {
			if f.URLWithheld {
				ids = append(ids, f.ID)
			}
		}
	}
	return ids
}
