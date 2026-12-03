// Package rankeval checks homepage ranking against editorial fixtures
// (issue #30, HS-030). A fixture case is a closed set of already-clustered
// stories at a fixed time, with the editorial judgements the ranking must
// honour: which story ranks above which, which stories carry the rumor
// (unverified) label, how many independent origins wire copies collapse to,
// and how many teams the top of the homepage covers.
//
// Stories are built and ranked with the production pipeline: team
// attribution (conf/teams.yaml), domain.BuildSnapshot with the configured
// scorer (conf/scoring.yaml, conf/evidence.yaml, outlets from
// conf/sources.yaml), Scorer.Diversify and domain.RankStories. Nothing is
// read from a database or the network, so a case gives the same ranking on
// every run.
package rankeval

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Categories are the editorial situations a case can cover. Every category
// the issue names must be covered by the committed fixtures
// (TestCommittedFixtures_CoverEveryCategory).
var Categories = []string{
	"major_confirmed", // significant confirmed news from several outlets
	"rumor",           // speculation, unconfirmed reports and rebuttals
	"wire",            // repetitive wire/syndicated coverage and outlet floods
	"small_team",      // significant news about a team with little coverage
	"diversity",       // one team's stream of stories against the rest
	"sensational",     // clickbait or alarmist framing without substance
}

// Fixtures is the editorial fixture file.
type Fixtures struct {
	Description string `yaml:"description"`
	Cases       []Case `yaml:"cases"`
}

// Case is one ranking situation evaluated at Now.
type Case struct {
	Name        string   `yaml:"name"`
	Categories  []string `yaml:"categories"`
	Description string   `yaml:"description"`
	// Now is the evaluation time (RFC3339): freshness and momentum are
	// measured from it.
	Now     string  `yaml:"now"`
	Stories []Story `yaml:"stories"`
	Expect  Expect  `yaml:"expect"`
}

// Story is one already-clustered story: its articles are one story group.
type Story struct {
	ID       string    `yaml:"id"`
	Articles []Article `yaml:"articles"`
}

// Article is one report: metadata only (headline, short summary, byline),
// never an article body.
type Article struct {
	Source      string `yaml:"source"`
	Title       string `yaml:"title"`
	Summary     string `yaml:"summary"`
	URL         string `yaml:"url"`
	PublishedAt string `yaml:"published_at"`
	Author      string `yaml:"author"`
}

// Expect holds a case's editorial judgements. Every entry is one check.
type Expect struct {
	// Above lists [higher, lower] pairs: higher must rank above lower.
	Above [][2]string `yaml:"above"`
	// Evidence maps a story to its expected evidence state
	// (unverified is the rumor label).
	Evidence map[string]string `yaml:"evidence"`
	// Origins maps a story to its expected number of independent origins:
	// wire copies and one outlet's updates count once.
	Origins map[string]int `yaml:"origins"`
	// Top constrains the first N stories of the ranking.
	Top *TopExpect `yaml:"top"`
}

// TopExpect constrains the first N ranked stories.
type TopExpect struct {
	N int `yaml:"n"`
	// MaxPerTeam is the most top-N stories one subject team may have
	// (0: unchecked).
	MaxPerTeam int `yaml:"max_per_team"`
	// MinTeams is the fewest distinct subject teams the top N must cover
	// (0: unchecked).
	MinTeams int `yaml:"min_teams"`
	// Include lists stories that must be in the top N.
	Include []string `yaml:"include"`
}

// LoadFixtures reads and validates a fixture file. Unknown keys are errors,
// so a misspelt expectation never silently passes.
func LoadFixtures(path string) (Fixtures, error) {
	data, err := os.ReadFile(path) // #nosec G304: operator-provided fixture path
	if err != nil {
		return Fixtures{}, fmt.Errorf("read fixtures %q: %w", path, err)
	}
	var f Fixtures
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return Fixtures{}, fmt.Errorf("parse fixtures %q: %w", path, err)
	}
	if err := f.Validate(); err != nil {
		return Fixtures{}, fmt.Errorf("fixtures %q: %w", path, err)
	}
	return f, nil
}

// Validate checks that every case is evaluable and every expectation names
// a story of its case.
func (f Fixtures) Validate() error {
	if len(f.Cases) == 0 {
		return fmt.Errorf("no cases")
	}
	known := map[string]bool{}
	for _, c := range Categories {
		known[c] = true
	}
	names := map[string]bool{}
	for _, c := range f.Cases {
		if c.Name == "" {
			return fmt.Errorf("case without name")
		}
		if names[c.Name] {
			return fmt.Errorf("duplicate case %q", c.Name)
		}
		names[c.Name] = true
		if err := c.validate(known); err != nil {
			return fmt.Errorf("case %q: %w", c.Name, err)
		}
	}
	return nil
}

