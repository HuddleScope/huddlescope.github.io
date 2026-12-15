// Package feeddiscovery finds the official football feeds an athletics
// website advertises (issue #538, FEEDS-15).
//
// SIDEARM Sports sites (and many others) publish their feed index at
// /rss_feeds or /rss_feeds.aspx, and every well-formed site also carries
// HTML feed metadata (<link rel="alternate" type="application/rss+xml">).
// The discoverer reads exactly those places — never by guessing feed URLs
// from patterns — resolves the advertised links, classifies them by sport
// evidence (title and path), deduplicates them and matches the domain
// against the team registry so a feed is only ever reported for the team
// that owns the website.
//
// The discoverer is a manual audit tool, not part of routine ingestion:
// nothing here runs during an ingest. It is respectful by construction:
//
//   - a fixed request budget per domain (the two feed-index paths, plus
//     the homepage only when no football feed was found yet);
//   - one request per path, no retries, an honest User-Agent, a per-host
//     delay and a per-request timeout;
//   - redirects are followed at most maxRedirects times and recorded;
//   - responses are read with a size cap;
//   - results are deterministic: domains are processed with a bounded
//     worker pool but reported in input order, and every result list is
//     sorted, so two runs over the same sites produce the same document.
package feeddiscovery

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Defaults of the discoverer. They are part of the documented contract of
// the CLI command built on this package.
const (
	DefaultTimeout    = 15 * time.Second
	DefaultHostDelay  = time.Second
	DefaultConcurrenc = 2
	MaxConcurrency    = 8
	defaultMaxBytes   = 1 << 20 // 1 MiB of HTML per response
	maxRedirects      = 5
	pageAccept        = "text/html, application/xhtml+xml;q=0.9"
)

// Sport classifications of a discovered feed.
const (
	SportFootball = "football"
	SportOther    = "other"
)

// probePaths are the well-known feed index locations, probed in order. The
// homepage ("/") is probed only when no football feed was found yet.
var probePaths = []string{"/rss_feeds", "/rss_feeds.aspx"}

// Options configures a Discover run.
type Options struct {
	// UserAgent is the honest identity sent with every request (the
	// built-in HuddleScope identity when empty).
	UserAgent string
	// Timeout bounds one request (DefaultTimeout when zero).
	Timeout time.Duration
	// HostDelay is the minimum interval between two requests to the same
	// host (DefaultHostDelay when zero; a negative value disables it, which
	// only makes sense for tests and offline replays).
	HostDelay time.Duration
	// Concurrency is the number of domains probed in parallel
	// (DefaultConcurrenc when zero, at most MaxConcurrency).
	Concurrency int
	// MaxBytes caps one response body (defaultMaxBytes when zero).
	MaxBytes int64
	// Client overrides the HTTP client. Tests inject one; production code
	// leaves it nil and gets the hardened default (TLS minimum 1.2, no
	// cookies, no proxy reuse beyond the default transport).
	Client *http.Client

	// hosts is the per-run request limiter, set by Discover.
	hosts *hostLimiter
}

func (o *Options) applyDefaults() {
	if strings.TrimSpace(o.UserAgent) == "" {
		o.UserAgent = domain.DefaultFeedUserAgent
	}
	if o.Timeout <= 0 {
		o.Timeout = DefaultTimeout
	}
	if o.HostDelay == 0 {
		o.HostDelay = DefaultHostDelay
	}
	if o.HostDelay < 0 {
		o.HostDelay = 0
	}
	if o.Concurrency <= 0 {
		o.Concurrency = DefaultConcurrenc
	}
	if o.Concurrency > MaxConcurrency {
		o.Concurrency = MaxConcurrency
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = defaultMaxBytes
	}
	if o.Client == nil {
		o.Client = &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
			},
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= maxRedirects {
					return fmt.Errorf("stopped after %d redirects", maxRedirects)
				}
				return nil
			},
		}
	}
}

