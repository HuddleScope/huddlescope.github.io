package domain

import (
	"fmt"
	"math"
	"reflect"
	"sort"
	"testing"
	"time"
)

var divNow = time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC)

func divStory(id string, score float64, teams []string, sources ...string) SnapshotStory {
	pubs := make([]PublisherRef, 0, len(sources))
	for _, s := range sources {
		pubs = append(pubs, PublisherRef{ID: s, Name: s, URL: "https://" + s + ".example/" + id})
	}
	return SnapshotStory{
		ID:               id,
		Title:            "Story " + id,
		Summary:          "Summary " + id,
		FirstPublishedAt: divNow.Format(time.RFC3339),
		Score:            score,
		Teams:            teams,
		Publishers:       pubs,
	}
}

// homepageOrder sorts like the Hugo homepage: score desc (ties by ID so the
// test is deterministic).
func homepageOrder(stories []SnapshotStory) []string {
	s := make([]SnapshotStory, len(stories))
	copy(s, stories)
	sort.SliceStable(s, func(i, j int) bool {
		if s[i].Score != s[j].Score {
			return s[i].Score > s[j].Score
		}
		return s[i].ID < s[j].ID
	})
	ids := make([]string, len(s))
	for i, st := range s {
		ids[i] = st.ID
	}
	return ids
}

func byID(stories []SnapshotStory) map[string]SnapshotStory {
	m := map[string]SnapshotStory{}
	for _, s := range stories {
		m[s.ID] = s
	}
	return m
}

// TestDiversify_TopicRepeat (#28): one team's stream of stories does not take
// every top slot; another team's story is lifted above the team's repeats.
func TestDiversify_TopicRepeat(t *testing.T) {
	s := NewScorer()
	in := []SnapshotStory{
		divStory("k1", 80, []string{"chiefs"}, "a"),
		divStory("k2", 78, []string{"chiefs"}, "b"),
		divStory("k3", 76, []string{"chiefs"}, "c"),
		divStory("b1", 70, []string{"bills"}, "d"),
	}
	before := homepageOrder(in)
	if want := []string{"k1", "k2", "k3", "b1"}; !reflect.DeepEqual(before, want) {
		t.Fatalf("base order = %v; want %v", before, want)
	}
	out := s.Diversify(in)
	if got, want := homepageOrder(out), []string{"k1", "b1", "k2", "k3"}; !reflect.DeepEqual(got, want) {
		t.Errorf("diversified order = %v; want %v", got, want)
	}
	m := byID(out)
	if m["k1"].Score != 80 || m["k1"].ScoreBase != 0 || m["k1"].RankingReasons != nil {
		t.Errorf("the leading story must be unadjusted: %+v", m["k1"])
	}
	if m["b1"].Score != 70 || m["b1"].RankingReasons != nil {
		t.Errorf("another team's story must be unadjusted: %+v", m["b1"])
	}
	if got := m["k2"].Score; math.Abs(got-78*0.85) > 1e-9 {
		t.Errorf("k2 score = %v; want 78 × 0.85", got)
	}
	if got := m["k3"].Score; math.Abs(got-76*0.85*0.85) > 1e-9 {
		t.Errorf("k3 score = %v; want 76 × 0.85²", got)
	}
	if m["k3"].ScoreBase != 76 || !reflect.DeepEqual(m["k3"].RankingReasons, []string{"topic_repeat:chiefs:2"}) {
		t.Errorf("k3 explanation = base %v reasons %v", m["k3"].ScoreBase, m["k3"].RankingReasons)
	}
	// Input order and values are preserved.
	for i := range in {
		if out[i].ID != in[i].ID {
			t.Fatalf("output order changed at %d", i)
		}
	}
	if in[1].Score != 78 || in[1].RankingReasons != nil {
		t.Error("Diversify must not mutate its input")
	}
}

