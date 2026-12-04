package domain

// ImageCoverageReport describes, per source, how the published stories got
// their optional images in one export (issue #324 / BRAND-12): how many of
// the source's articles carried an image, how many of those the current
// policy admits and can deliver, which stories selected one and whether it
// reached the site. It holds counts and source IDs only, no URL or secret.
//
// Coverage is evidence, not a gate: zero images is a valid outcome and never
// fails an export.
type ImageCoverageReport struct {
	// Stories is the number of published homepage stories.
	Stories int `json:"stories"`
	// StoriesWithImage is how many of them are published with an image.
	StoriesWithImage int `json:"stories_with_image"`
	// Sources is keyed by normalized source ID. Only sources with at least
	// one article in a published story appear.
	Sources map[string]SourceImageCoverage `json:"sources,omitempty"`
}

// SourceImageCoverage is one source's line of an ImageCoverageReport.
type SourceImageCoverage struct {
	// Articles is the number of the source's articles in published stories.
	Articles int `json:"articles"`
	// Discovered counts those articles that carry at least one stored image
	// candidate, before any policy is applied.
	Discovered int `json:"discovered"`
	// Eligible counts those articles with at least one image the current
	// policy admits and the export can deliver.
	Eligible int `json:"eligible"`
	// Selected counts the stories whose representative image came from the
	// source.
	Selected int `json:"selected"`
	// Delivered counts the stories published with the source's image.
	Delivered int `json:"delivered"`
	// Failed is Selected minus Delivered: selected images that could not be
	// prepared or delivered, whose stories were published as text.
	Failed int `json:"failed"`
}

// NewImageCoverage builds the coverage report of the published stories.
// groups gives each published story's articles (by story ID), discovered
// reports whether an article ID carried a stored image candidate, and
// selected maps a story ID to the source ID of its selected representative
// image (before delivery). Stories without a group are counted, but
// contribute no article.
func NewImageCoverage(published []SnapshotStory, groups map[string]StoryGroup, discovered func(articleID string) bool, selected map[string]string) ImageCoverageReport {
	r := ImageCoverageReport{Stories: len(published)}
	line := func(id string) SourceImageCoverage {
		if r.Sources == nil {
			r.Sources = map[string]SourceImageCoverage{}
		}
		return r.Sources[id]
	}
	for _, st := range published {
		for _, a := range groups[st.ID].Articles {
			id := NormalizeSourceID(a.SourceID)
			c := line(id)
			c.Articles++
			if discovered != nil && discovered(a.ID) {
				c.Discovered++
			}
			if len(a.Images) > 0 {
				c.Eligible++
			}
			r.Sources[id] = c
		}
		if src, ok := selected[st.ID]; ok && src != "" {
			id := NormalizeSourceID(src)
			c := line(id)
			c.Selected++
			if st.Image != nil && NormalizeSourceID(st.Image.SourceID) == id {
				c.Delivered++
			} else {
				c.Failed++
			}
			r.Sources[id] = c
		}
		if st.Image != nil {
			r.StoriesWithImage++
		}
	}
	return r
}