func (c Case) validate(knownCategories map[string]bool) error {
	if len(c.Categories) == 0 {
		return fmt.Errorf("no categories")
	}
	for _, cat := range c.Categories {
		if !knownCategories[cat] {
			return fmt.Errorf("unknown category %q (known: %s)", cat, strings.Join(Categories, ", "))
		}
	}
	if _, err := time.Parse(time.RFC3339, c.Now); err != nil {
		return fmt.Errorf("now %q is not RFC3339", c.Now)
	}
	if len(c.Stories) == 0 {
		return fmt.Errorf("no stories")
	}
	ids := map[string]bool{}
	for _, s := range c.Stories {
		if s.ID == "" {
			return fmt.Errorf("story without id")
		}
		if ids[s.ID] {
			return fmt.Errorf("duplicate story %q", s.ID)
		}
		ids[s.ID] = true
		if len(s.Articles) == 0 {
			return fmt.Errorf("story %q has no articles", s.ID)
		}
		for i, a := range s.Articles {
			if a.Source == "" || a.Title == "" || a.URL == "" {
				return fmt.Errorf("story %q article %d needs source, title and url", s.ID, i)
			}
			if _, err := time.Parse(time.RFC3339, a.PublishedAt); err != nil {
				return fmt.Errorf("story %q article %d: published_at %q is not RFC3339", s.ID, i, a.PublishedAt)
			}
		}
	}
	story := func(id string) error {
		if !ids[id] {
			return fmt.Errorf("expectation names unknown story %q", id)
		}
		return nil
	}
	e := c.Expect
	checks := len(e.Above) + len(e.Evidence) + len(e.Origins)
	for _, p := range e.Above {
		if err := story(p[0]); err != nil {
			return err
		}
		if err := story(p[1]); err != nil {
			return err
		}
		if p[0] == p[1] {
			return fmt.Errorf("above pair names %q twice", p[0])
		}
	}
	for id, state := range e.Evidence {
		if err := story(id); err != nil {
			return err
		}
		if _, ok := domain.ParseEvidenceLevel(state); !ok {
			return fmt.Errorf("story %q: unknown evidence state %q", id, state)
		}
	}
	for id, n := range e.Origins {
		if err := story(id); err != nil {
			return err
		}
		if n <= 0 {
			return fmt.Errorf("story %q: origins must be positive", id)
		}
	}
	if t := e.Top; t != nil {
		if t.N <= 0 || t.N > len(c.Stories) {
			return fmt.Errorf("top.n must be in [1, %d]", len(c.Stories))
		}
		if t.MaxPerTeam < 0 || t.MinTeams < 0 {
			return fmt.Errorf("top limits must not be negative")
		}
		for _, id := range t.Include {
			if err := story(id); err != nil {
				return err
			}
		}
		checks += len(t.Include)
		if t.MaxPerTeam > 0 {
			checks++
		}
		if t.MinTeams > 0 {
			checks++
		}
	}
	if checks == 0 {
		return fmt.Errorf("no expectations")
	}
	return nil
}

// NewScorer builds the scorer production ranks with from cfg: the ranking
// knobs and content types of its scoring file, the evidence ruleset and the
// outlet of every configured source.
func NewScorer(cfg config.Config) (*domain.Scorer, error) {
	evidence, err := cfg.EvidenceClassifier()
	if err != nil {
		return nil, fmt.Errorf("build evidence classifier: %w", err)
	}
	content, err := cfg.ContentClassifier()
	if err != nil {
		return nil, fmt.Errorf("build content type classifier: %w", err)
	}
	if err := cfg.Scoring.Validate(); err != nil {
		return nil, fmt.Errorf("scoring policy: %w", err)
	}
	return domain.NewScorer().WithPolicy(cfg.Scoring).WithEvidence(evidence).
		WithContent(content).WithOutlets(domain.NewOutletResolver(cfg.ToDomain())), nil
}

// StoryResult is one story's place in a case's ranking.
type StoryResult struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Rank  int    `json:"rank"`
	// Score is the homepage score after diversification; BaseScore is the
	// story's own score before it (equal when no repeat penalty applied).
	Score          float64  `json:"score"`
	BaseScore      float64  `json:"baseScore"`
	Evidence       string   `json:"evidence"`
	ContentType    string   `json:"contentType,omitempty"`
	Reports        int      `json:"reports"`
	Origins        int      `json:"origins"`
	Teams          []string `json:"teams,omitempty"`
	RankingReasons []string `json:"rankingReasons,omitempty"`
}

