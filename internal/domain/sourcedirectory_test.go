package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var dirNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

func dirTime(h int) *time.Time {
	t := dirNow.Add(-time.Duration(h) * time.Hour)
	return &t
}

// directoryFixture covers every feed state of the acceptance criteria:
// active, disabled, never polled, skipped (backing off), failing and
// multi-league, several feeds of one publisher, and unrelated publishers
// sharing a domain or a similar name.
func directoryFixture() ([]FeedSource, map[string]SourceHealthState) {
	logoPolicy := LogoPolicy{Status: ImagePolicyAllowed, Evidence: "https://example.org/brand", AllowedHosts: []string{"cdn.alpha.test"}, Delivery: LogoDeliveryRemote}
	sources := []FeedSource{
		{ID: "alpha-nfl", Name: "Alpha NFL", Publication: "Alpha Sports", URL: "https://alpha.test/nfl.xml", Enabled: true, Category: "national", Leagues: []string{"nfl"}, Scope: ScopeDedicated, Logo: logoPolicy},
		{ID: "alpha-ncaa", Name: "Alpha College", Publication: "Alpha Sports", URL: "https://alpha.test/ncaa.xml", Enabled: false, Category: "national", Leagues: []string{"ncaa-fcs", "ncaa-fbs"}, Scope: ScopeMixed},
		{ID: "alpha-mixed", Name: "Alpha All", Publication: "Alpha Sports", URL: "https://alpha.test/all.xml", Enabled: true, Category: "all-sports", Leagues: []string{"nfl", "cfl", "ufl"}, Scope: ScopeMixed},
		{ID: "beta-news", Name: "Beta News", Publication: "Beta", URL: "https://shared.test/beta.rss", Enabled: true, Leagues: []string{"nfl"}},
		{ID: "beta-blog", Name: "Beta Blog", Publication: "Beta Blog", URL: "https://shared.test/blog.rss", Enabled: true, Leagues: []string{"nfl"}},
		{ID: "gamma-new", Name: "Gamma", Publication: "Gamma", URL: "https://gamma.test/feed", Enabled: true, Leagues: []string{"cfl"}},
		{ID: "delta-fail", Name: "Delta", Publication: "Delta", URL: "https://delta.test/feed", Enabled: true, Leagues: []string{"nfl"}},
		{ID: "keyed", Name: "Keyed", Publication: "Keyed Media", URL: "https://api.keyed.test/rss?partnerKey=abcdef0123456789abcdef&tags=nfl", Enabled: false, Leagues: []string{"nfl"}},
		{ID: "nfl-com", Name: "NFL.com", Publication: "NFL.com", URL: "https://www.nfl.com/rss", Enabled: true, Leagues: []string{"nfl"}},
		{ID: "nfl-com-2", Name: "NFL com", Publication: "NFL com", URL: "https://nflcom.test/rss", Enabled: true, Leagues: []string{"nfl"}},
	}
	states := map[string]SourceHealthState{
		"alpha-nfl": {SourceID: "alpha-nfl", LastAttemptAt: dirTime(1), LastSuccessAt: dirTime(1), LastNewItemsAt: dirTime(1), Recent: "ooo",
			Logo: &PublisherLogo{URL: "https://cdn.alpha.test/logo.png", Provenance: LogoFromRSSImage, Width: 144, Height: 40, ObservedAt: dirNow}},
		"alpha-ncaa":  {SourceID: "alpha-ncaa", LastAttemptAt: dirTime(400), LastSuccessAt: dirTime(400), Recent: "o"},
		"alpha-mixed": {SourceID: "alpha-mixed", LastAttemptAt: dirTime(2), LastSuccessAt: dirTime(2), Recent: "on"},
		"beta-news":   {SourceID: "beta-news", LastAttemptAt: dirTime(3), LastSuccessAt: dirTime(30), ConsecutiveFailures: 4, Recent: "offff", BackoffUntil: dirTime(-2), LastError: "HTTP 503"},
		"delta-fail":  {SourceID: "delta-fail", LastAttemptAt: dirTime(1), ConsecutiveFailures: 1, Recent: "f", LastError: "HTTP 404"},
		// A retired source: stored health must never resurrect it.
		"retired": {SourceID: "retired", LastAttemptAt: dirTime(1), LastSuccessAt: dirTime(1), Recent: "o"},
	}
	return sources, states
}

func TestBuildSourceDirectory_OneEntryPerConfiguredFeed(t *testing.T) {
	sources, states := directoryFixture()
	for _, st := range []map[string]SourceHealthState{states, nil, {}} {
		dir := BuildSourceDirectory(sources, st, nil, dirNow)
		require.NoError(t, dir.Validate())

		ids := map[string]int{}
		for _, p := range dir.Publishers {
			for _, f := range p.Items {
				ids[f.ID]++
			}
		}
		assert.Len(t, ids, len(sources))
		for _, src := range sources {
			assert.Equal(t, 1, ids[src.ID], src.ID)
		}
		assert.NotContains(t, ids, "retired")
		assert.Equal(t, len(sources), dir.Summary.Feeds)
		assert.Equal(t, 8, dir.Summary.Enabled)
		assert.Equal(t, 2, dir.Summary.Disabled) // alpha-ncaa, keyed
	}
}

