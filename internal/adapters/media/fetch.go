// Package media prepares the article images a publisher permits HuddleScope
// to copy (issue #322 / BRAND-10): a hardened download, strict raster
// decoding under pixel limits, responsive resizing and content-addressed
// output files that ship inside the site-snapshot and Pages artifacts.
//
// Every failure omits the image, never the story: Prepare cannot fail an
// export.
package media

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/rss"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Raster formats accepted from publishers. Anything else (SVG and other
// active content, GIF, AVIF, HTML error pages...) is refused.
const (
	formatJPEG = "image/jpeg"
	formatPNG  = "image/png"
	formatWebP = "image/webp"
)

// declaredTypes are the Content-Type values accepted in a response. The
// bytes are sniffed again: the declared type alone is never trusted.
var declaredTypes = map[string]bool{
	formatJPEG: true, "image/jpg": true, "image/pjpeg": true,
	formatPNG:  true,
	formatWebP: true,
}

const imageAccept = "image/webp,image/png,image/jpeg;q=0.9"

// errNonPublic reports a refused connection target.
var errNonPublic = errors.New("refusing to connect to a non-public address")

// errRedirect reports a refused redirect.
var errRedirect = errors.New("redirect refused")

// omitError carries the domain.MediaOmit* reason of a failure.
type omitError struct {
	reason string
	err    error
}

func (e *omitError) Error() string { return e.reason + ": " + e.err.Error() }
func (e *omitError) Unwrap() error { return e.err }

func omit(reason string, format string, args ...any) error {
	return &omitError{reason: reason, err: fmt.Errorf(format, args...)}
}

// reasonOf returns the omit reason of an error.
func reasonOf(err error) string {
	var oe *omitError
	if errors.As(err, &oe) {
		return oe.reason
	}
	switch {
	case errors.Is(err, errNonPublic):
		return domain.MediaOmitAddress
	case errors.Is(err, errRedirect):
		return domain.MediaOmitRedirect
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return domain.MediaOmitTimeout
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return domain.MediaOmitTimeout
	}
	return domain.MediaOmitDownload
}

// fetcher downloads one image under the source's host allow-list.
type fetcher struct {
	userAgent    string
	maxBytes     int64
	maxRedirects int
	// dial refuses non-public addresses; tests replace it to reach a local
	// server.
	dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// transport, when set, is the base transport (tests trust a local
	// certificate with it); the dialer and limits always override it.
	transport *http.Transport
}

func newFetcher(userAgent string, p domain.MediaPolicy) *fetcher {
	if strings.TrimSpace(userAgent) == "" {
		userAgent = domain.DefaultFeedUserAgent
	}
	d := &net.Dialer{Timeout: p.Timeout, Control: publicOnly}
	return &fetcher{
		userAgent:    userAgent,
		maxBytes:     p.MaxDownloadBytes,
		maxRedirects: p.MaxRedirects,
		dial:         d.DialContext,
	}
}

// publicOnly runs on the address actually dialed, after DNS resolution, so
// neither a name resolving to an internal address nor DNS rebinding can
// reach one.
func publicOnly(network, address string, _ syscall.RawConn) error {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return fmt.Errorf("%w: network %q", errNonPublic, network)
	}
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: %q", errNonPublic, address)
	}
	if ap.Port() != 443 || !rss.IsPublicAddr(ap.Addr()) {
		return fmt.Errorf("%w: %s", errNonPublic, address)
	}
	return nil
}

// checkImageURL accepts an https URL without credentials on the default
// port whose host is listed in the source's allowed image hosts.
func checkImageURL(u *url.URL, allowedHosts []string) error {
	switch {
	case u == nil:
		return errors.New("missing URL")
	case !strings.EqualFold(u.Scheme, "https"):
		return fmt.Errorf("scheme %q is not https", u.Scheme)
	case u.User != nil:
		return errors.New("URL carries credentials")
	case u.Port() != "" && u.Port() != "443":
		return fmt.Errorf("port %s is not allowed", u.Port())
	case net.ParseIP(u.Hostname()) != nil:
		return errors.New("IP-literal hosts are not allowed")
	case !domain.HostMatches(u.Hostname(), allowedHosts):
		return fmt.Errorf("host %q is not an allowed image host", u.Hostname())
	}
	return nil
}

func (f *fetcher) client(allowedHosts []string) *http.Client {
	tr := f.transport
	if tr == nil {
		tr = &http.Transport{}
	} else {
		tr = tr.Clone()
	}
	tr.Proxy = nil // a proxy would bypass the address checks
	tr.DialContext = f.dial
	tr.MaxResponseHeaderBytes = 64 * 1024
	tr.DisableKeepAlives = true
	tr.DisableCompression = true
	return &http.Client{
		Transport: tr,
		Jar:       nil, // never store or send cookies
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > f.maxRedirects {
				return fmt.Errorf("%w: more than %d redirects", errRedirect, f.maxRedirects)
			}
			if err := checkImageURL(req.URL, allowedHosts); err != nil {
				return fmt.Errorf("%w: %v", errRedirect, err)
			}
			req.Header.Del("Referer")
			return nil
		},
	}
}

// fetch downloads the image at rawURL. It returns the bytes and the sniffed
// format (one of formatJPEG, formatPNG, formatWebP).
func (f *fetcher) fetch(ctx context.Context, rawURL string, allowedHosts []string) ([]byte, string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, "", omit(domain.MediaOmitDownload, "invalid URL: %v", err)
	}
	if err := checkImageURL(u, allowedHosts); err != nil {
		return nil, "", omit(domain.MediaOmitAddress, "%v", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", err
	}
	// An honest identity and nothing else: no cookies, credentials or
	// referrer are ever sent.
	req.Header.Set("User-Agent", f.userAgent)
	req.Header.Set("Accept", imageAccept)
	resp, err := f.client(allowedHosts).Do(req)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, "", omit(domain.MediaOmitHTTPStatus, "HTTP %d", resp.StatusCode)
	}
	declared, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if !declaredTypes[strings.ToLower(declared)] {
		return nil, "", omit(domain.MediaOmitContentType, "content type %q", declared)
	}
	if resp.ContentLength > f.maxBytes {
		return nil, "", omit(domain.MediaOmitTooLarge, "declared %d bytes, limit %d", resp.ContentLength, f.maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, f.maxBytes+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) > f.maxBytes {
		return nil, "", omit(domain.MediaOmitTooLarge, "more than %d bytes", f.maxBytes)
	}
	sniffed := http.DetectContentType(data)
	switch sniffed {
	case formatJPEG, formatPNG, formatWebP:
		return data, sniffed, nil
	}
	return nil, "", omit(domain.MediaOmitContentType, "content is %q", sniffed)
}