// TestDiversify_OutletFlooding (#28): one outlet's single-source stories are
// spread out; a story several outlets corroborate is never an outlet repeat.
func TestDiversify_OutletFlooding(t *testing.T) {
	s := NewScorer()
	in := []SnapshotStory{
		divStory("o1", 60, nil, "team-site"),
		divStory("o2", 59, nil, "team-site"),
		divStory("o3", 58, nil, "team-site"),
		divStory("x1", 55, nil, "espn"),
		divStory("m1", 57, nil, "team-site", "espn"),
	}
	out := byID(s.Diversify(in))
	if out["o2"].Score != 59*0.9 || !reflect.DeepEqual(out["o2"].RankingReasons, []string{"outlet_repeat:team-site:1"}) {
		t.Errorf("o2 = %v %v; want one outlet repeat", out["o2"].Score, out["o2"].RankingReasons)
	}
	if out["m1"].RankingReasons != nil || out["m1"].Score != 57 {
		t.Errorf("a multi-outlet story must not be an outlet repeat: %+v", out["m1"])
	}
	if out["x1"].RankingReasons != nil {
		t.Errorf("another outlet's story must not be adjusted: %+v", out["x1"])
	}
	if got := homepageOrder(s.Diversify(in)); got[1] != "m1" {
		t.Errorf("order = %v; the corroborated story should follow the lead", got)
	}
}

// TestDiversify_OutletResolver (#28): two feeds of one outlet are one outlet.
func TestDiversify_OutletResolver(t *testing.T) {
	s := NewScorer().WithOutlets(NewOutletResolver([]FeedSource{
		{ID: "espn-nfl", Publication: "ESPN"},
		{ID: "espn-chiefs", Publication: "ESPN"},
	}))
	out := byID(s.Diversify([]SnapshotStory{
		divStory("e1", 50, nil, "espn-nfl"),
		divStory("e2", 40, nil, "espn-chiefs"),
		divStory("e3", 30, nil, "espn-nfl", "espn-chiefs"),
	}))
	if !reflect.DeepEqual(out["e2"].RankingReasons, []string{"outlet_repeat:espn:1"}) {
		t.Errorf("e2 reasons = %v; want outlet_repeat:espn:1", out["e2"].RankingReasons)
	}
	if !reflect.DeepEqual(out["e3"].RankingReasons, []string{"outlet_repeat:espn:2"}) {
		t.Errorf("e3 reasons = %v; both feeds of one outlet are a single outlet", out["e3"].RankingReasons)
	}
}

// TestDiversify_Combined (#28): a topic and an outlet repeat both apply.
func TestDiversify_Combined(t *testing.T) {
	out := byID(NewScorer().Diversify([]SnapshotStory{
		divStory("a", 90, []string{"jets"}, "site"),
		divStory("b", 80, []string{"jets", "bills"}, "site"),
	}))
	if got, want := out["b"].Score, 80*0.85*0.9; math.Abs(got-want) > 1e-9 {
		t.Errorf("b score = %v; want %v", got, want)
	}
	if want := []string{"topic_repeat:jets:1", "outlet_repeat:site:1"}; !reflect.DeepEqual(out["b"].RankingReasons, want) {
		t.Errorf("b reasons = %v; want %v", out["b"].RankingReasons, want)
	}
	if err := out["b"].Validate(); err != nil {
		t.Errorf("an adjusted story must validate: %v", err)
	}
}

