// Package config provides configuration loading and validation.
package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

func TestLoad(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.LogLevel != "info" {
		t.Errorf("LogLevel = %q; want %q", cfg.LogLevel, "info")
	}
	if cfg.UserAgent != domain.DefaultFeedUserAgent {
		t.Errorf("UserAgent = %q; want %q", cfg.UserAgent, domain.DefaultFeedUserAgent)
	}
	if cfg.RequestTimeout != 30*time.Second {
		t.Errorf("RequestTimeout = %v; want %v", cfg.RequestTimeout, 30*time.Second)
	}
	if cfg.HugoBaseURL != "https://huddlescope.github.io/" {
		t.Errorf("HugoBaseURL = %q; want %q", cfg.HugoBaseURL, "https://huddlescope.github.io/")
	}
	if cfg.StorageBackend != "memory" {
		t.Errorf("StorageBackend = %q; want %q", cfg.StorageBackend, "memory")
	}
	if cfg.Env != "dev" {
		t.Errorf("Env = %q; want %q", cfg.Env, "dev")
	}
	if len(cfg.Sources) != 0 {
		t.Errorf("Sources = %v; want empty", cfg.Sources)
	}
}

func TestLoadEmptyConfigFile(t *testing.T) {
	// Empty string = no file, should use defaults
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load('') error = %v; want nil", err)
	}
	if cfg.LogLevel != "info" {
		t.Errorf("LogLevel = %q; want %q", cfg.LogLevel, "info")
	}
}

func TestLoadPathVarsDefaults(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load(\"\") error = %v; want nil", err)
	}
	if cfg.HeartbeatFile != defaultHeartbeatFile {
		t.Errorf("HeartbeatFile = %q; want default %q", cfg.HeartbeatFile, defaultHeartbeatFile)
	}
	if cfg.FeedsFile != defaultFeedsFile {
		t.Errorf("FeedsFile = %q; want default %q", cfg.FeedsFile, defaultFeedsFile)
	}
	if cfg.DataDir != defaultDataDir {
		t.Errorf("DataDir = %q; want default %q", cfg.DataDir, defaultDataDir)
	}
	if cfg.HugoContentDir != defaultHugoContentDir {
		t.Errorf("HugoContentDir = %q; want default %q", cfg.HugoContentDir, defaultHugoContentDir)
	}
	if cfg.DataFile != defaultDataFile {
		t.Errorf("DataFile = %q; want default %q", cfg.DataFile, defaultDataFile)
	}
}

func TestLoadPathVarsFromEnv(t *testing.T) {
	t.Setenv("HSC_HEARTBEAT_FILE", "tmp/heartbeat.json")
	t.Setenv("HSC_FEEDS_FILE", "tmp/feeds.json")
	t.Setenv("HSC_DATA_DIR", "tmp/data")
	t.Setenv("HSC_HUGO_CONTENT_DIR", "tmp/content")
	t.Setenv("HSC_DATA_FILE", "snap.json")

	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load(\"\") error = %v; want nil", err)
	}
	if cfg.HeartbeatFile != "tmp/heartbeat.json" {
		t.Errorf("HeartbeatFile = %q; want env override %q", cfg.HeartbeatFile, "tmp/heartbeat.json")
	}
	if cfg.FeedsFile != "tmp/feeds.json" {
		t.Errorf("FeedsFile = %q; want env override %q", cfg.FeedsFile, "tmp/feeds.json")
	}
	if cfg.DataDir != "tmp/data" {
		t.Errorf("DataDir = %q; want env override %q", cfg.DataDir, "tmp/data")
	}
	if cfg.HugoContentDir != "tmp/content" {
		t.Errorf("HugoContentDir = %q; want env override %q", cfg.HugoContentDir, "tmp/content")
	}
	if cfg.DataFile != "snap.json" {
		t.Errorf("DataFile = %q; want env override %q", cfg.DataFile, "snap.json")
	}
}

