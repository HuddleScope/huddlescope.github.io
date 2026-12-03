package application

import (
	"context"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Image delivery at export (issue #322): only images whose source permits
// embedding or copying reach the snapshot, copies come from the preparer,
// and a failed preparation omits the image, never the story.

// fakePreparer prepares every image except those listed in fail, and
// records the requests in order.
type fakePreparer struct {
	fail  map[string]bool
	calls [][]string
	memo  map[string]*domain.StoryImage
}

func (f *fakePreparer) Prepare(_ context.Context, reqs []domain.ImagePrepareRequest) []*domain.StoryImage {
	if f.memo == nil {
		f.memo = map[string]*domain.StoryImage{}
	}
	var urls []string
	out := make([]*domain.StoryImage, len(reqs))
	for i, r := range reqs {
		urls = append(urls, r.Image.URL)
		if r.Policy.EffectiveDelivery() != domain.ImageDeliveryCopy {
			panic("preparer asked to copy an image whose policy does not permit it")
		}
		if f.fail[r.Image.URL] {
			continue
		}
		if img, ok := f.memo[r.Image.URL]; ok {
			out[i] = img
			continue
		}
		img := r.Image
		img.Delivery = domain.StoryImageLocal
		img.Variants = []domain.ImageVariant{{Path: "media/0123456789abcdef0123456789abcdef.jpg", Width: 320, Height: 180, Bytes: 1000, MIMEType: "image/jpeg"}}
		f.memo[r.Image.URL] = &img
		out[i] = &img
	}
	f.calls = append(f.calls, urls)
	return out
}

func (f *fakePreparer) Report() domain.MediaReport { return domain.MediaReport{Enabled: true} }

func withDelivery(p domain.ImagePolicy, d domain.ImageDelivery) domain.ImagePolicy {
	p.Delivery = d
	if d == domain.ImageDeliveryCopy {
		p.Transformations = []string{domain.ImageTransformResize}
	}
	return p
}

func TestExport_NoDeliveryModeMeansNoPhotograph(t *testing.T) {
	// Allowed, but neither embedding nor copying is permitted: metadata
	// only, nothing published.
	app := imageApp(t, imageFixture(t),
		imageSource("pub-a", 1, withDelivery(imagePolicyAllowed("pub-a.example.com"), domain.ImageDeliveryNone)),
		imageSource("pub-b", 1, withDelivery(imagePolicyAllowed("pub-b.example.com"), "")),
		imageSource("pub-c", 1, imagePolicyAllowed("pub-c.example.com")),
	)
	snap := buildImageSnapshot(t, app)
	for _, st := range snap.Stories {
		if st.Image != nil {
			t.Errorf("story %s published image %+v without a delivery permission", st.ID, st.Image)
		}
	}
}

func TestExport_CopyNeedsAPreparer(t *testing.T) {
	sources := []domain.FeedSource{
		imageSource("pub-a", 1, withDelivery(imagePolicyAllowed("pub-a.example.com"), domain.ImageDeliveryCopy)),
		imageSource("pub-b", 10, withDelivery(imagePolicyAllowed("pub-b.example.com"), domain.ImageDeliveryRemote)),
		imageSource("pub-c", 1, imagePolicyAllowed("pub-c.example.com")),
	}
	// Without a preparer the copy-only image of pub-a is not a candidate:
	// the story shows pub-b's embeddable image instead of nothing.
	snap := buildImageSnapshot(t, imageApp(t, imageFixture(t), sources...))
	guard := storyWithArticle(t, snap, "pub-a")
	if guard.Image == nil || guard.Image.SourceID != "pub-b" || guard.Image.Delivery != domain.StoryImageRemote || len(guard.Image.Variants) != 0 {
		t.Fatalf("image = %+v, want pub-b embedded", guard.Image)
	}

	// With a preparer, pub-a's image (better priority) is copied.
	app := imageApp(t, imageFixture(t), sources...)
	prep := &fakePreparer{}
	WithImagePreparer(prep)(app)
	snap = buildImageSnapshot(t, app)
	guard = storyWithArticle(t, snap, "pub-a")
	if guard.Image == nil || guard.Image.SourceID != "pub-a" || guard.Image.Delivery != domain.StoryImageLocal || len(guard.Image.Variants) != 1 {
		t.Fatalf("image = %+v, want pub-a copied", guard.Image)
	}
	if app.MediaReport().Enabled != true {
		t.Error("media report not exposed")
	}
}

func TestExport_FailedPreparationOmitsOnlyTheImage(t *testing.T) {
	sources := []domain.FeedSource{
		imageSource("pub-a", 1, withDelivery(imagePolicyAllowed("pub-a.example.com"), domain.ImageDeliveryCopy)),
		imageSource("pub-b", 10, withDelivery(imagePolicyAllowed("pub-b.example.com"), domain.ImageDeliveryCopy)),
		imageSource("pub-c", 1, imagePolicyAllowed("pub-c.example.com")),
	}
	baseline := buildImageSnapshot(t, imageApp(t, imageFixture(t), sources...))

	app := imageApp(t, imageFixture(t), sources...)
	prep := &fakePreparer{fail: map[string]bool{"https://img.pub-a.example.com/smith.jpg": true}}
	WithImagePreparer(prep)(app)
	snap := buildImageSnapshot(t, app)
	if len(snap.Stories) != len(baseline.Stories) {
		t.Fatalf("stories = %d, want %d: a media failure must not drop news", len(snap.Stories), len(baseline.Stories))
	}
	for i := range snap.Stories {
		if snap.Stories[i].ID != baseline.Stories[i].ID || snap.Stories[i].Score != baseline.Stories[i].Score {
			t.Errorf("story %d changed: %s/%v vs %s/%v", i, snap.Stories[i].ID, snap.Stories[i].Score, baseline.Stories[i].ID, baseline.Stories[i].Score)
		}
	}
	if guard := storyWithArticle(t, snap, "pub-a"); guard.Image != nil {
		t.Errorf("failed image published: %+v", guard.Image)
	}

	// Story pages reuse the preparer's outcome: the same (absent) image.
	pub := &capturingPagePublisher{}
	if res := app.RunStoryPages(context.Background(), imageNow, pub); res.FailedStories != 0 {
		t.Fatalf("story pages failed: %+v", res.Errors)
	}
	for _, p := range pub.pages {
		if p.Image != nil {
			t.Errorf("page %s has image %+v", p.StoryID, p.Image)
		}
	}
}

func TestExport_StoryPagesGetTheSameCopies(t *testing.T) {
	sources := []domain.FeedSource{
		imageSource("pub-a", 1, withDelivery(imagePolicyAllowed("pub-a.example.com"), domain.ImageDeliveryCopy)),
		imageSource("pub-b", 10, withDelivery(imagePolicyAllowed("pub-b.example.com"), domain.ImageDeliveryCopy)),
		imageSource("pub-c", 1, imagePolicyAllowed("pub-c.example.com")),
	}
	app := imageApp(t, imageFixture(t), sources...)
	prep := &fakePreparer{}
	WithImagePreparer(prep)(app)
	snap := buildImageSnapshot(t, app)
	pub := &capturingPagePublisher{}
	app.RunStoryPages(context.Background(), imageNow, pub)
	guard := storyWithArticle(t, snap, "pub-a")
	for _, p := range pub.pages {
		if p.StoryID != guard.ID {
			continue
		}
		if p.Image == nil || p.Image.Delivery != domain.StoryImageLocal || p.Image.Variants[0] != guard.Image.Variants[0] {
			t.Errorf("page image %+v, homepage %+v", p.Image, guard.Image)
		}
	}
	// The homepage batch is one call in homepage order.
	if len(prep.calls) == 0 || len(prep.calls[0]) != 1 {
		t.Errorf("preparer calls = %v", prep.calls)
	}
}
