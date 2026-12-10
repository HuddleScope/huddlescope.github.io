package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Approved fixtures are generated in code (deterministic pixels), except
// the WebP one: the standard library cannot encode WebP.

func gradient(w, h int, alpha bool) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			a := uint8(255)
			if alpha && x < w/2 {
				a = 128
			}
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 255 / w), G: uint8(y * 255 / h), B: uint8((x + y) % 256), A: a})
		}
	}
	return img
}

func jpegFixture(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, gradient(w, h, false), &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func pngFixture(t *testing.T, w, h int, alpha bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, gradient(w, h, alpha)); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func webpFixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/photo.webp") // 800x450, opaque
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// pngHeaderOnly is a PNG whose header declares w x h but carries no pixel
// data: a decompression bomb must be refused from the header alone.
func pngHeaderOnly(w, h uint32) []byte {
	var buf bytes.Buffer
	buf.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8], ihdr[9] = 8, 2 // 8-bit RGB
	chunk := append([]byte("IHDR"), ihdr...)
	_ = binary.Write(&buf, binary.BigEndian, uint32(len(ihdr)))
	buf.Write(chunk)
	_ = binary.Write(&buf, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	return buf.Bytes()
}

func copyPolicy(transforms ...string) domain.ImagePolicy {
	if len(transforms) == 0 {
		transforms = []string{domain.ImageTransformResize}
	}
	return domain.ImagePolicy{
		Status:          domain.ImagePolicyAllowed,
		Evidence:        "https://example.com/terms",
		Attribution:     "Photo: Example",
		AllowedHosts:    []string{"example.com", ".example.com"},
		Transformations: transforms,
		Delivery:        domain.ImageDeliveryCopy,
	}
}

func TestProcess_ApprovedJPEGFixture(t *testing.T) {
	mp := domain.DefaultMediaPolicy()
	data := jpegFixture(t, 1600, 900)
	got, err := process(data, formatJPEG, copyPolicy(), mp)
	if err != nil {
		t.Fatalf("process() error = %v", err)
	}
	if got.width != 1600 || got.height != 900 {
		t.Errorf("source size = %dx%d", got.width, got.height)
	}
	want := [][2]int{{320, 180}, {640, 360}, {960, 540}}
	if len(got.files) != len(want) {
		t.Fatalf("variants = %d, want %d", len(got.files), len(want))
	}
	for i, f := range got.files {
		v := f.variant
		if v.Width != want[i][0] || v.Height != want[i][1] || v.MIMEType != formatJPEG {
			t.Errorf("variant %d = %+v, want %v jpeg", i, v, want[i])
		}
		if !domain.ValidVariantPath(v.Path) || v.Path != variantPath(f.data, formatJPEG) {
			t.Errorf("variant %d path %q is not content-addressed", i, v.Path)
		}
		if v.Bytes != int64(len(f.data)) || v.Bytes > mp.TargetBytes(v.Width) {
			t.Errorf("variant %d is %d bytes, target %d", i, v.Bytes, mp.TargetBytes(v.Width))
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(f.data))
		if err != nil || cfg.Width != v.Width || cfg.Height != v.Height {
			t.Errorf("variant %d decodes as %dx%d (%v)", i, cfg.Width, cfg.Height, err)
		}
	}
	// Deterministic: the same input gives byte-identical files and paths.
	again, err := process(data, formatJPEG, copyPolicy(), mp)
	if err != nil {
		t.Fatal(err)
	}
	for i := range got.files {
		if again.files[i].variant != got.files[i].variant || !bytes.Equal(again.files[i].data, got.files[i].data) {
			t.Errorf("variant %d differs between runs", i)
		}
	}
	img := req("https://img.example.com/a.jpg", copyPolicy()).Image
	img.Delivery = domain.StoryImageLocal
	for _, f := range got.files {
		img.Variants = append(img.Variants, f.variant)
	}
	if err := img.Validate(); err != nil {
		t.Errorf("variants do not validate: %v", err)
	}
}

func TestProcess_NoUpscaling(t *testing.T) {
	got, err := process(jpegFixture(t, 500, 300), formatJPEG, copyPolicy(), domain.DefaultMediaPolicy())
	if err != nil {
		t.Fatal(err)
	}
	var widths []int
	for _, f := range got.files {
		widths = append(widths, f.variant.Width)
	}
	if len(widths) != 2 || widths[0] != 320 || widths[1] != 500 {
		t.Errorf("widths = %v, want [320 500] (source width, never upscaled)", widths)
	}
}

func TestProcess_Formats(t *testing.T) {
	mp := domain.DefaultMediaPolicy()
	cases := []struct {
		name    string
		data    []byte
		format  string
		policy  domain.ImagePolicy
		wantFmt string
		reason  string
	}{
		{"png kept without format permission", pngFixture(t, 400, 300, false), formatPNG, copyPolicy(), formatPNG, ""},
		{"opaque png to jpeg with format permission", pngFixture(t, 400, 300, false), formatPNG, copyPolicy("resize", "format"), formatJPEG, ""},
		{"transparent png stays png", pngFixture(t, 400, 300, true), formatPNG, copyPolicy("resize", "format"), formatPNG, ""},
		{"webp needs format permission", webpFixture(t), formatWebP, copyPolicy(), "", domain.MediaOmitFormat},
		{"webp to jpeg with format permission", webpFixture(t), formatWebP, copyPolicy("resize", "format"), formatJPEG, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := process(tc.data, tc.format, tc.policy, mp)
			if tc.reason != "" {
				if reasonOf(err) != tc.reason {
					t.Fatalf("reason = %q (%v), want %q", reasonOf(err), err, tc.reason)
				}
				return
			}
			if err != nil {
				t.Fatalf("process() error = %v", err)
			}
			for _, f := range got.files {
				if f.variant.MIMEType != tc.wantFmt || http.DetectContentType(f.data) != tc.wantFmt {
					t.Errorf("variant %+v, want %s", f.variant, tc.wantFmt)
				}
			}
		})
	}
}

