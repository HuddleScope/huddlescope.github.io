package domain

import (
	"fmt"
	"slices"
	"sort"
	"time"
)

// League-specific rankings and latest-news lists (issue #311, ML-06).
//
// The global homepage ranks every story together (Scorer.Diversify, with the
// league diversity policy). Each league also gets its own section: the
// stories that concern it, ranked by their own scores with the topic and
// outlet diversity of the homepage but without the league adjustment, and
// its latest news. A cross-league story is one story listed in every
// section it concerns, never a copy per league. Quiet and off-season
// leagues simply have short (or no) sections: nothing is padded.

// SnapshotLeague is one league section of a snapshot.
type SnapshotLeague struct {
	// ID is the league's competition ID ("nfl", "cfl").
	ID string `json:"id"`
	// Stories are the IDs of the stories that concern the league, best
	// first. Every ID is a story of Snapshot.Stories.
	Stories []string `json:"stories"`
	// Latest is the league's latest news, newest first.
	Latest []SnapshotArticle `json:"latest"`
}

// LeagueSections builds the league sections of a snapshot from its
// published stories (after quarantine) and the stored articles behind them.
// A league gets a section when at least one published story or article
// concerns it; sections are ordered by league ID, so the output depends
// only on the input. It returns nil when nothing carries league membership
// (legacy single-league data), keeping such snapshots unchanged.
func (s *Scorer) LeagueSections(stories []SnapshotStory, articles []Story, latestLimit int, resolver SourceNameResolver) ([]SnapshotLeague, error) {
	byLeague := map[string][]Story{}
	present := map[string]bool{}
	for _, st := range stories {
		for _, l := range st.Leagues {
			present[l] = true
		}
	}
	for _, a := range articles {
		if a.Competitions == nil {
			continue
		}
		for _, l := range a.Competitions.Competitions() {
			present[l] = true
			byLeague[l] = append(byLeague[l], a)
		}
	}
	if len(present) == 0 {
		return nil, nil
	}
	leagues := make([]string, 0, len(present))
	for l := range present {
		leagues = append(leagues, l)
	}
	sort.Strings(leagues)

	out := make([]SnapshotLeague, 0, len(leagues))
	for _, l := range leagues {
		latest, err := buildLatestArticles(byLeague[l], latestLimit, resolver, s.Now)
		if err != nil {
			return nil, fmt.Errorf("league %s latest: %w", l, err)
		}
		if latest == nil {
			latest = []SnapshotArticle{}
		}
		ranked := s.RankLeague(stories, l)
		ids := make([]string, len(ranked))
		for i, st := range ranked {
			ids[i] = st.ID
		}
		out = append(out, SnapshotLeague{ID: l, Stories: ids, Latest: latest})
	}
	return out, nil
}

// RankLeague returns the stories that concern league (as primary or related
// league), best first. Each story is ranked on its own score (its base
// score when the homepage adjusted it), diversified by topic and outlet
// within the league; the league diversity of the global homepage does not
// apply inside one league. Ties are broken like Rank (newer first
// published, then ID). The input is not mutated.
func (s *Scorer) RankLeague(stories []SnapshotStory, league string) []SnapshotStory {
	return s.RankCompetition(stories, []string{league})
}

// RankCompetition ranks like RankLeague the stories that concern any of
// leagues: the section of a grouping (issue #313) ranks the stories of all
// its leagues together, each listed once.
func (s *Scorer) RankCompetition(stories []SnapshotStory, leagues []string) []SnapshotStory {
	var subset []SnapshotStory
	for _, st := range stories {
		if !slices.ContainsFunc(st.Leagues, func(l string) bool { return slices.Contains(leagues, l) }) {
			continue
		}
		if st.ScoreBase > 0 {
			st.Score = st.ScoreBase
		}
		st.ScoreBase, st.RankingReasons = 0, nil
		subset = append(subset, st)
	}
	if s != nil {
		within := *s
		within.Policy.LeagueRepeatPenalty = 0
		subset = within.Diversify(subset)
	}
	sort.SliceStable(subset, func(i, j int) bool {
		return storyRanksBefore(subset[i], subset[j])
	})
	return subset
}

// storyRanksBefore orders snapshot stories like Rank: score desc, newer
// first published, then ID asc.
func storyRanksBefore(a, b SnapshotStory) bool {
	if a.Score != b.Score {
		return a.Score > b.Score
	}
	if a.FirstPublishedAt != b.FirstPublishedAt {
		ta, _ := time.Parse(time.RFC3339, a.FirstPublishedAt)
		tb, _ := time.Parse(time.RFC3339, b.FirstPublishedAt)
		if !ta.Equal(tb) {
			return ta.After(tb)
		}
	}
	return a.ID < b.ID
}

// validateLeagues checks the league sections: valid unique league IDs,
// story IDs that name published stories (at most once per section) and
// latest articles with a URL.
func (s Snapshot) validateLeagues() error {
	if len(s.Leagues) == 0 {
		return nil
	}
	published := make(map[string]bool, len(s.Stories))
	for _, st := range s.Stories {
		published[st.ID] = true
	}
	seen := map[string]bool{}
	for i, l := range s.Leagues {
		if !ValidCompetitionID(l.ID) {
			return fmt.Errorf("league section %d has an invalid id %q", i, l.ID)
		}
		if seen[l.ID] {
			return fmt.Errorf("league section %q is listed twice", l.ID)
		}
		seen[l.ID] = true
		inSection := map[string]bool{}
		for _, id := range l.Stories {
			if !published[id] {
				return fmt.Errorf("league section %q lists unknown story %q", l.ID, id)
			}
			if inSection[id] {
				return fmt.Errorf("league section %q lists story %q twice", l.ID, id)
			}
			inSection[id] = true
		}
		for j, art := range l.Latest {
			if art.URL == "" {
				return fmt.Errorf("league section %q latest article %d has empty URL", l.ID, j)
			}
		}
	}
	return nil
}

// leaguesIdentical compares league sections as content: the same leagues,
// the same set of stories in each and the same latest news. The order of a
// section's stories is ranking, not content, as homepage scores are not
// compared either.
func leaguesIdentical(a, b []SnapshotLeague) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || len(a[i].Stories) != len(b[i].Stories) || len(a[i].Latest) != len(b[i].Latest) {
			return false
		}
		set := make(map[string]bool, len(a[i].Stories))
		for _, id := range a[i].Stories {
			set[id] = true
		}
		for _, id := range b[i].Stories {
			if !set[id] {
				return false
			}
		}
		for j := range a[i].Latest {
			if !a[i].Latest[j].equal(b[i].Latest[j]) {
				return false
			}
		}
	}
	return true
}
