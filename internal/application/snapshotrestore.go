package application

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotcontract"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotv1"
)

// RestoreSiteSnapshot re-projects the committed state carried by a restored
// v1 snapshot artifact into the presentation snapshot the site renders
// (issue #457 / SNAP-08). Publication is a read-only consumer of the
// artifact: the committed state, not the storage, is the input, and the same
// projection the producer ran (domain.BuildSnapshot) produces the story cards
// and the story-page projection.
//
// The committed state is authoritative: rank order, score and trend come
// from rankings.json, the evidence badge and the coverage terms from
// stories.json, and the representative image (with its prepared variants)
// travels with the state. What the projection recomputes is only what the
// documents already decide deterministically: page slugs, keys, aliases and
// the article listings.
func (a *Application) RestoreSiteSnapshot(st snapshotv1.State, generatedAt time.Time) (domain.Snapshot, error) {
	if a.scorer == nil {
		return domain.Snapshot{}, fmt.Errorf("restore: no scoring engine configured")
	}
	// Issue #580 / SNAP-11: the projection is evaluated at the committed
	// state's as-of, exactly like the producer's — the scorer, the diversity
	// windows and the tag cloud are a function of the committed state, never
	// of the instant the artifact was packaged. generatedAt stays the
	// generation instant the artifact carries (the #446 guards).
	scoreAt := stateProjectionInstant(st, generatedAt)
	articles := make(map[string]snapshotcontract.Article, len(st.Articles.Articles))
	for _, ad := range st.Articles.Articles {
		articles[ad.ID] = ad
	}

	stories := make([]domain.Story, 0, len(st.Stories.Stories))
	groups := make([]domain.StoryGroup, 0, len(st.Stories.Stories))
	for _, sd := range st.Stories.Stories {
		var lead snapshotcontract.Article
		groupArticles := make([]domain.Article, 0, len(sd.ArticleIDs))
		for _, aid := range sd.ArticleIDs {
			ad, ok := articles[aid]
			if !ok {
				return domain.Snapshot{}, fmt.Errorf("restore: story %s references article %s which is not in the artifact", sd.ID, aid)
			}
			if aid == sd.ArticleIDs[0] {
				lead = ad
			}
			groupArticles = append(groupArticles, domain.Article{
				ID:           ad.ID,
				SourceID:     ad.SourceID,
				Title:        ad.Title,
				DisplayTitle: ad.Title,
				Summary:      ad.Summary,
				URL:          ad.URL,
				PublishedAt:  ad.PublishedAt,
				FirstSeenAt:  ad.PublishedAt,
			})
		}
		if len(groupArticles) == 0 {
			return domain.Snapshot{}, fmt.Errorf("restore: story %s has no articles", sd.ID)
		}
		first, err := time.Parse(time.RFC3339, sd.FirstPublishedAt)
		if err != nil {
			return domain.Snapshot{}, fmt.Errorf("restore: story %s firstPublishedAt: %w", sd.ID, err)
		}
		last, err := time.Parse(time.RFC3339, sd.LastPublishedAt)
		if err != nil {
			return domain.Snapshot{}, fmt.Errorf("restore: story %s lastPublishedAt: %w", sd.ID, err)
		}
		group := domain.StoryGroup{
			ID: sd.ID,
			// The group headline is the normalized form (the page description
			// and the slug derive from it); the display headline keeps the feed
			// casing (issue #458 parity with the direct projection).
			Headline:         domain.NormalizeTitle(sd.Headline),
			DisplayHeadline:  sd.Headline,
			Articles:         groupArticles,
			CreatedAt:        first,
			FirstPublishedAt: first,
			LastPublishedAt:  last,
			Status:           domain.StoryStatus(sd.Status),
		}
		for _, alias := range sd.Aliases {
			group.Aliases = append(group.Aliases, domain.StoryAlias{Slug: domain.StorySlug(alias), Headline: sd.Headline})
		}
		groups = append(groups, group)
		// The league sections rank and list by the story's competition
		// membership: the committed state carries the primary league, so the
		// re-projection reproduces the section view from it (issue #458 parity
		// matrix).
		membership := domain.CompetitionMembership{Primary: sd.CompetitionID}
		stories = append(stories, domain.Story{
			ID:          sd.ID,
			Title:       sd.Headline,
			Summary:     sd.Summary,
			Source:      lead.SourceID,
			URL:         lead.URL,
			PublishedAt: last,
			// The league sections project each league's latest articles from the
			// story's article listing: the re-projection must carry the same
			// listing the direct projection had (issue #458 parity matrix).
			ArticleData:  groupArticles,
			ArticleIDs:   sd.ArticleIDs,
			Competitions: &membership,
		})
	}

	// The team registry is configuration (conf/teams.yaml), like the
	// competition and source registries: the re-projection resolves team
	// metadata from it, falling back to the committed teams document when the
	// consumer has no registry configured (#458 parity with the direct
	// projection, which resolves from the configured registry).
	registry := a.teamRegistry
	if registry == nil {
		registry = domain.NewTeamRegistryFromSlice(TeamsFromDocuments(st.Teams.Teams))
	}
	snapshot, err := domain.BuildSnapshot(stories, groups, a.scorer, generatedAt,
		newDocumentSourceResolver(st.Sources.Sources), registry, latestLimit)
	if err != nil {
		return domain.Snapshot{}, fmt.Errorf("restore: %w", err)
	}

	// The committed state wins over anything the projection recomputes.
	rankings := make(map[string]snapshotcontract.RankedStory, len(st.Rankings.Rankings))
	for _, rk := range st.Rankings.Rankings {
		rankings[rk.StoryID] = rk
	}
	people := personIndex(st.Entities.People)
	tags := tagIndex(st.Entities.Tags)
	byID := make(map[string]*domain.SnapshotStory, len(snapshot.Stories))
	for i := range snapshot.Stories {
		byID[snapshot.Stories[i].ID] = &snapshot.Stories[i]
	}
	pagesByID := make(map[string]*domain.SnapshotStoryPage, len(snapshot.StoryPages))
	for i := range snapshot.StoryPages {
		pagesByID[snapshot.StoryPages[i].StoryID] = &snapshot.StoryPages[i]
	}
	for _, sd := range st.Stories.Stories {
		card, ok := byID[sd.ID]
		if !ok {
			continue
		}
		if rk, ok := rankings[sd.ID]; ok {
			card.Score = rk.Score
			card.Trend = domainTrend(rk.Trend)
		}
		if sd.Summary != "" {
			card.Summary = sd.Summary
		}
		if sd.Evidence != "" {
			if level, ok := domain.ParseEvidenceLevel(sd.Evidence); ok {
				card.EvidenceLevel = level
			}
			card.EvidenceLevelCSS = sd.Evidence
		}
		// The publisher list and the page's article listing are committed
		// state: the articles and the source directory carry them.
		publishers := make([]domain.PublisherRef, 0, len(sd.ArticleIDs))
		pageArticles := make([]domain.SnapshotPublisherArticle, 0, len(sd.ArticleIDs))
		// The publisher list is per SOURCE, deduplicated and sorted exactly like
		// the direct projection's buildPublishers: the re-projection of a
		// generation must carry the same attribution contract (issue #458).
		publisherSeen := make(map[string]bool, len(sd.ArticleIDs))
		for _, aid := range sd.ArticleIDs {
			ad := articles[aid]
			if pid := domain.NormalizeSourceID(ad.SourceID); !publisherSeen[pid] {
				publisherSeen[pid] = true
				publishers = append(publishers, domain.PublisherRef{
					ID:   pid,
					Name: domain.PublisherDisplayName(a.sourceNameResolver(), ad.SourceID, ad.URL),
					URL:  ad.URL,
				})
			}
			pageArticles = append(pageArticles, domain.SnapshotPublisherArticle{
				SourceID: ad.SourceID,
				// The page listing carries the same display name the story
				// cards and the direct projection carry (issue #458 parity).
				SourceName: domain.PublisherDisplayName(a.sourceNameResolver(), ad.SourceID, ad.URL),
				URL:        ad.URL,
				Title:      ad.Title,
				// The excerpt of the article's own feed description (issue
				// #512): the committed state carries the summary, the
				// projection derives the excerpt exactly like the direct
				// projection does. An article without a usable description
				// carries no excerpt.
				Excerpt:     domain.ArticleExcerpt(ad.Summary, ad.Title),
				PublishedAt: ad.PublishedAt,
			})
		}
		sort.Slice(publishers, func(i, j int) bool { return publishers[i].ID < publishers[j].ID })
		card.Publishers = publishers
		card.Teams = sd.TeamIDs
		card.People = filterEntityRefs(sd.EntityIDs, people)
		card.Tags = filterEntityRefs(sd.EntityIDs, tags)
		if sd.CompetitionID != "" {
			card.Leagues = []string{sd.CompetitionID}
		}
		if sd.Image != nil {
			img := storyImageFromDocument(*sd.Image)
			card.Image = img
			if page := pagesByID[sd.ID]; page != nil {
				page.Image = img
			}
		}
		if page := pagesByID[sd.ID]; page != nil {
			page.Articles = pageArticles
			page.Teams = sd.TeamIDs
			page.Leagues = card.Leagues
			page.People = refSlugs(card.People)
			page.Tags = refSlugs(card.Tags)
			if sd.Evidence != "" {
				page.Evidence = sd.Evidence
			}
			if sd.Status != "" {
				page.Status = sd.Status
			}
			page.Aliases = sd.Aliases
		}
	}

	// The people/topics index and the tag cloud are committed state, not
	// recomputation; the competition index is rebuilt from the site revision's
	// competition registry exactly like the producer's (issue #313), so the
	// section labels, routes and states are the site's, not the state's.
	for _, p := range st.Entities.People {
		snapshot.People = append(snapshot.People, domain.EntityRef{Slug: p.Slug, Name: p.Name})
	}
	for _, t := range st.Entities.Tags {
		snapshot.Tags = append(snapshot.Tags, domain.EntityRef{Slug: t.Slug, Name: t.Name})
	}
	if a.topicExtractor != nil {
		snapshot.TagCloud = a.topicExtractor.BuildTagCloud(snapshot, indexInstant(generatedAt, scoreAt))
	}
	var leagueErr error
	snapshot.Leagues, leagueErr = a.scorer.WithScoreAt(scoreAt).WithTime(generatedAt).LeagueSections(snapshot.Stories, stories, latestLimit, a.sourceNameResolver())
	if leagueErr != nil {
		return domain.Snapshot{}, fmt.Errorf("restore: league sections: %w", leagueErr)
	}
	snapshot.Leagues = a.scorer.WithScoreAt(scoreAt).WithTime(generatedAt).GroupingSections(a.competitionRegistry, snapshot.Stories, snapshot.Leagues, latestLimit)
	if a.competitionRegistry != nil {
		snapshot.Competitions = domain.BuildCompetitions(a.competitionRegistry, snapshot, generatedAt)
		// The team index carries the league-section placement (conference and
		// division) the direct projection hydrates from the competition
		// registry (issue #458 parity matrix).
		domain.PlaceTeams(a.competitionRegistry, snapshot.Teams, registry)
	}
	if err := snapshot.Validate(); err != nil {
		return domain.Snapshot{}, fmt.Errorf("restore: projected snapshot is invalid: %w", err)
	}
	return snapshot, nil
}

