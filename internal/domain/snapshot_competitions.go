package domain

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// League-scoped site sections (issue #313, ML-08).
//
// The static site has one all-football homepage and one section per
// competition of conf/leagues.yaml: /nfl/, /cfl/, /ncaa/ and its
// subdivisions /ncaa/fbs/ and /ncaa/fcs/. The snapshot carries everything the
// templates need to build those sections without naming a competition: the
// competitions index below (labels, routes, state, counts, conferences and
// the people and topics of each section), the ranked and latest lists of
// every section (Snapshot.Leagues) and the league and conference of every
// team. A cross-league story stays one story with one detail page; each
// section only links to it.

// Competition section states. A section always says why it is short or
// empty: never padded, never silently blank.
const (
	// CompetitionStateActive: the section has stories.
	CompetitionStateActive = "active"
	// CompetitionStateQuiet: active and in season, but no current story.
	CompetitionStateQuiet = "quiet"
	// CompetitionStateOffSeason: active, out of season and no current story.
	CompetitionStateOffSeason = "off-season"
	// CompetitionStateDisabled: switched off in conf/leagues.yaml. Its
	// section is still built while it has stories, so no link breaks.
	CompetitionStateDisabled = "disabled"
)

// MaxSectionEntities bounds the people and topics listed per section.
const MaxSectionEntities = 12

// reservedSectionPaths are the site's own top-level routes, which a
// competition route must never shadow.
var reservedSectionPaths = map[string]bool{
	"stories": true, "teams": true, "people": true, "tags": true,
	"sources": true, "about": true, "status": true, "page": true,
	"categories": true,
}

// reservedSubPaths are the routes inside a section (its teams, stories and
// conferences pages), which a nested competition must never shadow.
var reservedSubPaths = map[string]bool{
	"stories": true, "teams": true, "conferences": true, "page": true,
}

// sectionPathRe is a competition route: one or more lowercase segments.
var sectionPathRe = regexp.MustCompile(`^/([a-z0-9]+(-[a-z0-9]+)*/)+$`)

// SnapshotCompetition is one competition of the site: its labels, its route
// and why its section looks the way it does.
type SnapshotCompetition struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ShortName string `json:"shortName"`
	// Kind is "league" or "grouping" (NCAA groups FBS and FCS).
	Kind   string `json:"kind"`
	Parent string `json:"parent,omitempty"`
	// Path is the section route, "/nfl/" or "/ncaa/fbs/" (see
	// CompetitionSectionPath).
	Path string `json:"path"`
	// Section is true when the site builds the section: the competition
	// is enabled, or it still has stories.
	Section bool `json:"section"`
	// Leagues are the leagues the section covers: the league itself, or
	// every league of a grouping, in registry order.
	Leagues []string `json:"leagues"`
	// Active is true when at least one covered league is enabled together
	// with its parent groupings.
	Active   bool   `json:"active"`
	InSeason bool   `json:"inSeason"`
	State    string `json:"state"`
	// Stories and Teams count the section's current stories and its teams.
	Stories int `json:"stories"`
	Teams   int `json:"teams"`
	// LastPublishedAt is the newest article of the section (RFC3339), the
	// basis of its "last updated" note. Empty without news.
	LastPublishedAt string               `json:"lastPublishedAt,omitempty"`
	Conferences     []SnapshotConference `json:"conferences,omitempty"`
	// People and Tags are the most covered people and topics of the
	// section's stories, most stories first.
	People []EntityRef `json:"people,omitempty"`
	Tags   []EntityRef `json:"tags,omitempty"`
}

// SnapshotConference is a conference of a league, with its divisions.
type SnapshotConference struct {
	ID        string             `json:"id"`
	Name      string             `json:"name"`
	ShortName string             `json:"shortName,omitempty"`
	Divisions []SnapshotDivision `json:"divisions,omitempty"`
}

// SnapshotDivision is a division of a conference.
type SnapshotDivision struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// CompetitionSectionPath returns the route of a competition section: its
// parent's route followed by its own segment. The segment is the ID without
// the parent's ID prefix ("ncaa-fbs" under "ncaa" is "fbs"), so the routes
// follow the registry and no competition is named in code.
func CompetitionSectionPath(r *CompetitionRegistry, id string) string {
	c, ok := r.Get(id)
	if !ok {
		return ""
	}
	if c.Parent == "" {
		return "/" + id + "/"
	}
	segment := strings.TrimPrefix(id, c.Parent+"-")
	if segment == "" {
		segment = id
	}
	return CompetitionSectionPath(r, c.Parent) + segment + "/"
}

