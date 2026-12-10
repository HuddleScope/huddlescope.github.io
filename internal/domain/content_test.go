package domain

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// testContentRules are synthetic rules for the classifier unit tests; the
// committed rules are tested in internal/config (TestRepoContentTypes).
func testContentRules() []ContentTypeRule {
	return []ContentTypeRule{
		{Name: "betting_promo", Multiplier: 0.2, TitlePhrases: []string{"promo code", "bonus bets"}, URLSegments: []string{"promos"}},
		{Name: "mailbag", Multiplier: 0.6, TitlePhrases: []string{"mailbag"}},
		{Name: "podcast_media", Multiplier: 0.5, TitlePhrases: []string{"podcast"}, URLSegments: []string{"podcasts"}},
		{Name: "roster_move", Multiplier: 1.1, TitlePhrases: []string{"released", "signs"}},
		{Name: "personnel", Multiplier: 1.15, TitlePhrases: []string{"hired"}},
	}
}

func mustContent(t *testing.T, rules []ContentTypeRule) *ContentClassifier {
	t.Helper()
	c, err := NewContentClassifier(rules)
	if err != nil {
		t.Fatalf("NewContentClassifier: %v", err)
	}
	return c
}

// TestNewContentClassifier_Invalid (#131): an invalid rule fails loading
// instead of silently ranking with an unintended policy.
func TestNewContentClassifier_Invalid(t *testing.T) {
	ok := ContentTypeRule{Name: "ok", Multiplier: 0.5, TitlePhrases: []string{"ok"}}
	for name, rules := range map[string][]ContentTypeRule{
		"bad name":         {{Name: "Bad-Name", Multiplier: 0.5, TitlePhrases: []string{"x"}}},
		"empty name":       {{Name: "", Multiplier: 0.5, TitlePhrases: []string{"x"}}},
		"duplicate name":   {ok, ok},
		"zero multiplier":  {{Name: "z", Multiplier: 0, TitlePhrases: []string{"x"}}},
		"huge boost":       {{Name: "z", Multiplier: MaxContentMultiplier + 0.01, TitlePhrases: []string{"x"}}},
		"no cues":          {{Name: "z", Multiplier: 0.5}},
		"empty phrase":     {{Name: "z", Multiplier: 0.5, TitlePhrases: []string{" - "}}},
		"shared phrase":    {ok, {Name: "other", Multiplier: 1.1, TitlePhrases: []string{"OK"}}},
		"shared segment":   {{Name: "a", Multiplier: 0.5, URLSegments: []string{"x"}}, {Name: "b", Multiplier: 0.5, URLSegments: []string{"x"}}},
		"segment w/ slash": {{Name: "z", Multiplier: 0.5, URLSegments: []string{"a/b"}}},
		"upper segment":    {{Name: "z", Multiplier: 0.5, URLSegments: []string{"Shop"}}},
	} {
		if _, err := NewContentClassifier(rules); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if c, err := NewContentClassifier(nil); c != nil || err != nil {
		t.Errorf("no rules = %v, %v; want a nil classifier", c, err)
	}
	if got := mustContent(t, testContentRules()).Types(); strings.Join(got, ",") != "betting_promo,mailbag,personnel,podcast_media,roster_move" {
		t.Errorf("Types() = %v; want sorted names", got)
	}
}

// TestClassifyArticle (#131): headline phrases match whole words, URL
// segments whole path segments, and a demotion wins over a boost.
func TestClassifyArticle(t *testing.T) {
	c := mustContent(t, testContentRules())
	for _, tc := range []struct {
		title, url string
		want       string
		cue        string
	}{
		{"Use FanDuel PROMO CODE for $200 in bonus bets", "", "betting_promo", "bonus bets"},
		{"Team promotes practice squad receiver", "", "", ""}, // "promo" is not a word of "promotes"
		{"Weekly show", "https://example.com/podcasts/episode-12", "podcast_media", "url:/podcasts/"},
		{"Weekly show", "https://example.com/news/podcasts-are-fun", "", ""}, // a slug is not a segment
		{"Veteran safety released", "", "roster_move", "released"},
		{"Mailbag: should the team have signs of life after the released veteran?", "", "mailbag", "mailbag"},
		{"Podcast mailbag", "", "podcast_media", "podcast"}, // strongest demotion
		{"Coordinator hired; veteran released", "", "personnel", "hired"},
		{"", "", "", ""},
		{"Plain news", "::not a url", "", ""},
	} {
		got := c.ClassifyArticle(Article{Title: tc.title, URL: tc.url})
		if got.Type != tc.want || got.Cue != tc.cue {
			t.Errorf("ClassifyArticle(%q, %q) = %+v; want %s (%q)", tc.title, tc.url, got, tc.want, tc.cue)
		}
	}
	// DisplayTitle is the fallback when the normalized title is empty.
	if got := c.ClassifyArticle(Article{DisplayTitle: "Mailbag"}); got.Type != "mailbag" {
		t.Errorf("DisplayTitle fallback = %+v", got)
	}
	var nilC *ContentClassifier
	if got := nilC.ClassifyArticle(Article{Title: "promo code"}); got.Type != "" {
		t.Errorf("nil classifier = %+v", got)
	}
}

// TestResolveGroup (#131): a story takes the type of its most newsworthy
// article, whatever the article order.
func TestResolveGroup(t *testing.T) {
	c := mustContent(t, testContentRules())
	promo := Article{ID: "p", Title: "Promo code for Sunday"}
	mail := Article{ID: "m", Title: "Mailbag"}
	news := Article{ID: "n", Title: "Quarterback leaves practice early"}
	move := Article{ID: "r", Title: "Veteran released"}
	for _, tc := range []struct {
		name string
		arts []Article
		want string
	}{
		{"all demoted", []Article{promo, mail}, "mailbag"},
		{"news rescues promo", []Article{promo, news}, ""},
		{"boost wins", []Article{promo, news, move}, "roster_move"},
		{"single promo", []Article{promo}, "betting_promo"},
		{"empty", nil, ""},
	} {
		for _, arts := range permutations(tc.arts) {
			if got := c.ResolveGroup(arts); got.Type != tc.want {
				t.Errorf("%s %v: ResolveGroup = %+v; want %q", tc.name, ids(arts), got, tc.want)
			}
		}
	}
}

// TestScorer_ContentType (#131): the multiplier scales the total, a boost
// never lifts a score past 100, and the notes explain the adjustment.
func TestScorer_ContentType(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	group := func(title string) StoryGroup {
		return StoryGroup{ID: title, FirstPublishedAt: now, Articles: []Article{{
			ID: title, SourceID: "outlet-a", Title: title, PublishedAt: now.Format(time.RFC3339),
		}}}
	}
	plain := NewScorer().WithTime(now)
	s := plain.WithContent(mustContent(t, testContentRules()))

	base := plain.Score(group("Promo code for Sunday")).TotalScore
	got := s.Score(group("Promo code for Sunday"))
	if want := base * 0.2; got.TotalScore != want {
		t.Errorf("promo score = %v; want %v", got.TotalScore, want)
	}
	if got.Content.Type != "betting_promo" || !hasNote(got.Notes, `content type betting_promo: score x0.20 (matched "promo code")`) {
		t.Errorf("promo breakdown = %+v %v", got.Content, got.Notes)
	}
	if got := s.Score(group("Ordinary news")); got.Content.Type != "" || got.TotalScore != plain.Score(group("Ordinary news")).TotalScore {
		t.Errorf("ordinary content changed: %+v", got)
	}

	// Saturate every component so the boost would exceed 100.
	p := DefaultScorePolicy()
	p.FreshnessWeight, p.SourceDiversityWeight, p.ImportanceWeight, p.MomentumWeight = 1, 0, 0, 0
	if got := s.WithPolicy(p).Score(group("Coordinator hired")).TotalScore; got != 100 {
		t.Errorf("boosted saturated score = %v; want 100", got)
	}
}

// TestContentRanking_LeadStory (#131): a widely syndicated promo, chat or
// mailbag post no longer takes the lead from breaking news, and the ranking
// is identical for every input order.
func TestContentRanking_LeadStory(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	story := func(id, title string, outlets int, age time.Duration) StoryGroup {
		g := StoryGroup{ID: id, Headline: title, FirstPublishedAt: now.Add(-age), LastPublishedAt: now.Add(-age)}
		for i := 0; i < outlets; i++ {
			g.Articles = append(g.Articles, Article{
				ID: fmt.Sprintf("%s-%d", id, i), SourceID: fmt.Sprintf("outlet-%d", i),
				Title: fmt.Sprintf("%s (%d)", title, i), URL: fmt.Sprintf("https://outlet-%d.example/%s", i, id),
				PublishedAt: now.Add(-age).Format(time.RFC3339),
			})
		}
		return g
	}
	groups := []StoryGroup{
		story("promo", "Use promo code for $200 in bonus bets", 4, 0),
		story("mailbag", "Mailbag: fans ask about the defense", 3, 0),
		story("podcast", "New podcast episode", 3, 0),
		story("news", "Starting quarterback released", 2, 2*time.Hour),
		story("feature", "Inside the rookie's rise", 2, 3*time.Hour),
	}

	plain := NewScorer().WithTime(now)
	if lead := plain.Rank(groups)[0].ID; lead != "promo" {
		t.Fatalf("fixture premise: without content types the promo leads, got %q", lead)
	}
	s := plain.WithContent(mustContent(t, testContentRules()))
	want := "news,feature,mailbag,podcast,promo"
	for _, perm := range permutations(groups) {
		if got := strings.Join(groupIDs(s.Rank(perm)), ","); got != want {
			t.Fatalf("Rank(%v) = %s; want %s", groupIDs(perm), got, want)
		}
	}
}

// TestSnapshotContentType (#131): the story's content type is exported and
// validated; ordinary stories carry no field, so their JSON is unchanged.
func TestSnapshotContentType(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	g := StoryGroup{ID: "g1", Headline: "Mailbag", DisplayHeadline: "Mailbag", FirstPublishedAt: now, LastPublishedAt: now,
		Articles: []Article{{ID: "a1", SourceID: "outlet-a", Title: "Mailbag", Summary: "Questions.", URL: "https://a.example/1", PublishedAt: now.Format(time.RFC3339)}}}
	plain := g
	plain.ID, plain.Headline, plain.DisplayHeadline = "g2", "Quarterback released", "Quarterback released"
	plain.Articles = []Article{{ID: "a2", SourceID: "outlet-a", Title: "Quarterback news", Summary: "News.", URL: "https://a.example/2", PublishedAt: now.Format(time.RFC3339)}}
	scorer := NewScorer().WithContent(mustContent(t, testContentRules()))
	ss, _, err := buildStories([]Story{{ID: "a1"}}, []StoryGroup{g, plain}, scorer, now, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ss[0].ContentType != "mailbag" || ss[1].ContentType != "" {
		t.Fatalf("content types = %q, %q", ss[0].ContentType, ss[1].ContentType)
	}
	b, _ := json.Marshal(ss[1])
	if strings.Contains(string(b), "contentType") {
		t.Errorf("ordinary story JSON carries contentType: %s", b)
	}
	if err := ss[0].Validate(); err != nil {
		t.Errorf("valid content type rejected: %v", err)
	}
	ss[0].ContentType = "Not Valid"
	if err := ss[0].Validate(); err == nil {
		t.Error("an invalid content type must fail validation")
	}
}

func hasNote(notes []string, want string) bool {
	for _, n := range notes {
		if n == want {
			return true
		}
	}
	return false
}

func groupIDs(gs []StoryGroup) []string {
	out := make([]string, len(gs))
	for i, g := range gs {
		out[i] = g.ID
	}
	return out
}

func ids(as []Article) []string {
	out := make([]string, len(as))
	for i, a := range as {
		out[i] = a.ID
	}
	return out
}

// permutations returns every ordering of xs (Heap's algorithm).
func permutations[T any](xs []T) [][]T {
	var out [][]T
	a := append([]T(nil), xs...)
	var gen func(int)
	gen = func(k int) {
		if k <= 1 {
			out = append(out, append([]T(nil), a...))
			return
		}
		for i := 0; i < k; i++ {
			gen(k - 1)
			if k%2 == 0 {
				a[i], a[k-1] = a[k-1], a[i]
			} else {
				a[0], a[k-1] = a[k-1], a[0]
			}
		}
	}
	gen(len(a))
	return out
}
