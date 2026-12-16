package application

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotcontract"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotv1"
)

// Issue #454 / SNAP-05: the immutable, versioned, JSON-only snapshot
// artifact is projected from the exact state the export just committed —
// the in-memory snapshot and the stored stories buildSnapshot projected
// from. There is no second database read and no Hugo/Markdown generation
// in this path: the artifact is the contract documents, nothing else.

// JSONArtifactInfo describes the v1 JSON artifact built for a committed
// snapshot.
type JSONArtifactInfo struct {
	Path          string
	GenerationID  string
	GeneratedAt   string
	DataAsOf      string
	StateRevision string
	// DataAsOfSource names where DataAsOf came from (issue #580 /
	// SNAP-11): "committed state" when the committed state anchored it, or an
	// explicit reason when the export clock had to stand in. The fallback is
	// never silent: it re-enables per-cycle identity churn, so operators must
	// be able to see it in the export report.
	DataAsOfSource string
}

// jsonArtifactExpiry is how long a built artifact stays publishable
// without a newer generation: the manifest's expiresAt must postdate
// generatedAt, and a stale artifact is never publishable (the validator
// refuses it).
const jsonArtifactExpiry = 14 * 24 * time.Hour

// buildJSONState projects the committed export state into the v1 contract.
// Every reference must resolve and every schema constraint must hold; the
// projection fails closed rather than emitting an artifact a consumer
// would have to reject.
func (a *Application) buildJSONState(ctx context.Context, snap domain.Snapshot, now time.Time) (snapshotv1.State, error) {
	st := snapshotv1.State{}

	// Sources: the configured feed registry. Articles may only reference
	// configured sources (source rights come from the registry entries).
	// The enabled sources are listed, plus any disabled source a stored
	// story still references: a rolled-back feed keeps stories inside the
	// export window, and like sourceNameResolver they resolve against every
	// configured source. A source absent from the registry still fails closed.
	sourceSet := map[string]bool{}
	if a.registry == nil {
		return st, fmt.Errorf("json snapshot: feed registry not configured")
	}
	referenced := map[string]bool{}
	for _, story := range a.lastBuiltStories {
		referenced[story.Source] = true
	}
	for _, src := range a.registry.All() {
		if !src.Enabled && !referenced[src.ID] {
			continue
		}
		if src.ID == "" || src.URL == "" || src.Name == "" {
			return st, fmt.Errorf("json snapshot: source %q lacks id/name/url", src.ID)
		}
		if sourceSet[src.ID] {
			return st, fmt.Errorf("json snapshot: duplicate source id %q", src.ID)
		}
		sourceSet[src.ID] = true
		entry := snapshotcontract.Source{
			ID: src.ID, Name: src.Name, Publication: src.Publication, URL: src.URL,
		}
		// The logo metadata the feed last declared travels with the source
		// (issue #407): the published site may only show it when the source's
		// policy allows it, which is decided at projection time.
		if h, ok := a.sourceHealth[src.ID]; ok && h.Logo != nil {
			entry.Logo = &snapshotcontract.SourceLogo{URL: h.Logo.URL, Width: h.Logo.Width, Height: h.Logo.Height}
		}
		st.Sources.Sources = append(st.Sources.Sources, entry)
	}
	sort.Slice(st.Sources.Sources, func(i, j int) bool { return st.Sources.Sources[i].ID < st.Sources.Sources[j].ID })

	// Articles: the export pipeline clusters exactly one article per stored
	// story (storiesToArticles: the story row is the article), so the
	// contract articles mirror that synthesis — same ids, same source, same
	// URL and publication time — and never a second representation.
	articleSet := map[string]bool{}
	for _, story := range a.lastBuiltStories {
		id := story.ID
		if id == "" {
			return st, fmt.Errorf("json snapshot: a stored story has no id")
		}
		if articleSet[id] {
			continue // stored once, never duplicated
		}
		if !sourceSet[story.Source] {
			return st, fmt.Errorf("json snapshot: article %s references unconfigured source %q", id, story.Source)
		}
		title := story.Display()
		if title == "" {
			title = story.Title
		}
		if title == "" || story.URL == "" {
			return st, fmt.Errorf("json snapshot: article %s lacks a title or url", id)
		}
		articleSet[id] = true
		st.Articles.Articles = append(st.Articles.Articles, snapshotcontract.Article{
			ID: id, SourceID: story.Source, URL: story.URL, Title: title,
			Summary: story.Summary, PublishedAt: story.PublishedAt.UTC().Format(time.RFC3339),
		})
	}
	sort.Slice(st.Articles.Articles, func(i, j int) bool { return st.Articles.Articles[i].ID < st.Articles.Articles[j].ID })

	// Teams: the hydrated team metadata of the snapshot.
	teamSet := map[string]bool{}
	for _, team := range snap.Teams {
		if team.Slug == "" || team.League == "" {
			return st, fmt.Errorf("json snapshot: team %q lacks a slug or league", team.Slug)
		}
		if teamSet[team.Slug] {
			return st, fmt.Errorf("json snapshot: duplicate team slug %q", team.Slug)
		}
		teamSet[team.Slug] = true
		st.Teams.Teams = append(st.Teams.Teams, snapshotcontract.Team{
			Slug: team.Slug, Name: team.Name, ShortName: team.ShortName,
			Abbreviation: team.Abbreviation, CompetitionID: team.League,
			Conference: team.Conference, Division: team.Division,
			Aliases: team.Aliases, Website: team.Website,
		})
	}
	sort.Slice(st.Teams.Teams, func(i, j int) bool { return st.Teams.Teams[i].Slug < st.Teams.Teams[j].Slug })

	// Competitions: the sections index.
	for _, comp := range snap.Competitions {
		// The section's newest publication time is semantic content (the rendered
		// site shows it): the artifact must carry it so the re-projection of a
		// generation matches the direct projection (issue #458 parity matrix).
		st.Competitions.Competitions = append(st.Competitions.Competitions, snapshotcontract.Competition{
			ID: comp.ID, Name: comp.Name, LastPublishedAt: comp.LastPublishedAt,
		})
	}

	// Entities: the people and topic index of the snapshot.
	for _, p := range snap.People {
		st.Entities.People = append(st.Entities.People, snapshotcontract.Person{
			Slug: p.Slug, Name: p.Name, Kind: "person",
		})
	}
	for _, t := range snap.Tags {
		st.Entities.Tags = append(st.Entities.Tags, snapshotcontract.Tag{Slug: t.Slug, Name: t.Name})
	}

	// Stories: ranked cards become contract stories with their article
	// relationships. The group -> article mapping comes from the clusters
	// buildSnapshot just formed (PublisherRef.ID is a source id, never an
	// article id), bounded to the stored articles.
	var variantPaths []string
	// The story page projection (issue #456) carries the page status and the
	// alias slugs; both travel with the story row so a read-only consumer
	// renders archived pages as archived (issue #457 / SNAP-08).
	pagesByID := map[string]domain.SnapshotStoryPage{}
	for _, page := range snap.StoryPages {
		pagesByID[page.StoryID] = page
	}
	groupArticles := map[string][]string{}
	for _, group := range a.builtGroups {
		ids := make([]string, 0, len(group.Articles))
		for _, art := range group.Articles {
			ids = append(ids, art.ID)
		}
		groupArticles[group.ID] = ids
	}
	for _, card := range snap.Stories {
		if card.ID == "" {
			return st, fmt.Errorf("json snapshot: a ranked story has no id")
		}
		if card.PrimaryLeague() == "" {
			return st, fmt.Errorf("json snapshot: story %s has no competition", card.ID)
		}
		articleIDs := make([]string, 0)
		seen := map[string]bool{}
		for _, id := range groupArticles[card.ID] {
			if !articleSet[id] || seen[id] {
				return st, fmt.Errorf("json snapshot: story %s references article %s outside the committed state", card.ID, id)
			}
			seen[id] = true
			articleIDs = append(articleIDs, id)
		}
		for _, teamID := range card.Teams {
			if !teamSet[teamID] {
				return st, fmt.Errorf("json snapshot: story %s references missing team %q", card.ID, teamID)
			}
		}
		entityIDs := make([]string, 0)
		for _, p := range card.People {
			entityIDs = append(entityIDs, p.Slug)
		}
		for _, t := range card.Tags {
			entityIDs = append(entityIDs, t.Slug)
		}
		evidence := card.EvidenceLevelCSS
		if evidence == "" {
			evidence = "unclassified"
		}
		contractStory := snapshotcontract.Story{
			ID: card.ID, Headline: card.Title, Summary: card.Summary,
			FirstPublishedAt: card.FirstPublishedAt, LastPublishedAt: card.LastPublishedAt,
			ArticleIDs: articleIDs, CompetitionID: card.PrimaryLeague(),
			TeamIDs: card.Teams, EntityIDs: entityIDs, Evidence: evidence,
		}
		if page, ok := pagesByID[card.ID]; ok {
			if page.Status != "" && page.Status != "active" {
				contractStory.Status = page.Status
			}
			contractStory.Aliases = page.Aliases
		}
		// The representative image travels with the state (issue #457 /
		// SNAP-08): publication renders exactly what the producer decided,
		// never re-derives an image. Local-delivery variants are bundled as
		// media members below.
		if card.Image != nil {
			img := &snapshotcontract.StoryImage{
				URL: card.Image.URL, Width: card.Image.Width, Height: card.Image.Height,
				Credit: card.Image.Credit, License: card.Image.License,
				Attribution:     card.Image.Attribution,
				Transformations: card.Image.Transformations,
				SourceID:        card.Image.SourceID,
				SourceName:      card.Image.SourceName,
				ArticleURL:      card.Image.ArticleURL,
				Provenance:      string(card.Image.Provenance),
				Delivery:        card.Image.Delivery,
			}
			for _, v := range card.Image.Variants {
				img.Variants = append(img.Variants, snapshotcontract.ImageVariant{
					Path: v.Path, Width: v.Width, Height: v.Height,
					Bytes: v.Bytes, MIMEType: v.MIMEType,
				})
				variantPaths = append(variantPaths, v.Path)
			}
			contractStory.Image = img
		}
		st.Stories.Stories = append(st.Stories.Stories, contractStory)
	}

	// Prepared image variants are bundled into the artifact as content-
	// addressed media members (issue #457 / SNAP-08). The bytes come from the
	// media cache that prepared them this run; a missing variant fails closed
	// rather than publishing a page the artifact cannot render.
	if len(variantPaths) > 0 {
		store, ok := a.imagePreparer.(domain.ImageVariantStore)
		if !ok {
			return st, fmt.Errorf("json snapshot: media preparer does not expose prepared variants")
		}
		media, err := store.ReadVariants(variantPaths)
		if err != nil {
			return st, fmt.Errorf("json snapshot: read prepared variants: %w", err)
		}
		st.Media = media
	}

	// Rankings: the committed order and scores, never card layout. The as-of
	// is the COMMITTED STATE's anchor, never the packaging clock (issue #580 /
	// SNAP-11): rankings.json is an identity member, so stamping it with the
	// export wall clock would hand every cycle a new generation and the
	// publication gate could never quiesce.
	dataAsOf, dataAsOfSource := a.committedDataAsOf(ctx, now)
	st.Rankings.DataAsOf = dataAsOf.UTC().Format(time.RFC3339)
	for i, card := range snap.Stories {
		st.Rankings.Rankings = append(st.Rankings.Rankings, snapshotcontract.RankedStory{
			StoryID: card.ID, Rank: i + 1, Score: card.Score,
			Trend: contractTrend(card.Trend),
		})
	}

	// Feed health: the in-memory source-health observations of this run,
	// bounded to configured sources.
	for _, state := range a.sourceHealth {
		if !sourceSet[state.SourceID] {
			continue
		}
		row := snapshotcontract.FeedHealth{SourceID: state.SourceID, Status: "ok", LastError: state.LastError}
		if state.LastError != "" || state.ConsecutiveFailures > 0 {
			// The schema/snapshot/v1 feed-health enum is ok|stale|error|disabled.
			row.Status = "error"
		}
		if ts := state.LastSuccessAt; ts != nil {
			row.LastFetchAt = ts.UTC().Format(time.RFC3339)
		} else if ts := state.LastAttemptAt; ts != nil {
			row.LastFetchAt = ts.UTC().Format(time.RFC3339)
		}
		st.FeedHealth.Sources = append(st.FeedHealth.Sources, row)
	}
	sort.Slice(st.FeedHealth.Sources, func(i, j int) bool { return st.FeedHealth.Sources[i].SourceID < st.FeedHealth.Sources[j].SourceID })
	// Health observations are stamped with the committed state's as-of,
	// never the build time: repackaging the same committed state must
	// reproduce byte-identical documents (retry-safe identity).
	st.FeedHealth.GeneratedAt = st.Rankings.DataAsOf

	// Heartbeat: the volatile operational facts stay out of the semantic
	// content identity — they change the documents, and therefore the
	// identity, only when real freshness or health changes. Every stamp here
	// is the committed anchor; the deploy instant belongs to the consumer,
	// which renders the site's own heartbeat.json (issue #580).
	st.Heartbeat = snapshotcontract.Heartbeat{
		GeneratedAt:            st.Rankings.DataAsOf,
		LastSuccessfulIngestAt: st.Rankings.DataAsOf,
		DataAsOf:               st.Rankings.DataAsOf,
		Stories:                len(snap.Stories),
		Articles:               len(st.Articles.Articles),
	}

	// Generation metadata: the exact committed state.
	revision := "unknown"
	if committer, ok := a.repo.(domain.IngestCommitter); ok {
		if rev, rerr := committer.LatestCommittedRevision(ctx); rerr == nil && rev != "" {
			revision = rev
		}
	}
	st.Generation = snapshotv1.Generation{
		GeneratedAt: snap.GeneratedAt,
		DataAsOf:    st.Rankings.DataAsOf,
		// The newest ingest result this state reflects (issue #580 /
		// SNAP-11): the committed anchor, never the packaging clock.
		LastSuccessfulIngestAt: st.Rankings.DataAsOf,
		ExpiresAt:              now.Add(jsonArtifactExpiry).UTC().Format(time.RFC3339),
		StateRevision:          revision,
		Rules:                  map[string]string{"snapshot-contract": snapshotcontract.SchemaVersion},
	}
	if len(snap.Stories) == 0 {
		st.Generation.EmptyReason = "no stories in lookback"
	}
	a.lastDataAsOfSource = dataAsOfSource
	return st, nil
}