// TeamPlacement returns the conference and division IDs of a team in its
// league. A season affiliation for one of the league's seasons wins (newest
// season first); otherwise the team's division label is matched against the
// league's divisions by ID or name ("afc east" is division "afc-east").
func (r *CompetitionRegistry) TeamPlacement(t Team) (conference, division string) {
	c, ok := r.Get(t.League)
	if !ok {
		return "", ""
	}
	for i := len(c.Seasons) - 1; i >= 0; i-- {
		if a, ok := t.AffiliationFor(c.Seasons[i]); ok && a.League == t.League && a.Conference != "" {
			return a.Conference, a.Division
		}
	}
	label := strings.ToLower(strings.TrimSpace(t.Division))
	if label == "" {
		return "", ""
	}
	key := strings.Join(strings.Fields(label), "-")
	for _, conf := range c.Conferences {
		for _, d := range conf.Divisions {
			if d.ID == key || strings.EqualFold(d.Name, label) {
				return conf.ID, d.ID
			}
		}
		if conf.ID == key || strings.EqualFold(conf.Name, label) {
			return conf.ID, ""
		}
	}
	return "", ""
}

// PlaceTeams sets the conference and division of every snapshot team that
// plays in a league of the registry (TeamPlacement). Teams unknown to the
// team registry are left as they are.
func PlaceTeams(r *CompetitionRegistry, teams []SnapshotTeam, registry *TeamRegistry) {
	if r == nil || registry == nil {
		return
	}
	for i := range teams {
		t, ok := registry.Get(teams[i].Slug)
		if !ok || t.League == "" {
			continue
		}
		teams[i].Conference, teams[i].DivisionID = r.TeamPlacement(*t)
	}
}

// Leaves returns the leagues at or below id (the league itself, or every
// league of a grouping) in definition order; nil for an unknown ID.
func (r *CompetitionRegistry) Leaves(id string) []string {
	if r == nil {
		return nil
	}
	if _, ok := r.byID[id]; !ok {
		return nil
	}
	return r.leaves(id)
}

// BuildCompetitions builds the competitions index of a snapshot whose
// stories, league sections (Snapshot.Leagues) and teams are final. Every
// registry competition is listed in registry order. It returns nil without a
// registry (legacy single-league mode), so such snapshots are unchanged.
func BuildCompetitions(r *CompetitionRegistry, s Snapshot, now time.Time) []SnapshotCompetition {
	if r == nil {
		return nil
	}
	sections := make(map[string]SnapshotLeague, len(s.Leagues))
	for _, l := range s.Leagues {
		sections[l.ID] = l
	}
	stories := make(map[string]SnapshotStory, len(s.Stories))
	for _, st := range s.Stories {
		stories[st.ID] = st
	}
	out := make([]SnapshotCompetition, 0, len(r.order))
	for _, c := range r.All() {
		leaves := r.leaves(c.ID)
		// A parent's count and season follow its enabled children (issue
		// #394): a paused subdivision neither adds stories nor keeps the
		// parent "in season". With no enabled child the parent is disabled
		// and keeps every leaf.
		covered := activeLeaves(r, leaves)
		if len(covered) == 0 {
			covered = leaves
		}
		sc := SnapshotCompetition{
			ID:        c.ID,
			Name:      c.Name,
			ShortName: c.ShortName,
			Kind:      string(c.Kind),
			Parent:    c.Parent,
			Path:      CompetitionSectionPath(r, c.ID),
			Leagues:   leaves,
			Active:    r.AnyActive(leaves),
			InSeason:  !r.OffSeason(covered, now),
		}
		if sc.ShortName == "" {
			sc.ShortName = c.Name
		}
		section := sections[c.ID]
		sc.Stories = coveredStories(section.Stories, stories, covered, len(covered) < len(leaves))
		for _, a := range section.Latest {
			// Issue #446: only articles published by the snapshot's
			// generation time count toward LastPublishedAt, so the public
			// section date never exceeds generatedAt.
			if a.PublishedAt > sc.LastPublishedAt && a.PublishedAt <= now.Format(time.RFC3339) {
				sc.LastPublishedAt = a.PublishedAt
			}
		}
		for _, t := range s.Teams {
			if t.League != "" && slices.Contains(leaves, t.League) {
				sc.Teams++
			}
		}
		for _, conf := range c.Conferences {
			entry := SnapshotConference{ID: conf.ID, Name: conf.Name, ShortName: conf.ShortName}
			for _, d := range conf.Divisions {
				entry.Divisions = append(entry.Divisions, SnapshotDivision(d))
			}
			sc.Conferences = append(sc.Conferences, entry)
		}
		sc.People, sc.Tags = sectionEntities(section.Stories, stories)
		switch {
		case !sc.Active:
			sc.State = CompetitionStateDisabled
		case sc.Stories > 0:
			sc.State = CompetitionStateActive
		case !sc.InSeason:
			sc.State = CompetitionStateOffSeason
		default:
			sc.State = CompetitionStateQuiet
		}
		sc.Section = sc.Active || len(section.Stories) > 0
		out = append(out, sc)
	}
	return out
}