// TeamInfo is one team of the registry, used to match a discovered domain
// back to the team that owns the website.
type TeamInfo struct {
	Slug   string
	ID     string
	Name   string
	League string
	// Website is the registry website URL (https://... or a bare host).
	Website string
}

// FeedLink is one advertised feed discovered on a domain.
type FeedLink struct {
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
	// Sport is the sport evidence classification: "football" or "other".
	Sport string `json:"sport"`
}

// RequestRecord is one HTTP request the discovery sent.
type RequestRecord struct {
	Path        string `json:"path"`
	FinalURL    string `json:"final_url,omitempty"`
	Status      int    `json:"http_status"`
	Redirects   int    `json:"redirects"`
	ContentType string `json:"content_type,omitempty"`
	Error       string `json:"error,omitempty"`
}

// TeamMatch is a registry team matched to a domain.
type TeamMatch struct {
	Slug   string `json:"slug"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	League string `json:"league,omitempty"`
}

// Result is the deterministic report of one probed domain.
type Result struct {
	Domain string `json:"domain"`
	// Team is the registry team owning the domain, when exactly one team
	// of the registry lists the domain as its website.
	Team *TeamMatch `json:"team,omitempty"`
	// Ambiguous lists every registry team sharing the domain when more
	// than one team lists it; the caller must resolve the ambiguity by
	// hand. Team stays empty in that case.
	Ambiguous []TeamMatch `json:"ambiguous_teams,omitempty"`
	// Feeds holds every advertised feed of the domain, deduplicated and
	// sorted by URL then title, football and other sports together.
	Feeds []FeedLink `json:"feeds"`
	// Requests lists the requests sent, in probe order.
	Requests []RequestRecord `json:"requests"`
	// Error is set when the domain itself could not be probed at all
	// (invalid input), never for a per-path HTTP failure.
	Error string `json:"error,omitempty"`
}

// FootballFeeds returns the football-classified feeds of a result.
func (r Result) FootballFeeds() []FeedLink {
	var out []FeedLink
	for _, f := range r.Feeds {
		if f.Sport == SportFootball {
			out = append(out, f)
		}
	}
	return out
}

// Discover probes domains and matches them against teams. Domains are
// processed with a bounded worker pool; the results keep the input order.
// A domain may be a bare host ("gobison.com") or a full URL
// ("https://gobison.com"); a full URL is used as given, which lets tests
// and offline replays point at a local server.
func Discover(ctx context.Context, opts Options, domains []string, teams []TeamInfo) []Result {
	opts.applyDefaults()
	results := make([]Result, len(domains))
	byHost := teamIndex(teams)
	opts.hosts = &hostLimiter{last: map[string]time.Time{}}

	sem := make(chan struct{}, opts.Concurrency)
	var wg sync.WaitGroup
	for i, d := range domains {
		wg.Add(1)
		go func(i int, d string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i] = probeDomain(ctx, opts, d, byHost)
		}(i, d)
	}
	wg.Wait()
	return results
}

// hostLimiter spaces out requests to the same host across the worker pool.
type hostLimiter struct {
	mu   sync.Mutex
	last map[string]time.Time
}

// teamIndex maps a normalized website host to the registry teams listing it.
func teamIndex(teams []TeamInfo) map[string][]TeamMatch {
	idx := make(map[string][]TeamMatch)
	for _, t := range teams {
		host := normalizeHost(t.Website)
		if host == "" {
			continue
		}
		idx[host] = append(idx[host], TeamMatch{Slug: t.Slug, ID: t.ID, Name: t.Name, League: t.League})
	}
	return idx
}

// NormalizeHost exports normalizeHost for callers matching registry
// websites against probed domains (the CLI deduplicates targets by host).
func NormalizeHost(raw string) string { return normalizeHost(raw) }

// normalizeHost lowercases a host and drops the scheme, path, port and a
// leading "www.", so registry websites and probed domains compare equal.
func normalizeHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	return strings.TrimPrefix(host, "www.")
}

// probeDomain runs the fixed request budget against one domain.
func probeDomain(ctx context.Context, opts Options, rawDomain string, byHost map[string][]TeamMatch) Result {
	res := Result{Domain: strings.TrimSpace(rawDomain)}
	base := strings.TrimSuffix(res.Domain, "/")
	if base == "" {
		res.Error = "empty domain"
		return res
	}
	if !strings.Contains(base, "://") {
		base = "https://" + base
	}
	res.Team, res.Ambiguous = matchTeam(res.Domain, byHost)

	links := map[string]FeedLink{}
	requested := 0
	footballFound := false
	for _, path := range probePaths {
		requested++
		body, rec := fetchPage(ctx, opts, base+path)
		res.Requests = append(res.Requests, rec)
		if rec.Error != "" || rec.Status != http.StatusOK {
			continue
		}
		for _, f := range parseFeedLinks(body, mustBase(base+path)) {
			if _, dup := links[f.URL]; dup {
				continue
			}
			links[f.URL] = f
			if f.Sport == SportFootball {
				footballFound = true
			}
		}
	}
	// The homepage carries <link rel="alternate"> metadata; it is only
	// worth a request when the feed indexes did not answer with football.
	if !footballFound {
		requested++
		body, rec := fetchPage(ctx, opts, base+"/")
		res.Requests = append(res.Requests, rec)
		if rec.Error == "" && rec.Status == http.StatusOK {
			for _, f := range parseFeedLinks(body, mustBase(base+"/")) {
				if _, dup := links[f.URL]; dup {
					continue
				}
				links[f.URL] = f
			}
		}
	}
	_ = requested

	res.Feeds = sortedFeeds(links)
	return res
}

// matchTeam resolves the domain against the registry website index.
func matchTeam(domain string, byHost map[string][]TeamMatch) (*TeamMatch, []TeamMatch) {
	host := normalizeHost(domain)
	matches := byHost[host]
	switch len(matches) {
	case 0:
		return nil, nil
	case 1:
		m := matches[0]
		return &m, nil
	default:
		sorted := append([]TeamMatch(nil), matches...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].Slug < sorted[j].Slug })
		return nil, sorted
	}
}

// waitHost blocks until the host's minimum interval has passed since the
// previous request of this run.
func (l *hostLimiter) wait(ctx context.Context, host string, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if last, ok := l.last[host]; ok {
		if wait := delay - now.Sub(last); wait > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
	}
	l.last[host] = time.Now()
	return nil
}

// fetchPage sends one GET and reads at most MaxBytes. Every failure is
// reported in the record, never as an error return: a domain with one bad
// path is still probed on its other paths.
func fetchPage(ctx context.Context, opts Options, rawURL string) ([]byte, RequestRecord) {
	rec := RequestRecord{Path: pathOf(rawURL)}
	u, err := url.Parse(rawURL)
	if err != nil {
		rec.Error = "invalid URL"
		return nil, rec
	}
	if err := opts.hosts.wait(ctx, strings.ToLower(u.Hostname()), opts.HostDelay); err != nil {
		rec.Error = "cancelled"
		return nil, rec
	}
	reqCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		rec.Error = "invalid URL"
		return nil, rec
	}
	req.Header.Set("User-Agent", opts.UserAgent)
	req.Header.Set("Accept", pageAccept)
	resp, err := opts.Client.Do(req)
	if err != nil {
		rec.Error = errors.New("request failed: " + err.Error()).Error()
		return nil, rec
	}
	defer func() { _ = resp.Body.Close() }()
	rec.FinalURL = resp.Request.URL.String()
	rec.Redirects = redirectsOf(req, resp)
	rec.Status = resp.StatusCode
	rec.ContentType = resp.Header.Get("Content-Type")
	if resp.StatusCode != http.StatusOK {
		return nil, rec
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, opts.MaxBytes))
	if err != nil {
		rec.Error = "read failed"
		return nil, rec
	}
	return body, rec
}

// redirectsOf counts the redirects of the final request chain.
func redirectsOf(req *http.Request, resp *http.Response) int {
	if resp.Request.Response == nil {
		return 0
	}
	n := 0
	r := resp.Request
	for r.Response != nil {
		n++
		r = r.Response.Request
	}
	_ = req
	return n
}

func pathOf(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Path != "" {
		return u.Path
	}
	return raw
}

func mustBase(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil {
		return nil
	}
	return u
}

// parseFeedLinks collects the feeds an HTML document advertises: anchor
// links whose href looks like a feed location and <link rel="alternate">
// metadata of an RSS/Atom/JSON type. Links are resolved against the page,
// deduplicated by URL and classified by sport evidence.
func parseFeedLinks(body []byte, page *url.URL) []FeedLink {
	if page == nil {
		return nil
	}
	doc, err := html.Parse(strings.NewReader(string(body)))
	if err != nil {
		return nil
	}
	var out []FeedLink
	seen := map[string]bool{}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		switch {
		case n.Type == html.ElementNode && n.DataAtom == atom.A:
			href, title := attr(n, "href"), attr(n, "title")
			if title == "" {
				title = textOf(n)
			}
			if looksLikeFeed(href) && !isFeedIndexPath(href, page) {
				add(&out, seen, page, href, title)
			}
		case n.Type == html.ElementNode && n.DataAtom == atom.Link:
			if !strings.EqualFold(attr(n, "rel"), "alternate") {
				return
			}
			t := strings.ToLower(attr(n, "type"))
			if !strings.Contains(t, "rss") && !strings.Contains(t, "atom") && !strings.Contains(t, "json") {
				return
			}
			add(&out, seen, page, attr(n, "href"), attr(n, "title"))
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return out
}

// looksLikeFeed reports whether an href points at a feed location.
func looksLikeFeed(href string) bool {
	h := strings.ToLower(href)
	return strings.Contains(h, "rss") || strings.Contains(h, "/feed") || strings.Contains(h, "feed?")
}

// isFeedIndexPath reports whether an href points at one of the probed feed
// index pages themselves (an HTML page, not a feed).
func isFeedIndexPath(href string, page *url.URL) bool {
	u, err := page.Parse(href)
	if err != nil {
		return false
	}
	for _, p := range probePaths {
		if u.Path == p {
			return true
		}
	}
	return false
}

func add(out *[]FeedLink, seen map[string]bool, page *url.URL, href, title string) {
	href = strings.TrimSpace(href)
	if href == "" || strings.HasPrefix(href, "#") || seen[href] {
		return
	}
	seen[href] = true
	resolved := href
	if u, err := page.Parse(href); err == nil {
		resolved = u.String()
	}
	title = strings.Join(strings.Fields(title), " ")
	if len(title) > 200 {
		title = title[:200]
	}
	*out = append(*out, FeedLink{URL: resolved, Title: title, Sport: classifySport(resolved, title)})
}

// classifySport uses the URL and the link text as sport evidence.
func classifySport(linkURL, title string) string {
	evidence := strings.ToLower(linkURL + " " + title)
	if strings.Contains(evidence, "football") {
		return SportFootball
	}
	return SportOther
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func textOf(n *html.Node) string {
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(c *html.Node) {
		if c.Type == html.TextNode {
			sb.WriteString(c.Data)
			return
		}
		for k := c.FirstChild; k != nil; k = k.NextSibling {
			walk(k)
		}
	}
	walk(n)
	return sb.String()
}

// sortedFeeds returns the collected links sorted by URL then title, so two
// runs over the same pages produce the same document.
func sortedFeeds(links map[string]FeedLink) []FeedLink {
	out := make([]FeedLink, 0, len(links))
	for _, f := range links {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].URL != out[j].URL {
			return out[i].URL < out[j].URL
		}
		return out[i].Title < out[j].Title
	})
	return out
}
