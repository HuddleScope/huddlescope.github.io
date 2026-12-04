package application

import (
	"context"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #324 (BRAND-12): every export reports per-source image discovery,
// eligibility, selection and delivery. Coverage is evidence, never a gate:
// zero images is a valid, successful export with the same ranking.

func coverageOf(t *testing.T, app *Application) (domain.Snapshot, domain.ImageCoverageReport) {
	t.Helper()
	res := app.RunSnapshotPreview(context.Background(), imageNow)
	if len(res.Errors) > 0 {
		t.Fatalf("snapshot errors: %v", res.Errors)
	}
	return res.Snapshot, res.Images
}

func TestImageCoverage_MixedStories(t *testing.T) {
	_, cov := coverageOf(t, imageApp(t, imageFixture(t),
		imageSource("pub-a", 10, imagePolicyAllowed("pub-a.example.com")),
		imageSource("pub-b", 1, imagePolicyAllowed("pub-b.example.com")),
		imageSource("pub-c", 1, imagePolicyAllowed("pub-c.example.com")),
	))
	if cov.Stories != 2 || cov.StoriesWithImage != 1 {
		t.Fatalf("stories = %d with image %d, want 2 and 1", cov.Stories, cov.StoriesWithImage)
	}
	want := map[string]domain.SourceImageCoverage{
		// pub-a's image is eligible but loses the selection to pub-b.
		"pub-a": {Articles: 1, Discovered: 1, Eligible: 1},
		"pub-b": {Articles: 1, Discovered: 1, Eligible: 1, Selected: 1, Delivered: 1},
		// The kicker story has no image at all.
		"pub-c": {Articles: 1},
	}
	assertCoverage(t, cov, want)
}

func TestImageCoverage_NoImagePermittedIsZeroNotFailure(t *testing.T) {
	repo := imageFixture(t)
	snap, cov := coverageOf(t, imageApp(t, repo,
		imageSource("pub-a", 1, domain.ImagePolicy{Status: domain.ImagePolicyDenied}),
		imageSource("pub-b", 1, domain.ImagePolicy{}),
		imageSource("pub-c", 1, domain.ImagePolicy{}),
	))
	if cov.Stories != len(snap.Stories) || cov.Stories == 0 || cov.StoriesWithImage != 0 {
		t.Fatalf("coverage = %+v, want every story counted and none with an image", cov)
	}
	// Images were discovered, none is eligible: a revoked or unknown policy.
	assertCoverage(t, cov, map[string]domain.SourceImageCoverage{
		"pub-a": {Articles: 1, Discovered: 1},
		"pub-b": {Articles: 1, Discovered: 1},
		"pub-c": {Articles: 1},
	})
}

func TestImageCoverage_TextOnlyStoriesAndUnchangedRanking(t *testing.T) {
	sources := []domain.FeedSource{
		imageSource("pub-a", 1, imagePolicyAllowed("pub-a.example.com")),
		imageSource("pub-b", 1, imagePolicyAllowed("pub-b.example.com")),
		imageSource("pub-c", 1, imagePolicyAllowed("pub-c.example.com")),
	}
	withImages, _ := coverageOf(t, imageApp(t, imageFixture(t), sources...))

	bare := storage.NewMemoryRepository()
	stories, _ := imageFixture(t).List()
	for _, s := range stories {
		s.Images = nil
		if _, err := bare.Upsert(s); err != nil {
			t.Fatal(err)
		}
	}
	textOnly, cov := coverageOf(t, imageApp(t, bare, sources...))
	if cov.StoriesWithImage != 0 {
		t.Fatalf("text-only export reports %d stories with images", cov.StoriesWithImage)
	}
	for id, c := range cov.Sources {
		if c.Discovered+c.Eligible+c.Selected+c.Delivered+c.Failed != 0 {
			t.Errorf("text-only source %s reports image activity %+v", id, c)
		}
	}
	if len(textOnly.Stories) != len(withImages.Stories) {
		t.Fatalf("stories = %d, want %d", len(textOnly.Stories), len(withImages.Stories))
	}
	for i := range textOnly.Stories {
		if textOnly.Stories[i].ID != withImages.Stories[i].ID || textOnly.Stories[i].Score != withImages.Stories[i].Score {
			t.Errorf("rank %d changed without images: %s/%v vs %s/%v", i,
				textOnly.Stories[i].ID, textOnly.Stories[i].Score, withImages.Stories[i].ID, withImages.Stories[i].Score)
		}
	}
}

func TestImageCoverage_FailedPreparationIsCountedPerSource(t *testing.T) {
	app := imageApp(t, imageFixture(t),
		imageSource("pub-a", 1, withDelivery(imagePolicyAllowed("pub-a.example.com"), domain.ImageDeliveryCopy)),
		imageSource("pub-b", 10, withDelivery(imagePolicyAllowed("pub-b.example.com"), domain.ImageDeliveryCopy)),
		imageSource("pub-c", 1, imagePolicyAllowed("pub-c.example.com")),
	)
	WithImagePreparer(&fakePreparer{fail: map[string]bool{"https://img.pub-a.example.com/smith.jpg": true}})(app)
	_, cov := coverageOf(t, app)
	if cov.StoriesWithImage != 0 {
		t.Fatalf("stories with image = %d, want 0 (the only selected image failed)", cov.StoriesWithImage)
	}
	assertCoverage(t, cov, map[string]domain.SourceImageCoverage{
		"pub-a": {Articles: 1, Discovered: 1, Eligible: 1, Selected: 1, Failed: 1},
		"pub-b": {Articles: 1, Discovered: 1, Eligible: 1},
		"pub-c": {Articles: 1},
	})
}

func TestNewImageCoverage_StoryWithoutGroup(t *testing.T) {
	img := &domain.StoryImage{SourceID: "Pub-A"}
	cov := domain.NewImageCoverage(
		[]domain.SnapshotStory{{ID: "s1", Image: img}, {ID: "s2"}},
		nil, nil, map[string]string{"s1": "pub-a", "s2": ""},
	)
	if cov.Stories != 2 || cov.StoriesWithImage != 1 {
		t.Fatalf("coverage = %+v", cov)
	}
	if got := cov.Sources["pub-a"]; got != (domain.SourceImageCoverage{Selected: 1, Delivered: 1}) {
		t.Errorf("pub-a = %+v", got)
	}
	if len(cov.Sources) != 1 {
		t.Errorf("sources = %+v, want only pub-a", cov.Sources)
	}
}

func assertCoverage(t *testing.T, cov domain.ImageCoverageReport, want map[string]domain.SourceImageCoverage) {
	t.Helper()
	if len(cov.Sources) != len(want) {
		t.Errorf("sources = %+v, want %+v", cov.Sources, want)
	}
	for id, w := range want {
		if got := cov.Sources[id]; got != w {
			t.Errorf("source %s = %+v, want %+v", id, got, w)
		}
	}
}
