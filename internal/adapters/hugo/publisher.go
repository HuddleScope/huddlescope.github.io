// Package hugo provides a concrete StoryPagePublisher that renders and commits story pages as Hugo content files.
package hugo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// generatorValue is the front-matter field value identifying pages generated
// by huddlescope.
const generatorValue = "huddlescope"

// generatorMarker is the full front-matter line identifying generated pages.
// Stale cleanup only ever deletes files carrying this marker, so
// hand-authored pages and test fixtures are never removed.
const generatorMarker = "generator: " + generatorValue

// Publisher implements domain.StoryPagePublisher by writing a story detail page as a Hugo content file.
type Publisher struct {
	OutDir  string
	BaseURL string
}

// Publish writes the story detail page as a Markdown file with YAML front-matter.
func (p *Publisher) Publish(ctx context.Context, page domain.StoryDetailPage) error {
	// Validate inputs
	if p.OutDir == "" {
		return fmt.Errorf("OutDir must not be empty")
	}
	if page.Path == "" || page.Slug == "" {
		return fmt.Errorf("page Path and Slug must not be empty")
	}

	// Render the content
	markdown, err := RenderMarkdown(page, p.BaseURL)
	if err != nil {
		return fmt.Errorf("render failed: %w", err)
	}

	// Compute output path: OutDir is the Hugo content directory (e.g. web/content)
	slug := string(page.Slug)
	outPath := filepath.Join(p.OutDir, "stories", slug+".md")

	// Ensure directory exists
	if err := os.MkdirAll(filepath.Dir(outPath), 0o750); err != nil {
		return fmt.Errorf("mkdir failed: %w", err)
	}

	// Write atomically: temp file then rename
	tmpPath := outPath + ".tmp"
	// #nosec G306: published story content is public static site content and must stay world-readable
	if err := os.WriteFile(tmpPath, markdown, 0o644); err != nil {
		return fmt.Errorf("temp write failed: %w", err)
	}

	if err := os.Rename(tmpPath, outPath); err != nil {
		// Clean up temp on failure
		_ = os.Remove(tmpPath)
		return fmt.Errorf("rename failed: %w", err)
	}

	return nil
}

