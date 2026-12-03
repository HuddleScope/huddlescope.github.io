package domain

import (
	"reflect"
	"testing"
)

func TestNormalizeImageURL(t *testing.T) {
	cases := []struct {
		raw, base, want, err string
	}{
		{raw: "https://Img.Example.com/a.jpg#frag", want: "https://img.example.com/a.jpg"},
		{raw: "https://img.example.com:443/a.jpg?w=800", want: "https://img.example.com/a.jpg?w=800"},
		{raw: "/photos/a.jpg", base: "https://news.example.com/story", want: "https://news.example.com/photos/a.jpg"},
		{raw: "//img.example.com/a.jpg", base: "https://news.example.com/story", want: "https://img.example.com/a.jpg"},
		{raw: "/photos/a.jpg", err: ImageRejectInvalidURL},
		{raw: "", err: ImageRejectInvalidURL},
		{raw: "http://img.example.com/a.jpg", err: ImageRejectUnsafeScheme},
		{raw: "javascript:alert(1)", err: ImageRejectUnsafeScheme},
		{raw: "data:image/png;base64,AAAA", err: ImageRejectUnsafeScheme},
		{raw: "ftp://img.example.com/a.jpg", err: ImageRejectUnsafeScheme},
		{raw: "https://user:pw@img.example.com/a.jpg", err: ImageRejectInvalidURL},
		{raw: "https://10.0.0.1/a.jpg", err: ImageRejectInvalidURL},
		{raw: "https://[::1]/a.jpg", err: ImageRejectInvalidURL},
		{raw: "https://localhost/a.jpg", err: ImageRejectInvalidURL},
		{raw: "https://img.example.com:8443/a.jpg", err: ImageRejectInvalidURL},
		{raw: "https://img.example.com/a b.jpg", err: ImageRejectInvalidURL},
		{raw: "https://img.example.com/a\n.jpg", err: ImageRejectInvalidURL},
		{raw: "https://[bad", err: ImageRejectInvalidURL},
		{raw: "https://img.example.com/" + string(make([]byte, MaxImageURLLen)), err: ImageRejectInvalidURL},
	}
	for _, tc := range cases {
		got, err := NormalizeImageURL(tc.raw, tc.base)
		gotErr := ""
		if err != nil {
			gotErr = err.Error()
		}
		if got != tc.want || gotErr != tc.err {
			t.Errorf("NormalizeImageURL(%q, %q) = %q, %q; want %q, %q", tc.raw, tc.base, got, gotErr, tc.want, tc.err)
		}
	}
}

func TestCheckImageCandidate(t *testing.T) {
	base := ImageCandidate{URL: "https://img.example.com/a.jpg", ArticleURL: "https://news.example.com/a"}
	if c, r := CheckImageCandidate(base); r != "" || c.URL != base.URL {
		t.Fatalf("valid candidate rejected: %q", r)
	}
	for name, tc := range map[string]struct {
		mod  func(*ImageCandidate)
		want string
	}{
		"article URL":    {func(c *ImageCandidate) { c.URL = c.ArticleURL }, ImageRejectArticleURL},
		"video type":     {func(c *ImageCandidate) { c.MIMEType = "video/mp4" }, ImageRejectNotImage},
		"tracking pixel": {func(c *ImageCandidate) { c.Width, c.Height = 1, 1 }, ImageRejectTooSmall},
		"icon":           {func(c *ImageCandidate) { c.Height = 32 }, ImageRejectTooSmall},
		"unsafe":         {func(c *ImageCandidate) { c.URL = "http://img.example.com/a.jpg" }, ImageRejectUnsafeScheme},
	} {
		c := base
		tc.mod(&c)
		if _, r := CheckImageCandidate(c); r != tc.want {
			t.Errorf("%s: reason = %q, want %q", name, r, tc.want)
		}
	}
	c := base
	c.Credit = "<b>Jane</b>   Photographer"
	got, _ := CheckImageCandidate(c)
	if got.Credit != "Jane Photographer" {
		t.Errorf("credit = %q", got.Credit)
	}
}