func TestLoadPathVarsFromEnvFile(t *testing.T) {
	tmpDir := t.TempDir()
	envFile := filepath.Join(tmpDir, ".env")

	content := `HSC_HEARTBEAT_FILE=file/heartbeat.json
HSC_FEEDS_FILE=file/feeds.json
HSC_DATA_DIR=file/data
HSC_HUGO_CONTENT_DIR=file/content
HSC_DATA_FILE=file-homepage.json
`
	if err := os.WriteFile(envFile, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg, err := Load(envFile)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.HeartbeatFile != "file/heartbeat.json" {
		t.Errorf("HeartbeatFile = %q; want file value %q", cfg.HeartbeatFile, "file/heartbeat.json")
	}
	if cfg.FeedsFile != "file/feeds.json" {
		t.Errorf("FeedsFile = %q; want file value %q", cfg.FeedsFile, "file/feeds.json")
	}
	if cfg.DataDir != "file/data" {
		t.Errorf("DataDir = %q; want file value %q", cfg.DataDir, "file/data")
	}
	if cfg.HugoContentDir != "file/content" {
		t.Errorf("HugoContentDir = %q; want file value %q", cfg.HugoContentDir, "file/content")
	}
	if cfg.DataFile != "file-homepage.json" {
		t.Errorf("DataFile = %q; want file value %q", cfg.DataFile, "file-homepage.json")
	}
}

func TestLoadPathVarsEnvBeatsFile(t *testing.T) {
	tmpDir := t.TempDir()
	envFile := filepath.Join(tmpDir, ".env")

	content := `HSC_HEARTBEAT_FILE=file/heartbeat.json
HSC_FEEDS_FILE=file/feeds.json
HSC_DATA_DIR=file/data
HSC_HUGO_CONTENT_DIR=file/content
HSC_DATA_FILE=file-homepage.json
`
	if err := os.WriteFile(envFile, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	// Env vars must override the config file values
	t.Setenv("HSC_HEARTBEAT_FILE", "env/heartbeat.json")
	t.Setenv("HSC_DATA_DIR", "env/data")
	t.Setenv("HSC_HUGO_CONTENT_DIR", "env/content")

	cfg, err := Load(envFile)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.HeartbeatFile != "env/heartbeat.json" {
		t.Errorf("HeartbeatFile = %q; want env override %q", cfg.HeartbeatFile, "env/heartbeat.json")
	}
	if cfg.FeedsFile != "file/feeds.json" {
		t.Errorf("FeedsFile = %q; want file value (not set in env) %q", cfg.FeedsFile, "file/feeds.json")
	}
	if cfg.DataDir != "env/data" {
		t.Errorf("DataDir = %q; want env override %q", cfg.DataDir, "env/data")
	}
	if cfg.HugoContentDir != "env/content" {
		t.Errorf("HugoContentDir = %q; want env override %q", cfg.HugoContentDir, "env/content")
	}
	if cfg.DataFile != "file-homepage.json" {
		t.Errorf("DataFile = %q; want file value (not set in env) %q", cfg.DataFile, "file-homepage.json")
	}
}

func TestLoadExplicitMissingFile(t *testing.T) {
	// Explicit non-existent file should return error
	_, err := Load("/nonexistent/.env")
	if err == nil {
		t.Fatalf("Load('/nonexistent/.env') error = nil; want error for missing explicit file")
	}
	if err.Error() == "" || !contains(err.Error(), "not found") {
		t.Errorf("Load('/nonexistent/.env') error = %v; want 'not found'", err)
	}
}

func TestLoadFromEnv(t *testing.T) {
	// Set env vars and load
	_ = os.Setenv("HSC_LOG_LEVEL", "debug")
	_ = os.Setenv("HSC_USER_AGENT", "test-agent/1.0")
	_ = os.Setenv("HSC_REQUEST_TIMEOUT", "60s")
	_ = os.Setenv("HSC_HUGO_BASE_URL", "http://localhost:1313")
	_ = os.Setenv("HSC_STORAGE_BACKEND", "turso")
	_ = os.Setenv("HSC_ENV", "production")
	_ = os.Setenv("TURSO_DATABASE_URL", "test-db")
	_ = os.Setenv("TURSO_AUTH_TOKEN", "test-token")
	defer func() {
		_ = os.Unsetenv("HSC_LOG_LEVEL")
		_ = os.Unsetenv("HSC_USER_AGENT")
		_ = os.Unsetenv("HSC_REQUEST_TIMEOUT")
		_ = os.Unsetenv("HSC_HUGO_BASE_URL")
		_ = os.Unsetenv("HSC_STORAGE_BACKEND")
		_ = os.Unsetenv("HSC_ENV")
		_ = os.Unsetenv("TURSO_DATABASE_URL")
		_ = os.Unsetenv("TURSO_AUTH_TOKEN")
	}()

	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.LogLevel != "debug" {
		t.Errorf("LogLevel = %q; want %q", cfg.LogLevel, "debug")
	}
	if cfg.UserAgent != "test-agent/1.0" {
		t.Errorf("UserAgent = %q; want %q", cfg.UserAgent, "test-agent/1.0")
	}
	if cfg.RequestTimeout != 60*time.Second {
		t.Errorf("RequestTimeout = %v; want %v", cfg.RequestTimeout, 60*time.Second)
	}
	if cfg.HugoBaseURL != "http://localhost:1313" {
		t.Errorf("HugoBaseURL = %q; want %q", cfg.HugoBaseURL, "http://localhost:1313")
	}
	if cfg.StorageBackend != "turso" {
		t.Errorf("StorageBackend = %q; want %q", cfg.StorageBackend, "turso")
	}
	if cfg.Env != "production" {
		t.Errorf("Env = %q; want %q", cfg.Env, "production")
	}
	if cfg.TursoDatabaseURL != "test-db" {
		t.Errorf("TursoDatabaseURL = %q; want %q", cfg.TursoDatabaseURL, "test-db")
	}
	if cfg.TursoAuthToken != "test-token" {
		t.Errorf("TursoAuthToken = %q; want %q", cfg.TursoAuthToken, "test-token")
	}
}

func TestLoadFile(t *testing.T) {
	tmpDir := t.TempDir()
	envFile := filepath.Join(tmpDir, ".env")

	content := `# Test environment file
HSC_LOG_LEVEL=warn
HSC_USER_AGENT=file-agent/1.0
HSC_REQUEST_TIMEOUT=45s
HSC_HUGO_BASE_URL=http://example.com
HSC_STORAGE_BACKEND=sqlite-file
HSC_ENV=dev
`
	if err := os.WriteFile(envFile, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg, err := Load(envFile)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.LogLevel != "warn" {
		t.Errorf("LogLevel = %q; want %q", cfg.LogLevel, "warn")
	}
	if cfg.UserAgent != "file-agent/1.0" {
		t.Errorf("UserAgent = %q; want %q", cfg.UserAgent, "file-agent/1.0")
	}
	if cfg.RequestTimeout != 45*time.Second {
		t.Errorf("RequestTimeout = %v; want %v", cfg.RequestTimeout, 45*time.Second)
	}
	if cfg.HugoBaseURL != "http://example.com" {
		t.Errorf("HugoBaseURL = %q; want %q", cfg.HugoBaseURL, "http://example.com")
	}
	if cfg.StorageBackend != "sqlite-file" {
		t.Errorf("StorageBackend = %q; want %q", cfg.StorageBackend, "sqlite-file")
	}
	if cfg.Env != "dev" {
		t.Errorf("Env = %q; want %q", cfg.Env, "dev")
	}
}

func TestLoadFileInvalidDuration(t *testing.T) {
	tmpDir := t.TempDir()
	envFile := filepath.Join(tmpDir, ".env")

	content := `HSC_REQUEST_TIMEOUT=invalid`
	if err := os.WriteFile(envFile, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	_, err := Load(envFile)
	if err == nil {
		t.Fatalf("Load() error = nil; want invalid duration error")
	}
	if !contains(err.Error(), "invalid duration") {
		t.Errorf("Load() error = %v; want 'invalid duration'", err)
	}
}

func TestLoadFileInvalidLine(t *testing.T) {
	tmpDir := t.TempDir()
	envFile := filepath.Join(tmpDir, ".env")

	content := `HSC_LOG_LEVEL=warn
invalid line without equals
`
	if err := os.WriteFile(envFile, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	_, err := Load(envFile)
	if err == nil {
		t.Fatalf("Load() error = nil; want invalid line error")
	}
	if !contains(err.Error(), "invalid line") {
		t.Errorf("Load() error = %v; want 'invalid line'", err)
	}
}

func TestLoadFromEnvPrecedence(t *testing.T) {
	tmpDir := t.TempDir()
	envFile := filepath.Join(tmpDir, ".env")

	content := `HSC_LOG_LEVEL=file_level
HSC_USER_AGENT=file_agent
`
	if err := os.WriteFile(envFile, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	// Set env var override with valid log level
	_ = os.Setenv("HSC_LOG_LEVEL", "warn")
	defer func() { _ = os.Unsetenv("HSC_LOG_LEVEL") }()

	cfg, err := Load(envFile)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	// Env vars should override file
	if cfg.LogLevel != "warn" {
		t.Errorf("LogLevel = %q; want env override %q", cfg.LogLevel, "warn")
	}
	if cfg.UserAgent != "file_agent" {
		t.Errorf("UserAgent = %q; want file value %q", cfg.UserAgent, "file_agent")
	}
}

func TestLoadSources(t *testing.T) {
	tmpDir := t.TempDir()
	envFile := filepath.Join(tmpDir, ".env")

	content := `HSC_SOURCES=nfl-news,NFL News,http://example.com,300
`
	if err := os.WriteFile(envFile, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg, err := Load(envFile)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if len(cfg.Sources) != 1 {
		t.Fatalf("Sources = %v; want 1", len(cfg.Sources))
	}
	if cfg.Sources[0].ID != "nfl-news" {
		t.Errorf("Sources[0].ID = %q; want %q", cfg.Sources[0].ID, "nfl-news")
	}
	if cfg.Sources[0].Name != "NFL News" {
		t.Errorf("Sources[0].Name = %q; want %q", cfg.Sources[0].Name, "NFL News")
	}
	if cfg.Sources[0].URL != "http://example.com" {
		t.Errorf("Sources[0].URL = %q; want %q", cfg.Sources[0].URL, "http://example.com")
	}
	if cfg.Sources[0].FetchSeconds != 300 {
		t.Errorf("Sources[0].FetchSeconds = %d; want %d", cfg.Sources[0].FetchSeconds, 300)
	}
}

func TestLoadSourcesMultiple(t *testing.T) {
	tmpDir := t.TempDir()
	envFile := filepath.Join(tmpDir, ".env")

	content := `HSC_SOURCES=nfl-news,NFL News,http://example.com,300;nfl-updates,NFL Updates,http://other.com
`
	if err := os.WriteFile(envFile, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg, err := Load(envFile)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if len(cfg.Sources) != 2 {
		t.Fatalf("Sources = %v; want 2", len(cfg.Sources))
	}

	if cfg.Sources[0].ID != "nfl-news" {
		t.Errorf("Sources[0].ID = %q; want %q", cfg.Sources[0].ID, "nfl-news")
	}
	if cfg.Sources[1].ID != "nfl-updates" {
		t.Errorf("Sources[1].ID = %q; want %q", cfg.Sources[1].ID, "nfl-updates")
	}
	if cfg.Sources[1].FetchSeconds != 15*60 {
		t.Errorf("Sources[1].FetchSeconds = %d; want %d (default)", cfg.Sources[1].FetchSeconds, 15*60)
	}
}

func TestLoadSourcesDuplicateID(t *testing.T) {
	tmpDir := t.TempDir()
	envFile := filepath.Join(tmpDir, ".env")

	content := `HSC_SOURCES=nfl-news,News,http://a.com;nfl-news,Duplicate,http://b.com
`
	if err := os.WriteFile(envFile, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	_, err := Load(envFile)
	if err == nil {
		t.Fatalf("Load() error = nil; want duplicate ID error")
	}
	if !contains(err.Error(), "duplicate") {
		t.Errorf("Load() error = %v; want 'duplicate'", err)
	}
}

func TestLoadSourcesInvalidURL(t *testing.T) {
	tmpDir := t.TempDir()
	envFile := filepath.Join(tmpDir, ".env")

	content := `HSC_SOURCES=nfl-news,News,not-a-url
`
	if err := os.WriteFile(envFile, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	_, err := Load(envFile)
	if err == nil {
		t.Fatalf("Load() error = nil; want invalid URL error")
	}
	if !contains(err.Error(), "URL") {
		t.Errorf("Load() error = %v; want 'URL'", err)
	}
}

func TestLoadSourcesEnvOverride(t *testing.T) {
	tmpDir := t.TempDir()
	envFile := filepath.Join(tmpDir, ".env")

	content := `HSC_SOURCES=file-sources,File,http://file.com
`
	if err := os.WriteFile(envFile, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	_ = os.Setenv("HSC_SOURCES", "env-sources,Env,http://env.com")
	defer func() { _ = os.Unsetenv("HSC_SOURCES") }()

	cfg, err := Load(envFile)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if len(cfg.Sources) != 1 || cfg.Sources[0].ID != "env-sources" {
		t.Errorf("Sources = %v; want env override", cfg.Sources)
	}
}

func TestParseSourcesRaw(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		errMatch  string
		wantCount int
	}{
		{"empty", "", "", 0},
		{"single", "id,name,http://url.com", "", 1},
		{"multiple", "id1,name1,http://a.com;id2,name2,http://b.com", "", 2},
		{"with-interval", "id,name,http://url.com,300", "", 1},
		{"whitespace", "  id  ,  name  ,  http://url.com  ,  300  ", "", 1},
		{"empty-id", ",name,http://url.com", "empty ID", 0},
		{"invalid-url", "id,name,not-a-url", "URL", 0},
		{"duplicate", "id,name,http://a.com;id,dup,http://b.com", "duplicate", 0},
		{"interval-parse", "id,name,http://url.com,invalid", "interval", 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{}
			err := cfg.parseSourcesRaw(tt.raw)
			if tt.errMatch == "" {
				if err != nil {
					t.Errorf("parseSourcesRaw(%q) error = %v; want nil", tt.raw, err)
				}
				if len(cfg.Sources) != tt.wantCount {
					t.Errorf("len(Sources) = %d; want %d", len(cfg.Sources), tt.wantCount)
				}
			} else {
				if err == nil {
					t.Errorf("parseSourcesRaw(%q) error = nil; want error containing %q", tt.raw, tt.errMatch)
				} else if !contains(err.Error(), tt.errMatch) {
					t.Errorf("parseSourcesRaw(%q) error = %v; want error containing %q", tt.raw, err, tt.errMatch)
				}
			}
		})
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name     string
		cfg      Config
		valid    bool
		errMatch string
	}{
		{"valid-dev", Config{LogLevel: "info", UserAgent: "test/1", RequestTimeout: 30 * time.Second, HugoBaseURL: "https://example.com", HeartbeatFile: "web/data/heartbeat.json", FeedsFile: "web/data/feeds.json", DataDir: "web/data", DataFile: "homepage.json", HugoContentDir: "web/content", SimilarityThreshold: 0.5, TemporalWindow: 48 * time.Hour}, true, ""},
		{"valid-production", Config{LogLevel: "info", UserAgent: "test/1", RequestTimeout: 30 * time.Second, HugoBaseURL: "https://example.com", StorageBackend: "turso", TursoDatabaseURL: "db", TursoAuthToken: "token", Env: "production", HeartbeatFile: "web/data/heartbeat.json", FeedsFile: "web/data/feeds.json", DataDir: "web/data", DataFile: "homepage.json", HugoContentDir: "web/content", SimilarityThreshold: 0.5, TemporalWindow: 48 * time.Hour}, true, ""},
		{"invalid-log-level", Config{LogLevel: "invalid"}, false, "invalid log level"},
		{"empty-user-agent", Config{UserAgent: ""}, false, "UserAgent"},
		{"empty-heartbeat-file", Config{HeartbeatFile: ""}, false, "HeartbeatFile"},
		{"empty-feeds-file", Config{FeedsFile: ""}, false, "FeedsFile"},
		{"empty-data-dir", Config{DataDir: ""}, false, "DataDir"},
		{"empty-content-dir", Config{HugoContentDir: ""}, false, "HugoContentDir"},
		{"empty-data-file", Config{DataFile: ""}, false, "DataFile"},
		{"long-user-agent", Config{UserAgent: strings.Repeat("a", 513)}, false, "UserAgent too long"},
		{"invalid-timeout-zero", Config{RequestTimeout: 0}, false, "RequestTimeout"},
		{"invalid-timeout-negative", Config{RequestTimeout: -1 * time.Second}, false, "RequestTimeout"},
		{"invalid-hugo-url", Config{HugoBaseURL: "ftp://example.com"}, false, "HugoBaseURL"},
		{"invalid-storage-backend", Config{StorageBackend: "unknown"}, false, "StorageBackend"},
		{"production-missing-storage", Config{Env: "production", TursoDatabaseURL: "db", TursoAuthToken: "token"}, false, "StorageBackend"},
		{"production-missing-db", Config{StorageBackend: "turso", Env: "production", TursoAuthToken: "token"}, false, "TURSO_DATABASE_URL"},
		{"production-missing-token", Config{StorageBackend: "turso", Env: "production", TursoDatabaseURL: "db"}, false, "TURSO_AUTH_TOKEN"},
		{"sources-empty-id", Config{Sources: []Source{{Name: "n", URL: "http://x.com"}}}, false, "empty ID"},
		{"sources-empty-url", Config{Sources: []Source{{ID: "id", Name: "n"}}}, false, "empty URL"},
		{"sources-invalid-url", Config{Sources: []Source{{ID: "id", Name: "n", URL: "not-a-url"}}}, false, "URL"},
		{"sources-invalid-scheme", Config{Sources: []Source{{ID: "id", Name: "n", URL: "ftp://x.com"}}}, false, "http or https"},
		{"sources-negative-interval", Config{Sources: []Source{{ID: "id", Name: "n", URL: "http://x.com", FetchSeconds: -1}}}, false, "FetchSeconds"},
		{"invalid-env", Config{Env: "unknown"}, false, "env must be"},
		{"all-errors-collected", Config{LogLevel: "bad", UserAgent: "", RequestTimeout: 0, StorageBackend: "bad", Env: "production"}, false, "UserAgent"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.Validate()
			if tt.valid && err != nil {
				t.Errorf("Validate() error = %v; want nil", err)
			}
			if !tt.valid && err == nil {
				t.Errorf("Validate() error = nil; want error containing %q", tt.errMatch)
			}
			if !tt.valid && err != nil && !contains(err.Error(), tt.errMatch) {
				t.Errorf("Validate() error = %v; want error containing %q", err, tt.errMatch)
			}
		})
	}
}

func TestValidateErrorsJoin(t *testing.T) {
	cfg := Config{
		LogLevel:       "invalid",
		UserAgent:      "",
		RequestTimeout: 0,
		StorageBackend: "unknown",
	}
	err := cfg.Validate()
	if err == nil {
		t.Fatalf("Validate() error = nil; want errors")
	}
	// Count occurrences of expected error strings
	errStr := err.Error()
	count := 0
	for _, substr := range []string{"log level", "UserAgent", "RequestTimeout", "StorageBackend"} {
		if contains(errStr, substr) {
			count++
		}
	}
	if count < 4 {
		t.Errorf("Validate() error = %v; should contain all 4 error parts", err)
	}
}

func TestMarshalJSON(t *testing.T) {
	cfg := Config{
		TursoAuthToken: "secret-token-123",
		LogLevel:       "info",
		FeedsFile:      "web/data/feeds.json",
		DataDir:        "web/data",
		DataFile:       "homepage.json",
		HugoContentDir: "web/content",
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}

	var result map[string]interface{}
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}

	// Token should not appear in JSON output
	tokenVal := result["TursoAuthToken"]
	if tokenVal != nil && tokenVal != "" && tokenVal != "******" {
		t.Errorf("json.Marshal() TursoAuthToken = %v; should be redacted", tokenVal)
	}

	// Other fields should be present
	if result["LogLevel"] != "info" {
		t.Errorf("json.Marshal() LogLevel = %v; want %q", result["LogLevel"], "info")
	}

	// Non-secret path fields should be exposed
	if result["FeedsFile"] != "web/data/feeds.json" {
		t.Errorf("json.Marshal() FeedsFile = %v; want %q", result["FeedsFile"], "web/data/feeds.json")
	}
	if result["DataDir"] != "web/data" {
		t.Errorf("json.Marshal() DataDir = %v; want %q", result["DataDir"], "web/data")
	}
	if result["DataFile"] != "homepage.json" {
		t.Errorf("json.Marshal() DataFile = %v; want %q", result["DataFile"], "homepage.json")
	}
	if result["HugoContentDir"] != "web/content" {
		t.Errorf("json.Marshal() HugoContentDir = %v; want %q", result["HugoContentDir"], "web/content")
	}
}

func TestMarshalJSONNoSecret(t *testing.T) {
	cfg := Config{
		TursoAuthToken: "my-secret-token",
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}

	// Check that the raw bytes don't contain the secret
	if bytes.Contains(data, []byte("my-secret-token")) {
		t.Errorf("json.Marshal() contains secret in output: %s", string(data))
	}
}

func TestRedacted(t *testing.T) {
	cfg := Config{
		TursoAuthToken:   "secret",
		TursoDatabaseURL: "https://db.example.com",
		LogLevel:         "debug",
	}
	redacted := cfg.Redacted()

	if redacted.TursoAuthToken != "***" {
		t.Errorf("Redacted().TursoAuthToken = %q; want %q", redacted.TursoAuthToken, "***")
	}
	if redacted.TursoDatabaseURL != "https://db.example.com" {
		t.Errorf("Redacted().TursoDatabaseURL = %q; want original", redacted.TursoDatabaseURL)
	}
	if redacted.LogLevel != "debug" {
		t.Errorf("Redacted().LogLevel = %q; want original", redacted.LogLevel)
	}

	// Original should be unchanged
	if cfg.TursoAuthToken != "secret" {
		t.Errorf("Original Config.TursoAuthToken = %q; should be unchanged", cfg.TursoAuthToken)
	}
}

func TestIdempotencyLoad(t *testing.T) {
	tmpDir := t.TempDir()
	envFile := filepath.Join(tmpDir, ".env")

	content := `HSC_LOG_LEVEL=warn
HSC_USER_AGENT=test-agent
`
	if err := os.WriteFile(envFile, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg1, err1 := Load(envFile)
	cfg2, err2 := Load(envFile)

	if err1 != nil || err2 != nil {
		t.Fatalf("Load() errors: err1=%v, err2=%v", err1, err2)
	}

	if !reflect.DeepEqual(cfg1, cfg2) {
		t.Errorf("Load() not idempotent: cfg1 != cfg2")
	}
}

func TestIdempotencyValidate(t *testing.T) {
	cfg := Config{
		LogLevel:       "invalid",
		UserAgent:      "",
		RequestTimeout: 0,
	}
	err1 := cfg.Validate()
	err2 := cfg.Validate()

	if err1.Error() != err2.Error() {
		t.Errorf("Validate() not idempotent: err1=%v, err2=%v", err1, err2)
	}
}

func TestLoadFileMissing(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load(\"\") error = %v; want nil for empty path", err)
	}
	if cfg.LogLevel != "info" {
		t.Errorf("LogLevel = %q; want default %q", cfg.LogLevel, "info")
	}
}

func TestTrimComment(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"key=value", "key=value"},
		{"key=value # comment", "key=value"},
		{"# full comment", ""},
		{"  key=value  # comment  ", "key=value"},
		{"key=value#no-space", "key=value"},
	}

	for _, tt := range tests {
		result := trimComment(tt.input)
		if result != tt.expected {
			t.Errorf("trimComment(%q) = %q; want %q", tt.input, result, tt.expected)
		}
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > len(substr) && findSubstring(s, substr))
}

func findSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// TestParseSourcesRawExtendedFields tests the extended field parsing.
func TestParseSourcesRawExtendedFields(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		errMatch  string
		wantCount int
		checks    func([]Source)
	}{
		{
			"basic only",
			"id,name,http://url.com",
			"", 1,
			func(srcs []Source) {
				if len(srcs) != 1 || srcs[0].ID != "id" {
					t.Errorf("basic: parsed incorrectly")
				}
			},
		},
		{
			"with interval",
			"id,name,http://url.com,300",
			"", 1,
			func(srcs []Source) {
				if srcs[0].FetchSeconds != 300 {
					t.Errorf("FetchSeconds = %d; want 300", srcs[0].FetchSeconds)
				}
			},
		},
		{
			"with all fields",
			"espn-nfl,ESPN NFL,https://espn.com/nfl/rss,300,1,true,ESPN,en,60,RSS syndication permitted,allowed",
			"", 1,
			func(srcs []Source) {
				src := srcs[0]
				if src.ID != "espn-nfl" {
					t.Errorf("ID = %s; want espn-nfl", src.ID)
				}
				if src.Publication != "ESPN" {
					t.Errorf("Publication = %s; want ESPN", src.Publication)
				}
				if src.Priority != 1 {
					t.Errorf("Priority = %d; want 1", src.Priority)
				}
				if !src.Enabled {
					t.Error("Enabled = false; want true")
				}
				if src.Language != "en" {
					t.Errorf("Language = %s; want en", src.Language)
				}
				if src.Timeout != 60 {
					t.Errorf("Timeout = %d; want 60", src.Timeout)
				}
				if src.License != "RSS syndication permitted" {
					t.Errorf("License = %s; want RSS syndication permitted", src.License)
				}
				if src.AcceptableUse != "allowed" {
					t.Errorf("AcceptableUse = %s; want allowed", src.AcceptableUse)
				}
			},
		},
		{
			"only required and enabled",
			"id,name,http://url.com,0,0,false",
			"", 1,
			func(srcs []Source) {
				if srcs[0].Enabled {
					t.Error("Enabled should be false")
				}
			},
		},
		{
			"invalid enabled value",
			"id,name,http://url.com,0,0,maybe", // enabled=maybe (invalid)
			"enabled", 0,
			func(srcs []Source) {},
		},
		{
			"invalid accept-use",
			"id,name,http://url.com,0,0,false,\"\",en,0,,invalid", // priority=0, enabled=false, pub="", lang=en, timeout=0, license="", accept-use=invalid
			"accept-use", 0,
			func(srcs []Source) {},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{}
			err := cfg.parseSourcesRaw(tt.raw)
			if tt.errMatch == "" {
				if err != nil {
					t.Errorf("parseSourcesRaw(%q) error = %v; want nil", tt.raw, err)
				}
				if len(cfg.Sources) != tt.wantCount {
					t.Errorf("len(Sources) = %d; want %d", len(cfg.Sources), tt.wantCount)
				}
				if tt.checks != nil {
					tt.checks(cfg.Sources)
				}
			} else {
				if err == nil {
					t.Errorf("parseSourcesRaw(%q) error = nil; want error containing %q", tt.raw, tt.errMatch)
				} else if !contains(err.Error(), tt.errMatch) {
					t.Errorf("parseSourcesRaw(%q) error = %v; want error containing %q", tt.raw, err, tt.errMatch)
				}
			}
		})
	}
}

// TestConfig_ToDomain tests the ToDomain mapping.
func TestConfig_ToDomain(t *testing.T) {
	cfg := Config{
		Sources: []Source{
			{
				ID:            "test",
				URL:           "https://example.com",
				Publication:   "Test Publication",
				Priority:      1,
				Enabled:       true,
				Language:      "en",
				Timeout:       60,
				License:       "Free to syndicate",
				AcceptableUse: "allowed",
			},
		},
	}

	domainSrcs := cfg.ToDomain()
	if len(domainSrcs) != 1 {
		t.Fatalf("ToDomain() returned %d sources; want 1", len(domainSrcs))
	}

	dom := domainSrcs[0]
	if dom.ID != "test" {
		t.Errorf("domain ID = %s; want test", dom.ID)
	}
	if dom.Publication != "Test Publication" {
		t.Errorf("domain Publication = %s; want Test Publication", dom.Publication)
	}
	if dom.Priority != 1 {
		t.Errorf("domain Priority = %d; want 1", dom.Priority)
	}
	if !dom.Enabled {
		t.Error("domain Enabled = false; want true")
	}
	if dom.Language != "en" {
		t.Errorf("domain Language = %s; want en", dom.Language)
	}
	if dom.Timeout != 60*time.Second {
		t.Errorf("domain Timeout = %v; want 60s", dom.Timeout)
	}
	if dom.License != "Free to syndicate" {
		t.Errorf("domain License = %s; want Free to syndicate", dom.License)
	}
	if dom.AcceptableUse != domain.AcceptanceAllowed {
		t.Errorf("domain AcceptableUse = %s; want allowed", dom.AcceptableUse.String())
	}
}

func TestSourceRegistry(t *testing.T) {
	cfg := Config{
		Sources: []Source{
			{ID: "espn-nfl", Name: "ESPN", URL: "https://espn.com/nfl/rss", Publication: "ESPN NFL", Priority: 1, Enabled: true, AcceptableUse: "allowed"},
			{ID: "cbs-nfl", Name: "CBS", URL: "https://cbs.com/nfl/rss", Priority: 2, Enabled: false, AcceptableUse: "allowed"},
		},
	}

	reg := cfg.SourceRegistry()
	if reg == nil {
		t.Fatal("SourceRegistry() returned nil")
	}
	if reg.Count() != 2 {
		t.Errorf("Count() = %d; want 2", reg.Count())
	}
	if reg.CountEnabled() != 1 {
		t.Errorf("CountEnabled() = %d; want 1", reg.CountEnabled())
	}
	src, ok := reg.Get("espn-nfl")
	if !ok {
		t.Fatal("Get(\"espn-nfl\") not found")
	}
	if src.Publication != "ESPN NFL" {
		t.Errorf("espn-nfl Publication = %q; want ESPN NFL", src.Publication)
	}
}

func TestSourceRegistryEmpty(t *testing.T) {
	reg := (Config{}).SourceRegistry()
	if reg == nil {
		t.Fatal("SourceRegistry() returned nil for empty config")
	}
	if reg.Count() != 0 {
		t.Errorf("Count() = %d; want 0 for empty config", reg.Count())
	}
}

func TestSourceRegistryInvalidPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("expected SourceRegistry() to panic on invalid (duplicate) sources")
		}
	}()
	cfg := Config{
		Sources: []Source{
			{ID: "dup", Name: "A", URL: "https://a.com"},
			{ID: "dup", Name: "B", URL: "https://b.com"},
		},
	}
	cfg.SourceRegistry() // duplicate ID -> NewFeedRegistry fails -> panic
}