// RenderMarkdown produces the Markdown content with YAML front-matter.
func RenderMarkdown(page domain.StoryDetailPage, baseURL string) ([]byte, error) {
	var buf strings.Builder

	// YAML front-matter
	fmt.Fprintf(&buf, "---\n")
	fmt.Fprintf(&buf, "title: %s\n", yamlString(page.Headline))
	fmt.Fprintf(&buf, "slug: %s\n", yamlString(string(page.Slug)))
	// storyID renders the stable, representative-derived PageKey (issue #26, D1).
	// The internal group hash (page.StoryID) is an opaque implementation detail
	// and is not published.
	storyID := string(page.PageKey)
	if storyID == "" {
		// Backward compatibility: if PageKey is not set (e.g. a legacy page
		// built before issue #26), fall back to the internal StoryID.
		storyID = page.StoryID
	}
	fmt.Fprintf(&buf, "storyID: %s\n", yamlString(storyID))
	fmt.Fprintf(&buf, "description: %s\n", yamlString(page.Headline))
	fmt.Fprintf(&buf, "source: multi\n")
	fmt.Fprintf(&buf, "canonical: %s\n", yamlString(string(page.Path)))
	// status front-matter (issue #26, AC-2): only rendered when non-active so
	// the default (active) page is byte-identical to pre-issue #26 output.
	if page.Status != "" && page.Status != domain.StatusActive {
		fmt.Fprintf(&buf, "status: %s\n", yamlString(string(page.Status)))
	}
	// aliases front-matter (Hugo-native redirect front-matter; issue #26, D7).
	// Capped at MaxAliases to keep front-matter bounded for large merges.
	if len(page.Aliases) > 0 {
		fmt.Fprintf(&buf, "aliases:\n")
		for i, a := range page.Aliases {
			if i >= maxAliases {
				break
			}
			fmt.Fprintf(&buf, "  - %s\n", yamlString(string(a.Slug)))
		}
	}
	// teams taxonomy (issue #266): only rendered when set, so a page without
	// teams is byte-identical to earlier output.
	if len(page.Teams) > 0 {
		fmt.Fprintf(&buf, "teams:\n")
		for _, t := range page.Teams {
			fmt.Fprintf(&buf, "  - %s\n", yamlString(t))
		}
	}
	// Competitions the story concerns (issue #313), primary first: the
	// league sections list and label the page from them. Rendered only when
	// set, so a page without membership is byte-identical to earlier output.
	if len(page.Leagues) > 0 {
		fmt.Fprintf(&buf, "leagues:\n")
		for _, l := range page.Leagues {
			fmt.Fprintf(&buf, "  - %s\n", yamlString(l))
		}
	}
	// people / tags taxonomies (issues #264/#265): slugs only, rendered only
	// when set.
	for _, tax := range []struct {
		key  string
		refs []domain.EntityRef
	}{{"people", page.People}, {"tags", page.Tags}} {
		if len(tax.refs) == 0 {
			continue
		}
		fmt.Fprintf(&buf, "%s:\n", tax.key)
		for _, r := range tax.refs {
			fmt.Fprintf(&buf, "  - %s\n", yamlString(r.Slug))
		}
	}
	// Story-level evidence (issue #341): the state and stable reason codes
	// the homepage card uses, rendered only when resolved.
	if page.Evidence != nil {
		fmt.Fprintf(&buf, "evidence: %s\n", yamlString(page.Evidence.State.String()))
		if len(page.Evidence.Reasons) > 0 {
			fmt.Fprintf(&buf, "evidenceReasons:\n")
			for _, r := range page.Evidence.Reasons {
				fmt.Fprintf(&buf, "  - %s\n", yamlString(r))
			}
		}
	}
	// Representative image (issue #321): rendered only when the story has
	// an eligible image, so a page without one is byte-identical to earlier
	// output. Metadata and provenance only; the image itself is never copied.
	if img := page.Image; img != nil {
		fmt.Fprintf(&buf, "image:\n")
		fmt.Fprintf(&buf, "  url: %s\n", yamlString(img.URL))
		if img.Width > 0 {
			fmt.Fprintf(&buf, "  width: %d\n", img.Width)
		}
		if img.Height > 0 {
			fmt.Fprintf(&buf, "  height: %d\n", img.Height)
		}
		if img.Credit != "" {
			fmt.Fprintf(&buf, "  credit: %s\n", yamlString(img.Credit))
		}
		if img.License != "" {
			fmt.Fprintf(&buf, "  license: %s\n", yamlString(img.License))
		}
		fmt.Fprintf(&buf, "  attribution: %s\n", yamlString(img.Attribution))
		if len(img.Transformations) > 0 {
			fmt.Fprintf(&buf, "  transformations:\n")
			for _, t := range img.Transformations {
				fmt.Fprintf(&buf, "    - %s\n", yamlString(t))
			}
		}
		fmt.Fprintf(&buf, "  sourceId: %s\n", yamlString(img.SourceID))
		fmt.Fprintf(&buf, "  source: %s\n", yamlString(img.SourceName))
		fmt.Fprintf(&buf, "  articleURL: %s\n", yamlString(img.ArticleURL))
		fmt.Fprintf(&buf, "  provenance: %s\n", yamlString(string(img.Provenance)))
		// Issue #322: how the site may show it, and the prepared copies.
		if img.Delivery != "" {
			fmt.Fprintf(&buf, "  delivery: %s\n", yamlString(img.Delivery))
		}
		if len(img.Variants) > 0 {
			fmt.Fprintf(&buf, "  variants:\n")
			for _, v := range img.Variants {
				fmt.Fprintf(&buf, "    - path: %s\n", yamlString(v.Path))
				fmt.Fprintf(&buf, "      width: %d\n", v.Width)
				fmt.Fprintf(&buf, "      height: %d\n", v.Height)
				fmt.Fprintf(&buf, "      bytes: %d\n", v.Bytes)
				fmt.Fprintf(&buf, "      mimeType: %s\n", yamlString(v.MIMEType))
			}
		}
	}
	fmt.Fprintf(&buf, "generator: %s\n", generatorValue)
	fmt.Fprintf(&buf, "firstPublished: %s\n", formatTime(page.FirstPublishedAt))
	fmt.Fprintf(&buf, "lastPublished: %s\n", formatTime(page.LastPublishedAt))
	fmt.Fprintf(&buf, "firstSeen: %s\n", formatTime(page.FirstSeenAt))
	fmt.Fprintf(&buf, "articles:\n")

	// Article entries
	for _, art := range page.Articles {
		fmt.Fprintf(&buf, "  - source: %s\n", yamlString(art.SourceName))
		fmt.Fprintf(&buf, "    sourceURL: %s\n", yamlString(art.URL))
		fmt.Fprintf(&buf, "    title: %s\n", yamlString(art.Title))
		fmt.Fprintf(&buf, "    published: %s\n", formatTime(art.PublishedAt))
	}

	fmt.Fprintf(&buf, "---\n\n")

	// Content body
	// Archive banner (issue #26, AC-2): rendered when the story is archived or closed.
	if page.Status == domain.StatusArchived || page.Status == domain.StatusClosed {
		fmt.Fprintf(&buf, "> **This story is archived.** Reporting on this story is no longer being tracked.\n\n")
	}

	fmt.Fprintf(&buf, "# %s\n\n", page.Headline)
	fmt.Fprintf(&buf, "This page aggregates reporting from multiple sources on this story.\n\n")
	fmt.Fprintf(&buf, "## Reporting Sources\n\n")

	for _, art := range page.Articles {
		fmt.Fprintf(&buf, "### %s\n\n", art.SourceName)
		fmt.Fprintf(&buf, "**Title:** [%s](%s)\n\n", art.Title, art.URL)
		fmt.Fprintf(&buf, "**Published:** %s\n\n", formatTime(art.PublishedAt))
		fmt.Fprintf(&buf, "[View original article](%s)\n\n", art.URL)
	}

	// Merged-from section (issue #26, AC-2): lists the identities of stories
	// that were merged into this one.
	if len(page.Aliases) > 0 {
		fmt.Fprintf(&buf, "## Merged From\n\n")
		for i, a := range page.Aliases {
			if i >= maxAliases {
				break
			}
			fmt.Fprintf(&buf, "- %s\n", a.Slug)
		}
		fmt.Fprintf(&buf, "\n")
	}

	fmt.Fprintf(&buf, "## Story Timeline\n\n")
	fmt.Fprintf(&buf, "- First published: %s\n", formatTime(page.FirstPublishedAt))
	fmt.Fprintf(&buf, "- Last published: %s\n", formatTime(page.LastPublishedAt))

	if baseURL != "" {
		fmt.Fprintf(&buf, "\n[Back to stories](%s)\n", baseURL+"/stories/")
	}

	return []byte(buf.String()), nil
}