// committedDataAsOf resolves the anchor the artifact's content identity is
// stamped with (issue #580 / SNAP-11).
//
// The anchor is the committed state: the start of the most recent successful
// ingest run that CHANGED editorial content. A cycle that fetches the same
// feeds and discovers no new news changes nothing, so the anchor stays put and
// the published identity is stable. That stability is what lets the
// publication gate quiesce instead of redeploying identical content every
// 30 minutes.
//
// When the repository exposes no committed state (a fresh install, or a backend
// with no run history such as the in-memory one), the export clock stands in —
// the previous behaviour — and the reason is reported through
// lastDataAsOfSource so the fallback is never silent.
func (a *Application) committedDataAsOf(ctx context.Context, fallback time.Time) (time.Time, string) {
	stamper, ok := a.repo.(domain.CommittedStateAsOf)
	if !ok {
		return fallback, "export clock: repository tracks no committed state"
	}
	at, err := stamper.LatestCommittedAsOf(ctx)
	if err != nil {
		return fallback, fmt.Sprintf("export clock: committed as-of unreadable (%v)", err)
	}
	if at.IsZero() {
		return fallback, "export clock: no content-changing ingest run recorded yet"
	}
	if at.After(fallback) {
		// Clock skew between hosts would make dataAsOf postdate generatedAt and
		// the artifact invalid: degrade explicitly instead of failing the export.
		return fallback, fmt.Sprintf("export clock: committed as-of %s postdates this export", at.UTC().Format(time.RFC3339))
	}
	return at.UTC(), "committed state"
}

// contractTrend maps the ranking trend vocabulary onto the contract's.
func contractTrend(t domain.Trend) string {
	switch t {
	case domain.TrendRising:
		return "up"
	case domain.TrendFalling:
		return "down"
	case domain.TrendStable:
		return "flat"
	default:
		return ""
	}
}

// buildJSONArtifact projects and writes the v1 JSON artifact for a
// committed snapshot. It is called only after a successful commit: a failed
// commit never produces an artifact (AC-2).
func (a *Application) buildJSONArtifact(ctx context.Context, snap domain.Snapshot, now time.Time, outPath string) (*JSONArtifactInfo, error) {
	st, err := a.buildJSONState(ctx, snap, now)
	if err != nil {
		return nil, err
	}
	manifest, err := snapshotv1.Build(st, outPath)
	if err != nil {
		return nil, err
	}
	return &JSONArtifactInfo{
		Path:           outPath,
		GenerationID:   manifest.GenerationID,
		GeneratedAt:    manifest.GeneratedAt,
		DataAsOf:       manifest.DataAsOf,
		StateRevision:  manifest.StateRevision,
		DataAsOfSource: a.lastDataAsOfSource,
	}, nil
}
