package domain

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Football competitions (issue #306, ML-01). The engine started NFL-only;
// the competitions it covers are now data: conf/leagues.yaml defines every
// competition with a stable ID (nfl, cfl, ncaa-fbs, ncaa-fcs), its place in
// a hierarchy (NCAA is a parent grouping of FBS and FCS, never a
// competition of its own), whether it is enabled, its seasons and its
// optional conferences and divisions. Nothing in code names a competition:
// a new one is a new YAML entry, never a schema or code change.
//
// Two kinds of node exist:
//
//	league    a competition news is about (NFL, CFL, NCAA FBS). Only
//	          leagues are ever assigned to articles and stories.
//	grouping  a parent that only groups competitions (NCAA). Naming a
//	          grouping (in a source's `leagues:`) means all its leagues.
//
// A league is active when it and every ancestor grouping are enabled, so
// competitions are switched on and off independently (or a whole grouping
// at once).

// CompetitionKind is the kind of a competition registry node.
type CompetitionKind string

const (
	// CompetitionLeague is a competition articles and stories belong to.
	CompetitionLeague CompetitionKind = "league"
	// CompetitionGrouping only groups other competitions (e.g. NCAA).
	CompetitionGrouping CompetitionKind = "grouping"
)

// MaxCompetitionDepth bounds the hierarchy (grouping > grouping > league).
const MaxCompetitionDepth = 4

// competitionID is the stable ID format of competitions, conferences and
// divisions: lowercase words joined by single hyphens ("ncaa-fbs").
var competitionID = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// seasonID is a season label: a year ("2026") or a split year ("2026-27").
var seasonID = regexp.MustCompile(`^[0-9]{4}(-[0-9]{2})?$`)

const maxCompetitionIDLen = 32

// Competition is one node of the competition registry.
type Competition struct {
	ID        string
	Name      string
	ShortName string
	Kind      CompetitionKind
	// Parent is the ID of the grouping this node belongs to ("" = root).
	Parent string
	// Enabled switches the node on. A league is active only when it and
	// all its ancestors are enabled (see CompetitionRegistry.Active).
	Enabled bool
	// Seasons are the season labels the competition is covered for
	// (optional).
	Seasons []string
	// Conferences are the league's optional conferences and divisions.
	Conferences []Conference
	// SeasonMonths are the calendar months (1-12) in which the league is
	// in season (issue #310, `season_months:`). Outside them the league is
	// off-season, so a reachable source with no news is "off_season", not
	// a problem. Empty = always in season (no off-season is assumed).
	SeasonMonths []int
}

// Conference is an optional conference of a league, with its divisions.
type Conference struct {
	ID   string
	Name string
	// ShortName is an optional short label ("AFC"), shown beside the
	// name on conference cards (issue #403).
	ShortName string
	Divisions []Division
}

// Division is an optional division of a conference.
type Division struct {
	ID   string
	Name string
}

// ValidCompetitionID reports whether id has the stable ID format.
func ValidCompetitionID(id string) bool {
	return len(id) <= maxCompetitionIDLen && competitionID.MatchString(id)
}

// validate checks one node on its own (the registry checks the hierarchy).
func (c Competition) validate() error {
	if !ValidCompetitionID(c.ID) {
		return fmt.Errorf("competition id %q must be lowercase words joined by hyphens (max %d chars)", c.ID, maxCompetitionIDLen)
	}
	if strings.TrimSpace(c.Name) == "" {
		return fmt.Errorf("competition %q: name must not be empty", c.ID)
	}
	switch c.Kind {
	case CompetitionLeague, CompetitionGrouping:
	default:
		return fmt.Errorf("competition %q: kind must be %q or %q, got %q", c.ID, CompetitionLeague, CompetitionGrouping, c.Kind)
	}
	if c.Parent == c.ID {
		return fmt.Errorf("competition %q cannot be its own parent", c.ID)
	}
	seenSeason := map[string]bool{}
	for _, s := range c.Seasons {
		if !seasonID.MatchString(s) {
			return fmt.Errorf("competition %q: season %q must be a year (2026) or a split year (2026-27)", c.ID, s)
		}
		if seenSeason[s] {
			return fmt.Errorf("competition %q: season %q is listed twice", c.ID, s)
		}
		seenSeason[s] = true
	}
	seenMonth := map[int]bool{}
	for _, m := range c.SeasonMonths {
		if m < 1 || m > 12 {
			return fmt.Errorf("competition %q: season month %d must be between 1 and 12", c.ID, m)
		}
		if seenMonth[m] {
			return fmt.Errorf("competition %q: season month %d is listed twice", c.ID, m)
		}
		seenMonth[m] = true
	}
	if c.Kind == CompetitionGrouping && len(c.SeasonMonths) > 0 {
		return fmt.Errorf("competition %q: a grouping cannot have season_months; define them on its leagues", c.ID)
	}
	if c.Kind == CompetitionGrouping && len(c.Conferences) > 0 {
		return fmt.Errorf("competition %q: a grouping cannot have conferences; define them on its leagues", c.ID)
	}
	seen := map[string]string{}
	claim := func(id, what string) error {
		if !ValidCompetitionID(id) {
			return fmt.Errorf("competition %q: %s id %q must be lowercase words joined by hyphens", c.ID, what, id)
		}
		if prev, ok := seen[id]; ok {
			return fmt.Errorf("competition %q: %s id %q is already used by a %s", c.ID, what, id, prev)
		}
		seen[id] = what
		return nil
	}
	for _, conf := range c.Conferences {
		if err := claim(conf.ID, "conference"); err != nil {
			return err
		}
		if strings.TrimSpace(conf.Name) == "" {
			return fmt.Errorf("competition %q: conference %q: name must not be empty", c.ID, conf.ID)
		}
		for _, div := range conf.Divisions {
			if err := claim(div.ID, "division"); err != nil {
				return err
			}
			if strings.TrimSpace(div.Name) == "" {
				return fmt.Errorf("competition %q: division %q: name must not be empty", c.ID, div.ID)
			}
		}
	}
	return nil
}

// CompetitionRegistry is the validated competition hierarchy. It is
// immutable after construction and safe for concurrent reads.
type CompetitionRegistry struct {
	order    []string // definition order
	byID     map[string]Competition
	children map[string][]string // grouping ID -> child IDs (definition order)
	defaults []string            // leagues of a source that names none
}

// NewCompetitionRegistry validates the competitions and the hierarchy and
// builds the registry. It rejects invalid or duplicate IDs, unknown
// parents, a league used as a parent, cycles, a hierarchy deeper than
// MaxCompetitionDepth, groupings without leagues, and a registry where no
// league is active. defaults are the competitions (leagues or groupings) a
// source covers when it lists none; they must exist.
func NewCompetitionRegistry(defaults []string, competitions ...Competition) (*CompetitionRegistry, error) {
	if len(competitions) == 0 {
		return nil, fmt.Errorf("no competitions defined")
	}
	r := &CompetitionRegistry{
		byID:     make(map[string]Competition, len(competitions)),
		children: map[string][]string{},
	}
	for _, c := range competitions {
		if err := c.validate(); err != nil {
			return nil, err
		}
		if _, dup := r.byID[c.ID]; dup {
			return nil, fmt.Errorf("competition %q is defined twice", c.ID)
		}
		c.Seasons = append([]string(nil), c.Seasons...)
		c.SeasonMonths = append([]int(nil), c.SeasonMonths...)
		c.Conferences = cloneConferences(c.Conferences)
		r.byID[c.ID] = c
		r.order = append(r.order, c.ID)
	}
	for _, id := range r.order {
		c := r.byID[id]
		if c.Parent == "" {
			continue
		}
		p, ok := r.byID[c.Parent]
		if !ok {
			return nil, fmt.Errorf("competition %q: unknown parent %q", id, c.Parent)
		}
		if p.Kind != CompetitionGrouping {
			return nil, fmt.Errorf("competition %q: parent %q is a league; only a grouping can be a parent", id, c.Parent)
		}
		r.children[c.Parent] = append(r.children[c.Parent], id)
	}
	for _, id := range r.order {
		depth := 1
		seen := map[string]bool{id: true}
		for p := r.byID[id].Parent; p != ""; p = r.byID[p].Parent {
			if seen[p] {
				return nil, fmt.Errorf("competition %q: parent cycle through %q", id, p)
			}
			seen[p] = true
			depth++
			if depth > MaxCompetitionDepth {
				return nil, fmt.Errorf("competition %q: hierarchy deeper than %d levels", id, MaxCompetitionDepth)
			}
		}
	}
	for _, id := range r.order {
		if r.byID[id].Kind == CompetitionGrouping && len(r.leaves(id)) == 0 {
			return nil, fmt.Errorf("competition %q: a grouping must contain at least one league", id)
		}
	}
	if len(r.Active()) == 0 {
		return nil, fmt.Errorf("no competition is enabled: enable at least one league (and its parent groupings)")
	}
	if len(defaults) == 0 {
		return nil, fmt.Errorf("default competitions must not be empty")
	}
	resolved, err := r.Expand(defaults)
	if err != nil {
		return nil, fmt.Errorf("default competitions: %w", err)
	}
	r.defaults = resolved
	return r, nil
}

func cloneConferences(in []Conference) []Conference {
	if in == nil {
		return nil
	}
	out := make([]Conference, len(in))
	for i, c := range in {
		out[i] = Conference{ID: c.ID, Name: c.Name, ShortName: c.ShortName, Divisions: append([]Division(nil), c.Divisions...)}
	}
	return out
}

// leaves returns the league IDs at or below id, in definition order.
func (r *CompetitionRegistry) leaves(id string) []string {
	c := r.byID[id]
	if c.Kind == CompetitionLeague {
		return []string{id}
	}
	var out []string
	for _, child := range r.children[id] {
		out = append(out, r.leaves(child)...)
	}
	return out
}

// Get returns the competition with the given ID.
func (r *CompetitionRegistry) Get(id string) (Competition, bool) {
	if r == nil {
		return Competition{}, false
	}
	c, ok := r.byID[id]
	return c, ok
}

// All returns every node in definition order.
func (r *CompetitionRegistry) All() []Competition {
	if r == nil {
		return nil
	}
	out := make([]Competition, 0, len(r.order))
	for _, id := range r.order {
		out = append(out, r.byID[id])
	}
	return out
}

// Leagues returns every league (enabled or not) in definition order.
func (r *CompetitionRegistry) Leagues() []string {
	if r == nil {
		return nil
	}
	var out []string
	for _, id := range r.order {
		if r.byID[id].Kind == CompetitionLeague {
			out = append(out, id)
		}
	}
	return out
}

// IsActive reports whether id is a league that is enabled together with all
// its ancestor groupings.
func (r *CompetitionRegistry) IsActive(id string) bool {
	if r == nil {
		return false
	}
	c, ok := r.byID[id]
	if !ok || c.Kind != CompetitionLeague {
		return false
	}
	for ; ok; c, ok = r.byID[c.Parent] {
		if !c.Enabled {
			return false
		}
		if c.Parent == "" {
			return true
		}
	}
	return false
}

// Active returns the active leagues in definition order.
func (r *CompetitionRegistry) Active() []string {
	var out []string
	for _, id := range r.Leagues() {
		if r.IsActive(id) {
			out = append(out, id)
		}
	}
	return out
}

// AnyActive reports whether at least one of the leagues is active.
func (r *CompetitionRegistry) AnyActive(ids []string) bool {
	for _, id := range ids {
		if r.IsActive(id) {
			return true
		}
	}
	return false
}

// InSeason reports whether league id is in season at now (issue #310): a
// league without season_months is always in season, and an unknown ID is
// treated as in season (no off-season is ever assumed without data).
func (r *CompetitionRegistry) InSeason(id string, now time.Time) bool {
	if r == nil {
		return true
	}
	c, ok := r.byID[id]
	if !ok || len(c.SeasonMonths) == 0 {
		return true
	}
	month := int(now.Month())
	for _, m := range c.SeasonMonths {
		if m == month {
			return true
		}
	}
	return false
}

// OffSeason reports whether every one of the leagues is off-season at now.
// An empty list is never off-season.
func (r *CompetitionRegistry) OffSeason(ids []string, now time.Time) bool {
	if r == nil || len(ids) == 0 {
		return false
	}
	for _, id := range ids {
		if r.InSeason(id, now) {
			return false
		}
	}
	return true
}

// Defaults returns the leagues a source covers when it lists none.
func (r *CompetitionRegistry) Defaults() []string {
	if r == nil {
		return nil
	}
	return append([]string(nil), r.defaults...)
}

// Expand resolves competition IDs to league IDs: a league is kept, a
// grouping is replaced by all its leagues. The result is deduplicated and
// in registry definition order. An unknown ID is an error.
func (r *CompetitionRegistry) Expand(ids []string) ([]string, error) {
	if r == nil {
		return nil, fmt.Errorf("no competition registry is configured")
	}
	want := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if _, ok := r.byID[id]; !ok {
			return nil, fmt.Errorf("unknown competition %q (known: %s)", id, strings.Join(r.order, ", "))
		}
		for _, leaf := range r.leaves(id) {
			want[leaf] = true
		}
	}
	var out []string
	for _, id := range r.Leagues() {
		if want[id] {
			out = append(out, id)
		}
	}
	return out, nil
}