// Check is the outcome of one expectation.
type Check struct {
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
	Passed bool   `json:"passed"`
	// Got explains a failure.
	Got string `json:"got,omitempty"`
}

// CaseResult is a case's ranking and checks.
type CaseResult struct {
	Name       string        `json:"name"`
	Categories []string      `json:"categories"`
	Stories    []StoryResult `json:"stories"`
	Checks     []Check       `json:"checks"`
	Failed     int           `json:"failed"`
}

// Report is the outcome of evaluating every case with one scorer.
type Report struct {
	Cases  []CaseResult `json:"cases"`
	Checks int          `json:"checks"`
	Failed int          `json:"failed"`
}

// Evaluate ranks every case with scorer and checks its expectations.
// registry attributes teams from headlines and summaries as ingest does; it
// may be nil (no teams). An error means a case could not be built at all.
func Evaluate(scorer *domain.Scorer, registry *domain.TeamRegistry, f Fixtures) (Report, error) {
	var r Report
	for _, c := range f.Cases {
		res, err := evaluateCase(scorer, registry, c)
		if err != nil {
			return Report{}, fmt.Errorf("case %q: %w", c.Name, err)
		}
		r.Cases = append(r.Cases, res)
		r.Checks += len(res.Checks)
		r.Failed += res.Failed
	}
	return r, nil
}

func evaluateCase(scorer *domain.Scorer, registry *domain.TeamRegistry, c Case) (CaseResult, error) {
	now, _ := time.Parse(time.RFC3339, c.Now) // validated
	var stories []domain.Story
	groups := make([]domain.StoryGroup, 0, len(c.Stories))
	for _, s := range c.Stories {
		var g domain.StoryGroup
		for i, a := range s.Articles {
			art := article(registry, s.ID, i, a)
			if i == 0 {
				g = domain.NewStoryGroup(art)
			} else {
				g.AddArticle(art)
			}
			// No URL: the latest-articles list is not part of the ranking.
			stories = append(stories, domain.Story{ID: art.ID, Title: art.Title, Source: art.SourceID, PublishedAt: now})
		}
		g.ID = s.ID
		groups = append(groups, g)
	}
	snap, err := domain.BuildSnapshot(stories, groups, scorer, now, nil, registry, 0)
	if err != nil {
		return CaseResult{}, err
	}
	for _, st := range snap.Stories {
		if err := st.Validate(); err != nil {
			return CaseResult{}, fmt.Errorf("story %q is not publishable: %w", st.ID, err)
		}
	}
	diversified := scorer.WithTime(now).Diversify(snap.Stories)
	byID := map[string]domain.SnapshotStory{}
	for _, st := range diversified {
		byID[st.ID] = st
	}

	res := CaseResult{Name: c.Name, Categories: c.Categories}
	for _, e := range domain.RankStories(diversified) {
		st := byID[e.StoryID]
		base := st.ScoreBase
		if base == 0 {
			base = st.Score
		}
		res.Stories = append(res.Stories, StoryResult{
			ID: st.ID, Title: st.Title, Rank: e.Rank, Score: st.Score, BaseScore: base,
			Evidence: st.EvidenceLevel.String(), ContentType: st.ContentType,
			Reports: st.EvidenceReports, Origins: st.EvidenceOrigins,
			Teams: st.Teams, RankingReasons: st.RankingReasons,
		})
	}
	res.Checks = check(c.Expect, res.Stories)
	for _, ch := range res.Checks {
		if !ch.Passed {
			res.Failed++
		}
	}
	return res, nil
}

// article converts a fixture article into a domain article with the teams
// ingest would attribute to it (NFL context: fixtures are admitted news).
func article(registry *domain.TeamRegistry, storyID string, i int, a Article) domain.Article {
	published, _ := time.Parse(time.RFC3339, a.PublishedAt) // validated
	entry := domain.FeedEntry{
		Title: a.Title, Source: a.Source, PublishedAt: published,
		Summary: a.Summary, URL: a.URL, Author: a.Author,
	}
	var background, context []string
	if registry != nil {
		attr := registry.Attribute(domain.TeamAttributionInput{Title: a.Title, Summary: a.Summary, NFLContext: true})
		entry.Teams, background, context = attr.Teams, attr.Background, attr.Context
	}
	art := domain.NewArticle(entry, fmt.Sprintf("%s-%d", storyID, i), published.UTC().Format(time.RFC3339))
	art.BackgroundTeams = background
	art.ContextTeams = context
	return art
}