func TestParseSourcesSurfacesYAMLValidationError(t *testing.T) {
	t.Setenv("HSC_SOURCES", "")

	tmpfile, err := os.CreateTemp("", "sources-*.yaml")
	if err != nil {
		t.Fatalf("failed to create temp file: %v", err)
	}
	defer func() { _ = os.Remove(tmpfile.Name()) }()
	yaml := `sources:
  - id: dup
    url: https://a.com/feed
    admission: strict
  - id: dup
    url: https://b.com/feed
    admission: strict
`
	if _, err := tmpfile.Write([]byte(yaml)); err != nil {
		t.Fatalf("failed to write temp file: %v", err)
	}
	_ = tmpfile.Close()

	cfg := Config{SourcesFile: tmpfile.Name()}
	err = cfg.parseSources()
	if err == nil {
		t.Fatal("parseSources() error = nil; want the duplicate ID error to surface")
	}
	if !contains(err.Error(), "duplicate source ID") {
		t.Errorf("parseSources() error = %v; want it to mention 'duplicate source ID'", err)
	}
}

func TestParseSourcesMissingFileIsNotAnError(t *testing.T) {
	t.Setenv("HSC_SOURCES", "")

	cfg := Config{SourcesFile: filepath.Join(t.TempDir(), "does-not-exist.yaml")}
	if err := cfg.parseSources(); err != nil {
		t.Fatalf("parseSources() error = %v; want nil for a missing file", err)
	}
	if len(cfg.Sources) != 0 {
		t.Errorf("len(Sources) = %d; want 0 for a missing file", len(cfg.Sources))
	}
}

