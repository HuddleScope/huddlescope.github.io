package snapshot

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Image variants in a site snapshot (issue #322).
//
// The archive holds exactly the variants homepage.json references, under
// media/<sha256 prefix>.<ext>. Validation fails closed on a missing,
// unreferenced, renamed, oversized or malformed variant, so a deployed site
// can never reference an image the artifact does not carry, and the
// artifact carries no image the snapshot does not show (a revoked
// permission removes the files with the reference).

// readMediaFile reads one variant file, bounded by domain.MaxVariantBytes.
func readMediaFile(path string) ([]byte, error) {
	f, err := os.Open(path) // #nosec G304: path is the operator's media directory joined with a validated content-addressed name
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	data, err := io.ReadAll(io.LimitReader(f, domain.MaxVariantBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > domain.MaxVariantBytes {
		return nil, fmt.Errorf("%s exceeds %d bytes", filepath.Base(path), domain.MaxVariantBytes)
	}
	return data, nil
}

// validateMedia checks the media members against the snapshot's variants.
func validateMedia(snap domain.Snapshot, members []member) error {
	want := map[string]domain.ImageVariant{}
	for _, st := range snap.Stories {
		if st.Image == nil {
			continue
		}
		for _, v := range st.Image.Variants {
			if prev, ok := want[v.Path]; ok && prev != v {
				return fmt.Errorf("media %s is referenced with different metadata", v.Path)
			}
			want[v.Path] = v
		}
	}
	got := map[string]bool{}
	for _, m := range members {
		if !strings.HasPrefix(m.path, mediaPrefix) {
			continue
		}
		v, ok := want[m.path]
		if !ok {
			return fmt.Errorf("media member %s is not referenced by %s", m.path, homepageMember)
		}
		if err := checkVariant(m.data, v); err != nil {
			return fmt.Errorf("media member %s: %w", m.path, err)
		}
		got[m.path] = true
	}
	for p := range want {
		if !got[p] {
			return fmt.Errorf("%s references media %s that the archive does not contain", homepageMember, p)
		}
	}
	return nil
}

// checkVariant verifies one variant file: content address, size, sniffed
// type and header dimensions.
func checkVariant(data []byte, v domain.ImageVariant) error {
	if int64(len(data)) != v.Bytes || len(data) > domain.MaxVariantBytes {
		return fmt.Errorf("size %d, declared %d", len(data), v.Bytes)
	}
	name := strings.TrimSuffix(filepath.Base(v.Path), filepath.Ext(v.Path))
	if !strings.HasPrefix(sha256Hex(data), name) {
		return fmt.Errorf("content does not match its content-addressed name")
	}
	if sniffed := http.DetectContentType(data); sniffed != v.MIMEType {
		return fmt.Errorf("content is %s, declared %s", sniffed, v.MIMEType)
	}
	var cfg image.Config
	var err error
	switch v.MIMEType {
	case "image/jpeg":
		cfg, err = jpeg.DecodeConfig(bytes.NewReader(data))
	case "image/png":
		cfg, err = png.DecodeConfig(bytes.NewReader(data))
	default:
		return fmt.Errorf("unsupported media type %s", v.MIMEType)
	}
	if err != nil {
		return fmt.Errorf("not a valid image: %w", err)
	}
	if cfg.Width != v.Width || cfg.Height != v.Height {
		return fmt.Errorf("image is %dx%d, declared %dx%d", cfg.Width, cfg.Height, v.Width, v.Height)
	}
	return nil
}

// removeStaleMedia deletes content-addressed variant files in mediaDir that
// the archive does not contain. Other files are left alone.
func removeStaleMedia(mediaDir string, members []member) error {
	inArchive := map[string]bool{}
	for _, m := range members {
		if strings.HasPrefix(m.path, mediaPrefix) {
			inArchive[filepath.Base(m.path)] = true
		}
	}
	entries, err := os.ReadDir(mediaDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read media dir: %w", err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || inArchive[name] || !domain.ValidVariantPath(mediaPrefix+name) {
			continue
		}
		if err := os.Remove(filepath.Join(mediaDir, name)); err != nil {
			return fmt.Errorf("remove stale media %s: %w", name, err)
		}
	}
	return nil
}
