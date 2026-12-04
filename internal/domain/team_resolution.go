package domain

import (
	"sort"
	"strings"
)

// Issue #342 (EVID-03): one team resolver for every consumer. Stored stories
// carry the teams attributed when they were ingested; the snapshot, the story
// pages, the team pages, clustering and importance scoring all read them
// through ResolveArticleTeams and GroupTeams, so they agree on which teams a
// story is about.

// ArticleTeams are the teams of one stored article, by role.
type ArticleTeams struct {
	// Teams are the subject teams: stored teams the current attribution
	// does not contradict.
	Teams []string
	// Context are teams named only as a contextual opponent or a
	// comparison; Background only as a past affiliation. Both are
	// clustering hints, never team pages or team-based scoring.
	Context    []string
	Background []string
}

// ResolveArticleTeams resolves the teams of a stored, admitted article with
// the current attribution rules. A stored team the text mentions but the
// rules no longer attribute (a contextual opponent, a background
// affiliation, an uncorroborated city) is dropped even before `relevance
// reclassify` rewrites storage. Stored teams the text does not mention (feed
// hints) are kept. A nil registry keeps the stored teams.
func (r *TeamRegistry) ResolveArticleTeams(stored []string, title, summary string) ArticleTeams {
	return r.ResolveArticleTeamsIn(nil, stored, title, summary)
}

// ResolveArticleTeamsIn is ResolveArticleTeams for an article that belongs to
// leagues (its competition membership, issue #307): an alias several teams
// share resolves to the team of those leagues (#308).
func (r *TeamRegistry) ResolveArticleTeamsIn(leagues, stored []string, title, summary string) ArticleTeams {
	if r == nil {
		return ArticleTeams{Teams: stored}
	}
	attr := r.Attribute(TeamAttributionInput{Title: title, Summary: summary, NFLContext: true, Leagues: leagues})
	attributed := make(map[string]bool, len(attr.Teams))
	for _, s := range attr.Teams {
		attributed[s] = true
	}
	notSubject := map[string]bool{}
	for _, m := range attr.Mentions {
		if m.Slug != "" && !attributed[m.Slug] {
			notSubject[m.Slug] = true
		}
	}
	var teams []string
	for _, s := range stored {
		if !notSubject[s] {
			teams = append(teams, s)
		}
	}
	return ArticleTeams{Teams: teams, Context: attr.Context, Background: attr.Background}
}

// GroupTeams returns the sorted subject teams of a story group. A team is a
// subject when at least one article attributes it and no more articles name
// it only as context (an opponent, a comparison or a past affiliation) than
// attribute it. One recap that names the opponent therefore does not put
// that opponent on a story most of whose reports treat it as context, while
// a game every report attributes to both teams keeps both.
func GroupTeams(g StoryGroup) []string {
	subject := map[string]int{}
	context := map[string]int{}
	for _, a := range g.Articles {
		inArticle := map[string]bool{}
		for _, s := range a.Teams {
			s = strings.TrimSpace(s)
			if s != "" && !inArticle[s] {
				inArticle[s] = true
				subject[s]++
			}
		}
		for _, list := range [][]string{a.ContextTeams, a.BackgroundTeams} {
			for _, s := range list {
				s = strings.TrimSpace(s)
				if s != "" && !inArticle[s] {
					inArticle[s] = true
					context[s]++
				}
			}
		}
	}
	var teams []string
	for s, n := range subject {
		if n >= context[s] {
			teams = append(teams, s)
		}
	}
	sort.Strings(teams)
	return teams
}
