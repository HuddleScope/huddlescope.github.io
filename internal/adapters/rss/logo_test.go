package rss

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #407 / UX-06: feed-level publisher logos.

func allowedLogoPolicy() domain.LogoPolicy {
	return domain.LogoPolicy{
		Status:       domain.ImagePolicyAllowed,
		Evidence:     "https://news.example.com/brand-guidelines",
		AllowedHosts: []string{"img.example.com", ".cdn.example.org"},
		Delivery:     domain.LogoDeliveryRemote,
	}
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

var logoTestTime = time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)

func TestFeedLogoCandidates(t *testing.T) {
	tests := []struct {
		fixture string
		want    []domain.LogoCandidate
	}{
		{"logo_rss.xml", []domain.LogoCandidate{{URL: "https://img.example.com/brand/logo.png", Provenance: domain.LogoFromRSSImage, Width: "144", Height: "40"}}},
		{"logo_atom.xml", []domain.LogoCandidate{
			{URL: "https://img.example.com/brand/logo.svg", Provenance: domain.LogoFromAtomLogo},
			{URL: "https://img.example.com/brand/icon.png", Provenance: domain.LogoFromAtomIcon},
		}},
		// iTunes artwork, channel media:content, a description <img>, item
		// media and enclosures are never publisher logos.
		{"logo_rss_article_only.xml", nil},
		// The #320 image fixtures declare channel logos: found as logos,
		// while their item images stay article images.
		{"rss_images.xml", []domain.LogoCandidate{{URL: "https://img.example.com/logo.png", Provenance: domain.LogoFromRSSImage}}},
		{"atom_images.xml", []domain.LogoCandidate{{URL: "https://img.example.com/atom-logo.png", Provenance: domain.LogoFromAtomLogo}}},
		{"feed.json", nil},
		{"malformed.xml", nil},
	}
	for _, tt := range tests {
		t.Run(tt.fixture, func(t *testing.T) {
			got := feedLogoCandidates(readFixture(t, tt.fixture))
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("candidates = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestFeedLogoReport(t *testing.T) {
	base := "https://cdn.example.org/feeds/nfl/rss.xml"
	tests := []struct {
		name         string
		fixture      string
		policy       domain.LogoPolicy
		wantURL      string
		wantProv     domain.LogoProvenance
		wantW, wantH int
		wantRejected map[string]int
	}{
		{name: "rss channel image", fixture: "logo_rss.xml", policy: allowedLogoPolicy(),
			wantURL: "https://img.example.com/brand/logo.png", wantProv: domain.LogoFromRSSImage, wantW: 144, wantH: 40},
		{name: "atom logo preferred over icon", fixture: "logo_atom.xml", policy: allowedLogoPolicy(),
			wantURL: "https://img.example.com/brand/logo.svg", wantProv: domain.LogoFromAtomLogo},
		{name: "relative resolved against final feed URL, bad dimensions dropped", fixture: "logo_rss_relative.xml", policy: allowedLogoPolicy(),
			wantURL: "https://cdn.example.org/feeds/brand/logo.png", wantProv: domain.LogoFromRSSImage},
		{name: "insecure logo falls back to icon", fixture: "logo_atom_icon.xml", policy: allowedLogoPolicy(),
			wantURL: "https://cdn.example.org/brand/icon.png", wantProv: domain.LogoFromAtomIcon,
			wantRejected: map[string]int{domain.ImageRejectUnsafeScheme: 1}},
		{name: "unsafe scheme and credentials rejected", fixture: "logo_invalid.xml", policy: allowedLogoPolicy(),
			wantRejected: map[string]int{domain.ImageRejectUnsafeScheme: 1, domain.ImageRejectInvalidURL: 1}},
		{name: "article images only", fixture: "logo_rss_article_only.xml", policy: allowedLogoPolicy()},
		{name: "unknown policy", fixture: "logo_rss.xml", policy: domain.LogoPolicy{},
			wantRejected: map[string]int{domain.ImageRejectPolicyUnknown: 1}},
		{name: "denied policy", fixture: "logo_atom.xml", policy: domain.LogoPolicy{Status: domain.ImagePolicyDenied},
			wantRejected: map[string]int{domain.ImageRejectPolicyDenied: 2}},
		{name: "host not allowed", fixture: "logo_rss.xml",
			policy:       domain.LogoPolicy{Status: domain.ImagePolicyAllowed, Evidence: "x", AllowedHosts: []string{"other.example.com"}},
			wantRejected: map[string]int{domain.ImageRejectHostNotAllowed: 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rep := feedLogoReport(readFixture(t, tt.fixture), base, tt.policy, logoTestTime)
			if tt.wantURL == "" {
				if rep.Selected != nil {
					t.Fatalf("selected %+v, want none", rep.Selected)
				}
			} else {
				want := domain.PublisherLogo{URL: tt.wantURL, Provenance: tt.wantProv, Width: tt.wantW, Height: tt.wantH, ObservedAt: logoTestTime}
				if rep.Selected == nil || *rep.Selected != want {
					t.Fatalf("selected %+v, want %+v", rep.Selected, want)
				}
			}
			if !reflect.DeepEqual(rep.Rejected, tt.wantRejected) {
				t.Fatalf("rejected = %v, want %v", rep.Rejected, tt.wantRejected)
			}
		})
	}
}

// roundTripFunc serves requests in memory, so a fetch can use public
// https names (redirects included) without any network access.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func memResponse(r *http.Request, status int, header http.Header, body []byte) *http.Response {
	if header == nil {
		header = http.Header{}
	}
	return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(bytes.NewReader(body)), Request: r}
}

// TestHTTPFetcher_PublisherLogo covers the fetcher path: the logo is only
// read for an allowed policy, relative references resolve against the URL
// that answered after a redirect, the article images are unchanged, and
// no extra request is made.
func TestHTTPFetcher_PublisherLogo(t *testing.T) {
	body := readFixture(t, "logo_rss_relative.xml")
	var requests []string
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests = append(requests, r.URL.String())
		if r.URL.Host == "news.example.com" {
			h := http.Header{"Location": {"https://cdn.example.org/feeds/nfl/rss.xml"}}
			return memResponse(r, http.StatusMovedPermanently, h, nil), nil
		}
		h := http.Header{"Content-Type": {"application/rss+xml"}}
		return memResponse(r, http.StatusOK, h, body), nil
	})}

	src := domain.FeedSource{ID: "logo-src", URL: "https://news.example.com/rss", Logo: allowedLogoPolicy()}
	f := NewHTTPFetcher(src, WithClient(client), WithClock(func() time.Time { return logoTestTime }))
	res, err := f.FetchFeed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := &domain.PublisherLogo{URL: "https://cdn.example.org/feeds/brand/logo.png", Provenance: domain.LogoFromRSSImage, ObservedAt: logoTestTime}
	if !res.LogoChecked || res.Logo == nil || *res.Logo != *want {
		t.Fatalf("logo = %v %+v, want %+v", res.LogoChecked, res.Logo, want)
	}
	diag := f.LastFetchDiagnostics()
	if !diag.LogoChecked || diag.Logo == nil || *diag.Logo != *want {
		t.Fatalf("diagnostics logo = %v %+v", diag.LogoChecked, diag.Logo)
	}
	if len(requests) != 2 {
		t.Fatalf("requests = %v, want the feed and its redirect only", requests)
	}
	for _, e := range res.Entries {
		if len(e.Images) != 0 {
			t.Fatalf("entry %q gained images %+v from the logo", e.Title, e.Images)
		}
	}
}