// domainTrend maps the contract's trend vocabulary (up/down/flat) back onto
// the domain's (rising/falling/stable); an unknown value degrades to no
// trend, never to an invalid one.
func domainTrend(t string) domain.Trend {
	switch t {
	case "up":
		return domain.TrendRising
	case "down":
		return domain.TrendFalling
	case "flat":
		return domain.TrendStable
	default:
		return ""
	}
}

// entityIndex maps the committed entity slugs of one index (people or topics)
// to their names, so a story's entity IDs resolve to display names.
func personIndex(refs []snapshotcontract.Person) map[string]string {
	set := make(map[string]string, len(refs))
	for _, ref := range refs {
		set[ref.Slug] = ref.Name
	}
	return set
}

func tagIndex(refs []snapshotcontract.Tag) map[string]string {
	set := make(map[string]string, len(refs))
	for _, ref := range refs {
		set[ref.Slug] = ref.Name
	}
	return set
}

func filterEntityRefs(ids []string, index map[string]string) []domain.EntityRef {
	var out []domain.EntityRef
	for _, id := range ids {
		if name, ok := index[id]; ok {
			out = append(out, domain.EntityRef{Slug: id, Name: name})
		}
	}
	return out
}

// refSlugs lists the slugs of resolved entity refs, the form the story-page
// projection carries.
func refSlugs(refs []domain.EntityRef) []string {
	if len(refs) == 0 {
		return nil
	}
	out := make([]string, 0, len(refs))
	for _, ref := range refs {
		out = append(out, ref.Slug)
	}
	return out
}

