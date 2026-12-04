package snapshot

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Image variants in site snapshots (issue #322).

func encodedVariant(t *testing.T, w, h int, format string) (domain.ImageVariant, []byte) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 90, A: 255})
		}
	}
	var buf bytes.Buffer
	ext := "jpg"
	if format == "image/png" {
		ext = "png"
		require.NoError(t, png.Encode(&buf, img))
	} else {
		require.NoError(t, jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}))
	}
	data := buf.Bytes()
	return domain.ImageVariant{
		Path:     "media/" + sha256Hex(data)[:32] + "." + ext,
		Width:    w,
		Height:   h,
		Bytes:    int64(len(data)),
		MIMEType: format,
	}, data
}

// mediaWorkspace writes a workspace whose first story has a local image
// with two variants, and returns the media directory.
func mediaWorkspace(t *testing.T, root string) (dataDir, storiesDir, mediaDir string, variants []domain.ImageVariant) {
	t.Helper()
	dataDir, storiesDir = writeWorkspace(t, root, "2026-12-03T10:00:00Z", nil)
	mediaDir = filepath.Join(root, "dist", "media")
	require.NoError(t, os.MkdirAll(mediaDir, 0o750))
	small, smallData := encodedVariant(t, 320, 180, "image/jpeg")
	large, largeData := encodedVariant(t, 640, 360, "image/png")
	require.NoError(t, os.WriteFile(filepath.Join(mediaDir, filepath.Base(small.Path)), smallData, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(mediaDir, filepath.Base(large.Path)), largeData, 0o644))
	variants = []domain.ImageVariant{small, large}

	var snap domain.Snapshot
	require.NoError(t, json.Unmarshal(validSnapshotJSON(t, "2026-12-03T10:00:00Z"), &snap))
	snap.Stories[0].Image = &domain.StoryImage{
		URL:         "https://img.publisher.test/photo.jpg",
		Width:       1600,
		Height:      900,
		Attribution: "Photo: Publisher",
		SourceID:    "p1",
		SourceName:  "P",
		ArticleURL:  "https://news.example.org/a",
		Provenance:  domain.ImageFromMediaContent,
		Delivery:    domain.StoryImageLocal,
		Variants:    variants,
	}
	b, err := snap.Render()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "homepage.json"), b, 0o644))
	return dataDir, storiesDir, mediaDir, variants
}