func TestProcess_Rejections(t *testing.T) {
	mp := domain.DefaultMediaPolicy()
	tight := mp
	tight.ThumbnailMaxBytes, tight.HeroMaxBytes = 200, 200
	cases := []struct {
		name   string
		data   []byte
		format string
		mp     domain.MediaPolicy
		reason string
	}{
		{"malformed", []byte("\xff\xd8\xff\xe0 not really a jpeg"), formatJPEG, mp, domain.MediaOmitDecode},
		{"truncated", jpegFixture(t, 800, 600)[:400], formatJPEG, mp, domain.MediaOmitDecode},
		{"tracking pixel", pngFixture(t, 1, 1, false), formatPNG, mp, domain.MediaOmitTooSmall},
		{"icon", pngFixture(t, 40, 40, false), formatPNG, mp, domain.MediaOmitTooSmall},
		{"decompression bomb", pngHeaderOnly(30000, 30000), formatPNG, mp, domain.MediaOmitPixels},
		{"too many pixels", pngHeaderOnly(7000, 7000), formatPNG, mp, domain.MediaOmitPixels},
		{"over size target", jpegFixture(t, 1200, 800), formatJPEG, tight, domain.MediaOmitTarget},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := process(tc.data, tc.format, copyPolicy(), tc.mp)
			if reasonOf(err) != tc.reason {
				t.Errorf("reason = %q (%v), want %q", reasonOf(err), err, tc.reason)
			}
		})
	}
}

func TestPublicOnly(t *testing.T) {
	for addr, ok := range map[string]bool{
		"93.184.216.34:443":      true,
		"[2606:4700::1111]:443":  true,
		"93.184.216.34:80":       false,
		"127.0.0.1:443":          false,
		"10.1.2.3:443":           false,
		"192.168.1.1:443":        false,
		"169.254.169.254:443":    false, // cloud metadata
		"100.64.0.1:443":         false,
		"[::1]:443":              false,
		"[fd00::1]:443":          false,
		"[::ffff:127.0.0.1]:443": false,
		"[64:ff9b::a00:1]:443":   false,
		"0.0.0.0:443":            false,
		"not-an-address:443":     false,
	} {
		err := publicOnly("tcp", addr, nil)
		if (err == nil) != ok {
			t.Errorf("publicOnly(%s) = %v, want allowed=%v", addr, err, ok)
		}
	}
	if publicOnly("udp", "93.184.216.34:443", nil) == nil {
		t.Error("udp must be refused")
	}
}

// --- Preparer tests against a local TLS server ---------------------------

type server struct {
	srv  *httptest.Server
	hits atomic.Int64
}