// TestDiversify_Disabled (#28): zero penalties (or a nil scorer) leave the
// scores untouched.
func TestDiversify_Disabled(t *testing.T) {
	p := DefaultScorePolicy()
	p.TopicRepeatPenalty, p.OutletRepeatPenalty = 0, 0
	in := []SnapshotStory{
		divStory("a", 90, []string{"jets"}, "site"),
		divStory("b", 80, []string{"jets"}, "site"),
	}
	if out := NewScorer().WithPolicy(p).Diversify(in); !reflect.DeepEqual(out, in) {
		t.Errorf("disabled diversity changed stories: %+v", out)
	}
	var nilScorer *Scorer
	if out := nilScorer.Diversify(in); !reflect.DeepEqual(out, in) {
		t.Errorf("a nil scorer changed stories: %+v", out)
	}
	p.TopicRepeatPenalty = 0
	p.OutletRepeatPenalty = 0.5
	out := byID(NewScorer().WithPolicy(p).Diversify(in))
	if !reflect.DeepEqual(out["b"].RankingReasons, []string{"outlet_repeat:site:1"}) {
		t.Errorf("a disabled topic penalty must not be reported: %v", out["b"].RankingReasons)
	}
	if empty := NewScorer().Diversify(nil); len(empty) != 0 {
		t.Errorf("Diversify(nil) = %v", empty)
	}
}

// TestDiversify_Deterministic (#28): the scores depend only on the set of
// stories, never on their input order, and repeating the call is a no-op on
// the input.
func TestDiversify_Deterministic(t *testing.T) {
	s := NewScorer()
	base := []SnapshotStory{
		divStory("a", 70, []string{"chiefs"}, "x"),
		divStory("b", 70, []string{"chiefs"}, "y"),
		divStory("c", 65, []string{"chiefs", "bills"}, "x"),
		divStory("d", 60, []string{"bills"}, "x"),
		divStory("e", 60, nil, "z"),
	}
	base[1].FirstPublishedAt = divNow.Add(-time.Hour).Format(time.RFC3339)
	want := byID(s.Diversify(base))
	perm := make([]SnapshotStory, len(base))
	var permute func(k int)
	n := 0
	permute = func(k int) {
		if k == len(base) {
			n++
			got := byID(s.Diversify(perm))
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("permutation %d changed the result:\n got %+v\nwant %+v", n, got, want)
			}
			return
		}
		for i := k; i < len(base); i++ {
			perm[k], perm[i] = perm[i], perm[k]
			permute(k + 1)
			perm[k], perm[i] = perm[i], perm[k]
		}
	}
	copy(perm, base)
	permute(0)
	if n != 120 {
		t.Fatalf("ran %d permutations; want 120", n)
	}
	// The tie between a and b goes to the newer one (a).
	if want["a"].RankingReasons != nil || want["b"].RankingReasons == nil {
		t.Errorf("tie-break must favour the newer story: a=%v b=%v", want["a"].RankingReasons, want["b"].RankingReasons)
	}
}

// TestDiversify_Monotonic (#28): the greedy order never puts a lower
// adjusted score ahead of a higher one, on a larger set.
func TestDiversify_Monotonic(t *testing.T) {
	teams := []string{"chiefs", "bills", "jets", "eagles"}
	var in []SnapshotStory
	for i := 0; i < 60; i++ {
		in = append(in, divStory(fmt.Sprintf("s%02d", i), float64(100-i), []string{teams[i%len(teams)]}, fmt.Sprintf("o%d", i%3)))
	}
	out := NewScorer().Diversify(in)
	for _, st := range out {
		if st.ScoreBase != 0 && st.Score > st.ScoreBase {
			t.Fatalf("%s score %v above its base %v", st.ID, st.Score, st.ScoreBase)
		}
		if err := st.Validate(); err != nil {
			t.Fatalf("%s: %v", st.ID, err)
		}
	}
	top := homepageOrder(out)[:4]
	seen := map[string]bool{}
	for _, id := range top {
		seen[byID(out)[id].Teams[0]] = true
	}
	if len(seen) != 4 {
		t.Errorf("top four %v cover %d teams; want all 4", top, len(seen))
	}
}