// CompetitionMembership is the competitions an article or a story concerns
// (issue #306). It keeps apart what was configured from what was found:
//
//	Hints       the competitions the source is configured for (its
//	            `leagues:`). A hint is a prior, never a classification.
//	Classified  the competitions the content shows evidence of, strongest
//	            first, as decided by the classifier.
//	Primary     the competition the item is mainly about.
//	Related     the other competitions it explicitly concerns.
//
// A story about several competitions is one story with one Primary and
// several Related competitions, never one copy per competition, so its
// canonical articles are never duplicated.
type CompetitionMembership struct {
	Hints      []string `json:"hints,omitempty"`
	Classified []string `json:"classified,omitempty"`
	Primary    string   `json:"primary,omitempty"`
	Related    []string `json:"related,omitempty"`
}

// IsZero reports whether the membership carries no competition at all.
func (m CompetitionMembership) IsZero() bool {
	return len(m.Hints) == 0 && len(m.Classified) == 0 && m.Primary == "" && len(m.Related) == 0
}

// Competitions returns Primary followed by Related: every competition the
// item concerns.
func (m CompetitionMembership) Competitions() []string {
	if m.Primary == "" {
		return append([]string(nil), m.Related...)
	}
	return append([]string{m.Primary}, m.Related...)
}