func newServer(t *testing.T, h http.HandlerFunc) *server {
	t.Helper()
	s := &server{}
	s.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Referer") != "" {
			http.Error(w, "credentials sent", http.StatusTeapot)
			return
		}
		h(w, r)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func serveBytes(ct string, data []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", ct)
		_, _ = w.Write(data)
	}
}

// newTestPreparer returns a preparer whose connections all reach s (the
// certificate is valid for example.com). Only the dialer and the trusted
// roots differ from production.
func newTestPreparer(t *testing.T, s *server, mp domain.MediaPolicy, cacheDir string) *Preparer {
	t.Helper()
	p, err := NewPreparer(Options{OutDir: filepath.Join(t.TempDir(), "media"), CacheDir: cacheDir, Policy: mp, UserAgent: "huddlescope-test/1"})
	if err != nil {
		t.Fatal(err)
	}
	addr := s.srv.Listener.Addr().String()
	p.fetch.dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}
	p.fetch.transport = s.srv.Client().Transport.(*http.Transport).Clone()
	return p
}

func req(url string, policy domain.ImagePolicy) domain.ImagePrepareRequest {
	return domain.ImagePrepareRequest{
		Image: domain.StoryImage{
			URL: url, Attribution: "Photo: Example", SourceID: "example", SourceName: "Example",
			ArticleURL: "https://www.example.com/news/1", Provenance: domain.ImageFromMediaContent,
			Transformations: policy.Transformations,
		},
		Policy: policy,
	}
}

func TestPreparer_PreparesAndWritesVariants(t *testing.T) {
	data := jpegFixture(t, 1600, 900)
	s := newServer(t, serveBytes("image/jpeg", data))
	p := newTestPreparer(t, s, domain.DefaultMediaPolicy(), "")
	out := p.Prepare(context.Background(), []domain.ImagePrepareRequest{req("https://img.example.com/a.jpg", copyPolicy())})
	img := out[0]
	if img == nil {
		t.Fatalf("image omitted: %+v", p.Report())
	}
	if img.Delivery != domain.StoryImageLocal || len(img.Variants) != 3 || img.Width != 1600 || img.Height != 900 {
		t.Fatalf("image = %+v", img)
	}
	if img.URL != "https://img.example.com/a.jpg" || img.Attribution == "" {
		t.Errorf("provenance and credit must be kept: %+v", img)
	}
	if err := img.Validate(); err != nil {
		t.Errorf("Validate() = %v", err)
	}
	for _, v := range img.Variants {
		b, err := os.ReadFile(filepath.Join(p.opts.OutDir, filepath.Base(v.Path)))
		if err != nil || int64(len(b)) != v.Bytes || variantPath(b, v.MIMEType) != v.Path {
			t.Errorf("variant file %s missing or wrong (%v)", v.Path, err)
		}
	}
	r := p.Report()
	if !r.Enabled || r.Requested != 1 || r.Prepared != 1 || r.Downloads != 1 || r.DownloadedBytes != int64(len(data)) || r.Variants != 3 || r.GeneratedBytes <= 0 {
		t.Errorf("report = %+v", r)
	}
	// Memoized: the story pages pass gets the same image without a download.
	again := p.Prepare(context.Background(), []domain.ImagePrepareRequest{req("https://img.example.com/a.jpg", copyPolicy())})
	if again[0] == nil || again[0].Variants[0] != img.Variants[0] || s.hits.Load() != 1 {
		t.Errorf("second Prepare = %+v, hits %d; want memoized", again[0], s.hits.Load())
	}
}