func TestBuildSourceDirectory_Health(t *testing.T) {
	sources, states := directoryFixture()
	dir := BuildSourceDirectory(sources, states, nil, dirNow)
	require.True(t, dir.HealthAvailable)
	feeds := directoryFeeds(dir)

	assert.Equal(t, FeedStatusHealthy, feeds["alpha-nfl"].Health.Status)
	assert.Equal(t, FeedStatusDisabled, feeds["alpha-ncaa"].Health.Status)
	assert.Equal(t, DiagnosisDisabled, feeds["alpha-ncaa"].Health.Diagnosis)
	assert.False(t, feeds["alpha-ncaa"].Health.Stale, "disabled feeds are never stale")
	assert.Equal(t, FeedStatusNoUpdates, feeds["alpha-mixed"].Health.Status)
	assert.Equal(t, FeedStatusFailed, feeds["beta-news"].Health.Status)
	assert.Equal(t, DiagnosisBackingOff, feeds["beta-news"].Health.Diagnosis)
	assert.True(t, feeds["beta-news"].Health.Stale)
	assert.Equal(t, FeedStatusNotChecked, feeds["gamma-new"].Health.Status)
	assert.Equal(t, DiagnosisUnknown, feeds["gamma-new"].Health.Diagnosis)
	assert.Equal(t, FeedStatusFailed, feeds["delta-fail"].Health.Status)
	assert.Equal(t, dirTime(1), feeds["delta-fail"].Health.LastChecked)

	s := dir.Summary
	assert.Equal(t, 1, s.Healthy)
	assert.Equal(t, 1, s.NoUpdates)
	assert.Equal(t, 2, s.Failed)
	assert.Equal(t, 4, s.NotChecked) // beta-blog, gamma-new, nfl-com, nfl-com-2

	// Without health data every enabled feed is not checked; nothing is lost.
	bare := BuildSourceDirectory(sources, nil, nil, dirNow)
	assert.False(t, bare.HealthAvailable)
	assert.Equal(t, bare.Summary.Enabled, bare.Summary.NotChecked)
	assert.Equal(t, 0, bare.Summary.Healthy+bare.Summary.Failed+bare.Summary.NoUpdates)
}

func TestBuildSourceDirectory_PublisherGrouping(t *testing.T) {
	sources, states := directoryFixture()
	dir := BuildSourceDirectory(sources, states, nil, dirNow)

	var names, ids []string
	for _, p := range dir.Publishers {
		names = append(names, p.Name)
		ids = append(ids, p.ID)
	}
	// Exact publication identity: Beta and Beta Blog share a domain but stay
	// apart; "NFL.com" and "NFL com" slug alike but are distinct publishers.
	assert.Equal(t, []string{"Alpha Sports", "Beta", "Beta Blog", "Delta", "Gamma", "Keyed Media", "NFL com", "NFL.com"}, names)
	assert.Equal(t, []string{"alpha-sports", "beta", "beta-blog", "delta", "gamma", "keyed-media", "nfl-com", "nfl-com-2"}, ids)
	assert.Equal(t, 8, dir.Summary.Publishers)

	alpha := dir.Publishers[0]
	assert.Equal(t, 3, alpha.Feeds)
	assert.Equal(t, 2, alpha.EnabledFeeds)
	assert.Equal(t, []string{"alpha-mixed", "alpha-ncaa", "alpha-nfl"}, []string{alpha.Items[0].ID, alpha.Items[1].ID, alpha.Items[2].ID})
	assert.Equal(t, []string{"cfl", "ncaa-fbs", "ncaa-fcs", "nfl", "ufl"}, alpha.Leagues)
	assert.Equal(t, []string{"ncaa-fbs", "ncaa-fcs"}, alpha.Items[1].Leagues, "league scope preserved, sorted")
	assert.Equal(t, ScopeMixed, alpha.Items[0].Scope)
	assert.Equal(t, map[string]int{"nfl": 8, "cfl": 2, "ufl": 1, "ncaa-fbs": 1, "ncaa-fcs": 1}, dir.Summary.Leagues)
}

func TestBuildSourceDirectory_LogoAndURLSanitizing(t *testing.T) {
	sources, states := directoryFixture()
	dir := BuildSourceDirectory(sources, states, nil, dirNow)
	feeds := directoryFeeds(dir)

	require.NotNil(t, feeds["alpha-nfl"].Logo)
	assert.Equal(t, DirectoryLogo{URL: "https://cdn.alpha.test/logo.png", Width: 144, Height: 40}, *feeds["alpha-nfl"].Logo)
	assert.Equal(t, feeds["alpha-nfl"].Logo, dir.Publishers[0].Logo)
	assert.Nil(t, dir.Publishers[1].Logo)

	// A stored logo is not shown once the policy stops allowing it.
	sources[0].Logo.Delivery = LogoDeliveryNone
	assert.Nil(t, directoryFeeds(BuildSourceDirectory(sources, states, nil, dirNow))["alpha-nfl"].Logo)

	assert.Empty(t, feeds["keyed"].URL)
	assert.True(t, feeds["keyed"].URLWithheld)
	assert.Equal(t, "https://alpha.test/nfl.xml", feeds["alpha-nfl"].URL)
	rendered, err := dir.Render()
	require.NoError(t, err)
	assert.NotContains(t, string(rendered), "partnerKey")
	assert.NotContains(t, string(rendered), "abcdef0123456789")
}

