// Package fixturegen synthesizes schema/snapshot/v1 artifacts from the
// committed curated site fixtures (issue #459 / SNAP-10).
//
// It is test infrastructure, not a producer: the only producer of snapshot
// state is `export run`, which reads live feeds, commits state and projects
// the artifact from the committed documents. This package exists only so
// the fixture-driven build and visual suites have real v1 artifacts without
// a storage backend, a network or a credential — the last consumers of the
// retired Markdown-era workspace archives (internal/snapshot) were those
// suites, and they now package v1 artifacts like every other consumer.
//
// The synthesis is the exact inverse of the publication projection
// (application.RestoreSiteSnapshot): the curated projection documents are
// folded back into the committed state documents the projection reads, so a
// projection-faithful fixture reproduces its homepage.json byte for byte
// from the artifact (enforced by the SNAP-10 round-trip tests).
package fixturegen

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotcontract"
	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotv1"
)

// Options controls one fixture synthesis.
type Options struct {
	// Substitute rewrites demo markers into synthetic names before
	// synthesis. The main fixture corpus carries demo markers (its rendered
	// build must never leak them); the visual corpus carries none.
	Substitute map[string]string
	// DropStoryIDs removes stories by their post-substitution ID — the
	// "a story missing from a later cycle" build scenario.
	DropStoryIDs []string
	// ImagePath attaches a prepared photograph to the first remaining story
	// — the "story with a photograph" build scenario. The file's bytes are
	// the media member; its dimensions and MIME type are read from the file.
	ImagePath string
}

// projection is the subset of the curated homepage.json the synthesis needs.
type projection struct {
	GeneratedAt string `json:"generatedAt"`
	Stories     []struct {
		ID               string   `json:"id"`
		Title            string   `json:"title"`
		Summary          string   `json:"summary"`
		Score            float64  `json:"score"`
		EvidenceLevel    string   `json:"evidenceLevel"`
		FirstPublishedAt string   `json:"firstPublishedAt"`
		LastPublishedAt  string   `json:"lastPublishedAt"`
		Leagues          []string `json:"leagues"`
		Teams            []string `json:"teams"`
		Publishers       []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			URL  string `json:"url"`
		} `json:"publishers"`
		Image *snapshotcontract.StoryImage `json:"image"`
	} `json:"stories"`
	StoryPages []struct {
		StoryID   string   `json:"storyId"`
		Source    string   `json:"source"`
		SourceURL string   `json:"sourceURL"`
		People    []string `json:"people"`
		Tags      []string `json:"tags"`
		Articles  []struct {
			SourceID    string `json:"sourceId"`
			SourceName  string `json:"sourceName"`
			URL         string `json:"url"`
			Title       string `json:"title"`
			PublishedAt string `json:"publishedAt"`
		} `json:"articles"`
	} `json:"storyPages"`
	People []struct {
		Slug string `json:"slug"`
		Name string `json:"name"`
	} `json:"people"`
	Tags []struct {
		Slug string `json:"slug"`
		Name string `json:"name"`
	} `json:"tags"`
	Competitions []struct {
		ID              string `json:"id"`
		Name            string `json:"name"`
		LastPublishedAt string `json:"lastPublishedAt"`
	} `json:"competitions"`
	Teams []struct {
		Slug         string `json:"slug"`
		Name         string `json:"name"`
		ShortName    string `json:"short_name"`
		Abbreviation string `json:"abbreviation"`
		Division     string `json:"division"`
		League       string `json:"league"`
		Conference   string `json:"conference"`
	} `json:"teams"`
}

// feedsFile is the curated feeds.json (the site's run-health shape).
type feedsFile struct {
	GeneratedAt string `json:"generatedAt"`
	RunID       string `json:"run_id"`
	Feeds       []struct {
		SourceID     string `json:"source_id"`
		Name         string `json:"name"`
		URL          string `json:"url"`
		Status       string `json:"status"`
		EntriesTotal int    `json:"entries_total"`
		LastChecked  string `json:"last_checked"`
	} `json:"feeds"`
}

// sourcesFile is the curated sources.json (the site's source-directory shape).
type sourcesFile struct {
	Publishers []struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Items []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			URL  string `json:"url"`
			Logo *struct {
				URL    string `json:"url"`
				Width  int    `json:"width"`
				Height int    `json:"height"`
			} `json:"logo"`
		} `json:"items"`
	} `json:"publishers"`
}

