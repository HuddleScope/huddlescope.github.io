package config

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/rss"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// UFL sources (issue #392, ML-14): the audited UFL feeds are registered for
// the UFL, enabled only with documented permission and a parseable feed,
// and polled only once the league is enabled. The offline fixtures in
// testdata/ufl are the feeds as probed on 2026-12-06 (headline, link, date,
// categories and the publisher's excerpt; no full text), fetched here
// through the shared RSS fetcher and classified with the UFL enabled, as
// the shadow review does (docs/ufl-coverage.md).

// uflEnabledSources are the UFL sources with a parseable feed: the two
// enabled by #392 plus oursportscentral-ufl, enabled on 2026-12-15 by
// operator decision in the bulk wave (docs/feed-recovery.md) after the feed
// began parsing on a live request.
var uflEnabledSources = []string{"oursportscentral-ufl", "uflnewshub", "yahoo-sports-ufl"}

func TestUFL_SourceRegistration(t *testing.T) {
	cfg := loadUFLEnabledConfig(t)
	off := loadUFLDisabledConfig(t)
	var enabled []string
	publications := map[string]bool{}
	for _, s := range cfg.Sources {
		if !slicesContain(s.Leagues, "ufl") {
			continue
		}
		if !reflect.DeepEqual(s.Leagues, []string{"ufl"}) {
			t.Errorf("%s: leagues %v, want [ufl]", s.ID, s.Leagues)
		}
		// theufl.com serves no feed, and FOX's api.foxsports.com disallows
		// every agent in robots.txt: neither may be registered for the UFL.
		for _, host := range []string{"theufl.com", "api.foxsports.com"} {
			if strings.Contains(s.URL, host) {
				t.Errorf("%s: %s must not be registered (docs/ufl-coverage.md)", s.ID, s.URL)
			}
		}
		if s.AcceptableUse == "restricted" && s.Enabled {
			t.Errorf("%s: restricted publisher is enabled", s.ID)
		}
		// strict admission everywhere; scope is mixed for feeds that also
		// carry other leagues, dedicated for genuinely league-scoped
		// publishers (issue #540: springballstories). Every UFL source
		// keeps an explicit poll interval.
		if s.Admission != domain.AdmissionStrict ||
			(s.Scope != domain.ScopeMixed && s.Scope != domain.ScopeDedicated) ||
			s.PollInterval == 0 {
			t.Errorf("%s: admission %q scope %q poll_interval %v, want strict, mixed-or-dedicated and a poll interval", s.ID, s.Admission, s.Scope, s.PollInterval)
		}
		if !s.Enabled {
			continue
		}
		enabled = append(enabled, s.ID)
		publications[s.Publication] = true
		if s.AcceptableUse != "allowed" || s.Verification != "confirmed_xml" || s.License == "" {
			t.Errorf("%s: enabled with acceptable_use %q, verification %q, license %q", s.ID, s.AcceptableUse, s.Verification, s.License)
		}
		// Disabled league: never polled. Enabled league: polled.
		if off.SourceActive(s) {
			t.Errorf("%s: polled while the UFL is disabled", s.ID)
		}
		if !cfg.SourceActive(s) {
			t.Errorf("%s: not polled with the UFL enabled", s.ID)
		}
	}
	if !reflect.DeepEqual(enabled, uflEnabledSources) {
		t.Fatalf("enabled UFL sources = %v, want %v", enabled, uflEnabledSources)
	}
	if len(publications) < 2 {
		t.Fatalf("enabled UFL publishers = %v, want at least two independent ones", publications)
	}
}

// fetchFixture serves a testdata/ufl feed and reads it with the shared RSS
// fetcher under the committed source's configuration.
func fetchFixture(t *testing.T, cfg Config, sourceID string) ([]domain.FeedEntry, error) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "ufl", sourceID+".xml"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	src, ok := cfg.SourceRegistry().Get(sourceID)
	if !ok {
		t.Fatalf("source %s is not registered", sourceID)
	}
	src.URL = srv.URL
	return rss.NewHTTPFetcher(*src).Fetch(context.Background(), sourceID)
}

type uflFixtureResult struct {
	outcome domain.CompetitionOutcome
	leagues []string
}

// classifyFixture classifies every entry of a fixture as ingest does
// (admitCompetitionEntries): the source's leagues as hints and its
// admission policy.
func classifyFixture(t *testing.T, cfg Config, sourceID string) map[string]uflFixtureResult {
	t.Helper()
	entries, err := fetchFixture(t, cfg, sourceID)
	if err != nil {
		t.Fatalf("%s: fetch: %v", sourceID, err)
	}
	comp, err := cfg.CompetitionClassifier()
	if err != nil || comp == nil {
		t.Fatalf("competition classifier: %v", err)
	}
	src, _ := cfg.SourceRegistry().Get(sourceID)
	got := make(map[string]uflFixtureResult, len(entries))
	for _, e := range entries {
		res := comp.Classify(domain.CompetitionInput{
			RelevanceInput: domain.RelevanceInput{Title: e.Title, Summary: e.Summary, URL: e.URL, Tags: e.Categories},
			Hints:          src.Leagues,
			Policy:         src.EffectiveAdmission(),
		})
		got[e.Title] = uflFixtureResult{res.Outcome, res.Leagues}
	}
	return got
}