func TestParseImageDimension(t *testing.T) {
	for in, want := range map[string]int{"800": 800, " 640px": 640, "": 0, "-5": 0, "abc": 0, "0": 0, "999999": 0} {
		if got := ParseImageDimension(in); got != want {
			t.Errorf("ParseImageDimension(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestSanitizeImageText_Bounded(t *testing.T) {
	long := ""
	for i := 0; i < 100; i++ {
		long += "é photographer "
	}
	got := SanitizeImageText(long)
	if len(got) > MaxImageTextLen {
		t.Errorf("len = %d, want <= %d", len(got), MaxImageTextLen)
	}
}

func TestHostMatches(t *testing.T) {
	patterns := []string{"img.example.com", ".cdn.example.net"}
	for host, want := range map[string]bool{
		"img.example.com":      true,
		"IMG.example.com":      true,
		"other.example.com":    false,
		"cdn.example.net":      true,
		"a.b.cdn.example.net":  true,
		"evilcdn.example.net":  false,
		"img.example.com.evil": false,
		"":                     false,
	} {
		if got := HostMatches(host, patterns); got != want {
			t.Errorf("HostMatches(%q) = %t, want %t", host, got, want)
		}
	}
}

func TestImagePolicy_Admit(t *testing.T) {
	c := ImageCandidate{URL: "https://img.example.com/a.jpg", Provenance: ImageFromMediaContent}
	allowed := ImagePolicy{Status: ImagePolicyAllowed, Evidence: "e", Attribution: "Photo: X",
		AllowedHosts: []string{"img.example.com"}, Transformations: []string{"resize"}}
	if err := allowed.Validate(); err != nil {
		t.Fatal(err)
	}

	for name, tc := range map[string]struct {
		p    ImagePolicy
		c    ImageCandidate
		want string
	}{
		"zero policy":           {ImagePolicy{}, c, ImageRejectPolicyUnknown},
		"denied":                {ImagePolicy{Status: ImagePolicyDenied}, c, ImageRejectPolicyDenied},
		"other host":            {allowed, ImageCandidate{URL: "https://ads.example.org/a.jpg"}, ImageRejectHostNotAllowed},
		"description not opted": {allowed, ImageCandidate{URL: c.URL, Provenance: ImageFromDescription}, ImageRejectNotPermittedKind},
		"page not opted":        {allowed, ImageCandidate{URL: c.URL, Provenance: ImageFromOpenGraph}, ImageRejectNotPermittedKind},
		"allowed":               {allowed, c, ""},
	} {
		got, r := tc.p.Admit(tc.c)
		if r != tc.want {
			t.Errorf("%s: reason = %q, want %q", name, r, tc.want)
		}
		if r == "" && (got.Attribution != "Photo: X" || !reflect.DeepEqual(got.Transformations, []string{"resize"})) {
			t.Errorf("%s: admitted = %+v, want policy attribution and transformations", name, got)
		}
	}
}

func TestImagePolicy_Defaults(t *testing.T) {
	var p ImagePolicy
	if p.EffectiveStatus() != ImagePolicyUnknown || p.Allowed() || p.PageLookups() {
		t.Errorf("zero policy = %+v, want unknown and inert", p)
	}
	if err := p.Validate(); err != nil {
		t.Errorf("zero policy invalid: %v", err)
	}
	for limit, want := range map[int]int{0: DefaultPageMetadataLimit, 3: 3, 99: MaxPageMetadataLimit} {
		if got := (ImagePolicy{PageMetadataLimit: limit}).EffectivePageMetadataLimit(); got != want {
			t.Errorf("limit %d -> %d, want %d", limit, got, want)
		}
	}
}

func TestFeedSourceValidate_ImagePolicy(t *testing.T) {
	src := FeedSource{ID: "s", URL: "https://s.example/rss", AcceptableUse: AcceptanceRestricted,
		Images: ImagePolicy{Status: ImagePolicyAllowed, Evidence: "e", Attribution: "a", AllowedHosts: []string{"img.example.com"}}}
	if err := src.Validate(); err == nil {
		t.Error("restricted source allowed images")
	}
	src.AcceptableUse = AcceptanceAllowed
	if err := src.Validate(); err != nil {
		t.Errorf("Validate() = %v", err)
	}
	src.Images.AllowedHosts = []string{"10.0.0.1"}
	if err := src.Validate(); err == nil {
		t.Error("IP host accepted")
	}
}

// TestCanonicalize_IgnoresImages: images never change how an entry is
// ingested (issue #320); persistence is BRAND-09.
func TestCanonicalize_IgnoresImages(t *testing.T) {
	e := FeedEntry{Title: "A story", Source: "s", URL: "https://news.example.com/a", Summary: "x"}
	withImage := e
	withImage.Images = []ImageCandidate{{URL: "https://img.example.com/a.jpg"}}
	a, b := Story{}.Canonicalize(e), Story{}.Canonicalize(withImage)
	if a.MeaningfulFieldsChanged(b) || a.ID != b.ID || a.DedupeKey != b.DedupeKey {
		t.Errorf("image metadata changed the canonical story: %+v vs %+v", a, b)
	}
}
