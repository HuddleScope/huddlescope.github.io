package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// parseMedia loads MediaFile (default conf/media.yaml, issue #322) into
// Media. A missing file keeps domain.DefaultMediaPolicy; a malformed file,
// an unknown key or an invalid value is an error. Keys left out keep their
// default.
func (c *Config) parseMedia() error {
	c.Media = domain.DefaultMediaPolicy()
	if c.MediaFile == "" {
		c.MediaFile = defaultMediaFile
	}
	data, err := os.ReadFile(c.MediaFile) // #nosec G304: operator-provided config path
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to read media file %q: %w", c.MediaFile, err)
	}
	var raw struct {
		Widths            []int  `yaml:"widths"`
		ThumbnailMaxWidth *int   `yaml:"thumbnail_max_width"`
		ThumbnailMaxBytes *int64 `yaml:"thumbnail_max_bytes"`
		HeroMaxBytes      *int64 `yaml:"hero_max_bytes"`
		JPEGQualities     []int  `yaml:"jpeg_qualities"`
		MaxDownloadBytes  *int64 `yaml:"max_download_bytes"`
		MaxEdge           *int   `yaml:"max_edge"`
		MaxPixels         *int64 `yaml:"max_pixels"`
		MaxImages         *int   `yaml:"max_images"`
		BudgetBytes       *int64 `yaml:"budget_bytes"`
		Timeout           string `yaml:"timeout"`
		TotalTimeout      string `yaml:"total_timeout"`
		Concurrency       *int   `yaml:"concurrency"`
		MaxRedirects      *int   `yaml:"max_redirects"`
		CacheMaxAge       string `yaml:"cache_max_age"`
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&raw); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("failed to parse media file %q: %w", c.MediaFile, err)
	}
	p := c.Media
	if raw.Widths != nil {
		p.Widths = raw.Widths
	}
	if raw.JPEGQualities != nil {
		p.JPEGQualities = raw.JPEGQualities
	}
	setInt := func(dst *int, v *int) {
		if v != nil {
			*dst = *v
		}
	}
	setInt64 := func(dst *int64, v *int64) {
		if v != nil {
			*dst = *v
		}
	}
	setInt(&p.ThumbnailMaxWidth, raw.ThumbnailMaxWidth)
	setInt64(&p.ThumbnailMaxBytes, raw.ThumbnailMaxBytes)
	setInt64(&p.HeroMaxBytes, raw.HeroMaxBytes)
	setInt64(&p.MaxDownloadBytes, raw.MaxDownloadBytes)
	setInt(&p.MaxEdge, raw.MaxEdge)
	setInt64(&p.MaxPixels, raw.MaxPixels)
	setInt(&p.MaxImages, raw.MaxImages)
	setInt64(&p.BudgetBytes, raw.BudgetBytes)
	setInt(&p.Concurrency, raw.Concurrency)
	setInt(&p.MaxRedirects, raw.MaxRedirects)
	for _, d := range []struct {
		key string
		raw string
		dst *time.Duration
	}{
		{"timeout", raw.Timeout, &p.Timeout},
		{"total_timeout", raw.TotalTimeout, &p.TotalTimeout},
		{"cache_max_age", raw.CacheMaxAge, &p.CacheMaxAge},
	} {
		if d.raw == "" {
			continue
		}
		v, err := time.ParseDuration(d.raw)
		if err != nil {
			return fmt.Errorf("media file %q: %s: %w", c.MediaFile, d.key, err)
		}
		*d.dst = v
	}
	if err := p.Validate(); err != nil {
		return fmt.Errorf("media file %q: %w", c.MediaFile, err)
	}
	c.Media = p
	return nil
}