func TestPackage_MediaVariantsAreArchivedAndChecksummed(t *testing.T) {
	root := t.TempDir()
	dataDir, storiesDir, mediaDir, variants := mediaWorkspace(t, root)
	// An unreferenced file in the media directory is not archived.
	_, stray := encodedVariant(t, 100, 100, "image/jpeg")
	require.NoError(t, os.WriteFile(filepath.Join(mediaDir, sha256Hex(stray)[:32]+".jpg"), stray, 0o644))

	out := filepath.Join(root, "dist", "site-snapshot")
	manifest, _, err := Package(dataDir, storiesDir, out, PackageMeta{MediaDir: mediaDir})
	require.NoError(t, err)
	declared := map[string]bool{}
	for _, f := range manifest.Files {
		declared[f.Path] = true
	}
	for _, v := range variants {
		assert.True(t, declared[v.Path], "manifest must checksum %s", v.Path)
	}
	assert.False(t, declared["media/"+sha256Hex(stray)[:32]+".jpg"], "unreferenced media archived")

	// Deterministic: packaging the same workspace again is byte-identical.
	first, err := os.ReadFile(out + ".tar.gz")
	require.NoError(t, err)
	_, _, err = Package(dataDir, storiesDir, out, PackageMeta{MediaDir: mediaDir})
	require.NoError(t, err)
	second, err := os.ReadFile(out + ".tar.gz")
	require.NoError(t, err)
	assert.Equal(t, first, second)

	// Restore promotes the variants and removes stale ones.
	restoreMedia := filepath.Join(root, "site", "static", "media")
	require.NoError(t, os.MkdirAll(restoreMedia, 0o750))
	staleName := strings.Repeat("b", 32) + ".jpg"
	require.NoError(t, os.WriteFile(filepath.Join(restoreMedia, staleName), []byte("old"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(restoreMedia, "keep.txt"), []byte("x"), 0o644))
	_, _, err = RestoreWithMedia(out+".tar.gz", filepath.Join(root, "site", "data"), filepath.Join(root, "site", "content", "stories"), restoreMedia)
	require.NoError(t, err)
	for _, v := range variants {
		data, err := os.ReadFile(filepath.Join(restoreMedia, filepath.Base(v.Path)))
		require.NoError(t, err)
		assert.Equal(t, v.Bytes, int64(len(data)))
	}
	assert.NoFileExists(t, filepath.Join(restoreMedia, staleName))
	assert.FileExists(t, filepath.Join(restoreMedia, "keep.txt"))

	// Without a media directory, a restore extracts no variant.
	plain := filepath.Join(root, "plain")
	_, _, err = Restore(out+".tar.gz", filepath.Join(plain, "data"), filepath.Join(plain, "stories"))
	require.NoError(t, err)
	assert.NoDirExists(t, filepath.Join(plain, "media"))
}

func TestPackage_MediaFailures(t *testing.T) {
	t.Run("no media directory", func(t *testing.T) {
		root := t.TempDir()
		dataDir, storiesDir, _, _ := mediaWorkspace(t, root)
		_, _, err := Package(dataDir, storiesDir, filepath.Join(root, "out"), PackageMeta{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no media directory")
	})
	t.Run("missing variant file", func(t *testing.T) {
		root := t.TempDir()
		dataDir, storiesDir, mediaDir, variants := mediaWorkspace(t, root)
		require.NoError(t, os.Remove(filepath.Join(mediaDir, filepath.Base(variants[1].Path))))
		_, _, err := Package(dataDir, storiesDir, filepath.Join(root, "out"), PackageMeta{MediaDir: mediaDir})
		require.Error(t, err)
		assert.NoFileExists(t, filepath.Join(root, "out.tar.gz"))
	})
	t.Run("variant file does not match its name", func(t *testing.T) {
		root := t.TempDir()
		dataDir, storiesDir, mediaDir, variants := mediaWorkspace(t, root)
		_, other := encodedVariant(t, 320, 180, "image/png")
		require.NoError(t, os.WriteFile(filepath.Join(mediaDir, filepath.Base(variants[0].Path)), other, 0o644))
		_, _, err := Package(dataDir, storiesDir, filepath.Join(root, "out"), PackageMeta{MediaDir: mediaDir})
		require.Error(t, err)
		assert.NoFileExists(t, filepath.Join(root, "out.tar.gz"))
	})
}

// repack rewrites a packaged archive after mutate changed its members,
// recomputing the manifest so that only the media checks can object.
func repack(t *testing.T, archive string, mutate func(members map[string][]byte)) string {
	t.Helper()
	members, _, err := readArchiveMembers(archive)
	require.NoError(t, err)
	byPath := map[string][]byte{}
	for _, m := range members {
		if m.path != ManifestMember {
			byPath[m.path] = m.data
		}
	}
	mutate(byPath)
	var snap domain.Snapshot
	require.NoError(t, json.Unmarshal(byPath[homepageMember], &snap))
	var files []domain.ManifestFile
	var out []member
	pages := 0
	for p, d := range byPath {
		files = append(files, domain.ManifestFile{Path: p, SHA256: sha256Hex(d)})
		out = append(out, member{path: p, data: d})
		if strings.HasPrefix(p, storiesPrefix) {
			pages++
		}
	}
	manifest := domain.BuildSnapshotManifest(snap, files, pages, "", "")
	mb, err := json.Marshal(manifest)
	require.NoError(t, err)
	out = append(out, member{path: ManifestMember, data: mb})
	sortMembers(out)
	path := filepath.Join(t.TempDir(), "tampered.tar.gz")
	require.NoError(t, writeArchive(path, out, time.Unix(0, 0).UTC()))
	return path
}

func TestValidate_MediaTampering(t *testing.T) {
	root := t.TempDir()
	dataDir, storiesDir, mediaDir, variants := mediaWorkspace(t, root)
	out := filepath.Join(root, "dist", "site-snapshot")
	_, _, err := Package(dataDir, storiesDir, out, PackageMeta{MediaDir: mediaDir})
	require.NoError(t, err)
	archive := out + ".tar.gz"

	_, extra := encodedVariant(t, 200, 100, "image/jpeg")
	cases := map[string]func(m map[string][]byte){
		"unreferenced variant": func(m map[string][]byte) {
			m["media/"+sha256Hex(extra)[:32]+".jpg"] = extra
		},
		"referenced variant missing": func(m map[string][]byte) {
			delete(m, variants[0].Path)
		},
		"content swapped": func(m map[string][]byte) {
			m[variants[0].Path], m[variants[1].Path] = m[variants[1].Path], m[variants[0].Path]
		},
		"active content": func(m map[string][]byte) {
			svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`)
			name := "media/" + sha256Hex(svg)[:32] + ".png"
			delete(m, variants[1].Path)
			m[name] = svg
			var snap domain.Snapshot
			require.NoError(t, json.Unmarshal(m[homepageMember], &snap))
			snap.Stories[0].Image.Variants[1].Path = name
			snap.Stories[0].Image.Variants[1].Bytes = int64(len(svg))
			b, err := snap.Render()
			require.NoError(t, err)
			m[homepageMember] = b
		},
		"wrong dimensions": func(m map[string][]byte) {
			var snap domain.Snapshot
			require.NoError(t, json.Unmarshal(m[homepageMember], &snap))
			snap.Stories[0].Image.Variants[0].Height = 200
			b, err := snap.Render()
			require.NoError(t, err)
			m[homepageMember] = b
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, err := Validate(repack(t, archive, mutate))
			assert.Error(t, err)
		})
	}
	t.Run("untouched repack is valid", func(t *testing.T) {
		_, _, err := Validate(repack(t, archive, func(map[string][]byte) {}))
		assert.NoError(t, err)
	})
	t.Run("off-whitelist media name", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "bad.tar.gz")
		buildArchive(t, p, map[string][]byte{"media/x.svg": []byte("<svg/>")}, nil)
		_, _, err := Validate(p)
		assert.Error(t, err)
	})
}

// TestPackage_LegacyAndTextOnlySnapshots (#324): snapshots without any image
// (text-only, or written before #321) and with an image from before #322
// (no delivery mode, no variants) package, validate and restore without a
// media directory and without any variant. Images are optional: they never
// make an otherwise valid snapshot unpublishable.
func TestPackage_LegacyAndTextOnlySnapshots(t *testing.T) {
	legacyImage := &domain.StoryImage{
		URL: "https://img.publisher.test/legacy.jpg", Attribution: "Photo: Publisher",
		SourceID: "p1", SourceName: "P", ArticleURL: "https://news.example.org/a", Provenance: domain.ImageFromMediaContent,
	}
	for name, image := range map[string]*domain.StoryImage{"text only": nil, "pre-delivery image": legacyImage} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dataDir, storiesDir := writeWorkspace(t, root, "2026-12-03T10:00:00Z", nil)
			var snap domain.Snapshot
			require.NoError(t, json.Unmarshal(validSnapshotJSON(t, "2026-12-03T10:00:00Z"), &snap))
			for i := range snap.Stories {
				snap.Stories[i].Image = image
			}
			b, err := snap.Render()
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(dataDir, "homepage.json"), b, 0o644))

			out := filepath.Join(root, "dist", "site-snapshot")
			manifest, _, err := Package(dataDir, storiesDir, out, PackageMeta{})
			require.NoError(t, err)
			for _, f := range manifest.Files {
				assert.False(t, strings.HasPrefix(f.Path, "media/"), "no variant expected, got %s", f.Path)
			}
			restoreMedia := filepath.Join(root, "site", "static", "media")
			_, _, err = RestoreWithMedia(out+".tar.gz", filepath.Join(root, "site", "data"), filepath.Join(root, "site", "content", "stories"), restoreMedia)
			require.NoError(t, err)
			entries, _ := os.ReadDir(restoreMedia)
			assert.Empty(t, entries)
		})
	}
}
