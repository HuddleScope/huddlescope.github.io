package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Source directory (issue #408 / UX-07).
//
// The source directory is the public inventory of every configured feed,
// projected from the validated source registry (conf/sources) at export
// time. It is independent of the last ingest run: a disabled, skipped,
// failing, newly added or never-polled feed is listed exactly like an
// active one, and a feed removed from the configuration disappears even if
// stale health state for it is still stored. Last-known health is joined by
// source ID when available and never adds or removes an entry.
//
// Feeds are grouped by publisher identity: the configured `publication`
// (the reader-facing brand), compared exactly. Two feeds share a publisher
// only when they carry the same publication, never because they share a
// domain or a similar name.
//
// feeds.json stays the operational diagnostics of the latest run; this
// projection is what readers see on /sources/.

// SourceDirectoryVersion is the schema version of sources.json.
const SourceDirectoryVersion = "1"

// SourceDirectory is the sources.json projection.
type SourceDirectory struct {
	Version     string `json:"version"`
	GeneratedAt string `json:"generatedAt"`
	// HealthAvailable is false when no per-source health state could be
	// joined: every enabled feed is then reported not_checked.
	HealthAvailable bool                   `json:"health_available"`
	Summary         SourceDirectorySummary `json:"summary"`
	Publishers      []DirectoryPublisher   `json:"publishers"`
}

// SourceDirectorySummary holds the directory counts.
type SourceDirectorySummary struct {
	Publishers int `json:"publishers"`
	Feeds      int `json:"feeds"`
	Enabled    int `json:"enabled"`
	Disabled   int `json:"disabled"`
	// Per health status of the feeds (sums to Feeds).
	Healthy    int `json:"healthy"`
	NoUpdates  int `json:"no_updates"`
	Failed     int `json:"failed"`
	NotChecked int `json:"not_checked"`
	// Leagues counts the feeds configured for each league (a mixed feed
	// counts once in every league it covers).
	Leagues map[string]int `json:"leagues,omitempty"`
}

// DirectoryPublisher is one publisher and every feed configured for it.
type DirectoryPublisher struct {
	// ID is a stable slug of the publisher name, unique in the directory.
	ID   string `json:"id"`
	Name string `json:"name"`
	// Feeds and EnabledFeeds count the publisher's feeds.
	Feeds        int `json:"feeds"`
	EnabledFeeds int `json:"enabled_feeds"`
	// Leagues is the union of the publisher's feed leagues, sorted.
	Leagues []string `json:"leagues,omitempty"`
	// Logo is the first displayable logo of the publisher's feeds (in feed
	// order), nil when none may be shown.
	Logo  *DirectoryLogo  `json:"logo,omitempty"`
	Items []DirectoryFeed `json:"items"`
}

// DirectoryFeed is one configured feed.
type DirectoryFeed struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// URL is the public feed URL; empty when it was withheld (URLWithheld)
	// because it carries credentials or a key.
	URL         string          `json:"url,omitempty"`
	URLWithheld bool            `json:"url_withheld,omitempty"`
	Enabled     bool            `json:"enabled"`
	Category    string          `json:"category,omitempty"`
	Language    string          `json:"language,omitempty"`
	Leagues     []string        `json:"leagues,omitempty"`
	Scope       SourceScope     `json:"scope,omitempty"`
	Team        string          `json:"team,omitempty"`
	Logo        *DirectoryLogo  `json:"logo,omitempty"`
	Health      DirectoryHealth `json:"health"`
}