// TestSnapshotStory_ValidateRanking (#28): ranking diagnostics are bounded.
func TestSnapshotStory_ValidateRanking(t *testing.T) {
	ok := divStory("a", 40, nil, "x")
	ok.ScoreBase, ok.RankingReasons = 50, []string{"topic_repeat:jets:1"}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid story: %v", err)
	}
	for name, mut := range map[string]func(*SnapshotStory){
		"too many reasons": func(s *SnapshotStory) { s.RankingReasons = []string{"a", "b", "c", "d"} },
		"blank reason":     func(s *SnapshotStory) { s.RankingReasons = []string{" "} },
		"score above base": func(s *SnapshotStory) { s.Score = 60 },
		"negative base":    func(s *SnapshotStory) { s.ScoreBase = -1 },
	} {
		st := ok
		mut(&st)
		if err := st.Validate(); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

// TestScorer_MomentumPerOriginCap (#28): one outlet's stream of distinct
// updates on an event counts at most MaxReportsPerOrigin toward momentum;
// independent outlets each count.
func TestScorer_MomentumPerOriginCap(t *testing.T) {
	mk := func(id, src string, h int) Article {
		return Article{
			ID:          id,
			SourceID:    src,
			URL:         "https://" + src + ".example/" + id,
			Title:       fmt.Sprintf("Update %s on the quarterback injury situation number %d", id, h),
			PublishedAt: divNow.Add(-time.Duration(h) * time.Hour).Format(time.RFC3339),
		}
	}
	var flood, independent []Article
	for i := 1; i <= 6; i++ {
		flood = append(flood, mk(fmt.Sprintf("f%d", i), "one-outlet", i))
		independent = append(independent, mk(fmt.Sprintf("i%d", i), fmt.Sprintf("outlet-%d", i), i))
	}
	s := NewScorer().WithTime(divNow)
	fb := s.Score(StoryGroup{ID: "flood", Articles: flood, FirstPublishedAt: divNow.Add(-6 * time.Hour)})
	ib := s.Score(StoryGroup{ID: "indep", Articles: independent, FirstPublishedAt: divNow.Add(-6 * time.Hour)})
	if fb.MomentumScore != 20 {
		t.Errorf("flooded momentum = %v; want 20 (2 of 6 reports count)", fb.MomentumScore)
	}
	if ib.MomentumScore != 60 {
		t.Errorf("independent momentum = %v; want 60", ib.MomentumScore)
	}
	found := false
	for _, n := range fb.Notes {
		if n == "outlet flooding capped: 6 reports count as 2 (max 2 per origin)" {
			found = true
		}
	}
	if !found {
		t.Errorf("missing the flooding note: %v", fb.Notes)
	}

	p := DefaultScorePolicy()
	p.MaxReportsPerOrigin = 0
	if got := s.WithPolicy(p).Score(StoryGroup{ID: "flood", Articles: flood, FirstPublishedAt: divNow.Add(-6 * time.Hour)}).MomentumScore; got != 60 {
		t.Errorf("uncapped momentum = %v; want 60", got)
	}
}

// TestScorePolicy_ValidateKnobs (#28): the new knobs are range-checked.
func TestScorePolicy_ValidateKnobs(t *testing.T) {
	def := DefaultScorePolicy()
	if err := def.Validate(); err != nil {
		t.Fatalf("default policy: %v", err)
	}
	for name, mut := range map[string]func(*ScorePolicy){
		"negative per-origin cap":   func(p *ScorePolicy) { p.MaxReportsPerOrigin = -1 },
		"topic penalty of 1":        func(p *ScorePolicy) { p.TopicRepeatPenalty = 1 },
		"negative outlet penalty":   func(p *ScorePolicy) { p.OutletRepeatPenalty = -0.1 },
		"evidence bonus":            func(p *ScorePolicy) { p.EvidenceMultiplierConfirmed = 1.2 },
		"negative evidence penalty": func(p *ScorePolicy) { p.EvidenceMultiplierUnverified = -0.1 },
	} {
		p := DefaultScorePolicy()
		mut(&p)
		if err := p.Validate(); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}