func TestLoadSourcesFromYAML(t *testing.T) {
	tests := []struct {
		name      string
		yaml      string
		errMatch  string
		wantCount int
		wantFirst Source
	}{
		{"empty-file", "", "", 0, Source{}},
		{"single-source", `sources:
  - id: test
    name: Test
    url: https://example.com/feed
    admission: strict`, "", 1, Source{ID: "test", Name: "Test", URL: "https://example.com/feed", Enabled: false}},
		{"multiple-sources", `sources:
  - id: a
    name: A
    url: https://a.com
    admission: strict
  - id: b
    name: B
    url: https://b.com
    admission: strict`, "", 2, Source{ID: "a"}},
		{"all-fields", `sources:
  - id: test
    name: Test
    url: https://example.com
    admission: strict
    category: national
    enabled: true
    verification: confirmed_xml
    publication: Test Pub
    priority: 5
    team: NYJ
    language: en
    timeout: 60
    license: RSS allowed
    acceptable_use: allowed`, "", 1, Source{ID: "test", Name: "Test", URL: "https://example.com", Enabled: true, Publication: "Test Pub", Priority: 5, Language: "en", Timeout: 60, License: "RSS allowed", AcceptableUse: "allowed"}},
		{"missing-id", `sources:
  - name: No ID
    url: https://example.com
    admission: strict`, "missing required field 'id'", 0, Source{}},
		{"missing-url", `sources:
  - id: no-url
    name: No URL`, "missing required field 'url'", 0, Source{}},
		{"invalid-url", `sources:
  - id: bad
    name: Bad
    url: not-a-url
    admission: strict`, "URL must use", 0, Source{}},
		{"duplicate-id", `sources:
  - id: dup
    name: First
    url: https://a.com
    admission: strict
  - id: dup
    name: Second
    url: https://b.com
    admission: strict`, "duplicate source ID", 0, Source{}},
		{"invalid-accept-use", `sources:
  - id: bad
    name: Bad
    url: https://a.com
    admission: strict
    acceptable_use: invalid`, "acceptable_use must be", 0, Source{}},
		{"file-not-found", "", "", 0, Source{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Write YAML to temp file
			tmpfile, err := os.CreateTemp("", "sources-*.yaml")
			if err != nil {
				t.Fatalf("failed to create temp file: %v", err)
			}
			defer func() { _ = os.Remove(tmpfile.Name()) }()

			if tt.yaml != "" {
				if _, err := tmpfile.Write([]byte(tt.yaml)); err != nil {
					t.Fatalf("failed to write temp file: %v", err)
				}
			}
			_ = tmpfile.Close()

			cfg := Config{SourcesFile: tmpfile.Name()}
			got, err := cfg.loadSourcesFromYAML()

			if tt.errMatch != "" {
				if err == nil {
					t.Errorf("loadSourcesFromYAML() error = nil; want error containing %q", tt.errMatch)
				} else if !contains(err.Error(), tt.errMatch) {
					t.Errorf("loadSourcesFromYAML() error = %v; want error containing %q", err, tt.errMatch)
				}
				return
			}

			if err != nil {
				t.Fatalf("loadSourcesFromYAML() error = %v; want nil", err)
			}

			if len(got) != tt.wantCount {
				t.Errorf("len(Sources) = %d; want %d", len(got), tt.wantCount)
			}

			if tt.wantCount > 0 && tt.wantFirst.ID != "" {
				if got[0].ID != tt.wantFirst.ID {
					t.Errorf("first ID = %q; want %q", got[0].ID, tt.wantFirst.ID)
				}
				if tt.wantFirst.URL != "" && got[0].URL != tt.wantFirst.URL {
					t.Errorf("first URL = %q; want %q", got[0].URL, tt.wantFirst.URL)
				}
				if got[0].Enabled != tt.wantFirst.Enabled {
					t.Errorf("first Enabled = %v; want %v", got[0].Enabled, tt.wantFirst.Enabled)
				}
			}
		})
	}
}