// TeamsFromDocuments rebuilds the team registry from the committed teams.json
// so team pages and attribution render exactly as the producer committed.
// The CLI publication consumer (issue #457) uses it to build the topic
// extractor before the restore projection.
func TeamsFromDocuments(teams []snapshotcontract.Team) []domain.Team {
	out := make([]domain.Team, 0, len(teams))
	for _, td := range teams {
		out = append(out, domain.Team{
			Slug:         td.Slug,
			Name:         td.Name,
			ShortName:    td.ShortName,
			Abbreviation: td.Abbreviation,
			League:       td.CompetitionID,
			Division:     td.Division,
		})
	}
	return out
}

// documentSourceResolver resolves source IDs to the names the producer
// committed in sources.json; unknown IDs resolve to the empty string, exactly
// like the producer's resolver for sources the artifact does not carry.
type documentSourceResolver struct{ names map[string]string }

func newDocumentSourceResolver(sources []snapshotcontract.Source) documentSourceResolver {
	names := make(map[string]string, len(sources))
	for _, sd := range sources {
		names[sd.ID] = sd.Name
	}
	return documentSourceResolver{names: names}
}

func (r documentSourceResolver) Resolve(sourceID string) string { return r.names[sourceID] }

// storyImageFromDocument converts the committed image document into the
// domain representation the Hugo projection renders.
func storyImageFromDocument(sd snapshotcontract.StoryImage) *domain.StoryImage {
	img := &domain.StoryImage{
		URL:             sd.URL,
		Width:           sd.Width,
		Height:          sd.Height,
		Credit:          sd.Credit,
		License:         sd.License,
		Attribution:     sd.Attribution,
		SourceID:        sd.SourceID,
		SourceName:      sd.SourceName,
		ArticleURL:      sd.ArticleURL,
		Provenance:      domain.ImageProvenance(sd.Provenance),
		Delivery:        sd.Delivery,
		Transformations: sd.Transformations,
	}
	for _, v := range sd.Variants {
		img.Variants = append(img.Variants, domain.ImageVariant{
			Path:     v.Path,
			Width:    v.Width,
			Height:   v.Height,
			Bytes:    v.Bytes,
			MIMEType: v.MIMEType,
		})
	}
	return img
}

// stateProjectionInstant is the instant a restored artifact is projected at:
// the committed state's as-of the artifact declares (issue #580 / SNAP-11).
// An artifact that carries none — or one this build cannot parse — is
// projected at its generation instant, which is the same thing for the
// fixtures and for every artifact this producer writes.
func stateProjectionInstant(st snapshotv1.State, generatedAt time.Time) time.Time {
	for _, raw := range []string{st.Rankings.DataAsOf, st.Generation.DataAsOf} {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		if at, err := time.Parse(time.RFC3339, raw); err == nil {
			return at.UTC()
		}
	}
	return generatedAt
}
