package domain

import (
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// Tests for the clustering tuning measured in issue #268 (NEWS-07).

func TestTitleTokenizer(t *testing.T) {
	tok := NewTitleTokenizer([]string{"the", "NFL", "for"}, false)
	got := tok.Tokenize("The Rams' Puka Nacua’s surgery: NFL suspends WR for 2 games")
	want := []string{"rams", "puka", "nacuas", "surgery", "suspends", "wr", "2", "games"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Tokenize = %v; want %v", got, want)
	}
	if got := tok.Tokenize(""); len(got) != 0 {
		t.Errorf("empty text: %v", got)
	}

	stem := NewTitleTokenizer(nil, true)
	a := stem.Tokenize("Broncos suspend RB J.K. Dobbins; Rams' injuries")
	b := stem.Tokenize("Bronco suspended rb J.K. dobbins, ram injury")
	if JaccardSimilarity(a, b) < 0.8 {
		t.Errorf("stemmed tokens should match: %v vs %v", a, b)
	}
}

func TestLightStem(t *testing.T) {
	for in, want := range map[string]string{
		"injuries":   "injury",
		"passes":     "pass",
		"chiefs":     "chief",
		"suspended":  "suspend",
		"suspends":   "suspend",
		"suspending": "suspend",
		"release":    "releas",
		"releases":   "releas",
		"released":   "releas",
		"status":     "status",
		"class":      "class",
		"analysis":   "analysis",
		"rams":       "ram",
		"49ers":      "49er",
		"qb":         "qb",
		"was":        "was",
	} {
		if got := lightStem(in); got != want {
			t.Errorf("lightStem(%q) = %q; want %q", in, got, want)
		}
	}
}

func TestBigramJaccard(t *testing.T) {
	a := []string{"steelers", "release", "aaron", "rodgers"}
	b := []string{"aaron", "rodgers", "release", "steelers"}
	if got := JaccardSimilarity(a, b); got != 1 {
		t.Fatalf("unigram Jaccard = %v; want 1", got)
	}
	// Same words, different order: only "aaron rodgers" is a shared bigram.
	if got := bigramJaccard(a, b); got != 0.2 {
		t.Errorf("bigramJaccard = %v; want 0.2", got)
	}
	if got := bigramJaccard([]string{"one"}, a); got != 0 {
		t.Errorf("single token has no bigrams: %v", got)
	}
}

func tuningArticle(id, source, title string, at time.Time, teams []string, people ...string) Article {
	a := NewArticle(FeedEntry{Title: title, Source: source, PublishedAt: at, URL: "https://" + source + ".example/" + id, Teams: teams}, id, at.Format(time.RFC3339))
	for _, p := range people {
		a.People = append(a.People, EntityRef{Slug: p, Name: p})
	}
	return a
}

func TestClusterer_BigramWeightSeparatesReorderedTitles(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	head := tuningArticle("a", "s1", "Chiefs vs. Bills odds: picks for Week 12", at, nil)
	other := tuningArticle("b", "s2", "Bills odds vs. Chiefs: Week 12 picks", at.Add(time.Hour), nil)

	plain := NewClusterer()
	if !plain.ExplainJoin(other, head).Joined {
		t.Fatal("unigram-only clusterer should join the reordered title")
	}
	withBigrams := NewClusterer()
	withBigrams.BigramWeight = 0.5
	if ex := withBigrams.ExplainJoin(other, head); ex.Joined {
		t.Errorf("bigram weight should reject the reordered title: %+v", ex)
	}
}

func TestClusterer_PersonBoost(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	head := tuningArticle("a", "s1", "Steelers bench Aaron Rodgers for Mason Rudolph", at, []string{"pittsburgh-steelers"}, "aaron-rodgers", "mason-rudolph")
	other := tuningArticle("b", "s2", "Pittsburgh benching Aaron Rodgers", at.Add(time.Hour), []string{"pittsburgh-steelers"}, "aaron-rodgers")

	c := NewClusterer()
	c.SimilarityThreshold = 0.35
	if ex := c.ExplainJoin(other, head); ex.Joined || ex.SharedPerson {
		t.Fatalf("without the boost the pair should not join: %+v", ex)
	}
	c.PersonBoost = 0.3
	ex := c.ExplainJoin(other, head)
	if !ex.Joined || !ex.SharedPerson {
		t.Errorf("shared person should lift the pair over the threshold: %+v", ex)
	}

	// Disjoint teams stay a hard negative even with a shared person.
	rival := tuningArticle("c", "s3", "Pittsburgh benching Aaron Rodgers", at.Add(time.Hour), []string{"green-bay-packers"}, "aaron-rodgers")
	if ex := c.ExplainJoin(rival, head); ex.Joined || ex.Blocked != BlockedEntityGate {
		t.Errorf("disjoint teams must block the join: %+v", ex)
	}
}

func TestClusterer_TimeDecay(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	head := tuningArticle("a", "s1", "Commanders hosting WR Brandon Aiyuk for visit", at, nil)
	soon := tuningArticle("b", "s2", "Commanders hosting Brandon Aiyuk for a visit", at.Add(2*time.Hour), nil)
	late := tuningArticle("c", "s3", "Commanders hosting Brandon Aiyuk for a visit", at.Add(40*time.Hour), nil)

	c := NewClusterer()
	c.TimeDecayHalfLife = 24 * time.Hour
	if ex := c.ExplainJoin(soon, head); !ex.Joined || ex.TimeDecay >= 1 {
		t.Errorf("a close article should still join: %+v", ex)
	}
	ex := c.ExplainJoin(late, head)
	if ex.Joined || ex.Blocked != BlockedBelowThreshold {
		t.Errorf("a late article should decay below the threshold: %+v", ex)
	}
	if c.timeDecay(24*time.Hour) != 0.5 || c.timeDecay(0) != 1 {
		t.Errorf("decay: 24h=%v 0=%v", c.timeDecay(24*time.Hour), c.timeDecay(0))
	}
	if ex := c.ExplainJoin(tuningArticle("d", "s4", "x", at.Add(72*time.Hour), nil), head); ex.Blocked != BlockedWindow {
		t.Errorf("outside the window: %+v", ex)
	}
}

// TestExplainJoin_AgreesWithCluster: for a two-article input, the pair is
// clustered together exactly when ExplainJoin says the newer one joins.
func TestExplainJoin_AgreesWithCluster(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	titles := []string{
		"Broncos suspend RB J.K. Dobbins one game",
		"Sean Payton suspends J.K. Dobbins for Week 12",
		"Broncos suspend RB J.K. Dobbins for Week 12",
		"Chiefs-Bills Week 12 injury report",
		"Bills injury report vs. Chiefs, Week 12",
	}
	teams := [][]string{nil, {"denver-broncos"}, {"denver-broncos", "kansas-city-chiefs"}}
	tuned := NewClusterer()
	tuned.SimilarityThreshold = 0.35
	tuned.Tokenizer = NewTitleTokenizer([]string{"for", "vs", "week"}, true)
	tuned.BigramWeight, tuned.PersonBoost, tuned.TimeDecayHalfLife = 0.3, 0.3, 24*time.Hour
	for _, c := range []*Clusterer{NewClusterer(), tuned} {
		for i, ta := range titles {
			for j, tb := range titles {
				for _, te := range teams {
					head := tuningArticle("a", "s1", ta, at, te, "jk-dobbins")
					other := tuningArticle("b", "s2", tb, at.Add(time.Duration(i+j)*time.Hour), teams[(i+j)%len(teams)])
					joined := c.ExplainJoin(other, head).Joined
					together := len(c.Cluster([]Article{head, other})) == 1
					if joined != together {
						t.Errorf("%q / %q: ExplainJoin=%v Cluster together=%v", ta, tb, joined, together)
					}
				}
			}
		}
	}
}

// TestCluster_OrderInvariant (#268): syndicated copies often share a
// timestamp; the partition and the group IDs must not depend on input order.
func TestCluster_OrderInvariant(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	var articles []Article
	for i, title := range []string{
		"Steelers release Aaron Rodgers",
		"Steelers releasing QB Aaron Rodgers",
		"Report: Steelers expected to release Aaron Rodgers",
		"Steelers bench Aaron Rodgers for Mason Rudolph",
		"Steelers bench Aaron Rodgers, start Mason Rudolph",
		"Colts sign QB Shane Buechele",
	} {
		articles = append(articles, tuningArticle(string(rune('a'+i)), "s", title, at.Add(time.Duration(i/2)*time.Hour), nil))
	}
	signature := func(groups []StoryGroup) string {
		var parts []string
		for _, g := range groups {
			var ids []string
			for _, a := range g.Articles {
				ids = append(ids, a.ID)
			}
			parts = append(parts, g.ID+"="+strings.Join(ids, ","))
		}
		sort.Strings(parts)
		return strings.Join(parts, " ")
	}
	c := NewClusterer()
	want := signature(c.Cluster(articles))
	r := rand.New(rand.NewSource(268))
	for n := 0; n < 50; n++ {
		shuffled := append([]Article(nil), articles...)
		r.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		if got := signature(c.Cluster(shuffled)); got != want {
			t.Fatalf("partition depends on input order:\n got %s\nwant %s", got, want)
		}
	}
}