// activeLeaves returns the enabled leagues of leaves, in order.
func activeLeaves(r *CompetitionRegistry, leaves []string) []string {
	var out []string
	for _, l := range leaves {
		if r.IsActive(l) {
			out = append(out, l)
		}
	}
	return out
}

// coveredStories counts the unique story IDs of a section; when filter is
// set, only those concerning one of the covered leagues. A story listed in
// two subdivisions counts once for their parent.
func coveredStories(ids []string, stories map[string]SnapshotStory, covered []string, filter bool) int {
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			continue
		}
		if filter && !slices.ContainsFunc(stories[id].Leagues, func(l string) bool { return slices.Contains(covered, l) }) {
			continue
		}
		seen[id] = true
	}
	return len(seen)
}

// sectionEntities returns the most covered people and topics of a section:
// by number of the section's stories naming them, then by name.
func sectionEntities(ids []string, stories map[string]SnapshotStory) (people, tags []EntityRef) {
	type counted struct {
		ref EntityRef
		n   int
	}
	top := func(pick func(SnapshotStory) []EntityRef) []EntityRef {
		bySlug := map[string]*counted{}
		for _, id := range ids {
			for _, ref := range pick(stories[id]) {
				if c, ok := bySlug[ref.Slug]; ok {
					c.n++
					continue
				}
				bySlug[ref.Slug] = &counted{ref: ref, n: 1}
			}
		}
		list := make([]counted, 0, len(bySlug))
		for _, c := range bySlug {
			list = append(list, *c)
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].n != list[j].n {
				return list[i].n > list[j].n
			}
			if list[i].ref.Name != list[j].ref.Name {
				return list[i].ref.Name < list[j].ref.Name
			}
			return list[i].ref.Slug < list[j].ref.Slug
		})
		var out []EntityRef
		for i := 0; i < len(list) && i < MaxSectionEntities; i++ {
			out = append(out, list[i].ref)
		}
		return out
	}
	return top(func(s SnapshotStory) []EntityRef { return s.People }),
		top(func(s SnapshotStory) []EntityRef { return s.Tags })
}