// FromProjection synthesizes one v1 snapshot state from a curated site data
// directory (homepage.json, feeds.json, sources.json) and an optional media
// directory. outPath is written by the caller through Build.
func FromProjection(dataDir string, mediaDir string, opts Options) (snapshotv1.State, error) {
	raw, err := readSubstituted(filepath.Join(dataDir, "homepage.json"), opts)
	if err != nil {
		return snapshotv1.State{}, err
	}
	var proj projection
	if err := json.Unmarshal(raw, &proj); err != nil {
		return snapshotv1.State{}, fmt.Errorf("fixturegen: homepage.json: %w", err)
	}
	// feeds.json and sources.json are optional: a workspace that carries only
	// homepage.json (admission-gate fixtures) synthesizes with empty health
	// and source directories.
	feedsRaw, feedsErr := readSubstituted(filepath.Join(dataDir, "feeds.json"), opts)
	var feeds feedsFile
	if feedsErr == nil {
		if err := json.Unmarshal(feedsRaw, &feeds); err != nil {
			return snapshotv1.State{}, fmt.Errorf("fixturegen: feeds.json: %w", err)
		}
	} else if !errors.Is(feedsErr, os.ErrNotExist) {
		return snapshotv1.State{}, feedsErr
	}
	sourcesRaw, sourcesErr := readSubstituted(filepath.Join(dataDir, "sources.json"), opts)
	var sources sourcesFile
	if sourcesErr == nil {
		if err := json.Unmarshal(sourcesRaw, &sources); err != nil {
			return snapshotv1.State{}, fmt.Errorf("fixturegen: sources.json: %w", err)
		}
	} else if !errors.Is(sourcesErr, os.ErrNotExist) {
		return snapshotv1.State{}, sourcesErr
	}

	drop := make(map[string]bool, len(opts.DropStoryIDs))
	for _, id := range opts.DropStoryIDs {
		drop[id] = true
	}
	pagesByStory := make(map[string]int, len(proj.StoryPages))
	for i, page := range proj.StoryPages {
		pagesByStory[page.StoryID] = i
	}

	state := snapshotv1.State{}
	var articles snapshotcontract.Articles
	var stories snapshotcontract.Stories
	var rankings snapshotcontract.Rankings
	articleSeq := 0
	for _, story := range proj.Stories {
		if drop[story.ID] {
			continue
		}
		pageIndex, hasPage := pagesByStory[story.ID]
		articleIDs := []string{}
		if hasPage {
			for _, article := range proj.StoryPages[pageIndex].Articles {
				articleSeq++
				id := fmt.Sprintf("fixture-article-%03d", articleSeq)
				articles.Articles = append(articles.Articles, snapshotcontract.Article{
					ID:          id,
					SourceID:    article.SourceID,
					URL:         article.URL,
					Title:       article.Title,
					Summary:     story.Summary,
					PublishedAt: article.PublishedAt,
				})
				articleIDs = append(articleIDs, id)
			}
			page := proj.StoryPages[pageIndex]
			if len(page.Articles) == 0 && page.SourceURL != "" {
				// A single-source story page carries no article listing (the
				// archive card links straight to the publisher), but the v1
				// contract still needs the story to resolve articles;
				// synthesize the page's own source as its single article.
				articleSeq++
				id := fmt.Sprintf("fixture-article-%03d", articleSeq)
				sourceID := strings.ToLower(strings.ReplaceAll(page.Source, " ", "-"))
				if sourceID == "" {
					sourceID = "fixture-source"
				}
				articles.Articles = append(articles.Articles, snapshotcontract.Article{
					ID:          id,
					SourceID:    sourceID,
					URL:         page.SourceURL,
					Title:       story.Title,
					Summary:     story.Summary,
					PublishedAt: story.FirstPublishedAt,
				})
				articleIDs = append(articleIDs, id)
			}
		}
		competition := ""
		if len(story.Leagues) > 0 {
			competition = story.Leagues[0]
		}
		entityIDs := []string{}
		if hasPage {
			entityIDs = append(entityIDs, proj.StoryPages[pageIndex].People...)
			entityIDs = append(entityIDs, proj.StoryPages[pageIndex].Tags...)
		}
		stories.Stories = append(stories.Stories, snapshotcontract.Story{
			ID:               story.ID,
			Headline:         story.Title,
			Summary:          story.Summary,
			FirstPublishedAt: story.FirstPublishedAt,
			LastPublishedAt:  story.LastPublishedAt,
			ArticleIDs:       articleIDs,
			CompetitionID:    competition,
			TeamIDs:          story.Teams,
			EntityIDs:        entityIDs,
			Evidence:         story.EvidenceLevel,
			Image:            story.Image,
		})
		rankings.Rankings = append(rankings.Rankings, snapshotcontract.RankedStory{
			StoryID: story.ID,
			Rank:    len(rankings.Rankings) + 1,
			Score:   story.Score,
		})
	}
	state.Articles = articles
	state.Stories = stories
	rankings.DataAsOf = proj.GeneratedAt
	state.Rankings = rankings

	for _, competition := range proj.Competitions {
		state.Competitions.Competitions = append(state.Competitions.Competitions, snapshotcontract.Competition{
			ID:              competition.ID,
			Name:            competition.Name,
			LastPublishedAt: competition.LastPublishedAt,
		})
	}
	seenTeams := map[string]bool{}
	for _, team := range proj.Teams {
		seenTeams[team.Slug] = true
		state.Teams.Teams = append(state.Teams.Teams, snapshotcontract.Team{
			Slug:          team.Slug,
			Name:          team.Name,
			ShortName:     team.ShortName,
			Abbreviation:  team.Abbreviation,
			CompetitionID: team.League,
			Conference:    team.Conference,
			Division:      team.Division,
		})
	}
	// Stories reference teams by registry slug; a fixture whose team index
	// predates the registry carries alias slugs. The reference must resolve,
	// so a missing slug travels as a bare registry entry (the projection
	// resolves team metadata from the configured registry, never from this
	// document).
	for _, story := range proj.Stories {
		for _, slug := range story.Teams {
			if seenTeams[slug] || slug == "" {
				continue
			}
			seenTeams[slug] = true
			state.Teams.Teams = append(state.Teams.Teams, snapshotcontract.Team{Slug: slug, Name: slug})
		}
	}
	for _, person := range proj.People {
		state.Entities.People = append(state.Entities.People, snapshotcontract.Person{Slug: person.Slug, Name: person.Name})
	}
	for _, tag := range proj.Tags {
		state.Entities.Tags = append(state.Entities.Tags, snapshotcontract.Tag{Slug: tag.Slug, Name: tag.Name})
	}
	// The committed source directory carries one entry per configured feed.
	// A publisher-level entry travels alongside so fixtures whose articles
	// reference the publisher instead of an individual feed still resolve
	// their references (the fixture corpus predates feed-level source IDs).
	seenSources := map[string]bool{}
	for _, publisher := range sources.Publishers {
		for _, item := range publisher.Items {
			if seenSources[item.ID] {
				continue
			}
			seenSources[item.ID] = true
			entry := snapshotcontract.Source{
				ID:          item.ID,
				Name:        item.Name,
				Publication: publisher.Name,
				URL:         item.URL,
			}
			if item.Logo != nil {
				entry.Logo = &snapshotcontract.SourceLogo{URL: item.Logo.URL, Width: item.Logo.Width, Height: item.Logo.Height}
			}
			state.Sources.Sources = append(state.Sources.Sources, entry)
		}
	}
	// Stories carry their publisher list; a fixture whose articles reference
	// a publisher the source directory does not list still resolves.
	for _, story := range proj.Stories {
		for _, publisher := range story.Publishers {
			if seenSources[publisher.ID] || publisher.ID == "" {
				continue
			}
			seenSources[publisher.ID] = true
			state.Sources.Sources = append(state.Sources.Sources, snapshotcontract.Source{
				ID:          publisher.ID,
				Name:        publisher.Name,
				Publication: publisher.Name,
				URL:         publisher.URL,
			})
		}
	}
	// Article source references the source directory does not carry at all
	// (fixture corpora predate the feed-level source IDs) resolve through a
	// synthesized entry named as the fixture itself renders it.
	for _, page := range proj.StoryPages {
		for _, article := range page.Articles {
			if seenSources[article.SourceID] || article.SourceID == "" {
				continue
			}
			seenSources[article.SourceID] = true
			state.Sources.Sources = append(state.Sources.Sources, snapshotcontract.Source{
				ID:          article.SourceID,
				Name:        article.SourceName,
				Publication: article.SourceName,
				URL:         article.URL,
			})
		}
	}
	// Committed feed health: the fixture run-health shape maps onto the
	// committed status vocabulary; rows never fetched (not_checked) have no
	// committed representation and are omitted, exactly like a producer that
	// only commits health it actually observed.
	for _, feed := range feeds.Feeds {
		status, ok := committedStatus(feed.Status)
		if !ok {
			continue
		}
		// A health row must resolve against the committed source directory:
		// the projected sources.json is rebuilt from the site revision's
		// configuration, so a fixture row whose feed is absent from the
		// fixture source directory travels as a source entry of its own.
		if !seenSources[feed.SourceID] && feed.SourceID != "" {
			seenSources[feed.SourceID] = true
			state.Sources.Sources = append(state.Sources.Sources, snapshotcontract.Source{
				ID:   feed.SourceID,
				Name: feed.Name,
				URL:  feed.URL,
			})
		}
		state.FeedHealth.GeneratedAt = feeds.GeneratedAt
		state.FeedHealth.Sources = append(state.FeedHealth.Sources, snapshotcontract.FeedHealth{
			SourceID:    feed.SourceID,
			LastFetchAt: feed.LastChecked,
			Status:      status,
			Items:       feed.EntriesTotal,
		})
	}
	state.Heartbeat = snapshotcontract.Heartbeat{
		GeneratedAt: feeds.GeneratedAt,
		// The committed state anchor the producer stamps (issue #580 /
		// SNAP-11): the newest ingest result this state reflects.
		LastSuccessfulIngestAt: proj.GeneratedAt,
		DataAsOf:               proj.GeneratedAt,
		Stories:                len(stories.Stories),
		Articles:               len(articles.Articles),
	}

	if opts.ImagePath != "" && len(stories.Stories) > 0 {
		image, err := newFixtureImage(opts.ImagePath)
		if err != nil {
			return snapshotv1.State{}, err
		}
		if state.Media == nil {
			state.Media = map[string][]byte{}
		}
		state.Media[image.variant.Path] = image.bytes
		stories.Stories[0].Image = image.image
		state.Stories = stories
	}

	generatedAt, err := time.Parse(time.RFC3339, proj.GeneratedAt)
	if err != nil {
		return snapshotv1.State{}, fmt.Errorf("fixturegen: generatedAt: %w", err)
	}
	state.Generation = snapshotv1.Generation{
		GeneratedAt:            proj.GeneratedAt,
		DataAsOf:               proj.GeneratedAt,
		LastSuccessfulIngestAt: state.Heartbeat.GeneratedAt,
		ExpiresAt:              generatedAt.AddDate(0, 0, 14).Format(time.RFC3339),
		StateRevision:          feeds.RunID,
	}
	if mediaDir != "" {
		if err := addMediaDir(&state, mediaDir); err != nil {
			return snapshotv1.State{}, err
		}
	}
	return state, nil
}