func TestConfig_LookbackWindow(t *testing.T) {
	tests := []struct {
		name     string
		lookback string
		want     time.Duration
		wantErr  bool
	}{
		{"default", "", defaultLookbackWindow, false},
		{"12 hours", "12h", 12 * time.Hour, false},
		{"24 hours", "24h", 24 * time.Hour, false},
		{"1 day", "24h0m0s", 24 * time.Hour, false},
		{"negative", "-1h", 0, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Load("")
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if tt.lookback != "" {
				t.Setenv("HSC_LOOKBACK", tt.lookback)
				if tt.name == "negative" {
					// Negative lookback should fail validation
					cfg.LookbackWindow = -1 * time.Hour
				} else {
					cfg, err = Load("")
					if err != nil {
						t.Fatalf("Load() error = %v", err)
					}
				}
			}
			err = cfg.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Config.Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && cfg.LookbackWindow != tt.want {
				t.Errorf("LookbackWindow = %v, want %v", cfg.LookbackWindow, tt.want)
			}
		})
	}
}

func TestConfig_PublicationSkew(t *testing.T) {
	tests := []struct {
		name string
		set  string
		want time.Duration
	}{
		{"default is five minutes", "", defaultPublicationSkew},
		{"custom", "10m", 10 * time.Minute},
		{"zero disables tolerance", "0s", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.set != "" {
				t.Setenv("HSC_PUBLICATION_SKEW", tt.set)
			}
			cfg, err := Load("")
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if err := cfg.Validate(); err != nil {
				t.Fatalf("Validate() error = %v", err)
			}
			if cfg.PublicationSkew != tt.want {
				t.Errorf("PublicationSkew = %v, want %v", cfg.PublicationSkew, tt.want)
			}
		})
	}

	t.Run("negative is rejected", func(t *testing.T) {
		t.Setenv("HSC_PUBLICATION_SKEW", "-5m")
		if _, err := Load(""); err == nil {
			t.Error("negative PublicationSkew must be rejected")
		}
		cfg := Config{PublicationSkew: -time.Minute}
		if err := cfg.Validate(); err == nil {
			t.Error("negative PublicationSkew must fail validation")
		}
	})
}