// GroupingSections builds the section of every grouping of the registry
// (NCAA) from the league sections of its leagues: the stories that concern
// any of them, ranked like a league section (RankCompetition), and their
// merged latest news. A grouping without stories or news gets no section,
// like a league. The league sections are not changed; the result is the
// league and grouping sections ordered by ID.
func (s *Scorer) GroupingSections(r *CompetitionRegistry, stories []SnapshotStory, leagues []SnapshotLeague, latestLimit int) []SnapshotLeague {
	if r == nil || len(leagues) == 0 {
		return leagues
	}
	byID := make(map[string]SnapshotLeague, len(leagues))
	for _, l := range leagues {
		byID[l.ID] = l
	}
	out := append([]SnapshotLeague(nil), leagues...)
	for _, c := range r.All() {
		if c.Kind != CompetitionGrouping {
			continue
		}
		if _, exists := byID[c.ID]; exists {
			continue
		}
		leaves := r.leaves(c.ID)
		var latest []SnapshotArticle
		seen := map[string]bool{}
		for _, leaf := range leaves {
			for _, a := range byID[leaf].Latest {
				if !seen[a.URL] {
					seen[a.URL] = true
					latest = append(latest, a)
				}
			}
		}
		sort.SliceStable(latest, func(i, j int) bool {
			if latest[i].PublishedAt != latest[j].PublishedAt {
				return latest[i].PublishedAt > latest[j].PublishedAt
			}
			return latest[i].SourceID > latest[j].SourceID
		})
		if latestLimit > 0 && len(latest) > latestLimit {
			latest = latest[:latestLimit]
		}
		ranked := s.RankCompetition(stories, leaves)
		if len(ranked) == 0 && len(latest) == 0 {
			continue
		}
		ids := make([]string, len(ranked))
		for i, st := range ranked {
			ids[i] = st.ID
		}
		if latest == nil {
			latest = []SnapshotArticle{}
		}
		out = append(out, SnapshotLeague{ID: c.ID, Stories: ids, Latest: latest})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// validateCompetitions checks the competitions index: valid unique IDs,
// known parents, unique well-formed routes that never shadow a site route,
// known states and a section for every competition that has one in
// Snapshot.Leagues with stories.
func (s Snapshot) validateCompetitions() error {
	if len(s.Competitions) == 0 {
		return nil
	}
	ids := map[string]bool{}
	paths := map[string]bool{}
	for i, c := range s.Competitions {
		if !ValidCompetitionID(c.ID) {
			return fmt.Errorf("competition %d has an invalid id %q", i, c.ID)
		}
		if ids[c.ID] {
			return fmt.Errorf("competition %q is listed twice", c.ID)
		}
		ids[c.ID] = true
		if strings.TrimSpace(c.Name) == "" || strings.TrimSpace(c.ShortName) == "" {
			return fmt.Errorf("competition %q has an empty name", c.ID)
		}
		if c.Kind != string(CompetitionLeague) && c.Kind != string(CompetitionGrouping) {
			return fmt.Errorf("competition %q has an unknown kind %q", c.ID, c.Kind)
		}
		if !sectionPathRe.MatchString(c.Path) {
			return fmt.Errorf("competition %q has an invalid path %q", c.ID, c.Path)
		}
		for k, segment := range strings.Split(strings.Trim(c.Path, "/"), "/") {
			if (k == 0 && reservedSectionPaths[segment]) || (k > 0 && reservedSubPaths[segment]) {
				return fmt.Errorf("competition %q path %q shadows a site route", c.ID, c.Path)
			}
		}
		if paths[c.Path] {
			return fmt.Errorf("competition %q path %q is used twice", c.ID, c.Path)
		}
		paths[c.Path] = true
		switch c.State {
		case CompetitionStateActive, CompetitionStateQuiet, CompetitionStateOffSeason, CompetitionStateDisabled:
		default:
			return fmt.Errorf("competition %q has an unknown state %q", c.ID, c.State)
		}
		if c.Stories < 0 || c.Teams < 0 {
			return fmt.Errorf("competition %q has negative counts", c.ID)
		}
		if (c.State == CompetitionStateActive) != (c.Active && c.Stories > 0) {
			return fmt.Errorf("competition %q state %q disagrees with its stories (%d)", c.ID, c.State, c.Stories)
		}
		if c.Stories > 0 && !c.Section {
			return fmt.Errorf("competition %q has stories but no section", c.ID)
		}
		if len(c.Leagues) == 0 {
			return fmt.Errorf("competition %q covers no league", c.ID)
		}
	}
	for _, c := range s.Competitions {
		if c.Parent != "" && !ids[c.Parent] {
			return fmt.Errorf("competition %q has an unknown parent %q", c.ID, c.Parent)
		}
	}
	for _, l := range s.Leagues {
		if len(l.Stories) > 0 && !ids[l.ID] {
			return fmt.Errorf("league section %q has no competition entry", l.ID)
		}
	}
	return nil
}

// LeagueStoryCounts returns the number of stories of every section of the
// snapshot, by section ID (the deployed manifest records them, issue #313).
// Nil when the snapshot has no sections.
func (s Snapshot) LeagueStoryCounts() map[string]int {
	if len(s.Leagues) == 0 {
		return nil
	}
	out := make(map[string]int, len(s.Leagues))
	for _, l := range s.Leagues {
		out[l.ID] = len(l.Stories)
	}
	return out
}

// Competition returns the competitions index entry with the given ID.
func (s Snapshot) Competition(id string) (SnapshotCompetition, bool) {
	for _, c := range s.Competitions {
		if c.ID == id {
			return c, true
		}
	}
	return SnapshotCompetition{}, false
}

// competitionsIdentical compares competitions indexes as content.
func competitionsIdentical(a, b []SnapshotCompetition) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.ID != y.ID || x.Name != y.Name || x.ShortName != y.ShortName || x.Kind != y.Kind ||
			x.Parent != y.Parent || x.Path != y.Path || x.Section != y.Section || x.Active != y.Active ||
			x.InSeason != y.InSeason || x.State != y.State || x.Stories != y.Stories || x.Teams != y.Teams ||
			x.LastPublishedAt != y.LastPublishedAt || !sliceEqual(x.Leagues, y.Leagues) ||
			!refsIdentical(x.People, y.People) || !refsIdentical(x.Tags, y.Tags) ||
			len(x.Conferences) != len(y.Conferences) {
			return false
		}
		for j := range x.Conferences {
			if x.Conferences[j].ID != y.Conferences[j].ID || x.Conferences[j].Name != y.Conferences[j].Name ||
				!slices.Equal(x.Conferences[j].Divisions, y.Conferences[j].Divisions) {
				return false
			}
		}
	}
	return true
}
