package sqlite

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #321: image metadata is persisted with the story row (story_data),
// bounded, optional and compatible with rows written before it.

func storedTestImage(name string) domain.ImageCandidate {
	return domain.ImageCandidate{
		URL: "https://img.example.com/" + name + ".jpg", ArticleURL: "https://example.com/img-1",
		SourceID: "cbs", Width: 1200, Height: 675, Credit: "Jane Doe / AP", License: "© AP",
		MIMEType: "image/jpeg", Provenance: domain.ImageFromMediaContent,
		Attribution: "Photo: CBS", Transformations: []string{domain.ImageTransformResize},
	}
}

func imageTestStory() domain.Story {
	return domain.Story{
		ID: "img-1", Title: "Chiefs sign veteran guard", Source: "cbs", PublishedAt: now(),
		Summary: "The Chiefs signed a veteran guard.", URL: "https://example.com/img-1",
		GUID: "guid-img-1", DedupeKey: "cbs|guid-img-1",
	}
}

func listedImages(t *testing.T, repo *Repository, id string) []domain.ImageCandidate {
	t.Helper()
	stories, err := repo.List()
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	for _, s := range stories {
		if s.ID == id {
			return s.Images
		}
	}
	t.Fatalf("story %s not found", id)
	return nil
}

func TestUpsert_ImageMetadataLifecycle(t *testing.T) {
	repo, err := NewRepository("")
	if err != nil {
		t.Fatalf("NewRepository() error = %v", err)
	}
	defer func() { _ = repo.Close() }()

	// Insert with an image: round trip of every metadata field.
	story := imageTestStory()
	story.Images = []domain.ImageCandidate{storedTestImage("first")}
	if st, err := repo.Upsert(story); err != nil || st != domain.UpsertCreated {
		t.Fatalf("insert: status=%v err=%v", st, err)
	}
	got := listedImages(t, repo, story.ID)
	if !domain.ImagesEqual(got, story.Images) {
		t.Fatalf("round trip:\n got %+v\nwant %+v", got, story.Images)
	}

	// Same copy again: unchanged.
	if st, _ := repo.Upsert(story); st != domain.UpsertUnchanged {
		t.Errorf("identical upsert status = %v, want unchanged", st)
	}

	// Image-only update: counted as an update and stored.
	updated := story
	updated.Images = []domain.ImageCandidate{storedTestImage("second")}
	if st, err := repo.Upsert(updated); err != nil || st != domain.UpsertUpdated {
		t.Fatalf("image-only update: status=%v err=%v", st, err)
	}
	if got := listedImages(t, repo, story.ID); len(got) != 1 || got[0].URL != updated.Images[0].URL {
		t.Fatalf("after image-only update: %+v", got)
	}

	// Transient miss (copy without images, policy still allowing): kept.
	miss := story
	miss.Images = nil
	if st, _ := repo.Upsert(miss); st != domain.UpsertUnchanged {
		t.Errorf("transient miss status = %v, want unchanged", st)
	}
	if got := listedImages(t, repo, story.ID); len(got) != 1 || got[0].URL != updated.Images[0].URL {
		t.Fatalf("transient miss erased stored images: %+v", got)
	}

	// Revoked permission (authoritative empty copy): removed.
	revoked := story
	revoked.Images = nil
	revoked.ImagesAuthoritative = true
	if st, _ := repo.Upsert(revoked); st != domain.UpsertUpdated {
		t.Errorf("revocation status = %v, want updated", st)
	}
	if got := listedImages(t, repo, story.ID); got != nil {
		t.Fatalf("revoked images still stored: %+v", got)
	}
}