// committedStatus maps the fixture run-health status vocabulary onto the
// committed feed-health vocabulary (feedStatusFromCommitted on the read
// side). not_checked has no committed representation.
func committedStatus(status string) (string, bool) {
	switch status {
	case "healthy":
		return "ok", true
	case "no_updates":
		return "stale", true
	case "failed":
		return "error", true
	case "disabled":
		return "disabled", true
	default:
		return "", false
	}
}

// fixtureImage is one synthesized photograph: the committed image document,
// its prepared variant and the member bytes.
type fixtureImage struct {
	image   *snapshotcontract.StoryImage
	variant snapshotcontract.ImageVariant
	bytes   []byte
}

// fixtureImage turns a fixture photograph into the committed image document
// and its content-addressed media member.
func newFixtureImage(path string) (fixtureImage, error) {
	var out fixtureImage
	// #nosec G304 -- caller-supplied fixture path (test infrastructure).
	data, err := os.ReadFile(path)
	if err != nil {
		return out, fmt.Errorf("fixturegen: image %s: %w", path, err)
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	mime, width, height, err := probeImage(data)
	if err != nil {
		return out, err
	}
	// The archive member layout is content-addressed with the first 32 hex
	// characters of the digest (mediaMemberRe in the v1 validator).
	name := digest[:32] + "." + extOfMIME(mime)
	out.bytes = data
	out.variant = snapshotcontract.ImageVariant{
		Path:     "media/" + name,
		Width:    width,
		Height:   height,
		Bytes:    int64(len(data)),
		MIMEType: mime,
	}
	out.image = &snapshotcontract.StoryImage{
		URL:             "https://media.synthetic.test/" + name,
		Width:           width,
		Height:          height,
		Attribution:     "Fixture photograph",
		Transformations: []string{"resize"},
		SourceID:        "fixture",
		SourceName:      "Fixture Wire",
		ArticleURL:      "https://synthetic-news.test/story",
		Provenance:      "media_content",
		Delivery:        "local",
		Variants:        []snapshotcontract.ImageVariant{out.variant},
	}
	return out, nil
}

func probeImage(data []byte) (mime string, width, height int, err error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", 0, 0, fmt.Errorf("fixturegen: unsupported image format: %w", err)
	}
	switch format {
	case "jpeg":
		mime = "image/jpeg"
	case "png":
		mime = "image/png"
	default:
		return "", 0, 0, fmt.Errorf("fixturegen: unsupported image format %q", format)
	}
	return mime, cfg.Width, cfg.Height, nil
}