func TestPreparer_FailuresOmitTheImageOnly(t *testing.T) {
	mp := domain.DefaultMediaPolicy()
	mp.MaxDownloadBytes = 64 << 10
	mp.Timeout = 300 * time.Millisecond
	mp.TotalTimeout = 5 * time.Second
	big := jpegFixture(t, 2000, 1500)
	if len(big) <= int(mp.MaxDownloadBytes) {
		t.Fatalf("fixture too small: %d", len(big))
	}
	ok := jpegFixture(t, 800, 450)
	s := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok.jpg":
			serveBytes("image/jpeg", ok)(w, r)
		case "/missing.jpg":
			http.NotFound(w, r)
		case "/page.jpg":
			serveBytes("text/html", []byte("<html><body>login</body></html>"))(w, r)
		case "/svg.jpg":
			serveBytes("image/svg+xml", []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`))(w, r)
		case "/lying.jpg":
			serveBytes("image/jpeg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`))(w, r)
		case "/gif.jpg":
			serveBytes("image/gif", []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;"))(w, r)
		case "/big.jpg":
			serveBytes("image/jpeg", big)(w, r)
		case "/big-chunked.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			for i := 0; i < len(big); i += 4096 {
				_, _ = w.Write(big[i:min(i+4096, len(big))])
				w.(http.Flusher).Flush()
			}
		case "/malformed.jpg":
			serveBytes("image/jpeg", append([]byte("\xff\xd8\xff\xe0"), make([]byte, 500)...))(w, r)
		case "/pixel.png":
			serveBytes("image/png", pngFixture(t, 1, 1, false))(w, r)
		case "/bomb.png":
			serveBytes("image/png", pngHeaderOnly(40000, 40000))(w, r)
		case "/slow.jpg":
			time.Sleep(time.Second)
			serveBytes("image/jpeg", ok)(w, r)
		case "/redirect-out":
			http.Redirect(w, r, "https://evil.test/x.jpg", http.StatusFound)
		case "/redirect-http":
			http.Redirect(w, r, "http://img.example.com/ok.jpg", http.StatusFound)
		case "/redirect-ok":
			http.Redirect(w, r, "https://cdn.example.com/ok.jpg", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	})
	p := newTestPreparer(t, s, mp, "")
	cases := []struct {
		path   string
		reason string
	}{
		{"/ok.jpg", ""},
		{"/missing.jpg", domain.MediaOmitHTTPStatus},
		{"/page.jpg", domain.MediaOmitContentType},
		{"/svg.jpg", domain.MediaOmitContentType},
		{"/lying.jpg", domain.MediaOmitContentType},
		{"/gif.jpg", domain.MediaOmitContentType},
		{"/big.jpg", domain.MediaOmitTooLarge},
		{"/big-chunked.jpg", domain.MediaOmitTooLarge},
		{"/malformed.jpg", domain.MediaOmitDecode},
		{"/pixel.png", domain.MediaOmitTooSmall},
		{"/bomb.png", domain.MediaOmitPixels},
		{"/slow.jpg", domain.MediaOmitTimeout},
		{"/redirect-out", domain.MediaOmitRedirect},
		{"/redirect-http", domain.MediaOmitRedirect},
		{"/redirect-ok", ""},
		{"/loop", domain.MediaOmitRedirect},
	}
	var reqs []domain.ImagePrepareRequest
	for _, c := range cases {
		reqs = append(reqs, req("https://img.example.com"+c.path, copyPolicy()))
	}
	// Not on the allow-list, an IP literal and plain http: refused before
	// any request.
	reqs = append(reqs,
		req("https://other.test/x.jpg", copyPolicy()),
		req("https://127.0.0.1/x.jpg", copyPolicy()),
		req("http://img.example.com/ok.jpg", copyPolicy()),
	)
	out := p.Prepare(context.Background(), reqs)
	for i, c := range cases {
		if (out[i] != nil) != (c.reason == "") {
			t.Errorf("%s: prepared=%v, want reason %q", c.path, out[i] != nil, c.reason)
		}
	}
	for i := len(cases); i < len(reqs); i++ {
		if out[i] != nil {
			t.Errorf("%s must be refused", reqs[i].Image.URL)
		}
	}
	r := p.Report()
	want := map[string]int{
		domain.MediaOmitHTTPStatus:  1,
		domain.MediaOmitContentType: 4,
		domain.MediaOmitTooLarge:    2,
		domain.MediaOmitDecode:      1,
		domain.MediaOmitTooSmall:    1,
		domain.MediaOmitPixels:      1,
		domain.MediaOmitTimeout:     1,
		domain.MediaOmitRedirect:    3,
		domain.MediaOmitAddress:     3,
	}
	for k, v := range want {
		if r.Omitted[k] != v {
			t.Errorf("omitted[%s] = %d, want %d (report %+v)", k, r.Omitted[k], v, r.Omitted)
		}
	}
	if r.Prepared != 2 {
		t.Errorf("prepared = %d, want 2", r.Prepared)
	}
}

