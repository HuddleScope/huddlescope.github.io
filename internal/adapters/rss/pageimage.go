package rss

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
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Optional article-page image metadata (issue #320).
//
// For sources whose image policy opts in (images.page_metadata), the
// og:image / twitter:image of the exact article page may be read when the
// feed item carries no eligible image. The lookup is bounded and hardened:
//
//   - https only, to hosts listed in images.article_hosts, port 443;
//   - every connection is checked after DNS resolution: loopback, private,
//     link-local, CGNAT, documentation, multicast and other non-public
//     addresses are refused (also for redirect targets and rebinding);
//   - at most pageMaxRedirects redirects, each to an allowed https host;
//   - no proxy, no cookie jar, no credentials, honest User-Agent;
//   - only a 200 text/html answer is read, at most pageMaxBytes, and only
//     the document head;
//   - robots meta or X-Robots-Tag noimageindex/none/noai/noimageai is a
//     publisher opt-out: no image is taken from the page.
//
// Failures are reported to the caller and never fail a feed fetch.

const (
	pageTimeout      = 10 * time.Second
	pageMaxBytes     = 512 * 1024
	pageMaxRedirects = 3
	pageAccept       = "text/html, application/xhtml+xml;q=0.9"
	// pageBudget bounds all page lookups of one feed fetch.
	pageBudget = 60 * time.Second
)

// errPageOptOut reports a page whose robots directives refuse image reuse.
var errPageOptOut = errors.New("article page opts out of image reuse")

// errNonPublicAddress reports a connection to a non-public address.
var errNonPublicAddress = errors.New("refusing to connect to a non-public address")

// PageImageResolver reads image metadata from article pages.
type PageImageResolver struct {
	userAgent string
	maxBytes  int64
	timeout   time.Duration
	// dial is the connection function; the default refuses non-public
	// addresses. Tests replace it to reach a local server.
	dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// transport, when set, is the base transport (tests use it to trust a
	// local certificate); the dialer and limits above always override it.
	transport *http.Transport
}

// NewPageImageResolver creates a resolver sending userAgent (the built-in
// HuddleScope identity when empty).
func NewPageImageResolver(userAgent string) *PageImageResolver {
	if strings.TrimSpace(userAgent) == "" {
		userAgent = domain.DefaultFeedUserAgent
	}
	d := &net.Dialer{Timeout: pageTimeout, Control: publicAddressControl}
	return &PageImageResolver{
		userAgent: userAgent,
		maxBytes:  pageMaxBytes,
		timeout:   pageTimeout,
		dial:      d.DialContext,
	}
}

// publicAddressControl runs after DNS resolution, on the address actually
// dialed, so neither a hostname resolving to an internal address nor a
// rebinding answer can reach one.
func publicAddressControl(network, address string, _ syscall.RawConn) error {
	return checkDialAddress(network, address)
}

// checkDialAddress accepts only TCP connections to public unicast addresses
// on port 443.
func checkDialAddress(network, address string) error {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return fmt.Errorf("%w: network %q", errNonPublicAddress, network)
	}
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: %q", errNonPublicAddress, address)
	}
	if ap.Port() != 443 {
		return fmt.Errorf("%w: port %d", errNonPublicAddress, ap.Port())
	}
	if !IsPublicAddr(ap.Addr()) {
		return fmt.Errorf("%w: %s", errNonPublicAddress, ap.Addr())
	}
	return nil
}

// nonPublicPrefixes are special-purpose ranges not covered by the netip
// predicates (RFC 6890 and successors).
var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),   // CGNAT
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2
	netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved, broadcast
	netip.MustParsePrefix("64:ff9b::/96"),    // NAT64 (may embed internal IPv4)
	netip.MustParsePrefix("64:ff9b:1::/48"),  // local-use NAT64
	netip.MustParsePrefix("100::/64"),        // discard-only
	netip.MustParsePrefix("2001::/23"),       // IETF protocol assignments
	netip.MustParsePrefix("2001:db8::/32"),   // documentation
	netip.MustParsePrefix("2002::/16"),       // 6to4 (may embed internal IPv4)
}