func TestStorage(t *testing.T) {
	cfg := Config{
		StorageBackend:   "turso",
		StoragePath:      "/data/huddlescope.db",
		TursoDatabaseURL: "libsql://example.turso.io",
		TursoAuthToken:   "token-123",
	}
	got := cfg.Storage()
	want := StorageConfig{
		Backend:    "turso",
		Path:       "/data/huddlescope.db",
		TursoURL:   "libsql://example.turso.io",
		TursoToken: "token-123",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Config.Storage() = %+v; want %+v", got, want)
	}

	// Empty config maps to a zero-value StorageConfig (factory applies its own defaults).
	if got := (Config{}).Storage(); got != (StorageConfig{}) {
		t.Errorf("zero Config.Storage() = %+v; want %+v", got, StorageConfig{})
	}
}

// TestConfig_RunnerOrigin (issue #159 / AC-6): HSC_RUNNER_ORIGIN parsing and
// sanitization (file + env, env wins; charset [a-z0-9-], default "local").
func TestConfig_RunnerOrigin_Default(t *testing.T) {
	c := Config{RunnerOrigin: defaultRunnerOrigin}
	if c.RunnerOrigin != "local" {
		t.Errorf("default origin = %q, want local", c.RunnerOrigin)
	}
}

func TestConfig_RunnerOrigin_Env(t *testing.T) {
	t.Setenv("HSC_RUNNER_ORIGIN", "Raspberry-Pi_1")
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.RunnerOrigin != "raspberry-pi1" {
		t.Errorf("origin = %q, want raspberry-pi1 (sanitized, _ dropped)", cfg.RunnerOrigin)
	}
}

func TestConfig_RunnerOrigin_EnvWinsOverFile(t *testing.T) {
	t.Setenv("HSC_RUNNER_ORIGIN", "vps")
	// Build a config file with a different origin, then env should win.
	tmp := t.TempDir()
	file := tmp + "/env"
	if err := os.WriteFile(file, []byte("HSC_RUNNER_ORIGIN=raspberry\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	cfg, err := Load(file)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.RunnerOrigin != "vps" {
		t.Errorf("origin = %q, want vps (env wins)", cfg.RunnerOrigin)
	}
}

func TestConfig_RunnerOrigin_Sanitization(t *testing.T) {
	cases := []struct{ in, want string }{
		{"github-backup", "github-backup"},
		{"  VPS-PROD  ", "vps-prod"},
		{"a/b\\c:d", "abcd"},
		{"x", "x"},
		{"", ""},
	}
	for _, c := range cases {
		if got := sanitizeRunnerOrigin(c.in); got != c.want {
			t.Errorf("sanitizeRunnerOrigin(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestConfig_RunnerOrigin_FileKey(t *testing.T) {
	tmp := t.TempDir()
	file := tmp + "/env"
	if err := os.WriteFile(file, []byte("HSC_RUNNER_ORIGIN=github-backup\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	cfg, err := Load(file)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.RunnerOrigin != "github-backup" {
		t.Errorf("origin = %q, want github-backup", cfg.RunnerOrigin)
	}
}

// --- issue #158 (HS-PORT-02) tests ---

func TestLoadWithFlagOverridesWinOverEnv(t *testing.T) {
	t.Setenv("HSC_SOURCES_FILE", "/env/sources.yaml")
	t.Setenv("HSC_TEAMS_FILE", "/env/teams.yaml")

	cfg, err := LoadWith("", Overrides{
		SourcesFile: "/flag/sources.yaml",
		TeamsFile:   "/flag/teams.yaml",
	})
	if err != nil {
		t.Fatalf("LoadWith: %v", err)
	}
	if cfg.SourcesFile != "/flag/sources.yaml" {
		t.Errorf("SourcesFile = %q, want /flag/sources.yaml", cfg.SourcesFile)
	}
	if cfg.TeamsFile != "/flag/teams.yaml" {
		t.Errorf("TeamsFile = %q, want /flag/teams.yaml", cfg.TeamsFile)
	}
}

func TestLoadWithEnvWinsOverFile(t *testing.T) {
	f := writeConfigFile(t, "HSC_SOURCES_FILE=/file/sources.yaml\n")
	t.Setenv("HSC_SOURCES_FILE", "/env/sources.yaml")

	cfg, err := LoadWith(f, Overrides{})
	if err != nil {
		t.Fatalf("LoadWith: %v", err)
	}
	if cfg.SourcesFile != "/env/sources.yaml" {
		t.Errorf("SourcesFile = %q, want /env/sources.yaml", cfg.SourcesFile)
	}
}

func TestLoadWithFileWinsOverDefault(t *testing.T) {
	f := writeConfigFile(t, "HSC_SOURCES_FILE=/file/sources.yaml\n")
	cfg, err := LoadWith(f, Overrides{})
	if err != nil {
		t.Fatalf("LoadWith: %v", err)
	}
	if cfg.SourcesFile != "/file/sources.yaml" {
		t.Errorf("SourcesFile = %q, want /file/sources.yaml", cfg.SourcesFile)
	}
}

func TestLoadWithTimeoutAndLogLevelOverrides(t *testing.T) {
	t.Setenv("HSC_TIMEOUT", "10s")
	t.Setenv("HSC_LOG_LEVEL", "debug")

	cfg, err := LoadWith("", Overrides{
		Timeout:  30 * time.Second,
		LogLevel: "warn",
	})
	if err != nil {
		t.Fatalf("LoadWith: %v", err)
	}
	if cfg.RequestTimeout != 30*time.Second {
		t.Errorf("RequestTimeout = %v, want 30s", cfg.RequestTimeout)
	}
	if cfg.LogLevel != "warn" {
		t.Errorf("LogLevel = %q, want warn", cfg.LogLevel)
	}
}

func TestLoadWithZeroOverridesFallThrough(t *testing.T) {
	t.Setenv("HSC_SOURCES_FILE", "/env/sources.yaml")
	cfg, err := LoadWith("", Overrides{})
	if err != nil {
		t.Fatalf("LoadWith: %v", err)
	}
	if cfg.SourcesFile != "/env/sources.yaml" {
		t.Errorf("SourcesFile = %q, want /env/sources.yaml", cfg.SourcesFile)
	}
}

func TestLoadEnvFileSourcesTeamsPublishJSONLog(t *testing.T) {
	f := writeConfigFile(t, `HSC_SOURCES_FILE=/abs/sources.yaml
HSC_TEAMS_FILE=/abs/teams.yaml
HSC_PUBLISH_SITE_DATA=true
HSC_JSON_LOG=true
`)
	cfg, err := LoadWith(f, Overrides{})
	if err != nil {
		t.Fatalf("LoadWith: %v", err)
	}
	if cfg.SourcesFile != "/abs/sources.yaml" {
		t.Errorf("SourcesFile = %q, want /abs/sources.yaml", cfg.SourcesFile)
	}
	if cfg.TeamsFile != "/abs/teams.yaml" {
		t.Errorf("TeamsFile = %q, want /abs/teams.yaml", cfg.TeamsFile)
	}
	if cfg.PublishSiteData != "true" {
		t.Errorf("PublishSiteData = %q, want true", cfg.PublishSiteData)
	}
	if cfg.JSONLog != "true" {
		t.Errorf("JSONLog = %q, want true", cfg.JSONLog)
	}
}

func TestShouldPublishSiteData(t *testing.T) {
	cases := []struct {
		publish string
		env     string
		want    bool
	}{
		{"", "development", true},
		{"auto", "development", true},
		{"", "production", false},
		{"auto", "production", false},
		{"true", "production", true},
		{"true", "development", true},
		{"false", "development", false},
		{"false", "production", false},
		{"TRUE", "production", true},
	}
	for _, c := range cases {
		cfg := Config{Env: c.env, PublishSiteData: c.publish}
		if got := cfg.ShouldPublishSiteData(); got != c.want {
			t.Errorf("ShouldPublishSiteData(publish=%q, env=%q) = %v, want %v", c.publish, c.env, got, c.want)
		}
	}
}

func TestShouldJSONLog(t *testing.T) {
	cases := []struct {
		jsonLog string
		want    bool
	}{
		{"", false},
		{"false", false},
		{"true", true},
		{"1", true},
		{"yes", true},
		{"on", true},
	}
	for _, c := range cases {
		cfg := Config{JSONLog: c.jsonLog}
		if got := cfg.ShouldJSONLog(); got != c.want {
			t.Errorf("ShouldJSONLog(JSONLog=%q) = %v, want %v", c.jsonLog, got, c.want)
		}
	}
}

func TestValidateRejectsRelativeSourcesFile(t *testing.T) {
	cfg := validBaseConfig()
	cfg.SourcesFile = "conf/relative.yaml"
	errs := cfg.Validate()
	if errs == nil {
		t.Fatal("Validate() = nil, want error for relative sources file")
	}
	if !contains(errs.Error(), "HSC_SOURCES_FILE") {
		t.Errorf("error = %q, want mention of HSC_SOURCES_FILE", errs.Error())
	}
}

func TestValidateRejectsRelativeTeamsFile(t *testing.T) {
	cfg := validBaseConfig()
	cfg.TeamsFile = "relative/teams.yaml"
	errs := cfg.Validate()
	if errs == nil {
		t.Fatal("Validate() = nil, want error for relative teams file")
	}
	if !contains(errs.Error(), "HSC_TEAMS_FILE") {
		t.Errorf("error = %q, want mention of HSC_TEAMS_FILE", errs.Error())
	}
}

func TestValidateAcceptsDefaultRelativeSourcesFile(t *testing.T) {
	cfg := validBaseConfig()
	cfg.SourcesFile = "conf/sources.yaml" // exactly the legacy default
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate() with legacy default sources file = %v, want nil", err)
	}
}

func TestValidateAcceptsDefaultSourcesDir(t *testing.T) {
	cfg := validBaseConfig()
	cfg.SourcesFile = "conf/sources/" // exactly the default (issue #400)
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate() with default sources dir = %v, want nil", err)
	}
}

func TestValidateAcceptsAbsoluteSourcesFile(t *testing.T) {
	cfg := validBaseConfig()
	cfg.SourcesFile = "/etc/huddlescope/sources.yaml"
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate() with absolute sources file = %v, want nil", err)
	}
}

func TestValidateProductionRejectsRelativeOutputPaths(t *testing.T) {
	cfg := validBaseConfig()
	cfg.Env = "production"
	cfg.StorageBackend = "turso"
	cfg.TursoDatabaseURL = "libsql://example.com"
	cfg.TursoAuthToken = "token"
	cfg.HeartbeatFile = "relative/heartbeat.json"
	cfg.FeedsFile = "relative/feeds.json"
	cfg.DataDir = "relative/data"
	cfg.HugoContentDir = "relative/content"
	cfg.StoragePath = "relative/storage.db"
	errs := cfg.Validate()
	if errs == nil {
		t.Fatal("Validate() = nil, want errors for relative output paths in production")
	}
	msg := errs.Error()
	for _, key := range []string{"HSC_HEARTBEAT_FILE", "HSC_FEEDS_FILE", "HSC_DATA_DIR", "HSC_HUGO_CONTENT_DIR", "HSC_STORAGE_PATH"} {
		if !contains(msg, key) {
			t.Errorf("error = %q, want mention of %s", msg, key)
		}
	}
}

func TestValidateProductionAcceptsAbsoluteOutputPaths(t *testing.T) {
	cfg := validBaseConfig()
	cfg.Env = "production"
	cfg.StorageBackend = "turso"
	cfg.TursoDatabaseURL = "libsql://example.com"
	cfg.TursoAuthToken = "token"
	cfg.SourcesFile = "/etc/huddlescope/sources.yaml"
	cfg.TeamsFile = "/etc/huddlescope/teams.yaml"
	cfg.HeartbeatFile = "/var/lib/huddlescope/web/data/heartbeat.json"
	cfg.FeedsFile = "/var/lib/huddlescope/web/data/feeds.json"
	cfg.DataDir = "/var/lib/huddlescope/data"
	cfg.HugoContentDir = "/var/lib/huddlescope/site/content"
	cfg.StoragePath = "/var/lib/huddlescope/storage.db"
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate() with absolute output paths in production = %v, want nil", err)
	}
}

// writeConfigFile writes the given content to a temp .env file and returns its path.
func writeConfigFile(t *testing.T, content string) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(f, []byte(content), 0o600); err != nil {
		t.Fatalf("write config file: %v", err)
	}
	return f
}