// acceptedFor lists the titles accepted for a league.
func acceptedFor(got map[string]uflFixtureResult, league string) map[string]bool {
	out := map[string]bool{}
	for title, r := range got {
		if r.outcome == domain.CompetitionAccepted && slicesContain(r.leagues, league) {
			out[title] = true
		}
	}
	return out
}

func TestUFL_SourceFixtures(t *testing.T) {
	cfg := loadUFLEnabledConfig(t)

	// UFL News Hub (?category=ufl): 50 items, every one UFL news. Stories
	// about UFL players in the NFL are also NFL news. Two UFL stories are
	// listed for the NFL only because their summary names the NFL Draft
	// ("Five former NFL Draft picks…", "…what the NFL Draft has become"): a
	// known NFL-gate limit, recorded for the ML-15 shadow review.
	hub := classifyFixture(t, cfg, "uflnewshub")
	if len(hub) != 50 || len(acceptedFor(hub, "ufl")) != 50 {
		t.Fatalf("uflnewshub: %d entries, %d accepted as UFL; want 50 and 50", len(hub), len(acceptedFor(hub, "ufl")))
	}
	wantHubNFL := map[string]bool{
		"UFL-To-NFL Pipeline: Week 10 Top 5 Standout Players":                                                true,
		"UFL-To-NFL Pipeline: Week 11 Top 5 Standout Players":                                                true,
		"UFL-To-NFL Pipeline: Week 12 Top 5 Standout Players":                                                true,
		"UFL Alumni Watch: NFL Week 10":                                                                      true,
		"UFL Alumni Watch: NFL Week 11":                                                                      true,
		"Orlando Storm Punter Jack Browning signs with Miami Dolphins Practice Squad ahead of the UFL Draft": true,
		"UFL Teams Add 50 Free Agents as Offseason Rosters Expand to 64 Players":                             true,
		"PARKS: UFL hits solid double with first televised draft":                                            true,
	}
	if got := acceptedFor(hub, "nfl"); !reflect.DeepEqual(got, wantHubNFL) {
		t.Errorf("uflnewshub NFL stories = %v, want %v", got, wantHubNFL)
	}

	// Yahoo Sports UFL (off-season): mostly NFL stories about former UFL
	// players, which stay NFL stories. Only the draft stories are UFL news.
	yahoo := classifyFixture(t, cfg, "yahoo-sports-ufl")
	wantYahooUFL := map[string]bool{
		"7 former Seahawks chosen in the 2027 UFL Draft":                                                    true,
		"7 former Packers players have a new opportunity to keep their professional football careers alive": true,
		"2027 UFL Draft tracker, results, top prospects as Diego Pavia finds landing spot":                  true,
	}
	if got := acceptedFor(yahoo, "ufl"); !reflect.DeepEqual(got, wantYahooUFL) {
		t.Errorf("yahoo-sports-ufl UFL stories = %v, want %v", got, wantYahooUFL)
	}
	for title, want := range map[string]uflFixtureResult{
		"Cam Jordan Is Still Locked In": {domain.CompetitionAccepted, []string{"nfl"}},
		// College football is FBS news, never UFL news because of the feed.
		"Potential Candidates To Join Glenn Schumann&#39;s First FSU Football Coaching Staff": {domain.CompetitionAccepted, []string{"ncaa-fbs"}},
		// An NBA player is not football news of any league.
		"Zach LaVine: Raiders fan, but riding with the Seahawks": {domain.CompetitionAmbiguous, nil},
		// XFL history alone is a weak hint.
		"From XFL to NFL Prominence, How Falcons DL Has Emerged": {domain.CompetitionAmbiguous, nil},
	} {
		if got, ok := yahoo[title]; !ok || got.outcome != want.outcome || !reflect.DeepEqual(got.leagues, want.leagues) {
			t.Errorf("yahoo-sports-ufl %q = %+v (present %v), want %+v", title, got, ok, want)
		}
	}

	// Neither feed adds a league it gives no evidence for.
	for id, got := range map[string]map[string]uflFixtureResult{"uflnewshub": hub, "yahoo-sports-ufl": yahoo} {
		if n := len(acceptedFor(got, "cfl")) + len(acceptedFor(got, "ncaa-fcs")); n != 0 {
			t.Errorf("%s: %d entries accepted for the CFL or FCS", id, n)
		}
	}

	// OurSports Central is not parseable: the same fetcher fails on it, so
	// it stays disabled rather than being repaired by hand.
	_, err := fetchFixture(t, cfg, "oursportscentral-ufl")
	var access *domain.FeedAccessError
	if !errors.As(err, &access) || access.Reason != domain.ReasonMalformed {
		t.Fatalf("oursportscentral-ufl: err = %v, want a malformed feed", err)
	}
}