func TestHTTPFetcher_PublisherLogoNotReadWithoutPermission(t *testing.T) {
	body := readFixture(t, "logo_rss.xml")
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return memResponse(r, http.StatusOK, http.Header{"Content-Type": {"application/rss+xml"}}, body), nil
	})}
	for _, p := range []domain.LogoPolicy{{}, {Status: domain.ImagePolicyDenied}} {
		f := NewHTTPFetcher(domain.FeedSource{ID: "s", URL: "https://news.example.com/rss", Logo: p}, WithClient(client))
		res, err := f.FetchFeed(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if res.LogoChecked || res.Logo != nil || f.LastFetchDiagnostics().LogoChecked {
			t.Fatalf("policy %q: logo recorded without permission: %+v", p.Status, res.Logo)
		}
		if len(res.Entries) != 1 {
			t.Fatalf("policy %q: entries = %d, ingestion must not depend on logos", p.Status, len(res.Entries))
		}
	}
}

// A 304 and a failed fetch report no logo refresh, so the stored metadata
// is preserved; a feed without a logo is a complete refresh with none.
func TestHTTPFetcher_PublisherLogoNotModifiedAndFailures(t *testing.T) {
	status := http.StatusNotModified
	body := readFixture(t, "logo_rss_article_only.xml")
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return memResponse(r, status, http.Header{"Content-Type": {"application/rss+xml"}}, body), nil
	})}
	src := domain.FeedSource{ID: "s", URL: "https://news.example.com/rss", Logo: allowedLogoPolicy()}
	f := NewHTTPFetcher(src, WithClient(client), WithRetryPolicy(RetryPolicy{Attempts: 1}))

	res, err := f.FetchFeed(context.Background())
	if err != nil || !res.Unchanged || res.LogoChecked || f.LastFetchDiagnostics().LogoChecked {
		t.Fatalf("304: res=%+v err=%v", res, err)
	}

	status = http.StatusForbidden
	if _, err := f.FetchFeed(context.Background()); err == nil || f.LastFetchDiagnostics().LogoChecked {
		t.Fatalf("403: err=%v diag=%+v", err, f.LastFetchDiagnostics())
	}

	status = http.StatusOK
	res, err = f.FetchFeed(context.Background())
	if err != nil || !res.LogoChecked || res.Logo != nil {
		t.Fatalf("no-logo feed: checked=%v logo=%+v err=%v", res.LogoChecked, res.Logo, err)
	}
	if len(res.Entries) != 1 || len(res.Entries[0].Images) != 0 {
		t.Fatalf("article images changed: %+v", res.Entries)
	}
}

func TestValidator_ReportsPublisherLogo(t *testing.T) {
	srv, _ := serveFixture(t, "logo_atom.xml", "application/atom+xml")
	v := NewValidator(nil, SourceCheckOptions{Now: func() time.Time { return logoTestTime }})
	res, err := v.Check(context.Background(), domain.FeedSource{ID: "s", URL: srv.URL, Logo: allowedLogoPolicy()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Logo.Candidates != 2 || res.Logo.Selected == nil || res.Logo.Selected.Provenance != domain.LogoFromAtomLogo {
		t.Fatalf("logo report = %+v", res.Logo)
	}
}
