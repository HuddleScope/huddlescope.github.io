package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

func writeMedia(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "media.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestParseMedia (issue #322): conf/media.yaml overrides only the keys it
// names; a missing or empty file keeps the defaults.
func TestParseMedia(t *testing.T) {
	c := Config{MediaFile: writeMedia(t, `
widths: [400, 800]
thumbnail_max_bytes: 100000
hero_max_bytes: 200000
budget_bytes: 1048576
timeout: 5s
cache_max_age: 24h
`)}
	if err := c.parseMedia(); err != nil {
		t.Fatal(err)
	}
	want := domain.DefaultMediaPolicy()
	want.Widths = []int{400, 800}
	want.ThumbnailMaxBytes = 100000
	want.HeroMaxBytes = 200000
	want.BudgetBytes = 1 << 20
	want.Timeout = 5 * time.Second
	want.CacheMaxAge = 24 * time.Hour
	if !reflect.DeepEqual(c.Media, want) {
		t.Errorf("Media = %+v\nwant  %+v", c.Media, want)
	}

	for name, path := range map[string]string{
		"missing": filepath.Join(t.TempDir(), "absent.yaml"),
		"empty":   writeMedia(t, ""),
	} {
		c := Config{MediaFile: path}
		if err := c.parseMedia(); err != nil || !reflect.DeepEqual(c.Media, domain.DefaultMediaPolicy()) {
			t.Errorf("%s: Media = %+v, err %v; want defaults", name, c.Media, err)
		}
	}
}

func TestParseMedia_Invalid(t *testing.T) {
	for name, body := range map[string]string{
		"unknown key":      "max_megapixels: 3\n",
		"bad duration":     "timeout: soon\n",
		"unordered widths": "widths: [640, 320]\n",
		"bad quality":      "jpeg_qualities: [100]\n",
		"zero budget":      "budget_bytes: 0\n",
		"not a mapping":    "- 1\n",
	} {
		c := Config{MediaFile: writeMedia(t, body)}
		if err := c.parseMedia(); err == nil || !strings.Contains(err.Error(), "media file") {
			t.Errorf("%s: parseMedia() = %v, want an error naming the media file", name, err)
		}
	}
}

// TestProductionMediaFile: the committed conf/media.yaml is valid and
// matches the documented initial targets (120 KiB thumbnails, 250 KiB hero).
func TestProductionMediaFile(t *testing.T) {
	c := Config{MediaFile: filepath.Join("..", "..", "conf", "media.yaml")}
	if err := c.parseMedia(); err != nil {
		t.Fatal(err)
	}
	if c.Media.ThumbnailMaxBytes != 120<<10 || c.Media.HeroMaxBytes != 250<<10 {
		t.Errorf("targets = %d / %d", c.Media.ThumbnailMaxBytes, c.Media.HeroMaxBytes)
	}
	if !reflect.DeepEqual(c.Media.Widths, []int{320, 640, 960}) {
		t.Errorf("widths = %v", c.Media.Widths)
	}
}