// DirectoryLogo is a logo the source's policy lets the site show (see
// LogoPolicy.Display): a remote reference, never image bytes.
type DirectoryLogo struct {
	URL    string `json:"url"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

// DirectoryHealth is the last-known health of a feed.
type DirectoryHealth struct {
	// Status is disabled, not_checked, healthy, no_updates or failed.
	Status        FeedStatus      `json:"status"`
	Diagnosis     SourceDiagnosis `json:"diagnosis"`
	LastChecked   *time.Time      `json:"last_checked,omitempty"`
	LastSucceeded *time.Time      `json:"last_succeeded,omitempty"`
	Stale         bool            `json:"stale"`
}

// BuildSourceDirectory projects the configured sources into the source
// directory. states is the persisted per-source health (nil when
// unavailable); states of sources that are not configured are ignored.
// policyFor resolves the per-source health policy (nil = defaults). The
// output depends only on its inputs, so it is deterministic.
func BuildSourceDirectory(sources []FeedSource, states map[string]SourceHealthState, policyFor func(string) SourceHealthPolicy, now time.Time) SourceDirectory {
	if policyFor == nil {
		policyFor = func(string) SourceHealthPolicy { return DefaultSourceHealthPolicy() }
	}
	dir := SourceDirectory{
		Version:         SourceDirectoryVersion,
		GeneratedAt:     now.UTC().Format(time.RFC3339),
		HealthAvailable: states != nil,
		Publishers:      []DirectoryPublisher{},
	}

	byName := make(map[string][]FeedSource)
	for _, src := range sources {
		name := publisherName(src)
		byName[name] = append(byName[name], src)
	}
	names := make([]string, 0, len(byName))
	for n := range byName {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		a, b := strings.ToLower(names[i]), strings.ToLower(names[j])
		if a != b {
			return a < b
		}
		return names[i] < names[j]
	})

	usedIDs := make(map[string]bool, len(names))
	leagues := make(map[string]int)
	for _, name := range names {
		srcs := byName[name]
		sort.Slice(srcs, func(i, j int) bool { return srcs[i].ID < srcs[j].ID })
		pub := DirectoryPublisher{
			ID:    uniqueSlug(name, usedIDs),
			Name:  SanitizeName(name),
			Items: make([]DirectoryFeed, 0, len(srcs)),
		}
		pubLeagues := make(map[string]bool)
		for _, src := range srcs {
			f := directoryFeed(src, states, policyFor, now)
			pub.Items = append(pub.Items, f)
			pub.Feeds++
			if f.Enabled {
				pub.EnabledFeeds++
				dir.Summary.Enabled++
			} else {
				dir.Summary.Disabled++
			}
			if pub.Logo == nil && f.Logo != nil {
				l := *f.Logo
				pub.Logo = &l
			}
			for _, l := range f.Leagues {
				pubLeagues[l] = true
				leagues[l]++
			}
			switch f.Health.Status {
			case FeedStatusHealthy:
				dir.Summary.Healthy++
			case FeedStatusNoUpdates:
				dir.Summary.NoUpdates++
			case FeedStatusFailed:
				dir.Summary.Failed++
			case FeedStatusNotChecked:
				dir.Summary.NotChecked++
			}
			dir.Summary.Feeds++
		}
		for l := range pubLeagues {
			pub.Leagues = append(pub.Leagues, l)
		}
		sort.Strings(pub.Leagues)
		dir.Publishers = append(dir.Publishers, pub)
	}
	dir.Summary.Publishers = len(dir.Publishers)
	if len(leagues) > 0 {
		dir.Summary.Leagues = leagues
	}
	return dir
}

// directoryFeed builds the entry of one configured source.
func directoryFeed(src FeedSource, states map[string]SourceHealthState, policyFor func(string) SourceHealthPolicy, now time.Time) DirectoryFeed {
	f := DirectoryFeed{
		ID:       src.ID,
		Name:     SanitizeName(firstNonEmpty(src.Name, src.ID)),
		Enabled:  src.Enabled,
		Category: src.Category,
		Language: src.Language,
		Scope:    src.Scope,
		Team:     src.Team,
	}
	if len(src.Leagues) > 0 {
		f.Leagues = append([]string(nil), src.Leagues...)
		sort.Strings(f.Leagues)
	}
	if u, ok := PublicFeedURL(src.URL); ok {
		f.URL = u
	} else {
		f.URLWithheld = true
	}

	row := feedFromState(src, states)
	f.Health.Status = row.Status
	f.Health.LastChecked = row.LastChecked
	var state *SourceHealthState
	if st, ok := states[src.ID]; ok {
		state = &st
		f.Health.LastSucceeded = st.LastSuccessAt
		if l := src.Logo.Display(st.Logo); l != nil {
			f.Logo = &DirectoryLogo{URL: l.URL, Width: l.Width, Height: l.Height}
		}
	}
	f.Health.Stale = IsStale(src.Enabled, f.Health.LastSucceeded, now)
	f.Health.Diagnosis = DiagnoseSource(src.Enabled, state, policyFor(src.ID), now)
	return f
}

// publisherName is the publisher identity of a source: its configured
// publication, falling back to the feed name and then the ID.
func publisherName(src FeedSource) string {
	return firstNonEmpty(strings.TrimSpace(src.Publication), strings.TrimSpace(src.Name), src.ID)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// uniqueSlug slugifies name and appends -2, -3, ... when the slug is
// already taken by another publisher, so distinct publishers never merge.
func uniqueSlug(name string, used map[string]bool) string {
	base := directorySlug(name)
	slug := base
	for i := 2; used[slug]; i++ {
		slug = base + "-" + strconv.Itoa(i)
	}
	used[slug] = true
	return slug
}

// directorySlug lowercases name and joins its letters and digits with
// hyphens ("NFL.com" → "nfl-com").
func directorySlug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
			dash = false
			continue
		}
		if b.Len() > 0 && !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	s := strings.TrimSuffix(b.String(), "-")
	if s == "" {
		return "publisher"
	}
	return s
}

// secretQueryParam reports whether a query parameter name looks like a
// credential (partnerKey, api_key, token, sig, ...).
func secretQueryParam(name string) bool {
	n := strings.ToLower(name)
	if n == "sig" {
		return true
	}
	for _, w := range []string{"key", "token", "secret", "password", "passwd", "signature", "auth", "credential", "session"} {
		if strings.Contains(n, w) {
			return true
		}
	}
	return false
}

// PublicFeedURL returns the feed URL as it may be published: an absolute
// http(s) URL without a fragment. It reports false (withhold the URL) when
// the URL carries user credentials, a credential-like query parameter or a
// secret pattern, or is not a valid absolute http(s) URL.
func PublicFeedURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return "", false
	}
	for name := range u.Query() {
		if secretQueryParam(name) {
			return "", false
		}
	}
	u.Fragment = ""
	s := u.String()
	if len(s) > 500 || isSecretPattern(s) || redactSecrets(s) != s {
		return "", false
	}
	return s, true
}

// Render produces the canonical JSON of the directory.
func (d SourceDirectory) Render() ([]byte, error) {
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal source directory: %w", err)
	}
	return b, nil
}

// ContentEqual reports whether two directories match ignoring generatedAt.
func (d SourceDirectory) ContentEqual(other SourceDirectory) bool {
	a, b := d, other
	a.GeneratedAt, b.GeneratedAt = "", ""
	return jsonEqual(a, b)
}

// Validate checks the schema, uniqueness, count consistency and that no
// published URL can leak a credential.
func (d SourceDirectory) Validate() error {
	if d.Version != SourceDirectoryVersion {
		return fmt.Errorf("invalid version %q; must be %q", d.Version, SourceDirectoryVersion)
	}
	if _, err := time.Parse(time.RFC3339, d.GeneratedAt); err != nil {
		return fmt.Errorf("invalid generatedAt: %w", err)
	}
	if d.Publishers == nil {
		return errors.New("publishers must not be nil")
	}
	pubIDs := make(map[string]bool, len(d.Publishers))
	feedIDs := make(map[string]bool)
	var sum SourceDirectorySummary
	for i, p := range d.Publishers {
		if p.ID == "" || p.Name == "" {
			return fmt.Errorf("publisher %d has an empty id or name", i)
		}
		if pubIDs[p.ID] {
			return fmt.Errorf("duplicate publisher id %q", p.ID)
		}
		pubIDs[p.ID] = true
		if len(p.Items) == 0 {
			return fmt.Errorf("publisher %q has no feeds", p.ID)
		}
		enabled := 0
		for _, f := range p.Items {
			if f.ID == "" {
				return fmt.Errorf("publisher %q has a feed with an empty id", p.ID)
			}
			if feedIDs[f.ID] {
				return fmt.Errorf("duplicate feed id %q", f.ID)
			}
			feedIDs[f.ID] = true
			if f.URL != "" {
				if pub, ok := PublicFeedURL(f.URL); !ok || pub != f.URL {
					return fmt.Errorf("feed %q has a URL that may not be published", f.ID)
				}
			}
			if f.Logo != nil && !strings.HasPrefix(f.Logo.URL, "https://") {
				return fmt.Errorf("feed %q has a non-https logo", f.ID)
			}
			if f.Enabled {
				enabled++
				sum.Enabled++
			} else {
				sum.Disabled++
			}
			if f.Health.Status < FeedStatusHealthy || f.Health.Status > FeedStatusNotChecked {
				return fmt.Errorf("feed %q has an invalid status", f.ID)
			}
			if !f.Enabled && f.Health.Status != FeedStatusDisabled {
				return fmt.Errorf("disabled feed %q has status %s", f.ID, f.Health.Status)
			}
			sum.Feeds++
		}
		if p.Feeds != len(p.Items) || p.EnabledFeeds != enabled {
			return fmt.Errorf("publisher %q counts (feeds=%d enabled=%d) do not match its %d feeds (%d enabled)",
				p.ID, p.Feeds, p.EnabledFeeds, len(p.Items), enabled)
		}
	}
	s := d.Summary
	if s.Publishers != len(d.Publishers) || s.Feeds != sum.Feeds || s.Enabled != sum.Enabled || s.Disabled != sum.Disabled {
		return fmt.Errorf("summary counts (publishers=%d feeds=%d enabled=%d disabled=%d) do not match the directory (%d, %d, %d, %d)",
			s.Publishers, s.Feeds, s.Enabled, s.Disabled, len(d.Publishers), sum.Feeds, sum.Enabled, sum.Disabled)
	}
	if s.Healthy+s.NoUpdates+s.Failed+s.NotChecked+s.Disabled != s.Feeds {
		return fmt.Errorf("summary status counts do not add up to %d feeds", s.Feeds)
	}
	return nil
}