func TestBuildSourceDirectory_Deterministic(t *testing.T) {
	sources, states := directoryFixture()
	a, err := BuildSourceDirectory(sources, states, nil, dirNow).Render()
	require.NoError(t, err)
	reversed := make([]FeedSource, len(sources))
	for i, s := range sources {
		reversed[len(sources)-1-i] = s
	}
	b, err := BuildSourceDirectory(reversed, states, nil, dirNow).Render()
	require.NoError(t, err)
	assert.Equal(t, string(a), string(b), "configuration order must not change the output")

	later := BuildSourceDirectory(sources, states, nil, dirNow)
	later.GeneratedAt = dirNow.Add(time.Minute).Format(time.RFC3339)
	assert.True(t, BuildSourceDirectory(sources, states, nil, dirNow).ContentEqual(later))
}

func TestPublicFeedURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://example.org/feed":                       "https://example.org/feed",
		" https://example.org/rss.xml?category=ufl#top ": "https://example.org/rss.xml?category=ufl",
		"http://example.org/feed":                        "http://example.org/feed",
	} {
		got, ok := PublicFeedURL(raw)
		assert.True(t, ok, raw)
		assert.Equal(t, want, got)
	}
	for _, raw := range []string{
		"",
		"ftp://example.org/feed",
		"/relative/feed",
		"https://user:pass@example.org/feed",
		"https://example.org/feed?api_key=x",
		"https://example.org/feed?partnerKey=x",
		"https://example.org/feed?access_token=abc",
		"https://example.org/feed?sig=abc",
		"https://example.org/ghp_abcdefabcdef/feed",
	} {
		_, ok := PublicFeedURL(raw)
		assert.False(t, ok, raw)
	}
}

func TestSourceDirectoryValidate(t *testing.T) {
	sources, states := directoryFixture()
	valid := func() SourceDirectory { return BuildSourceDirectory(sources, states, nil, dirNow) }
	require.NoError(t, valid().Validate())

	cases := map[string]func(*SourceDirectory){
		"version":         func(d *SourceDirectory) { d.Version = "0" },
		"generatedAt":     func(d *SourceDirectory) { d.GeneratedAt = "yesterday" },
		"nil publishers":  func(d *SourceDirectory) { d.Publishers = nil },
		"duplicate pub":   func(d *SourceDirectory) { d.Publishers[1].ID = d.Publishers[0].ID },
		"duplicate feed":  func(d *SourceDirectory) { d.Publishers[1].Items[0].ID = d.Publishers[0].Items[0].ID },
		"secret url":      func(d *SourceDirectory) { d.Publishers[0].Items[0].URL = "https://x.test/?token=abcdefabcdefabcdef" },
		"http logo":       func(d *SourceDirectory) { d.Publishers[0].Items[2].Logo = &DirectoryLogo{URL: "http://x.test/l.png"} },
		"publisher count": func(d *SourceDirectory) { d.Publishers[0].Feeds++ },
		"summary count":   func(d *SourceDirectory) { d.Summary.Feeds++ },
		"status count":    func(d *SourceDirectory) { d.Summary.Healthy++ },
		"disabled status": func(d *SourceDirectory) { d.Publishers[0].Items[1].Health.Status = FeedStatusHealthy },
		"empty publisher": func(d *SourceDirectory) { d.Publishers[0].Items = []DirectoryFeed{} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			d := valid()
			mutate(&d)
			assert.Error(t, d.Validate())
		})
	}
}

func directoryFeeds(d SourceDirectory) map[string]DirectoryFeed {
	out := map[string]DirectoryFeed{}
	for _, p := range d.Publishers {
		for _, f := range p.Items {
			out[f.ID] = f
		}
	}
	return out
}

// feeds.json applies the same rule: a keyed feed URL is never published.
func TestEnrichFeedHealth_WithholdsKeyedURL(t *testing.T) {
	srcs := []FeedSource{
		{ID: "keyed", Name: "Keyed", URL: "https://api.keyed.test/rss?partnerKey=abcdef0123456789abcdef", Enabled: false},
		{ID: "plain", Name: "Plain", URL: "https://plain.test/rss?category=nfl", Enabled: false},
	}
	fh := EnrichFeedHealth(FeedHealth{Version: FeedHealthVersion}, srcs, nil, nil, dirNow)
	require.Len(t, fh.Sources, 2)
	assert.Empty(t, fh.Sources[0].URL)
	assert.Equal(t, "https://plain.test/rss?category=nfl", fh.Sources[1].URL)
}