// Concerns reports whether the item concerns the competition id.
func (m CompetitionMembership) Concerns(id string) bool {
	for _, c := range m.Competitions() {
		if c == id {
			return true
		}
	}
	return false
}

// Equal reports whether two memberships are identical.
func (m CompetitionMembership) Equal(o CompetitionMembership) bool {
	return m.Primary == o.Primary &&
		stringsEqualOrdered(m.Hints, o.Hints) &&
		stringsEqualOrdered(m.Classified, o.Classified) &&
		stringsEqualOrdered(m.Related, o.Related)
}

func stringsEqualOrdered(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// ResolveMembership resolves an article's membership from its source hints
// and the classifier's findings (strongest first). Both must name leagues
// of the registry. The primary competition is the strongest classified one
// the source is configured for, else the strongest classified one; without
// any classification a source configured for exactly one league gives that
// league. Every other classified competition is related. The result is
// deterministic for identical input.
func ResolveMembership(r *CompetitionRegistry, hints, classified []string) (CompetitionMembership, error) {
	h, err := r.leagueList(hints, "hint")
	if err != nil {
		return CompetitionMembership{}, err
	}
	c, err := r.leagueList(classified, "classified")
	if err != nil {
		return CompetitionMembership{}, err
	}
	m := CompetitionMembership{Hints: h, Classified: c}
	hinted := map[string]bool{}
	for _, id := range h {
		hinted[id] = true
	}
	for _, id := range c {
		if hinted[id] {
			m.Primary = id
			break
		}
	}
	if m.Primary == "" && len(c) > 0 {
		m.Primary = c[0]
	}
	if m.Primary == "" && len(h) == 1 {
		m.Primary = h[0]
	}
	for _, id := range c {
		if id != m.Primary {
			m.Related = append(m.Related, id)
		}
	}
	sort.Strings(m.Related)
	return m, nil
}

// leagueList checks that ids are leagues of the registry and drops
// duplicates, keeping the first occurrence (order carries strength).
func (r *CompetitionRegistry) leagueList(ids []string, what string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if r == nil {
		return nil, fmt.Errorf("no competition registry is configured")
	}
	seen := map[string]bool{}
	var out []string
	for _, id := range ids {
		c, ok := r.byID[id]
		if !ok {
			return nil, fmt.Errorf("%s competition %q is unknown", what, id)
		}
		if c.Kind != CompetitionLeague {
			return nil, fmt.Errorf("%s competition %q is a grouping; only leagues can be assigned", what, id)
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

// MergeMemberships combines the memberships of a story's articles into the
// story's membership. Hints and classified competitions are unioned (in
// first-seen order); the primary competition is the one most articles name
// as primary (ties go to the competition named first); every other
// competition any article concerns is related. Each article is counted
// once, so a story spanning competitions stays a single story.
func MergeMemberships(ms []CompetitionMembership) CompetitionMembership {
	var out CompetitionMembership
	seenHint, seenClass := map[string]bool{}, map[string]bool{}
	votes := map[string]int{}
	var firstSeen []string
	concerned := map[string]bool{}
	for _, m := range ms {
		for _, id := range m.Hints {
			if !seenHint[id] {
				seenHint[id] = true
				out.Hints = append(out.Hints, id)
			}
		}
		for _, id := range m.Classified {
			if !seenClass[id] {
				seenClass[id] = true
				out.Classified = append(out.Classified, id)
			}
		}
		if m.Primary != "" {
			if votes[m.Primary] == 0 {
				firstSeen = append(firstSeen, m.Primary)
			}
			votes[m.Primary]++
		}
		for _, id := range m.Competitions() {
			concerned[id] = true
		}
	}
	for _, id := range firstSeen {
		if votes[id] > votes[out.Primary] {
			out.Primary = id
		}
	}
	for id := range concerned {
		if id != out.Primary {
			out.Related = append(out.Related, id)
		}
	}
	sort.Strings(out.Related)
	return out
}
