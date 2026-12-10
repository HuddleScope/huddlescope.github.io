package application

// StoryPageResult represents the result of the story page projection of a
// published snapshot (issue #456 / SNAP-07). The story pages are no longer
// written as Markdown files: they are projected into the snapshot itself
// (domain.Snapshot.StoryPages) and rendered by the Hugo stories content
// adapter, so the export only reports how many pages the projection carried.
type StoryPageResult struct {
	// PagesBuilt is the number of story groups that own a page reference
	// (domain.StoryPageRefs): a group that lost the slug collision or has no
	// article with a URL owns no page.
	PagesBuilt int
	// PagesPublished is the number of pages in the projection
	// (domain.Snapshot.StoryPages).
	PagesPublished int
	// FailedStories is the number of owned pages the projection could not
	// carry. The projection is derived from the same committed state as the
	// story cards, so an owned page is always projected; the count exists
	// for the export summary contract (issue #262).
	FailedStories int
	// Errors lists projection failures, if any ever occur.
	Errors []error
	// Failures lists the story pages the projection could not carry, with
	// the reason (issue #262).
	Failures []QuarantinedStory
}
