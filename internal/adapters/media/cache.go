package media

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// pipelineVersion changes whenever processing changes in a way that makes
// cached variants differ from fresh ones; it is part of every cache key.
const pipelineVersion = "1"

// maxCacheMeta bounds a cache entry's metadata file.
const maxCacheMeta = 64 << 10

var cacheKeyRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// cache keeps prepared variants between publication runs, only for sources
// whose policy permits caching. Entries are checked again when read (age,
// owner, checksums, decodable headers, current size targets) and every entry
// not used by the current run is removed at the end of it, so a revoked
// permission or a dropped story leaves nothing behind. The cache is bounded
// by the per-export image limit and media budget.
type cache struct {
	dir string
}

type cacheMeta struct {
	URL       string                `json:"url"`
	SourceID  string                `json:"sourceId"`
	FetchedAt time.Time             `json:"fetchedAt"`
	Width     int                   `json:"width"`
	Height    int                   `json:"height"`
	Variants  []domain.ImageVariant `json:"variants"`
}

// cacheKey identifies one image prepared with one set of parameters.
func cacheKey(req domain.ImagePrepareRequest, mp domain.MediaPolicy) string {
	params, _ := json.Marshal(struct {
		V         string
		URL       string
		Source    string
		Widths    []int
		ThumbW    int
		ThumbB    int64
		HeroB     int64
		Qualities []int
		Format    bool
	}{
		pipelineVersion, req.Image.URL, req.Image.SourceID, mp.Widths, mp.ThumbnailMaxWidth,
		mp.ThumbnailMaxBytes, mp.HeroMaxBytes, mp.JPEGQualities,
		req.Policy.PermitsTransform(domain.ImageTransformFormat),
	})
	sum := sha256.Sum256(params)
	return hex.EncodeToString(sum[:])[:32]
}

// get returns a valid cached entry. Any invalid entry is removed.
func (c *cache) get(key string, req domain.ImagePrepareRequest, mp domain.MediaPolicy, now time.Time) (processed, bool) {
	if c == nil || !cacheKeyRe.MatchString(key) {
		return processed{}, false
	}
	dir := filepath.Join(c.dir, key)
	p, err := c.read(dir, req, mp, now)
	if err != nil {
		_ = os.RemoveAll(dir)
		return processed{}, false
	}
	return p, true
}

func (c *cache) read(dir string, req domain.ImagePrepareRequest, mp domain.MediaPolicy, now time.Time) (processed, error) {
	raw, err := readCapped(filepath.Join(dir, "meta.json"), maxCacheMeta)
	if err != nil {
		return processed{}, err
	}
	var m cacheMeta
	if err := json.Unmarshal(raw, &m); err != nil {
		return processed{}, err
	}
	switch {
	case m.URL != req.Image.URL || m.SourceID != req.Image.SourceID:
		return processed{}, fmt.Errorf("entry belongs to another image")
	case now.Sub(m.FetchedAt) > mp.CacheMaxAge || m.FetchedAt.After(now.Add(time.Minute)):
		return processed{}, fmt.Errorf("entry expired")
	case len(m.Variants) == 0 || len(m.Variants) > domain.MaxImageVariants:
		return processed{}, fmt.Errorf("entry has %d variants", len(m.Variants))
	}
	out := processed{width: m.Width, height: m.Height}
	for _, v := range m.Variants {
		if !domain.ValidVariantPath(v.Path) || v.MIMEType != domain.VariantMIMEType(v.Path) {
			return processed{}, fmt.Errorf("invalid variant %q", v.Path)
		}
		if v.Bytes > mp.TargetBytes(v.Width) {
			return processed{}, fmt.Errorf("variant %s exceeds the current size target", v.Path)
		}
		data, err := readCapped(filepath.Join(dir, filepath.Base(v.Path)), domain.MaxVariantBytes)
		if err != nil {
			return processed{}, err
		}
		if int64(len(data)) != v.Bytes || variantPath(data, v.MIMEType) != v.Path {
			return processed{}, fmt.Errorf("variant %s fails its checksum", v.Path)
		}
		cfg, err := decodeConfig(data, v.MIMEType)
		if err != nil || cfg.Width != v.Width || cfg.Height != v.Height {
			return processed{}, fmt.Errorf("variant %s is not a %dx%d image", v.Path, v.Width, v.Height)
		}
		out.files = append(out.files, variantFile{variant: v, data: data})
	}
	return out, nil
}

// put stores a prepared image (best effort: a failure only loses the cache).
func (c *cache) put(key string, req domain.ImagePrepareRequest, p processed, now time.Time) {
	if c == nil || !cacheKeyRe.MatchString(key) {
		return
	}
	if err := os.MkdirAll(c.dir, 0o750); err != nil {
		return
	}
	tmp, err := os.MkdirTemp(c.dir, ".entry-*")
	if err != nil {
		return
	}
	m := cacheMeta{URL: req.Image.URL, SourceID: req.Image.SourceID, FetchedAt: now.UTC(), Width: p.width, Height: p.height}
	for _, f := range p.files {
		m.Variants = append(m.Variants, f.variant)
		if err := os.WriteFile(filepath.Join(tmp, filepath.Base(f.variant.Path)), f.data, 0o600); err != nil {
			_ = os.RemoveAll(tmp)
			return
		}
	}
	meta, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(tmp, "meta.json"), meta, 0o600); err != nil {
		_ = os.RemoveAll(tmp)
		return
	}
	dest := filepath.Join(c.dir, key)
	_ = os.RemoveAll(dest)
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.RemoveAll(tmp)
	}
}

// prune removes every entry not in keep, and any leftover temporary entry.
func (c *cache) prune(keep map[string]bool) {
	if c == nil {
		return
	}
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if (cacheKeyRe.MatchString(name) && !keep[name]) || strings.HasPrefix(name, ".entry-") {
			_ = os.RemoveAll(filepath.Join(c.dir, name))
		}
	}
}

// readCapped reads a regular file of at most limit bytes.
func readCapped(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path) // #nosec G304: path is built from the operator's cache directory and a validated name
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > limit {
		return nil, fmt.Errorf("%s is not a regular file of at most %d bytes", filepath.Base(path), limit)
	}
	return io.ReadAll(io.LimitReader(f, limit+1))
}