func TestUpsert_ImagesOnDedupePath(t *testing.T) {
	repo, err := NewRepository("")
	if err != nil {
		t.Fatalf("NewRepository() error = %v", err)
	}
	defer func() { _ = repo.Close() }()

	story := imageTestStory()
	if _, err := repo.Upsert(story); err != nil {
		t.Fatal(err)
	}
	// Same dedupe key, new story key (edited title): images arrive.
	edited := story
	edited.ID = "img-1-edited"
	edited.Images = []domain.ImageCandidate{storedTestImage("dedupe")}
	if st, err := repo.Upsert(edited); err != nil || st != domain.UpsertUpdated {
		t.Fatalf("dedupe image update: status=%v err=%v", st, err)
	}
	// The deduped row now carries the incoming copy's images, under the
	// row's stored story ID (issue #484: an update never adopts the copy's
	// recomputed ID).
	if got := listedImages(t, repo, story.ID); len(got) != 1 || got[0].URL != edited.Images[0].URL {
		t.Fatalf("dedupe path images = %+v", got)
	}
	// Transient miss on the dedupe path keeps them.
	edited.Images = nil
	if st, _ := repo.Upsert(edited); st != domain.UpsertUnchanged {
		t.Errorf("dedupe transient miss status = %v, want unchanged", st)
	}
	if got := listedImages(t, repo, story.ID); len(got) != 1 {
		t.Fatalf("dedupe transient miss erased images: %+v", got)
	}
}

func TestUpsert_LegacyRowWithoutImages(t *testing.T) {
	repo, err := NewRepository("")
	if err != nil {
		t.Fatalf("NewRepository() error = %v", err)
	}
	defer func() { _ = repo.Close() }()

	story := imageTestStory()
	if _, err := repo.Upsert(story); err != nil {
		t.Fatal(err)
	}
	// Simulate a row written before issue #321: story_data without the key
	// (and a hand-written legacy payload with an unsafe image is bounded).
	legacy := `{"id":"img-1","title":"chiefs sign veteran guard","source":"cbs",` +
		`"publishedAt":"` + now().Format("2006-01-02T15:04:05Z") + `","summary":"s","url":"https://example.com/img-1",` +
		`"firstSeenAt":"` + now().Format("2006-01-02T15:04:05Z") + `","updatedAt":"` + now().Format("2006-01-02T15:04:05Z") + `"}`
	if _, err := repo.DB().Exec(`UPDATE stories SET story_data = ? WHERE story_key = ?`, legacy, story.ID); err != nil {
		t.Fatal(err)
	}
	if got := listedImages(t, repo, story.ID); got != nil {
		t.Fatalf("legacy row images = %+v, want none", got)
	}
	// A later fetch adds images to the legacy row.
	story.Images = []domain.ImageCandidate{storedTestImage("late")}
	if st, err := repo.Upsert(story); err != nil || st != domain.UpsertUpdated {
		t.Fatalf("image backfill on legacy row: status=%v err=%v", st, err)
	}
	if got := listedImages(t, repo, story.ID); len(got) != 1 {
		t.Fatalf("legacy row did not get images: %+v", got)
	}
}

// TestRetentionRoundTrip_KeepsImageMetadata: retention export/import moves
// story_data verbatim, so archived stories keep their image metadata.
func TestRetentionRoundTrip_KeepsImageMetadata(t *testing.T) {
	db := newRetentionTestDB(t)
	old := oldDateStr(t, 120)
	if _, err := seedStory(db, "img-s", "Story with image", old); err != nil {
		t.Fatal(err)
	}
	story := imageTestStory()
	story.Images = []domain.ImageCandidate{storedTestImage("archived")}
	data, err := story.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE stories SET story_data = ? WHERE story_key = ?`, string(data), "img-s"); err != nil {
		t.Fatal(err)
	}

	outPath := filepath.Join(t.TempDir(), "pkg.tar.gz")
	if _, err := exportForTest(db, outPath, domain.NewRetentionPolicy()); err != nil {
		t.Fatalf("export: %v", err)
	}
	for _, table := range []string{"story_articles", "articles", "stories", "ranking_snapshots"} {
		if _, err := db.Exec("DELETE FROM " + table); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := importForTest(db, outPath); err != nil {
		t.Fatalf("import: %v", err)
	}
	var raw []byte
	if err := db.QueryRow(`SELECT story_data FROM stories WHERE story_key = ?`, "img-s").Scan(&raw); err != nil && err != sql.ErrNoRows {
		t.Fatal(err)
	}
	var back domain.Story
	if err := back.UnmarshalJSON(raw); err != nil {
		t.Fatalf("unmarshal imported story_data: %v", err)
	}
	if !domain.ImagesEqual(back.Images, story.Images) {
		t.Fatalf("images after retention round trip = %+v", back.Images)
	}
}
