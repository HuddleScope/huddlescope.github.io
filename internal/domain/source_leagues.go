package domain

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// League-aware feed registration (issue #310, ML-05). A source is one
// endpoint of one publisher. What it covers is configuration, never code:
//
//	scope            dedicated  the publisher scopes the endpoint to one
//	                            competition (a league, or a grouping such as
//	                            ncaa): an NFL section feed, a CFL-only site.
//	                 mixed      the endpoint carries several competitions or
//	                            sports; its entries are classified one by one.
//	leagues          the competitions the source is allowed to cover.
//	league_priority  the polling priority of the source for one league,
//	                 used instead of `priority` when that league is polled.
//
// Every source runs through the same fetch loop whatever its leagues: a new
// competition is new configuration, never a new fetch implementation. An
// endpoint is registered once; a publisher endpoint that covers several
// leagues lists them all on one source so it is polled once per run.

// SourceScope is how much of the football landscape a feed endpoint covers.
type SourceScope string

const (
	// ScopeDedicated is an endpoint the publisher scopes to one competition.
	ScopeDedicated SourceScope = "dedicated"
	// ScopeMixed is an endpoint that carries several competitions or sports.
	ScopeMixed SourceScope = "mixed"
)

// ParseSourceScope parses a `scope:` value; empty is returned unchanged so
// the caller can derive the default.
func ParseSourceScope(raw string) (SourceScope, error) {
	switch s := SourceScope(strings.TrimSpace(raw)); s {
	case "", ScopeDedicated, ScopeMixed:
		return s, nil
	default:
		return "", fmt.Errorf("scope must be %q or %q, got %q", ScopeDedicated, ScopeMixed, raw)
	}
}

// languageTag is a pragmatic BCP-47 shape check: a 2-3 letter primary
// language subtag followed by optional 2-8 character subtags ("en",
// "en-CA", "fr-CA", "es-419").
var languageTag = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)

// ValidLanguageTag reports whether tag looks like a BCP-47 language tag.
func ValidLanguageTag(tag string) bool {
	return languageTag.MatchString(tag)
}