// IsPublicAddr reports whether a is a globally routable unicast address.
func IsPublicAddr(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() ||
		a.IsLinkLocalUnicast() || a.IsMulticast() || a.IsUnspecified() {
		return false
	}
	for _, p := range nonPublicPrefixes {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// client builds the hardened client for one lookup.
func (r *PageImageResolver) client(articleHosts []string) *http.Client {
	tr := r.transport
	if tr == nil {
		tr = &http.Transport{}
	} else {
		tr = tr.Clone()
	}
	tr.Proxy = nil // a proxy would bypass the address checks
	tr.DialContext = r.dial
	tr.TLSHandshakeTimeout = r.timeout
	tr.ResponseHeaderTimeout = r.timeout
	tr.MaxResponseHeaderBytes = 64 * 1024
	tr.DisableKeepAlives = true
	return &http.Client{
		Transport: tr,
		Timeout:   r.timeout,
		Jar:       nil,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > pageMaxRedirects {
				return fmt.Errorf("stopped after %d redirects", pageMaxRedirects)
			}
			if err := checkPageURL(req.URL, articleHosts); err != nil {
				return fmt.Errorf("redirect refused: %w", err)
			}
			for _, h := range crossHostDropHeaders {
				req.Header.Del(h)
			}
			return nil
		},
	}
}

// checkPageURL accepts an https URL without credentials whose host is one
// of the article hosts, on the default port.
func checkPageURL(u *url.URL, articleHosts []string) error {
	switch {
	case u == nil:
		return errors.New("missing URL")
	case !strings.EqualFold(u.Scheme, "https"):
		return fmt.Errorf("scheme %q is not https", u.Scheme)
	case u.User != nil:
		return errors.New("URL carries credentials")
	case u.Port() != "" && u.Port() != "443":
		return fmt.Errorf("port %s is not allowed", u.Port())
	case !domain.HostMatches(u.Hostname(), articleHosts):
		return fmt.Errorf("host %q is not an allowed article host", u.Hostname())
	}
	return nil
}

// Resolve reads the og:image / twitter:image candidates of the article page
// at articleURL. It returns errPageOptOut when the page refuses image
// reuse, and an error for any refused or failed request.
func (r *PageImageResolver) Resolve(ctx context.Context, articleURL string, articleHosts []string) ([]domain.ImageCandidate, error) {
	u, err := url.Parse(strings.TrimSpace(articleURL))
	if err != nil {
		return nil, fmt.Errorf("invalid article URL: %w", err)
	}
	if err := checkPageURL(u, articleHosts); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", r.userAgent)
	req.Header.Set("Accept", pageAccept)

	resp, err := r.client(articleHosts).Do(req)
	if err != nil {
		return nil, err
	}
	defer closeResponseBody(resp)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("article page answered HTTP %d", resp.StatusCode)
	}
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mt != "text/html" && mt != "application/xhtml+xml" {
		return nil, fmt.Errorf("article page is %q, not HTML", mt)
	}
	for _, v := range resp.Header.Values("X-Robots-Tag") {
		if robotsOptOut(v) {
			return nil, errPageOptOut
		}
	}
	meta, err := readPageHead(io.LimitReader(resp.Body, r.maxBytes))
	if err != nil {
		return nil, err
	}
	if meta.optOut {
		return nil, errPageOptOut
	}
	final := resp.Request.URL // relative references resolve against the answering page
	var out []domain.ImageCandidate
	add := func(raw string, p domain.ImageProvenance) {
		if strings.TrimSpace(raw) == "" {
			return
		}
		c := domain.ImageCandidate{
			URL:        strings.TrimSpace(raw),
			ArticleURL: articleURL,
			Provenance: p,
		}
		if abs, err := final.Parse(c.URL); err == nil {
			c.URL = abs.String()
		}
		if p == domain.ImageFromOpenGraph {
			c.Width = domain.ParseImageDimension(meta.ogWidth)
			c.Height = domain.ParseImageDimension(meta.ogHeight)
			c.MIMEType = strings.ToLower(strings.TrimSpace(meta.ogType))
		}
		out = append(out, c)
	}
	add(meta.ogImage, domain.ImageFromOpenGraph)
	if meta.twitterImage != meta.ogImage {
		add(meta.twitterImage, domain.ImageFromTwitterCard)
	}
	return out, nil
}

// robotsOptOut reports robots directives refusing image reuse.
func robotsOptOut(v string) bool {
	for _, d := range strings.FieldsFunc(strings.ToLower(v), func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
		// X-Robots-Tag may be scoped to a user agent: "otherbot: noindex".
		d = d[strings.LastIndex(d, ":")+1:]
		switch d {
		case "noimageindex", "none", "noai", "noimageai":
			return true
		}
	}
	return false
}

type pageMeta struct {
	ogImage, ogWidth, ogHeight, ogType string
	twitterImage                       string
	optOut                             bool
}

// readPageHead tokenizes the document head and collects image metadata and
// robots directives. It stops at <body> or </head>.
func readPageHead(r io.Reader) (pageMeta, error) {
	var m pageMeta
	z := html.NewTokenizer(r)
	for {
		switch z.Next() {
		case html.ErrorToken:
			if errors.Is(z.Err(), io.EOF) {
				return m, nil
			}
			return m, z.Err()
		case html.EndTagToken:
			if name, _ := z.TagName(); atom.Lookup(name) == atom.Head {
				return m, nil
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			tok := z.Token()
			switch tok.DataAtom {
			case atom.Body:
				return m, nil
			case atom.Meta:
				m.apply(tok.Attr)
			}
		}
	}
}

func (m *pageMeta) apply(attrs []html.Attribute) {
	var key, content string
	for _, a := range attrs {
		switch strings.ToLower(a.Key) {
		case "property", "name":
			if key == "" {
				key = strings.ToLower(strings.TrimSpace(a.Val))
			}
		case "content":
			content = a.Val
		}
	}
	setOnce := func(dst *string) {
		if *dst == "" {
			*dst = strings.TrimSpace(content)
		}
	}
	switch key {
	case "og:image:secure_url":
		// Preferred over og:image: it is the https form.
		if strings.TrimSpace(content) != "" {
			m.ogImage = strings.TrimSpace(content)
		}
	case "og:image", "og:image:url":
		setOnce(&m.ogImage)
	case "og:image:width":
		setOnce(&m.ogWidth)
	case "og:image:height":
		setOnce(&m.ogHeight)
	case "og:image:type":
		setOnce(&m.ogType)
	case "twitter:image", "twitter:image:src":
		setOnce(&m.twitterImage)
	case "robots":
		if robotsOptOut(content) {
			m.optOut = true
		}
	}
}