// validBaseConfig returns a Config that passes validation in dev (no storage
// backend required), with the default sources/teams paths and the fields that
// Validate requires (similarity threshold, temporal window, data file, user
// agent, request timeout).
func validBaseConfig() Config {
	return Config{
		Env:                 "dev",
		UserAgent:           "huddlescope-test",
		SimilarityThreshold: 0.8,
		TemporalWindow:      24 * time.Hour,
		RequestTimeout:      30 * time.Second,
		DataFile:            "data/huddlescope-data.json",
		SourcesFile:         "conf/sources.yaml",
		TeamsFile:           "conf/teams.yaml",
		HeartbeatFile:       "web/data/heartbeat.json",
		FeedsFile:           "web/data/feeds.json",
		DataDir:             "data",
		HugoContentDir:      "site/content",
		StoragePath:         "data/story.db",
	}
}

// --- issue #165 / HS-PORT-09: HSC_FAKE_NOW test-only clock hook ---

// TestEffectiveNowHonorsDevFakeNow verifies that a valid HSC_FAKE_NOW is
// honored in dev, returning the fixed injected time.
func TestEffectiveNowHonorsDevFakeNow(t *testing.T) {
	real := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cfg := validBaseConfig()
	cfg.Env = "dev"
	cfg.FakeNow = "2024-07-31T14:00:00Z"
	got, err := cfg.EffectiveNow(real)
	if err != nil {
		t.Fatalf("EffectiveNow() error = %v, want nil", err)
	}
	want := time.Date(2024, 7, 31, 14, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Errorf("EffectiveNow() = %v, want %v", got, want)
	}
}

// TestEffectiveNowHonorsFakeNowWhenEnvUnset verifies that an empty Env (unset)
// is treated like dev: the injected clock is honored.
func TestEffectiveNowHonorsFakeNowWhenEnvUnset(t *testing.T) {
	real := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cfg := validBaseConfig()
	cfg.Env = ""
	cfg.FakeNow = "2024-07-31T14:00:00Z"
	got, err := cfg.EffectiveNow(real)
	if err != nil {
		t.Fatalf("EffectiveNow() error = %v, want nil", err)
	}
	if got.Year() != 2024 {
		t.Errorf("EffectiveNow().Year = %d, want 2024 (injected clock honored when env unset)", got.Year())
	}
}

// TestEffectiveNowProductionRejectsFakeNow verifies that a doctored clock in
// production fails closed (non-zero), never silently used.
func TestEffectiveNowProductionRejectsFakeNow(t *testing.T) {
	real := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cfg := validBaseConfig()
	cfg.Env = "production"
	cfg.FakeNow = "2024-07-31T14:00:00Z"
	_, err := cfg.EffectiveNow(real)
	if err == nil {
		t.Fatal("EffectiveNow() in production with HSC_FAKE_NOW set = nil, want error (fail closed)")
	}
	if !strings.Contains(err.Error(), "test-only") {
		t.Errorf("error %q should explain the override is test-only", err)
	}
}

// TestEffectiveNowProductionWithoutFakeNowUsesRealClock verifies that production
// with no HSC_FAKE_NOW set returns the real clock unchanged.
func TestEffectiveNowProductionWithoutFakeNowUsesRealClock(t *testing.T) {
	real := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cfg := validBaseConfig()
	cfg.Env = "production"
	cfg.FakeNow = ""
	got, err := cfg.EffectiveNow(real)
	if err != nil {
		t.Fatalf("EffectiveNow() error = %v, want nil", err)
	}
	if !got.Equal(real) {
		t.Errorf("EffectiveNow() = %v, want real clock %v", got, real)
	}
}

