package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

func writeScoring(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "scoring.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestParseScoring (#28): conf/scoring.yaml overrides only the knobs it
// names; a missing or empty file keeps the defaults.
func TestParseScoring(t *testing.T) {
	c := Config{ScoringFile: writeScoring(t, `
weights: {freshness: 0.5, source_diversity: 0.3, importance: 0.1, momentum: 0.1}
freshness_half_life: 6h
max_reports_per_origin: 3
topic_repeat_penalty: 0.2
evidence_multipliers: {unverified: 0.7}
`)}
	if err := c.parseScoring(); err != nil {
		t.Fatalf("parseScoring: %v", err)
	}
	want := domain.DefaultScorePolicy()
	want.FreshnessWeight, want.ImportanceWeight = 0.5, 0.1
	want.FreshnessHalfLife = 6 * time.Hour
	want.MaxReportsPerOrigin = 3
	want.TopicRepeatPenalty = 0.2
	want.EvidenceMultiplierUnverified = 0.7
	if !reflect.DeepEqual(c.Scoring, want) {
		t.Errorf("Scoring = %+v\nwant %+v", c.Scoring, want)
	}

	for name, path := range map[string]string{
		"missing": filepath.Join(t.TempDir(), "missing.yaml"),
		"empty":   writeScoring(t, ""),
	} {
		c := Config{ScoringFile: path}
		if err := c.parseScoring(); err != nil {
			t.Errorf("%s file: %v", name, err)
		}
		if !reflect.DeepEqual(c.Scoring, domain.DefaultScorePolicy()) {
			t.Errorf("%s file: Scoring = %+v; want defaults", name, c.Scoring)
		}
	}
}

// TestParseScoring_Invalid (#28): a typo or an invalid value fails instead of
// ranking with an unintended policy.
func TestParseScoring_Invalid(t *testing.T) {
	for name, body := range map[string]string{
		"unknown key":       "topic_penalty: 0.2\n",
		"weights not 1":     "weights: {freshness: 0.9}\n",
		"bad duration":      "momentum_window: soon\n",
		"zero half-life":    "freshness_half_life: 0s\n",
		"penalty of 1":      "outlet_repeat_penalty: 1\n",
		"evidence bonus":    "evidence_multipliers: {confirmed: 1.5}\n",
		"negative per-orig": "max_reports_per_origin: -1\n",
		"league penalty 1":  "league_diversity: {repeat_penalty: 1}\n",
		"league zero cap":   "league_diversity: {repeat_cap: 0}\n",
		"league bad window": "league_diversity: {fresh_window: later}\n",
		"league unknown":    "league_diversity: {quota: 3}\n",
		"malformed":         "weights: [\n",
	} {
		c := Config{ScoringFile: writeScoring(t, body)}
		err := c.parseScoring()
		if err == nil {
			t.Errorf("%s: expected an error", name)
			continue
		}
		if !strings.Contains(err.Error(), "scoring file") {
			t.Errorf("%s: error %q does not name the scoring file", name, err)
		}
	}
	dir := t.TempDir()
	c := Config{ScoringFile: dir}
	if err := c.parseScoring(); err == nil {
		t.Error("an unreadable scoring path must be an error")
	}
}

// TestParseScoring_LeagueDiversity (#311): the league_diversity section
// overrides the global homepage's league balancing knobs, and a zero
// penalty disables it.
func TestParseScoring_LeagueDiversity(t *testing.T) {
	c := Config{ScoringFile: writeScoring(t, `
league_diversity:
  repeat_penalty: 0.2
  repeat_cap: 3
  fresh_window: 48h
`)}
	if err := c.parseScoring(); err != nil {
		t.Fatalf("parseScoring: %v", err)
	}
	if p := c.Scoring; p.LeagueRepeatPenalty != 0.2 || p.LeagueRepeatCap != 3 || p.LeagueFreshWindow != 48*time.Hour {
		t.Fatalf("league diversity = %v/%v/%v", p.LeagueRepeatPenalty, p.LeagueRepeatCap, p.LeagueFreshWindow)
	}
	c = Config{ScoringFile: writeScoring(t, "league_diversity: {repeat_penalty: 0}\n")}
	if err := c.parseScoring(); err != nil || c.Scoring.LeagueRepeatPenalty != 0 {
		t.Fatalf("disabled league diversity: %v (penalty %v)", err, c.Scoring.LeagueRepeatPenalty)
	}
}

// TestRepoScoringFile (#28): the committed conf/scoring.yaml is valid and
// documents exactly the built-in defaults, so the docs table stays true.
func TestRepoScoringFile(t *testing.T) {
	c := Config{ScoringFile: filepath.Join("..", "..", "conf", "scoring.yaml")}
	if err := c.parseScoring(); err != nil {
		t.Fatalf("conf/scoring.yaml: %v", err)
	}
	if !reflect.DeepEqual(c.Scoring, domain.DefaultScorePolicy()) {
		t.Errorf("conf/scoring.yaml = %+v\nwant the defaults %+v", c.Scoring, domain.DefaultScorePolicy())
	}
	if c.Trends != domain.DefaultTrendPolicy() {
		t.Errorf("conf/scoring.yaml trends = %+v\nwant the defaults %+v", c.Trends, domain.DefaultTrendPolicy())
	}
}

// TestLoadScoringFileEnv (#28): HSC_SCORING_FILE selects the file.
func TestLoadScoringFileEnv(t *testing.T) {
	path := writeScoring(t, "topic_repeat_penalty: 0.3\n")
	t.Setenv("HSC_SCORING_FILE", path)
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ScoringFile != path || cfg.Scoring.TopicRepeatPenalty != 0.3 {
		t.Errorf("ScoringFile = %q, TopicRepeatPenalty = %v", cfg.ScoringFile, cfg.Scoring.TopicRepeatPenalty)
	}
}

// TestParseScoring_ContentTypes (#131): the content_types section becomes
// ContentTypes (sorted by name); without it there are no rules and the
// classifier is nil.
func TestParseScoring_ContentTypes(t *testing.T) {
	c := Config{ScoringFile: writeScoring(t, `
content_types:
  roster_move: {multiplier: 1.1, title_phrases: [released]}
  betting_promo: {multiplier: 0.2, title_phrases: [promo code], url_segments: [promos]}
`)}
	if err := c.parseScoring(); err != nil {
		t.Fatalf("parseScoring: %v", err)
	}
	want := []domain.ContentTypeRule{
		{Name: "betting_promo", Multiplier: 0.2, TitlePhrases: []string{"promo code"}, URLSegments: []string{"promos"}},
		{Name: "roster_move", Multiplier: 1.1, TitlePhrases: []string{"released"}},
	}
	if !reflect.DeepEqual(c.ContentTypes, want) {
		t.Errorf("ContentTypes = %+v\nwant %+v", c.ContentTypes, want)
	}
	if cl, err := c.ContentClassifier(); err != nil || cl == nil {
		t.Errorf("ContentClassifier() = %v, %v", cl, err)
	}

	none := Config{ScoringFile: writeScoring(t, "topic_repeat_penalty: 0.2\n")}
	if err := none.parseScoring(); err != nil {
		t.Fatal(err)
	}
	if cl, err := none.ContentClassifier(); none.ContentTypes != nil || cl != nil || err != nil {
		t.Errorf("no section: ContentTypes = %v, classifier = %v, %v", none.ContentTypes, cl, err)
	}

	for name, body := range map[string]string{
		"no multiplier": "content_types: {chat: {title_phrases: [chat]}}\n",
		"no cues":       "content_types: {chat: {multiplier: 0.5}}\n",
		"shared cue":    "content_types: {a: {multiplier: 0.5, title_phrases: [chat]}, b: {multiplier: 0.4, title_phrases: [Chat]}}\n",
		"big boost":     "content_types: {a: {multiplier: 3, title_phrases: [x]}}\n",
		"unknown key":   "content_types: {a: {multiplier: 0.5, phrases: [x]}}\n",
		"bad name":      "content_types: {Bad Name: {multiplier: 0.5, title_phrases: [x]}}\n",
	} {
		c := Config{ScoringFile: writeScoring(t, body)}
		if err := c.parseScoring(); err == nil || !strings.Contains(err.Error(), "scoring file") {
			t.Errorf("%s: err = %v; want a scoring file error", name, err)
		}
	}
}

// repoContent loads the committed content types and teams.
func repoContent(t *testing.T) (*domain.ContentClassifier, []domain.Team) {
	t.Helper()
	c := Config{
		ScoringFile: filepath.Join("..", "..", "conf", "scoring.yaml"),
		TeamsFile:   filepath.Join("..", "..", "conf", "teams.yaml"),
	}
	if err := c.parseTeams(); err != nil {
		t.Fatal(err)
	}
	if err := c.parseScoring(); err != nil {
		t.Fatal(err)
	}
	cl, err := c.ContentClassifier()
	if err != nil || cl == nil {
		t.Fatalf("committed content types must load: %v, %v", cl, err)
	}
	return cl, c.ToDomainTeams()
}

// TestRepoContentTypes (#131): the committed rules classify the formats
// found in the production audit (generic headlines in their shape), leave
// ordinary football news alone, and never demote news for a word inside
// another word.
func TestRepoContentTypes(t *testing.T) {
	cl, _ := repoContent(t)
	for _, tc := range []struct{ title, url, want string }{
		// Demoted formats seen in the audit.
		{"Best sportsbook promo code: claim $55 bonus for Sunday Night Football", "", "betting_promo"},
		{"Use the promo code to get $200 in bonus bets for Monday Night Football", "", "betting_promo"},
		{"Week 12 NFL betting promos: get bonuses from betting apps", "", "betting_promo"},
		{"Holiday gift guide for every fan", "", "shop_promo"},
		{"Team store holiday sale", "https://team.example/shop/holiday-sale", "shop_promo"},
		{"Week 11 early games open thread", "", "chat_thread"},
		{"Home team vs. visitors live discussion, chat", "", "chat_thread"},
		{"Mailbag: can the defense play a complete game?", "", "mailbag"},
		{"Asked and Answered: Dec. 3", "", "mailbag"},
		{"Episode 112: the bye week", "https://team.example/podcasts/112", "podcast_media"},
		{"✈️ Travel photos: team flies to the road game", "", "podcast_media"},
		{"How to watch Sunday's game: TV, radio, streaming", "", "viewing_guide"},
		{"Your Week 13 announcing schedule", "", "viewing_guide"},
		{"How well do you know the rivalry's history?", "", "trivia_history"},
		{"The 'first-overall draft picks' quiz", "", "trivia_history"},
		{"Week 12 NFL odds, lines, totals and best bets", "", "betting_odds"},
		{"5 things to know ahead of Week 13", "", "routine_digest"},
		{"Quick hits | storylines for Monday night", "", "routine_digest"},
		{"Team releases depth chart ahead of Week 12", "", "routine_digest"},
		{"Wednesday injury report: four players held out", "", "injury_report"},
		// A demotion wins over a boost in the same headline.
		{"Falcons injury report: 5 players ruled out", "", "injury_report"},
		{"Mailbag: was the veteran released too soon?", "", "mailbag"},
		// Breaking football news is preferred.
		{"Veteran quarterback released after being benched", "", "roster_move"},
		{"Team signs veteran safety to the active roster", "", "roster_move"},
		{"Receiver suffers torn ACL, out for the season", "", "injury_news"},
		{"Running back suspended one game for conduct detrimental", "", "personnel"},
		{"Team and running back part ways after suspension", "", "personnel"},
		// Ordinary news and analysis keep their score.
		{"Team promotes practice squad receiver to the active roster", "", ""},
		{"Coach won't be fired, says owner", "", ""},
		{"Can the defense make a Super Bowl run?", "", ""},
		{"Playoff odds still high despite the loss", "", ""},
		{"MVP primer: the top candidates after 12 weeks", "", ""},
	} {
		if got := cl.ClassifyArticle(domain.Article{Title: tc.title, URL: tc.url}); got.Type != tc.want {
			t.Errorf("%q: content type %q (cue %q); want %q", tc.title, got.Type, got.Cue, tc.want)
		}
	}
}

// TestRepoContentTypes_TeamNeutral (#131): no rule names a team, and every
// team's headlines get the same content type and multiplier, whichever
// source publishes them.
func TestRepoContentTypes_TeamNeutral(t *testing.T) {
	cl, teams := repoContent(t)
	if len(teams) < 32 {
		t.Fatalf("expected the full team list, got %d", len(teams))
	}
	c := Config{ScoringFile: filepath.Join("..", "..", "conf", "scoring.yaml")}
	if err := c.parseScoring(); err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, tm := range teams {
		for _, n := range append([]string{tm.Name, tm.ShortName, tm.Abbreviation}, tm.Aliases...) {
			if k := domain.NormalizeRelevanceText(n); k != "" {
				names[k] = tm.Slug
			}
		}
	}
	for _, r := range c.ContentTypes {
		for _, p := range r.TitlePhrases {
			for _, w := range append([]string{domain.NormalizeRelevanceText(p)}, strings.Fields(domain.NormalizeRelevanceText(p))...) {
				if slug, ok := names[w]; ok {
					t.Errorf("content type %s cue %q names team %s", r.Name, p, slug)
				}
			}
		}
	}

	templates := []string{
		"%s mailbag: questions about the defense",
		"Use the promo code for %s game bonus bets",
		"%s release veteran; safety released after review",
		"%s injury report: two ruled out",
		"%s coordinator hired",
		"Inside the %s locker room",
	}
	for _, tpl := range templates {
		var first domain.ContentMatch
		for i, tm := range teams {
			src := "team-official-" + tm.Slug
			if i%2 == 1 {
				src = "national-outlet"
			}
			got := cl.ClassifyArticle(domain.Article{SourceID: src, Title: fmt.Sprintf(tpl, tm.ShortName)})
			if i == 0 {
				first = got
				continue
			}
			if got.Type != first.Type || got.Multiplier != first.Multiplier {
				t.Errorf("%q for %s = %+v; %s got %+v", tpl, tm.Slug, got, teams[0].Slug, first)
			}
		}
	}
}

// TestParseScoring_Trends (#29): the trends section overrides only the knobs
// it names; without it the defaults apply; invalid values are errors.
func TestParseScoring_Trends(t *testing.T) {
	c := Config{ScoringFile: writeScoring(t, `
trends:
  bucket_interval: 30m
  min_observations: 4
  rank_threshold: 2
`)}
	if err := c.parseScoring(); err != nil {
		t.Fatalf("parseScoring: %v", err)
	}
	want := domain.DefaultTrendPolicy()
	want.BucketInterval = 30 * time.Minute
	want.MinObservations = 4
	want.RankThreshold = 2
	if c.Trends != want {
		t.Errorf("Trends = %+v\nwant %+v", c.Trends, want)
	}

	c = Config{ScoringFile: writeScoring(t, "momentum_cap: 5\n")}
	if err := c.parseScoring(); err != nil || c.Trends != domain.DefaultTrendPolicy() {
		t.Errorf("without trends: %v, %+v; want defaults", err, c.Trends)
	}

	for name, body := range map[string]string{
		"bad duration": "trends: {lookback: soon}\n",
		"negative":     "trends: {retention: -1h}\n",
		"invalid":      "trends: {min_observations: 0}\n",
		"inconsistent": "trends: {lookback: 2h, min_observations: 3}\n",
		"unknown key":  "trends: {window: 2h}\n",
	} {
		c := Config{ScoringFile: writeScoring(t, body)}
		if err := c.parseScoring(); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

// TestWithScoringFile (#30): a candidate scoring file replaces the ranking
// knobs of a copy; the original config is untouched, and a missing or
// invalid candidate is an error instead of silently ranking with defaults.
func TestWithScoringFile(t *testing.T) {
	base := Config{ScoringFile: writeScoring(t, "topic_repeat_penalty: 0.2\n")}
	if err := base.parseScoring(); err != nil {
		t.Fatal(err)
	}
	candidate := writeScoring(t, "topic_repeat_penalty: 0.05\ncontent_types:\n  mailbag: {multiplier: 0.5, title_phrases: [mailbag]}\n")
	got, err := base.WithScoringFile(candidate)
	if err != nil {
		t.Fatalf("WithScoringFile: %v", err)
	}
	if got.Scoring.TopicRepeatPenalty != 0.05 || got.ScoringFile != candidate || len(got.ContentTypes) != 1 {
		t.Errorf("candidate config = %+v", got.Scoring)
	}
	if base.Scoring.TopicRepeatPenalty != 0.2 || base.ScoringFile == candidate || base.ContentTypes != nil {
		t.Errorf("original config mutated: %+v", base.Scoring)
	}

	if _, err := base.WithScoringFile(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Error("missing candidate accepted")
	}
	if _, err := base.WithScoringFile(writeScoring(t, "weights: {freshness: 2}\n")); err == nil {
		t.Error("invalid candidate accepted")
	}
}