// maxAliases caps the number of aliases rendered in front-matter and body to
// keep output bounded for very large merges (issue #26, risk #3).
const maxAliases = 20

// formatTime produces a stable formatted time string.
func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

// escapeYamlString escapes a string for use inside YAML double-quoted strings.
func escapeYamlString(s string) string {
	// Simple escaping: replace backslash, double-quote, newline
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "\"", "\\\"")
	s = strings.ReplaceAll(s, "\n", "\\n")
	return s
}

// yamlString renders a string as a YAML double-quoted scalar so values with
// colons, leading indicators, quotes or empty strings round-trip unchanged.
func yamlString(s string) string {
	return "\"" + escapeYamlString(s) + "\""
}

// CleanupStale removes generated story pages whose slugs are no longer part of
// the published set. Only files carrying the generator marker are deleted;
// _index.md, hand-authored pages and unparseable files are always kept.
// It returns an error describing per-file failures so callers can report them
// without failing the export.
func (p *Publisher) CleanupStale(ctx context.Context, pages []domain.StoryDetailPage) error {
	if p.OutDir == "" {
		return fmt.Errorf("OutDir must not be empty")
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	storiesDir := filepath.Join(p.OutDir, "stories")
	entries, err := os.ReadDir(storiesDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // directory does not exist yet; nothing to clean
		}
		return fmt.Errorf("read stories dir failed: %w", err)
	}

	current := make(map[string]bool, len(pages))
	for _, page := range pages {
		current[string(page.Slug)] = true
	}

	var errs []error
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".md") || name == "_index.md" {
			continue // collection index and non-markdown files are never touched
		}
		slug := strings.TrimSuffix(name, ".md")
		if current[slug] {
			continue // still part of the published set
		}

		// #nosec G304: path is OutDir + entry name from os.ReadDir of that same directory, both operator-controlled
		data, err := os.ReadFile(filepath.Join(storiesDir, name))
		if err != nil {
			errs = append(errs, fmt.Errorf("stale cleanup: read %s failed: %w", name, err))
			continue
		}
		if !hasGeneratorMarker(data) {
			continue // hand-authored or fixture page; keep
		}
		if err := os.Remove(filepath.Join(storiesDir, name)); err != nil {
			errs = append(errs, fmt.Errorf("stale cleanup: remove %s failed: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

// hasGeneratorMarker reports whether the YAML front-matter block of a Markdown
// document contains the generator marker line. Files without a front-matter
// block or without the marker are considered non-generated.
func hasGeneratorMarker(data []byte) bool {
	text := string(data)
	if !strings.HasPrefix(text, "---\n") {
		return false
	}
	rest := text[4:]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return false
	}
	block := rest[:end]
	for _, line := range strings.Split(block, "\n") {
		if strings.TrimSpace(line) == generatorMarker {
			return true
		}
	}
	return false
}

// NoopPublisher is a no-op publisher for testing or offline scenarios.
type NoopPublisher struct{}

func (p *NoopPublisher) Publish(ctx context.Context, page domain.StoryDetailPage) error {
	// No-op: in production, this would commit to Hugo or CMS
	return nil
}

// NewPublisher creates a new Publisher with the given output directory and base URL.
func NewPublisher(outDir, baseURL string) *Publisher {
	return &Publisher{
		OutDir:  outDir,
		BaseURL: baseURL,
	}
}
