package domain

import (
	"strings"
	"testing"
)

func TestResolveHTTPProfile_Precedence(t *testing.T) {
	source := HTTPProfile{Accept: "application/rss+xml"}
	global := HTTPProfile{UserAgent: "HuddleScope-global/1", Accept: "application/atom+xml"}

	if got := ResolveHTTPProfile(); got != (HTTPProfile{UserAgent: DefaultFeedUserAgent, Accept: DefaultFeedAccept}) {
		t.Errorf("built-in = %+v", got)
	}
	got := ResolveHTTPProfile(source, global)
	want := HTTPProfile{UserAgent: "HuddleScope-global/1", Accept: "application/rss+xml"}
	if got != want {
		t.Errorf("source > global = %+v; want %+v", got, want)
	}
	if got := ResolveHTTPProfile(HTTPProfile{}, HTTPProfile{Accept: "text/xml"}); got.UserAgent != DefaultFeedUserAgent || got.Accept != "text/xml" {
		t.Errorf("global > built-in = %+v", got)
	}
}

func TestHTTPProfile_Validate(t *testing.T) {
	if err := ResolveHTTPProfile().Validate(); err != nil {
		t.Fatalf("built-in profile must be valid: %v", err)
	}
	valid := []HTTPProfile{
		{},
		{UserAgent: "HuddleScope/0.1 (+https://huddlescope.github.io; approved)"},
		{Accept: "application/rss+xml"},
		{Accept: "application/rss+xml, application/xml;q=0.9, */*;q=0.1"},
	}
	for _, p := range valid {
		if err := p.Validate(); err != nil {
			t.Errorf("%+v: unexpected error %v", p, err)
		}
	}
	invalid := map[string]HTTPProfile{
		"CRLF injection":   {UserAgent: "HuddleScope\r\nCookie: a=b"},
		"LF in accept":     {Accept: "application/rss+xml\nX-Evil: 1"},
		"tab":              {UserAgent: "Huddle\tScope"},
		"NUL":              {UserAgent: "Huddle\x00Scope"},
		"non-ASCII":        {UserAgent: "HuddleScöpe/1"},
		"blank":            {UserAgent: "   "},
		"padded":           {UserAgent: " HuddleScope/1"},
		"too long":         {UserAgent: "H" + strings.Repeat("a", MaxHTTPHeaderValueLen)},
		"browser identity": {UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/120.0"},
		"not a media type": {Accept: "rss please"},
		"empty media item": {Accept: "application/rss+xml,,text/xml"},
	}
	for name, p := range invalid {
		if err := p.Validate(); err == nil {
			t.Errorf("%s: %+v must fail validation", name, p)
		}
	}

	src := FeedSource{ID: "s", URL: "https://s.example/rss", HTTP: HTTPProfile{UserAgent: "bad\r\nX: y"}}
	if err := src.Validate(); err == nil || !strings.Contains(err.Error(), "http") {
		t.Errorf("FeedSource.Validate must reject an invalid http profile: %v", err)
	}
}
