package domain

import (
	"container/heap"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// Ranking reason codes (issue #28). Each code is followed by the repeated
// key and how many higher-ranked stories share it, for example
// "topic_repeat:kansas-city-chiefs:2" or "outlet_repeat:espn:1".
const (
	RankingReasonTopicRepeat  = "topic_repeat"
	RankingReasonOutletRepeat = "outlet_repeat"
	RankingReasonLeagueRepeat = "league_repeat"
)

// maxSnapshotRankingReasons bounds the exported ranking reasons: at most one
// topic, one outlet and one league code per story.
const maxSnapshotRankingReasons = 3

// Diversify adjusts the stories' scores so the homepage covers several
// topics and outlets instead of one team's or one outlet's stream of stories
// (issue #28). It ranks greedily: the next story is the one with the highest
// adjusted score, where a story's score is its own (base) score multiplied by
//
//	(1 - TopicRepeatPenalty)^t × (1 - OutletRepeatPenalty)^o
//
//	× (1 - LeagueRepeatPenalty)^min(l, LeagueRepeatCap)
//
// t is the largest number of already-ranked stories sharing one of its
// subject teams, and o is the number of already-ranked stories published only
// by the outlet that alone publishes this story (a story corroborated by
// several outlets is never an outlet repeat). Stories without subject teams
// are league-wide news and never topic repeats.
//
// l is the number of already-ranked stories of the story's primary league
// (issue #311): a high-volume competition cannot crowd the others off the
// homepage. The league term applies only while at least two leagues have a
// story last published within LeagueFreshWindow of the scorer's time, so a
// single-league homepage, an off-season league whose stories are stale, or
// a quiet day ranks exactly as without it; no quota is forced, and a story
// without a league is never a league repeat. The cap bounds the adjustment,
// so a busy league's later stories are never pushed below stale news.
//
// The result keeps the input order; only Score changes. A story whose score
// was adjusted carries its base score in ScoreBase and the reason codes in
// RankingReasons. Ties are broken like Rank (newer first published, then ID),
// so the output depends only on the input set. The input is not mutated.
func (s *Scorer) Diversify(stories []SnapshotStory) []SnapshotStory {
	out := make([]SnapshotStory, len(stories))
	copy(out, stories)
	if s == nil {
		return out
	}
	leaguePenalty := s.leaguePenalty(out)
	if s.Policy.TopicRepeatPenalty <= 0 && s.Policy.OutletRepeatPenalty <= 0 && leaguePenalty <= 0 {
		return out
	}

	items := make([]*diversityItem, len(out))
	h := make(diversityHeap, 0, len(out))
	for i, st := range out {
		first, _ := time.Parse(time.RFC3339, st.FirstPublishedAt)
		it := &diversityItem{
			index:  i,
			id:     st.ID,
			base:   st.Score,
			adj:    st.Score,
			first:  first,
			teams:  sortedUnique(st.Teams),
			outlet: s.singleOutlet(st.Publishers),
		}
		if leaguePenalty > 0 {
			it.league = st.PrimaryLeague()
		}
		items[i] = it
		h = append(h, it)
	}
	heap.Init(&h)

	teamCount := map[string]int{}
	outletCount := map[string]int{}
	leagueCount := map[string]int{}
	for h.Len() > 0 {
		it := h[0]
		team, t := repeatedTeam(it.teams, teamCount)
		o := 0
		if it.outlet != "" {
			o = outletCount[it.outlet]
		}
		l := 0
		if it.league != "" {
			l = min(leagueCount[it.league], s.Policy.LeagueRepeatCap)
		}
		if t != it.t || o != it.o || l != it.l {
			// Lazy greedy: adjusted scores only fall as stories are ranked, so
			// a stale entry is refreshed and re-queued until the top is current.
			it.t, it.o, it.l, it.team = t, o, l, team
			it.adj = it.base * math.Pow(1-s.Policy.TopicRepeatPenalty, float64(t)) *
				math.Pow(1-s.Policy.OutletRepeatPenalty, float64(o)) *
				math.Pow(1-leaguePenalty, float64(l))
			heap.Fix(&h, 0)
			continue
		}
		heap.Pop(&h)
		for _, tm := range it.teams {
			teamCount[tm]++
		}
		if it.outlet != "" {
			outletCount[it.outlet]++
		}
		if it.league != "" {
			leagueCount[it.league]++
		}
	}

	for _, it := range items {
		if it.t == 0 && it.o == 0 && it.l == 0 {
			continue
		}
		st := &out[it.index]
		st.ScoreBase = it.base
		st.Score = it.adj
		var reasons []string
		if it.t > 0 && s.Policy.TopicRepeatPenalty > 0 {
			reasons = append(reasons, fmt.Sprintf("%s:%s:%d", RankingReasonTopicRepeat, it.team, it.t))
		}
		if it.o > 0 && s.Policy.OutletRepeatPenalty > 0 {
			reasons = append(reasons, fmt.Sprintf("%s:%s:%d", RankingReasonOutletRepeat, it.outlet, it.o))
		}
		if it.l > 0 {
			reasons = append(reasons, fmt.Sprintf("%s:%s:%d", RankingReasonLeagueRepeat, it.league, it.l))
		}
		if st.Score == st.ScoreBase {
			// A disabled penalty (or a zero score) leaves nothing to explain.
			st.ScoreBase, reasons = 0, nil
		}
		st.RankingReasons = reasons
	}
	return out
}

// leaguePenalty returns the league repeat penalty in effect for stories:
// the configured one when at least two leagues have a story last published
// within LeagueFreshWindow of the scorer's time (a story without a parsable
// last-published time is not fresh), else 0.
func (s *Scorer) leaguePenalty(stories []SnapshotStory) float64 {
	p := s.Policy
	if p.LeagueRepeatPenalty <= 0 || p.LeagueRepeatCap <= 0 || p.LeagueFreshWindow <= 0 {
		return 0
	}
	fresh := map[string]bool{}
	for _, st := range stories {
		league := st.PrimaryLeague()
		if league == "" || fresh[league] {
			continue
		}
		last, err := time.Parse(time.RFC3339, st.LastPublishedAt)
		if err != nil || s.instant().Sub(last) > p.LeagueFreshWindow {
			continue
		}
		fresh[league] = true
		if len(fresh) >= 2 {
			return p.LeagueRepeatPenalty
		}
	}
	return 0
}

// singleOutlet returns the slug of the one outlet publishing every article
// of a story, or "" when several outlets (or none) publish it.
func (s *Scorer) singleOutlet(pubs []PublisherRef) string {
	outlet := ""
	for _, p := range pubs {
		o := strings.Join(strings.Fields(outletName(p.ID, s.Outlets)), "-")
		if o == "" {
			continue
		}
		if outlet != "" && outlet != o {
			return ""
		}
		outlet = o
	}
	return outlet
}

// repeatedTeam returns the subject team shared with the most ranked stories
// and that count; ties go to the first team in sorted order.
func repeatedTeam(teams []string, count map[string]int) (string, int) {
	best, n := "", 0
	for _, t := range teams {
		if count[t] > n {
			best, n = t, count[t]
		}
	}
	return best, n
}

func sortedUnique(xs []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(xs))
	for _, x := range xs {
		if x = strings.TrimSpace(x); x != "" && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	sort.Strings(out)
	return out
}

type diversityItem struct {
	index  int
	id     string
	base   float64
	adj    float64
	first  time.Time
	teams  []string
	outlet string
	// league is the primary league counted for the league repeat penalty
	// ("" when it does not apply).
	league string
	// t, o and l are the repeat counts adj was computed with; team is the
	// subject team behind t.
	t, o, l int
	team    string
}

// diversityHeap orders items like Rank: adjusted score desc, then newer
// first published, then ID asc.
type diversityHeap []*diversityItem

func (h diversityHeap) Len() int { return len(h) }
func (h diversityHeap) Less(i, j int) bool {
	a, b := h[i], h[j]
	if a.adj != b.adj {
		return a.adj > b.adj
	}
	if !a.first.Equal(b.first) {
		return a.first.After(b.first)
	}
	return a.id < b.id
}
func (h diversityHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *diversityHeap) Push(x any)   { *h = append(*h, x.(*diversityItem)) }
func (h *diversityHeap) Pop() any {
	old := *h
	it := old[len(old)-1]
	*h = old[:len(old)-1]
	return it
}