// NormalizeEndpoint returns the identity of a feed endpoint: lowercase
// scheme and host, default ports, empty path and trailing slashes, and the
// fragment are dropped; the query is kept (it often selects the feed). Two
// sources with the same endpoint would poll the same document twice.
func NormalizeEndpoint(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return strings.ToLower(strings.TrimSpace(raw))
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	defaultPort := map[string]string{"http": "80", "https": "443"}[scheme]
	if p := u.Port(); p != "" && p != defaultPort {
		host += ":" + p
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	out := scheme + "://" + host + path
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	return out
}

// DuplicateEndpoints returns, for every endpoint registered by more than
// one source, a message naming the sources. The result is sorted.
func DuplicateEndpoints(sources []FeedSource) []string {
	byEndpoint := map[string][]string{}
	for _, s := range sources {
		key := NormalizeEndpoint(s.URL)
		byEndpoint[key] = append(byEndpoint[key], s.ID)
	}
	var out []string
	for endpoint, ids := range byEndpoint {
		if len(ids) > 1 {
			out = append(out, fmt.Sprintf("endpoint %s is registered by sources %s: register it once and list every league it covers on that source", endpoint, strings.Join(ids, ", ")))
		}
	}
	sort.Strings(out)
	return out
}

// Covers reports whether the source is allowed to cover at least one of
// the leagues. An empty selection selects every source; a source without
// leagues (legacy single-league mode) is covered by an empty selection only.
func (fs FeedSource) Covers(selection []string) bool {
	if len(selection) == 0 {
		return true
	}
	for _, l := range fs.Leagues {
		for _, sel := range selection {
			if l == sel {
				return true
			}
		}
	}
	return false
}

// PriorityFor is the source's polling priority when the selected leagues
// are polled: the lowest league_priority among the selected leagues the
// source covers, else its `priority`. An empty selection considers every
// league of the source.
func (fs FeedSource) PriorityFor(selection []string) int {
	best, found := 0, false
	for _, l := range fs.Leagues {
		p, ok := fs.LeaguePriority[l]
		if !ok || (len(selection) > 0 && !sourceListHas(selection, l)) {
			continue
		}
		if !found || p < best {
			best, found = p, true
		}
	}
	if !found {
		return fs.Priority
	}
	return best
}

// SelectSources returns the sources covering the selected leagues (every
// source for an empty selection), each with its Priority replaced by its
// PriorityFor the selection, so a registry built from them polls in league
// priority order. Sources are copied; the input is not modified.
func SelectSources(sources []FeedSource, selection []string) []FeedSource {
	out := make([]FeedSource, 0, len(sources))
	for _, s := range sources {
		if !s.Covers(selection) {
			continue
		}
		s.Priority = s.PriorityFor(selection)
		out = append(out, s)
	}
	return out
}

func sourceListHas(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// LeagueHealthVerdict is the operator-facing state of one league's feed
// coverage (issue #310), derived from the diagnoses of its sources.
type LeagueHealthVerdict string

const (
	// LeagueDisabled: the league is disabled in the competition registry;
	// its sources are listed but not polled for it.
	LeagueDisabled LeagueHealthVerdict = "disabled"
	// LeagueNoSources: active, but no enabled source covers it.
	LeagueNoSources LeagueHealthVerdict = "no_sources"
	// LeagueHealthy: at least one source is reachable and publishing, and
	// none is failing.
	LeagueHealthy LeagueHealthVerdict = "healthy"
	// LeagueQuiet: sources are reachable, none has new items.
	LeagueQuiet LeagueHealthVerdict = "quiet"
	// LeagueOffSeason: sources are reachable and quiet because the league
	// is off-season. Expected, not an error.
	LeagueOffSeason LeagueHealthVerdict = "off_season"
	// LeagueDegraded: some of its sources are failing, others still work.
	LeagueDegraded LeagueHealthVerdict = "degraded"
	// LeagueOutage: every attempted source of the league is failing.
	LeagueOutage LeagueHealthVerdict = "outage"
	// LeagueUnknown: no source of the league has been attempted yet.
	LeagueUnknown LeagueHealthVerdict = "unknown"
)

// LeagueHealth summarizes the sources of one league.
type LeagueHealth struct {
	League    string              `json:"league"`
	Active    bool                `json:"active"`
	OffSeason bool                `json:"off_season"`
	Verdict   LeagueHealthVerdict `json:"verdict"`
	// Sources counts the league's sources per diagnosis (disabled
	// included, so disabled sources stay visible).
	Sources map[SourceDiagnosis]int `json:"sources"`
}

// SummarizeLeagueHealth derives a league's verdict from the diagnoses of
// the sources covering it. Disabled sources are counted but never decide
// the verdict; an outage of one league's sources says nothing about
// another league.
func SummarizeLeagueHealth(league string, active, offSeason bool, diagnoses []SourceDiagnosis) LeagueHealth {
	h := LeagueHealth{League: league, Active: active, OffSeason: offSeason, Sources: map[SourceDiagnosis]int{}}
	var enabled, failing, unknown, quiet, offSeasonQuiet int
	for _, d := range diagnoses {
		h.Sources[d]++
		switch {
		case d == DiagnosisDisabled:
			continue
		case d.IsOutage():
			failing++
		case d == DiagnosisUnknown:
			unknown++
		case d == DiagnosisQuiet || d == DiagnosisFiltered:
			quiet++
		case d == DiagnosisOffSeason:
			offSeasonQuiet++
		}
		enabled++
	}
	attempted := enabled - unknown
	switch {
	case !active:
		h.Verdict = LeagueDisabled
	case enabled == 0:
		h.Verdict = LeagueNoSources
	case attempted == 0:
		h.Verdict = LeagueUnknown
	case failing == attempted:
		h.Verdict = LeagueOutage
	case failing > 0:
		h.Verdict = LeagueDegraded
	case offSeasonQuiet > 0 && offSeasonQuiet+quiet == attempted:
		h.Verdict = LeagueOffSeason
	case quiet+offSeasonQuiet == attempted:
		h.Verdict = LeagueQuiet
	default:
		h.Verdict = LeagueHealthy
	}
	return h
}
