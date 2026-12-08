package domain

import (
	"strings"
	"testing"
	"time"
)

// Issue #407 / UX-06: publisher logo policy, selection and persistence
// semantics.

func testLogoPolicy() LogoPolicy {
	return LogoPolicy{
		Status:       ImagePolicyAllowed,
		Evidence:     "https://news.example.com/brand",
		AllowedHosts: []string{".example.com"},
		Delivery:     LogoDeliveryRemote,
	}
}

func TestLogoPolicyValidate(t *testing.T) {
	tests := []struct {
		name    string
		p       LogoPolicy
		wantErr string
	}{
		{name: "zero value", p: LogoPolicy{}},
		{name: "denied", p: LogoPolicy{Status: ImagePolicyDenied}},
		{name: "allowed metadata only", p: LogoPolicy{Status: ImagePolicyAllowed, Evidence: "e", AllowedHosts: []string{"img.example.com"}}},
		{name: "allowed remote", p: testLogoPolicy()},
		{name: "bad status", p: LogoPolicy{Status: "maybe"}, wantErr: "logo.status"},
		{name: "allowed without evidence", p: LogoPolicy{Status: ImagePolicyAllowed, AllowedHosts: []string{"img.example.com"}}, wantErr: "requires evidence"},
		{name: "allowed without hosts", p: LogoPolicy{Status: ImagePolicyAllowed, Evidence: "e"}, wantErr: "requires allowed_hosts"},
		{name: "bad host", p: LogoPolicy{Status: ImagePolicyAllowed, Evidence: "e", AllowedHosts: []string{"https://x.example.com"}}, wantErr: "logo.allowed_hosts"},
		{name: "remote without permission", p: LogoPolicy{Delivery: LogoDeliveryRemote}, wantErr: "requires status allowed"},
		{name: "unsupported delivery", p: LogoPolicy{Status: ImagePolicyAllowed, Evidence: "e", AllowedHosts: []string{"a.example.com"}, Delivery: "copy"}, wantErr: "none or remote"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.p.Validate()
			if tt.wantErr == "" && err != nil {
				t.Fatalf("Validate() = %v", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("Validate() = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestLogoPolicyDeliveryAndDisplay(t *testing.T) {
	logo := &PublisherLogo{URL: "https://img.example.com/logo.png", Provenance: LogoFromRSSImage}
	if got := testLogoPolicy().Display(logo); got == nil || *got != *logo {
		t.Fatalf("remote display = %+v", got)
	}
	metadataOnly := testLogoPolicy()
	metadataOnly.Delivery = ""
	if metadataOnly.EffectiveDelivery() != LogoDeliveryNone || metadataOnly.Display(logo) != nil {
		t.Fatal("delivery none must not display")
	}
	denied := LogoPolicy{Status: ImagePolicyDenied, Delivery: LogoDeliveryRemote}
	if denied.EffectiveDelivery() != LogoDeliveryNone || denied.Display(logo) != nil {
		t.Fatal("a denied policy never delivers")
	}
	otherHost := testLogoPolicy()
	otherHost.AllowedHosts = []string{"cdn.other.org"}
	if otherHost.Display(logo) != nil {
		t.Fatal("a logo on a host no longer allowed must not display")
	}
	if testLogoPolicy().Display(nil) != nil {
		t.Fatal("missing logo must display nothing")
	}
	if _, err := ParseLogoDelivery("copy"); err == nil {
		t.Fatal("copy is not a logo delivery")
	}
}

func TestCheckLogoCandidate(t *testing.T) {
	base := "https://feeds.example.com/nfl/rss.xml"
	tests := []struct {
		name     string
		c        LogoCandidate
		wantURL  string
		wantCode string
	}{
		{name: "absolute", c: LogoCandidate{URL: "https://img.example.com/l.png", Provenance: LogoFromAtomLogo}, wantURL: "https://img.example.com/l.png"},
		{name: "relative", c: LogoCandidate{URL: "logo.png", Provenance: LogoFromRSSImage}, wantURL: "https://feeds.example.com/nfl/logo.png"},
		{name: "fragment dropped", c: LogoCandidate{URL: "https://img.example.com/l.png#x", Provenance: LogoFromAtomIcon}, wantURL: "https://img.example.com/l.png"},
		{name: "http", c: LogoCandidate{URL: "http://img.example.com/l.png", Provenance: LogoFromAtomLogo}, wantCode: ImageRejectUnsafeScheme},
		{name: "data", c: LogoCandidate{URL: "data:image/png;base64,AAAA", Provenance: LogoFromAtomLogo}, wantCode: ImageRejectUnsafeScheme},
		{name: "credentials", c: LogoCandidate{URL: "https://u:p@img.example.com/l.png", Provenance: LogoFromAtomLogo}, wantCode: ImageRejectInvalidURL},
		{name: "ip literal", c: LogoCandidate{URL: "https://10.0.0.1/l.png", Provenance: LogoFromAtomLogo}, wantCode: ImageRejectInvalidURL},
		{name: "port", c: LogoCandidate{URL: "https://img.example.com:8443/l.png", Provenance: LogoFromAtomLogo}, wantCode: ImageRejectInvalidURL},
		{name: "too long", c: LogoCandidate{URL: "https://img.example.com/" + strings.Repeat("a", MaxImageURLLen), Provenance: LogoFromAtomLogo}, wantCode: ImageRejectInvalidURL},
		{name: "the feed itself", c: LogoCandidate{URL: base, Provenance: LogoFromAtomLogo}, wantCode: ImageRejectNotImage},
		{name: "article image provenance", c: LogoCandidate{URL: "https://img.example.com/l.png", Provenance: LogoProvenance(ImageFromMediaContent)}, wantCode: ImageRejectNotPermittedKind},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, code := CheckLogoCandidate(tt.c, base)
			if code != tt.wantCode || got.URL != tt.wantURL {
				t.Fatalf("CheckLogoCandidate() = %q %q, want %q %q", got.URL, code, tt.wantURL, tt.wantCode)
			}
		})
	}
	got, _ := CheckLogoCandidate(LogoCandidate{URL: "https://img.example.com/l.png", Provenance: LogoFromRSSImage, Width: "88", Height: "999999"}, "")
	if got.Width != 88 || got.Height != 0 {
		t.Fatalf("dimensions = %dx%d, want 88x0", got.Width, got.Height)
	}
}

func TestSelectPublisherLogoPrecedence(t *testing.T) {
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, time.FixedZone("x", 3600))
	// Feed order puts the icon first; the explicit logo still wins.
	cands := []LogoCandidate{
		{URL: "https://img.example.com/icon.png", Provenance: LogoFromAtomIcon},
		{URL: " ", Provenance: LogoFromAtomLogo},
		{URL: "https://img.example.com/logo.png", Provenance: LogoFromAtomLogo},
	}
	rep := SelectPublisherLogo(cands, "", testLogoPolicy(), at)
	if rep.Selected == nil || rep.Selected.Provenance != LogoFromAtomLogo || !rep.Selected.ObservedAt.Equal(at) || rep.Selected.ObservedAt.Location() != time.UTC {
		t.Fatalf("selected = %+v", rep.Selected)
	}
	if rep.Candidates != 2 || rep.Rejected != nil {
		t.Fatalf("report = %+v", rep)
	}
	if rep := SelectPublisherLogo(nil, "", testLogoPolicy(), at); rep.Selected != nil || rep.Candidates != 0 {
		t.Fatalf("no candidates: %+v", rep)
	}
	// Deterministic: the same input always selects the same logo.
	for i := 0; i < 5; i++ {
		if again := SelectPublisherLogo(cands, "", testLogoPolicy(), at); *again.Selected != *rep.Selected {
			t.Fatal("selection is not deterministic")
		}
	}
}

func TestSourceHealthApplyLogo(t *testing.T) {
	p := DefaultSourceHealthPolicy()
	t0 := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	logoA := &PublisherLogo{URL: "https://img.example.com/a.png", Provenance: LogoFromRSSImage, ObservedAt: t0}
	logoB := &PublisherLogo{URL: "https://img.example.com/b.png", Provenance: LogoFromAtomLogo, ObservedAt: t0.Add(time.Hour)}

	st := SourceHealthState{}.Apply(SourceFetchObservation{SourceID: "s", RunID: "r1", At: t0, Outcome: FetchOutcomeOK, LogoChecked: true, Logo: logoA}, p)
	if st.Logo == nil || *st.Logo != *logoA {
		t.Fatalf("first refresh: %+v", st.Logo)
	}
	if st.Logo == logoA {
		t.Fatal("state must not alias the observation's logo")
	}

	keep := []SourceFetchObservation{
		{SourceID: "s", RunID: "r2", At: t0, Outcome: FetchOutcomeNotModified},
		{SourceID: "s", RunID: "r3", At: t0, Outcome: FetchOutcomeFailed, Error: "boom"},
		{SourceID: "s", RunID: "r4", At: t0, Outcome: FetchOutcomeSkipped},
		// A successful fetch that did not look (e.g. `sources check --record`).
		{SourceID: "s", RunID: "r5", At: t0, Outcome: FetchOutcomeOK},
	}
	for _, obs := range keep {
		st = st.Apply(obs, p)
		if st.Logo == nil || *st.Logo != *logoA {
			t.Fatalf("%s (%s) dropped the logo: %+v", obs.RunID, obs.Outcome, st.Logo)
		}
	}

	st = st.Apply(SourceFetchObservation{SourceID: "s", RunID: "r6", At: t0, Outcome: FetchOutcomeOK, LogoChecked: true, Logo: logoB}, p)
	if st.Logo == nil || *st.Logo != *logoB {
		t.Fatalf("update: %+v", st.Logo)
	}
	st = st.Apply(SourceFetchObservation{SourceID: "s", RunID: "r7", At: t0, Outcome: FetchOutcomeOK, LogoChecked: true}, p)
	if st.Logo != nil {
		t.Fatalf("a complete refresh without a logo must remove it: %+v", st.Logo)
	}
}

func TestObservationCarriesLogo(t *testing.T) {
	logo := &PublisherLogo{URL: "https://img.example.com/a.png", Provenance: LogoFromRSSImage}
	obs := ObservationFromSourceStatus("r", SourceRunStatus{SourceID: "s", LogoChecked: true, Logo: logo}, time.Now())
	if !obs.LogoChecked || obs.Logo == nil || *obs.Logo != *logo || obs.Logo == logo {
		t.Fatalf("observation = %+v", obs)
	}
}

func TestReconcileSourceLogos(t *testing.T) {
	logo := &PublisherLogo{URL: "https://img.example.com/a.png", Provenance: LogoFromRSSImage}
	states := map[string]SourceHealthState{
		"kept":     {SourceID: "kept", Logo: logo, Recent: "o"},
		"disabled": {SourceID: "disabled", Logo: logo},
		"revoked":  {SourceID: "revoked", Logo: logo, Recent: "oo"},
		"denied":   {SourceID: "denied", Logo: logo},
		"moved":    {SourceID: "moved", Logo: logo},
		"retired":  {SourceID: "retired", Logo: logo, Recent: "f"},
		"nologo":   {SourceID: "nologo"},
	}
	moved := testLogoPolicy()
	moved.AllowedHosts = []string{"cdn.other.org"}
	sources := []FeedSource{
		{ID: "kept", Enabled: true, Logo: testLogoPolicy()},
		{ID: "disabled", Enabled: false, Logo: testLogoPolicy()},
		{ID: "revoked", Enabled: true},
		{ID: "denied", Enabled: true, Logo: LogoPolicy{Status: ImagePolicyDenied}},
		{ID: "moved", Enabled: true, Logo: moved},
		{ID: "nologo", Enabled: true, Logo: testLogoPolicy()},
	}
	got := ReconcileSourceLogos(states, sources)
	for id, want := range map[string]bool{"kept": true, "disabled": true, "revoked": false, "denied": false, "moved": false, "retired": false, "nologo": false} {
		if has := got[id].Logo != nil; has != want {
			t.Errorf("%s: has logo %v, want %v", id, has, want)
		}
	}
	if got["revoked"].Recent != "oo" || got["retired"].Recent != "f" || len(got) != len(states) {
		t.Fatal("reconciliation must only touch logo metadata")
	}
	if states["revoked"].Logo == nil {
		t.Fatal("input map modified")
	}
	if ReconcileSourceLogos(nil, sources) != nil {
		t.Fatal("nil states stay nil")
	}
}
