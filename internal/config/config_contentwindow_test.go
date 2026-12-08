package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #427: the routine content retention window.

func TestContentRetentionDefault(t *testing.T) {
	t.Setenv("HSC_CONTENT_RETENTION_DAYS", "")
	cfg, err := LoadWith("", Overrides{})
	if err != nil {
		t.Fatalf("LoadWith: %v", err)
	}
	if cfg.ContentRetentionDays != domain.DefaultContentRetentionDays {
		t.Errorf("ContentRetentionDays = %d; want %d", cfg.ContentRetentionDays, domain.DefaultContentRetentionDays)
	}
}

func TestContentRetentionEnv(t *testing.T) {
	t.Setenv("HSC_CONTENT_RETENTION_DAYS", "30")
	cfg, err := LoadWith("", Overrides{})
	if err != nil {
		t.Fatalf("LoadWith: %v", err)
	}
	if cfg.ContentRetentionDays != 30 {
		t.Errorf("ContentRetentionDays = %d; want 30", cfg.ContentRetentionDays)
	}
}

func TestContentRetentionFile(t *testing.T) {
	t.Setenv("HSC_CONTENT_RETENTION_DAYS", "")
	path := filepath.Join(t.TempDir(), "config.env")
	if err := os.WriteFile(path, []byte("HSC_CONTENT_RETENTION_DAYS=21\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadWith(path, Overrides{})
	if err != nil {
		t.Fatalf("LoadWith: %v", err)
	}
	if cfg.ContentRetentionDays != 21 {
		t.Errorf("ContentRetentionDays = %d; want 21 from the file", cfg.ContentRetentionDays)
	}
}

func TestContentRetentionFileInvalid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.env")
	if err := os.WriteFile(path, []byte("HSC_CONTENT_RETENTION_DAYS=soon\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadWith(path, Overrides{}); err == nil || !strings.Contains(err.Error(), "HSC_CONTENT_RETENTION_DAYS") {
		t.Errorf("invalid file value: err = %v; want an HSC_CONTENT_RETENTION_DAYS error", err)
	}
}

func TestContentRetentionValidation(t *testing.T) {
	tests := []struct {
		name  string
		cfg   Config
		valid bool
	}{
		{"negative", Config{ContentRetentionDays: -1}, false},
		{"zero is unset", Config{ContentRetentionDays: 0}, true},
		{"within physical retention", Config{ContentRetentionDays: 14, RetentionEnabled: true, RetentionWindowDays: 90}, true},
		{"equal to physical retention", Config{ContentRetentionDays: 90, RetentionEnabled: true, RetentionWindowDays: 90}, true},
		{"beyond physical retention", Config{ContentRetentionDays: 120, RetentionEnabled: true, RetentionWindowDays: 90}, false},
		{"physical retention disabled", Config{ContentRetentionDays: 120, RetentionEnabled: false, RetentionWindowDays: 90}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Fill the unrelated required fields so Validate reports only the
			// content-window rule under test.
			cfg := tt.cfg
			cfg.HeartbeatFile, cfg.FeedsFile, cfg.DataDir, cfg.DataFile, cfg.HugoContentDir = "h", "f", "d", "df", "c"
			cfg.UserAgent, cfg.RequestTimeout = "test/1", time.Second
			cfg.LookbackWindow, cfg.TemporalWindow, cfg.SimilarityThreshold = 0, 48*time.Hour, 0.5
			err := cfg.Validate()
			got := err == nil
			if got != tt.valid {
				t.Errorf("Validate() error = %v; valid = %v, want %v", err, got, tt.valid)
			}
			if !tt.valid && err != nil && !strings.Contains(err.Error(), "ContentRetentionDays") {
				t.Errorf("error %v should mention ContentRetentionDays", err)
			}
		})
	}
}