// check evaluates every expectation against the ranked stories. The order
// of checks is fixed (above, evidence, origins, top) and map entries are
// sorted, so reports are deterministic.
func check(e Expect, ranked []StoryResult) []Check {
	byID := map[string]StoryResult{}
	for _, s := range ranked {
		byID[s.ID] = s
	}
	var out []Check
	for _, p := range e.Above {
		hi, lo := byID[p[0]], byID[p[1]]
		out = append(out, Check{
			Kind:   "above",
			Detail: fmt.Sprintf("%s ranks above %s", p[0], p[1]),
			Passed: hi.Rank < lo.Rank,
			Got:    fmt.Sprintf("#%d (%.2f) vs #%d (%.2f)", hi.Rank, hi.Score, lo.Rank, lo.Score),
		})
	}
	for _, id := range sortedKeys(e.Evidence) {
		want, _ := domain.ParseEvidenceLevel(e.Evidence[id])
		got := byID[id].Evidence
		out = append(out, Check{
			Kind:   "evidence",
			Detail: fmt.Sprintf("%s is %s", id, want),
			Passed: got == want.String(),
			Got:    got,
		})
	}
	for _, id := range sortedKeys(e.Origins) {
		got := byID[id].Origins
		out = append(out, Check{
			Kind:   "origins",
			Detail: fmt.Sprintf("%s has %d independent origins", id, e.Origins[id]),
			Passed: got == e.Origins[id],
			Got:    fmt.Sprintf("%d origins, %d reports", got, byID[id].Reports),
		})
	}
	if t := e.Top; t != nil {
		top := ranked[:t.N]
		perTeam := map[string]int{}
		for _, s := range top {
			for _, tm := range s.Teams {
				perTeam[tm]++
			}
		}
		if t.MaxPerTeam > 0 {
			team, n := "", 0
			for _, tm := range sortedKeys(perTeam) {
				if perTeam[tm] > n {
					team, n = tm, perTeam[tm]
				}
			}
			out = append(out, Check{
				Kind:   "top_max_per_team",
				Detail: fmt.Sprintf("top %d has at most %d stories per team", t.N, t.MaxPerTeam),
				Passed: n <= t.MaxPerTeam,
				Got:    fmt.Sprintf("%s has %d", team, n),
			})
		}
		if t.MinTeams > 0 {
			out = append(out, Check{
				Kind:   "top_min_teams",
				Detail: fmt.Sprintf("top %d covers at least %d teams", t.N, t.MinTeams),
				Passed: len(perTeam) >= t.MinTeams,
				Got:    fmt.Sprintf("%d teams: %s", len(perTeam), strings.Join(sortedKeys(perTeam), ", ")),
			})
		}
		for _, id := range t.Include {
			r := byID[id].Rank
			out = append(out, Check{
				Kind:   "top_include",
				Detail: fmt.Sprintf("%s is in the top %d", id, t.N),
				Passed: r <= t.N,
				Got:    fmt.Sprintf("#%d", r),
			})
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// WriteText writes a human-readable report: a summary, then every case's
// ranking and checks (only the failing cases unless verbose).
func (r Report) WriteText(w io.Writer, verbose bool) error {
	p := func(format string, args ...any) {
		_, _ = fmt.Fprintf(w, format, args...)
	}
	p("Ranking evaluation: %d cases, %d checks, %d failed\n", len(r.Cases), r.Checks, r.Failed)
	for _, c := range r.Cases {
		if c.Failed == 0 && !verbose {
			continue
		}
		status := "ok"
		if c.Failed > 0 {
			status = fmt.Sprintf("%d FAILED", c.Failed)
		}
		p("\n%s [%s] %s\n", c.Name, strings.Join(c.Categories, ", "), status)
		for _, s := range c.Stories {
			p("  #%d %6.2f", s.Rank, s.Score)
			if s.BaseScore != s.Score {
				p(" (base %.2f)", s.BaseScore)
			}
			p("  %-24s %-12s origins=%d", s.ID, s.Evidence, s.Origins)
			if s.ContentType != "" {
				p(" content=%s", s.ContentType)
			}
			if len(s.Teams) > 0 {
				p(" teams=%s", strings.Join(s.Teams, ","))
			}
			p("\n")
		}
		for _, ch := range c.Checks {
			mark := "PASS"
			if !ch.Passed {
				mark = "FAIL"
			}
			p("  %s %s", mark, ch.Detail)
			if !ch.Passed || verbose {
				p(" (got %s)", ch.Got)
			}
			p("\n")
		}
	}
	return nil
}