// TestEffectiveNowInvalidFakeNowRejected verifies that a syntactically invalid
// HSC_FAKE_NOW is always an error (dev included) — a typo'd clock must surface
// loudly, never be silently ignored.
func TestEffectiveNowInvalidFakeNowRejected(t *testing.T) {
	real := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, env := range []string{"dev", "", "production"} {
		cfg := validBaseConfig()
		cfg.Env = env
		cfg.FakeNow = "not-a-timestamp"
		if _, err := cfg.EffectiveNow(real); err == nil {
			t.Errorf("EffectiveNow(env=%q, bad HSC_FAKE_NOW) = nil, want error", env)
		}
	}
}

// TestLoadFromEnvFakeNow verifies HSC_FAKE_NOW is parsed from the environment.
func TestLoadFromEnvFakeNow(t *testing.T) {
	t.Setenv("HSC_FAKE_NOW", "2024-07-31T14:00:00Z")
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.FakeNow != "2024-07-31T14:00:00Z" {
		t.Errorf("FakeNow = %q, want %q", cfg.FakeNow, "2024-07-31T14:00:00Z")
	}
}

// TestLoadEnvFileFakeNow verifies HSC_FAKE_NOW is parsed from a --config file.
func TestLoadEnvFileFakeNow(t *testing.T) {
	path := writeConfigFile(t, "HSC_FAKE_NOW=2024-07-31T14:00:00Z\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.FakeNow != "2024-07-31T14:00:00Z" {
		t.Errorf("FakeNow = %q, want %q", cfg.FakeNow, "2024-07-31T14:00:00Z")
	}
}

// TestRedactedKeepsFakeNow verifies HSC_FAKE_NOW is non-secret and appears in
// the redacted/marshaled output as a flag marker (the operator can see the
// clock was doctored, but no secret is exposed).
func TestRedactedKeepsFakeNow(t *testing.T) {
	cfg := validBaseConfig()
	cfg.FakeNow = "2024-07-31T14:00:00Z"
	cfg.TursoAuthToken = "super-secret"
	r := cfg.Redacted()
	if r.FakeNow != "2024-07-31T14:00:00Z" {
		t.Errorf("Redacted().FakeNow = %q, want the clock preserved (non-secret)", r.FakeNow)
	}
	if r.TursoAuthToken != "***" {
		t.Errorf("Redacted().TursoAuthToken = %q, want ***", r.TursoAuthToken)
	}
	// MarshalJSON must include the FakeNow flag marker.
	b, err := cfg.MarshalJSON()
	if err != nil {
		t.Fatalf("MarshalJSON() error = %v", err)
	}
	if !strings.Contains(string(b), "FakeNow") {
		t.Errorf("MarshalJSON() = %s, want to contain FakeNow flag marker", string(b))
	}
	if !strings.Contains(string(b), "2024-07-31T14:00:00Z") {
		t.Errorf("MarshalJSON() = %s, want to contain the injected clock value", string(b))
	}
}

// Issue #32 / HS-032: the controlled entity registry is configured in the
// registry section of the entities file; a malformed registry fails load.
func TestConfig_EntityRegistry(t *testing.T) {
	write := func(t *testing.T, body string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "entities.yaml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
		t.Setenv("HSC_ENTITIES_FILE", path)
		return path
	}

	t.Run("registry entries load and resolve", func(t *testing.T) {
		write(t, `
registry:
  - name: Patrick Mahomes
    kind: player
    aliases:
      - Mahomes
    teams:
      - team: kansas-city-chiefs
        from: 2017
  - name: Andy Reid
    kind: coach
`)
		cfg, err := Load("")
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		if len(cfg.EntityEntries) != 2 {
			t.Fatalf("EntityEntries = %+v", cfg.EntityEntries)
		}
		r, err := cfg.EntityRegistry(nil)
		if err != nil || r == nil {
			t.Fatalf("EntityRegistry() = %v, %v", r, err)
		}
		e, ok := r.Resolve("mahomes", "", time.Now())
		if !ok || e.Name != "Patrick Mahomes" || e.Kind != domain.EntityPlayer {
			t.Fatalf("Resolve = %+v, %v", e, ok)
		}
		if _, ok := r.Resolve("Andy Reid", "", time.Now()); !ok {
			t.Error("Andy Reid must resolve")
		}
	})

	t.Run("unknown kind is rejected", func(t *testing.T) {
		write(t, "registry:\n  - name: A B\n    kind: referee\n")
		if _, err := Load(""); err == nil {
			t.Error("unknown kind must fail load")
		}
	})

	t.Run("reversed span is rejected", func(t *testing.T) {
		write(t, "registry:\n  - name: A B\n    kind: player\n    teams:\n      - team: x\n        from: 2020\n        to: 2017\n")
		if _, err := Load(""); err == nil {
			t.Error("reversed span must fail load")
		}
	})

	t.Run("no registry leaves the dynamic behaviour", func(t *testing.T) {
		write(t, "people:\n  min_sources: 2\n")
		cfg, err := Load("")
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		r, err := cfg.EntityRegistry(nil)
		if err != nil || r != nil {
			t.Fatalf("EntityRegistry() = %+v, %v", r, err)
		}
		if cfg.PersonExtractor(nil) == nil {
			t.Error("PersonExtractor must still build")
		}
	})
}

// The shipped conf/entities.yaml (registry section included) must always
// parse: a broken tuning file fails every run.
func TestShippedEntitiesFileParses(t *testing.T) {
	t.Setenv("HSC_ENTITIES_FILE", "../../conf/entities.yaml")
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if _, err := cfg.EntityRegistry(nil); err != nil {
		t.Fatalf("EntityRegistry() error = %v", err)
	}
}

// TestConfig_WorkingSetLimits covers the bounded working-set guardrail
// variables (issue #451 / SNAP-02): unset keeps zero (the loader applies
// the documented defaults), a custom value wins, malformed keeps the
// previous value.
func TestConfig_WorkingSetLimits(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.WorkingSetLimits != (domain.WorkingSetLimits{}) {
		t.Errorf("default limits = %+v; want zero (loader defaults)", cfg.WorkingSetLimits)
	}
	if got := cfg.Storage().WorkingSet; got != cfg.WorkingSetLimits {
		t.Errorf("Storage().WorkingSet = %+v; want the config value", got)
	}

	t.Setenv("HSC_WORKING_SET_MAX_STORIES", "1234")
	t.Setenv("HSC_WORKING_SET_MAX_ARTICLES", "4321")
	t.Setenv("HSC_WORKING_SET_MAX_BYTES", "not-a-number")
	cfg, err = Load("")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.WorkingSetLimits.MaxStories != 1234 || cfg.WorkingSetLimits.MaxArticles != 4321 {
		t.Errorf("limits = %+v; want stories 1234, articles 4321", cfg.WorkingSetLimits)
	}
	if cfg.WorkingSetLimits.MaxBytes != 0 {
		t.Errorf("MaxBytes = %d; a malformed value must keep the default", cfg.WorkingSetLimits.MaxBytes)
	}
}

// Offline loading (snapshot project, issue #457): production skips only the
// storage backend and credential requirements.
func TestLoadWith_OfflineSkipsProductionStorageRequirements(t *testing.T) {
	t.Setenv("HSC_ENV", "production")
	t.Setenv("HSC_STORAGE_BACKEND", "")
	t.Setenv("TURSO_DATABASE_URL", "")
	t.Setenv("TURSO_AUTH_TOKEN", "")
	t.Chdir("../..")

	if _, err := LoadWith("", Overrides{}); err == nil || !strings.Contains(err.Error(), "TURSO_DATABASE_URL") {
		t.Fatalf("online production load without credentials: err = %v, want the Turso requirement", err)
	}
	if _, err := LoadWith("", Overrides{Offline: true}); err != nil {
		t.Fatalf("offline production load: %v", err)
	}

	t.Setenv("HSC_ENV", "staging")
	if _, err := LoadWith("", Overrides{Offline: true}); err == nil {
		t.Fatal("offline load must still validate the rest of the config (invalid HSC_ENV accepted)")
	}
}