func extOfMIME(mime string) string {
	switch mime {
	case "image/jpeg":
		return "jpg"
	case "image/png":
		return "png"
	default:
		return "bin"
	}
}

func addMediaDir(state *snapshotv1.State, dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("fixturegen: media dir: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		// #nosec G304 -- the entry name comes from the fixture media directory listing.
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return fmt.Errorf("fixturegen: media %s: %w", entry.Name(), err)
		}
		if state.Media == nil {
			state.Media = map[string][]byte{}
		}
		state.Media["media/"+entry.Name()] = data
	}
	return nil
}

func readSubstituted(path string, opts Options) ([]byte, error) {
	// #nosec G304 -- caller-supplied fixture path (test infrastructure).
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("fixturegen: %s: %w", path, err)
	}
	if len(opts.Substitute) == 0 {
		return data, nil
	}
	replacer := strings.NewReplacer(pairs(opts.Substitute)...)
	return []byte(replacer.Replace(string(data))), nil
}

func pairs(substitute map[string]string) []string {
	out := make([]string, 0, len(substitute)*2)
	for from, to := range substitute {
		out = append(out, from, to)
	}
	return out
}

// FixtureSubstitution is the demo-marker rewrite the fixture build always
// applied: no demo marker may reach a packaged artifact or a rendered page
// (issue #459 keeps the demo-leakage gate on both paths). The headline
// rewrites keep the synthesized page slugs at the historical synthetic
// names, because a v1 projection derives story slugs from the headline.
// A new demo marker added to domain.DemoMarkers without a rewrite here fails
// loudly: the v1 member scan rejects the packaged artifact.
func FixtureSubstitution() map[string]string {
	return map[string]string{
		"example.com": "synthetic-news.test",
		"seed-run-":   "synthetic-run-",

		"top-free-agents-2024":      "synthetic-alpha-story",
		"pro-bowl-2025-format":      "synthetic-beta-story",
		"preseason-week-1-overview": "synthetic-gamma-story",

		"Top free agents 2024: Complete player movement tracker": "Synthetic Alpha Story",
		// The page headline is the lead article's title, so the slug follows
		// it; the article title carries the same synthetic name.
		"Top free agents 2024: Every signing, trade": "Synthetic Alpha Story",
		"Pro Bowl Game 2025 format changes":          "Synthetic Beta Story",
		"2024 NFL preseason Week 1 outlook":          "Synthetic Gamma Story",
	}
}

// BuildArtifact writes the synthesized artifact to outPath.
func BuildArtifact(dataDir string, mediaDir string, opts Options, outPath string) (snapshotcontract.Manifest, error) {
	state, err := FromProjection(dataDir, mediaDir, opts)
	if err != nil {
		return snapshotcontract.Manifest{}, err
	}
	return snapshotv1.Build(state, outPath)
}
