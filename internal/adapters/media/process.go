package media

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/jpeg"
	"image/png"

	"golang.org/x/image/draw"
	"golang.org/x/image/webp"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// variantFile is one encoded variant and its bytes.
type variantFile struct {
	variant domain.ImageVariant
	data    []byte
}

// processed is a successfully prepared image.
type processed struct {
	width, height int // decoded source size
	files         []variantFile
}

func (p processed) totalBytes() int64 {
	var n int64
	for _, f := range p.files {
		n += int64(len(f.data))
	}
	return n
}

// decodeConfig reads only the header of a raster image.
func decodeConfig(data []byte, format string) (image.Config, error) {
	r := bytes.NewReader(data)
	switch format {
	case formatJPEG:
		return jpeg.DecodeConfig(r)
	case formatPNG:
		return png.DecodeConfig(r)
	case formatWebP:
		return webp.DecodeConfig(r)
	}
	return image.Config{}, omit(domain.MediaOmitContentType, "unsupported format %q", format)
}

func decode(data []byte, format string) (image.Image, error) {
	r := bytes.NewReader(data)
	switch format {
	case formatJPEG:
		return jpeg.Decode(r)
	case formatPNG:
		return png.Decode(r)
	case formatWebP:
		return webp.Decode(r)
	}
	return nil, omit(domain.MediaOmitContentType, "unsupported format %q", format)
}

// variantWidths returns the widths to produce for a source of width srcW:
// every configured width below it, plus the source width itself when it is
// below the largest configured width. Images are never upscaled.
func variantWidths(srcW int, widths []int) []int {
	var out []int
	for _, w := range widths {
		if w < srcW {
			out = append(out, w)
		}
	}
	if len(widths) > 0 && srcW <= widths[len(widths)-1] {
		out = append(out, srcW)
	}
	return out
}

// outputFormat chooses the encoding of the variants. The source format is
// kept unless the publisher permits format changes: then an opaque image
// becomes JPEG (smaller) and a transparent one PNG. WebP cannot be encoded
// with the standard library, so a WebP source needs the format permission.
func outputFormat(srcFormat string, img image.Image, formatPermitted bool) (string, bool) {
	opaque := true
	if o, ok := img.(interface{ Opaque() bool }); ok {
		opaque = o.Opaque()
	}
	switch {
	case srcFormat == formatJPEG:
		return formatJPEG, true
	case !formatPermitted && srcFormat == formatPNG:
		return formatPNG, true
	case !formatPermitted:
		return "", false
	case opaque:
		return formatJPEG, true
	}
	return formatPNG, true
}

// process checks, decodes and resizes one downloaded image. Pixel limits
// are enforced on the header before any pixel is decoded.
func process(data []byte, format string, policy domain.ImagePolicy, mp domain.MediaPolicy) (processed, error) {
	cfg, err := decodeConfig(data, format)
	if err != nil {
		return processed{}, omit(domain.MediaOmitDecode, "%v", err)
	}
	switch {
	case cfg.Width < domain.MinImageEdge || cfg.Height < domain.MinImageEdge:
		return processed{}, omit(domain.MediaOmitTooSmall, "%dx%d", cfg.Width, cfg.Height)
	case cfg.Width > mp.MaxEdge || cfg.Height > mp.MaxEdge || int64(cfg.Width)*int64(cfg.Height) > mp.MaxPixels:
		return processed{}, omit(domain.MediaOmitPixels, "%dx%d", cfg.Width, cfg.Height)
	}
	src, err := decode(data, format)
	if err != nil {
		return processed{}, omit(domain.MediaOmitDecode, "%v", err)
	}
	b := src.Bounds()
	if b.Dx() != cfg.Width || b.Dy() != cfg.Height {
		return processed{}, omit(domain.MediaOmitDecode, "header %dx%d, decoded %dx%d", cfg.Width, cfg.Height, b.Dx(), b.Dy())
	}
	outFmt, ok := outputFormat(format, src, policy.PermitsTransform(domain.ImageTransformFormat))
	if !ok {
		return processed{}, omit(domain.MediaOmitFormat, "%s needs the format transformation", format)
	}

	widths := variantWidths(cfg.Width, mp.Widths)
	out := processed{width: cfg.Width, height: cfg.Height}
	// Largest first: each smaller variant is scaled from the previous one,
	// which keeps large sources cheap to process.
	prev := src
	for i := len(widths) - 1; i >= 0; i-- {
		w := widths[i]
		h := int((int64(cfg.Height)*int64(w) + int64(cfg.Width)/2) / int64(cfg.Width))
		if h < domain.MinImageEdge {
			continue
		}
		scaled := scale(prev, w, h, outFmt)
		prev = scaled
		enc, ok := encode(scaled, outFmt, mp.TargetBytes(w), mp.JPEGQualities)
		if !ok {
			continue
		}
		out.files = append([]variantFile{{
			variant: domain.ImageVariant{
				Path:     variantPath(enc, outFmt),
				Width:    w,
				Height:   h,
				Bytes:    int64(len(enc)),
				MIMEType: outFmt,
			},
			data: enc,
		}}, out.files...)
	}
	if len(out.files) == 0 {
		return processed{}, omit(domain.MediaOmitTarget, "no variant fits its size target")
	}
	return out, nil
}

// scale resizes src to w x h. JPEG output is drawn on an opaque canvas.
func scale(src image.Image, w, h int, outFmt string) image.Image {
	rect := image.Rect(0, 0, w, h)
	var dst draw.Image
	if outFmt == formatJPEG {
		dst = image.NewRGBA(rect)
	} else {
		dst = image.NewNRGBA(rect)
	}
	if src.Bounds().Dx() == w && src.Bounds().Dy() == h {
		// Same size: copy the pixels (re-encoding strips all metadata).
		draw.Draw(dst, rect, src, src.Bounds().Min, draw.Src)
		return dst
	}
	draw.CatmullRom.Scale(dst, rect, src, src.Bounds(), draw.Src, nil)
	return dst
}

// encode encodes img within target bytes: JPEG tries each quality in turn,
// PNG uses the best compression once. Encoders strip every metadata block
// (EXIF, GPS, comments), and their output is deterministic.
func encode(img image.Image, outFmt string, target int64, qualities []int) ([]byte, bool) {
	var buf bytes.Buffer
	if outFmt == formatPNG {
		enc := png.Encoder{CompressionLevel: png.BestCompression}
		if err := enc.Encode(&buf, img); err != nil || int64(buf.Len()) > target {
			return nil, false
		}
		return buf.Bytes(), true
	}
	for _, q := range qualities {
		buf.Reset()
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: q}); err != nil {
			return nil, false
		}
		if int64(buf.Len()) <= target {
			return append([]byte(nil), buf.Bytes()...), true
		}
	}
	return nil, false
}

// variantPath is the content-addressed site path of an encoded variant.
func variantPath(data []byte, outFmt string) string {
	sum := sha256.Sum256(data)
	ext := "jpg"
	if outFmt == formatPNG {
		ext = "png"
	}
	return domain.MediaDirName + "/" + hex.EncodeToString(sum[:])[:32] + "." + ext
}