func TestPreparer_BudgetAndImageLimitFollowRequestOrder(t *testing.T) {
	s := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		// A distinct image per path, so each one costs its own bytes.
		n := len(r.URL.Path)
		serveBytes("image/jpeg", jpegFixture(t, 900+n, 500))(w, r)
	})
	probe := newTestPreparer(t, s, domain.DefaultMediaPolicy(), "")
	one := probe.Prepare(context.Background(), []domain.ImagePrepareRequest{req("https://img.example.com/a.jpg", copyPolicy())})[0]
	if one == nil {
		t.Fatal("probe image omitted")
	}
	var size int64
	for _, v := range one.Variants {
		size += v.Bytes
	}

	mp := domain.DefaultMediaPolicy()
	mp.BudgetBytes = size*2 + size/2 // room for two images, not three
	urls := []string{"https://img.example.com/a.jpg", "https://img.example.com/bb.jpg", "https://img.example.com/ccc.jpg", "https://img.example.com/dddd.jpg"}
	for run := 0; run < 3; run++ {
		p := newTestPreparer(t, s, mp, "")
		var reqs []domain.ImagePrepareRequest
		for _, u := range urls {
			reqs = append(reqs, req(u, copyPolicy()))
		}
		out := p.Prepare(context.Background(), reqs)
		if out[0] == nil || out[1] == nil || out[2] != nil || out[3] != nil {
			t.Fatalf("run %d: prepared %v, want the first two only", run, []bool{out[0] != nil, out[1] != nil, out[2] != nil, out[3] != nil})
		}
		if r := p.Report(); r.Omitted[domain.MediaOmitBudget] != 2 || r.GeneratedBytes > mp.BudgetBytes {
			t.Errorf("report = %+v", r)
		}
	}

	limit := domain.DefaultMediaPolicy()
	limit.MaxImages = 1
	p := newTestPreparer(t, s, limit, "")
	out := p.Prepare(context.Background(), []domain.ImagePrepareRequest{req(urls[0], copyPolicy()), req(urls[1], copyPolicy())})
	if out[0] == nil || out[1] != nil || p.Report().Omitted[domain.MediaOmitImageLimit] != 1 {
		t.Errorf("image limit not applied: %+v", p.Report())
	}
}

func TestPreparer_CacheOnlyWherePermitted(t *testing.T) {
	data := jpegFixture(t, 1200, 700)
	s := newServer(t, serveBytes("image/jpeg", data))
	cacheDir := t.TempDir()
	url := "https://img.example.com/cached.jpg"

	// Without the cache permission nothing is stored.
	p := newTestPreparer(t, s, domain.DefaultMediaPolicy(), cacheDir)
	if p.Prepare(context.Background(), []domain.ImagePrepareRequest{req(url, copyPolicy())})[0] == nil {
		t.Fatal("image omitted")
	}
	p.Finish()
	if entries, _ := os.ReadDir(cacheDir); len(entries) != 0 {
		t.Fatalf("cache written without permission: %v", entries)
	}

	cached := copyPolicy()
	cached.Cache = true
	first := newTestPreparer(t, s, domain.DefaultMediaPolicy(), cacheDir)
	a := first.Prepare(context.Background(), []domain.ImagePrepareRequest{req(url, cached)})[0]
	first.Finish()
	hits := s.hits.Load()

	second := newTestPreparer(t, s, domain.DefaultMediaPolicy(), cacheDir)
	b := second.Prepare(context.Background(), []domain.ImagePrepareRequest{req(url, cached)})[0]
	if a == nil || b == nil || s.hits.Load() != hits || second.Report().CacheHits != 1 || second.Report().Downloads != 0 {
		t.Fatalf("cache not reused: hits %d -> %d, report %+v", hits, s.hits.Load(), second.Report())
	}
	for i := range a.Variants {
		if a.Variants[i] != b.Variants[i] {
			t.Errorf("cached variant %d differs", i)
		}
	}
	if _, err := os.Stat(filepath.Join(second.opts.OutDir, filepath.Base(b.Variants[0].Path))); err != nil {
		t.Errorf("cached variant not written to the output: %v", err)
	}
	second.Finish()

	// A tampered entry is refused and replaced by a fresh download.
	entries, _ := os.ReadDir(cacheDir)
	if len(entries) != 1 {
		t.Fatalf("cache entries = %d", len(entries))
	}
	victim := filepath.Join(cacheDir, entries[0].Name(), filepath.Base(b.Variants[0].Path))
	if err := os.WriteFile(victim, []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	third := newTestPreparer(t, s, domain.DefaultMediaPolicy(), cacheDir)
	if third.Prepare(context.Background(), []domain.ImagePrepareRequest{req(url, cached)})[0] == nil || third.Report().CacheHits != 0 || third.Report().Downloads != 1 {
		t.Errorf("tampered cache entry reused: %+v", third.Report())
	}
	third.Finish()

	// Expired entries are not reused.
	old := newTestPreparer(t, s, domain.DefaultMediaPolicy(), cacheDir)
	old.now = func() time.Time { return time.Now().Add(8 * 24 * time.Hour) }
	if old.Prepare(context.Background(), []domain.ImagePrepareRequest{req(url, cached)})[0] == nil || old.Report().CacheHits != 0 {
		t.Errorf("expired cache entry reused: %+v", old.Report())
	}

	// Revoked: a run that no longer requests the image (policy changed)
	// prunes its entry.
	revoked := newTestPreparer(t, s, domain.DefaultMediaPolicy(), cacheDir)
	revoked.Finish()
	if entries, _ := os.ReadDir(cacheDir); len(entries) != 0 {
		t.Errorf("unused cache entries kept after revocation: %d", len(entries))
	}
}

func TestPreparer_FinishRemovesStaleVariants(t *testing.T) {
	s := newServer(t, serveBytes("image/jpeg", jpegFixture(t, 700, 400)))
	p := newTestPreparer(t, s, domain.DefaultMediaPolicy(), "")
	if err := os.MkdirAll(p.opts.OutDir, 0o750); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(p.opts.OutDir, strings.Repeat("a", 32)+".jpg")
	keep := filepath.Join(p.opts.OutDir, "README")
	for _, f := range []string{stale, keep} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	img := p.Prepare(context.Background(), []domain.ImagePrepareRequest{req("https://img.example.com/a.jpg", copyPolicy())})[0]
	p.Finish()
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Error("stale variant kept")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Error("unrelated file removed")
	}
	if _, err := os.Stat(filepath.Join(p.opts.OutDir, filepath.Base(img.Variants[0].Path))); err != nil {
		t.Error("current variant removed")
	}
}

func TestNewPreparer_Validation(t *testing.T) {
	if _, err := NewPreparer(Options{Policy: domain.DefaultMediaPolicy()}); err == nil {
		t.Error("missing output directory accepted")
	}
	bad := domain.DefaultMediaPolicy()
	bad.Widths = []int{640, 320}
	if _, err := NewPreparer(Options{OutDir: t.TempDir(), Policy: bad}); err == nil {
		t.Error("invalid policy accepted")
	}
}

// TestPreparer_ReadVariants (issue #457 / SNAP-08): the snapshot writer
// bundles prepared variant bytes from the cache by their content-addressed
// paths; a path no valid entry carries fails closed.
func TestPreparer_ReadVariants(t *testing.T) {
	data := jpegFixture(t, 1200, 700)
	s := newServer(t, serveBytes("image/jpeg", data))
	cacheDir := t.TempDir()
	cached := copyPolicy()
	cached.Cache = true
	p := newTestPreparer(t, s, domain.DefaultMediaPolicy(), cacheDir)
	img := p.Prepare(context.Background(), []domain.ImagePrepareRequest{req("https://img.example.com/cached.jpg", cached)})[0]
	if img == nil {
		t.Fatal("image omitted")
	}
	p.Finish()

	paths := make([]string, len(img.Variants))
	for i, v := range img.Variants {
		paths[i] = v.Path
	}
	got, err := p.ReadVariants(paths)
	if err != nil {
		t.Fatalf("ReadVariants: %v", err)
	}
	for _, v := range img.Variants {
		b, ok := got[v.Path]
		if !ok {
			t.Fatalf("variant %s missing", v.Path)
		}
		if int64(len(b)) != v.Bytes || variantPath(b, v.MIMEType) != v.Path {
			t.Errorf("variant %s bytes wrong (%d bytes)", v.Path, len(b))
		}
	}
	// The bytes are the prepared copies the pipeline wrote, re-checked on
	// read against the cache entry checksums.
	onDisk, err := os.ReadFile(filepath.Join(p.opts.OutDir, filepath.Base(img.Variants[0].Path)))
	if err != nil || !bytes.Equal(onDisk, got[img.Variants[0].Path]) {
		t.Errorf("ReadVariants disagrees with the prepared variant (%v)", err)
	}

	if _, err := p.ReadVariants([]string{"media/" + strings.Repeat("0", 32) + ".jpg"}); err == nil {
		t.Fatal("expected an error for an unknown variant path")
	}
}
