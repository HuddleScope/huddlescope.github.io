package application

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #321: representative story images are selected at export from the
// group's own articles under the current publisher image policies, and they
// never change admission, grouping or ranking.

var imageNow = time.Date(2026, 12, 1, 13, 0, 0, 0, time.UTC)

func imagePolicyAllowed(host string) domain.ImagePolicy {
	return domain.ImagePolicy{
		Status:       domain.ImagePolicyAllowed,
		Evidence:     "https://" + host + "/terms",
		Attribution:  "Photo: " + host,
		AllowedHosts: []string{"." + host},
		// Embedding opt-in (issue #322); without a delivery mode no image
		// reaches the site.
		Delivery: domain.ImageDeliveryRemote,
	}
}

func imageSource(id string, priority int, policy domain.ImagePolicy) domain.FeedSource {
	return domain.FeedSource{
		ID: id, URL: "https://" + id + ".example.com/feed", Publication: strings.ToUpper(id),
		Priority: priority, Enabled: true, Images: policy,
	}
}

func imageStory(id, source, title, summary string, at time.Time, imageURL string) domain.Story {
	url := "https://" + source + ".example.com/" + id
	s := domain.Story{
		ID: id, Title: strings.ToLower(title), DisplayTitle: title, Source: source,
		PublishedAt: at, Summary: summary, URL: url, GUID: id, DedupeKey: source + "|" + id,
	}
	if imageURL != "" {
		s.Images = []domain.ImageCandidate{{
			URL: imageURL, ArticleURL: url, SourceID: source, Width: 1200, Height: 675,
			Credit: "Staff photographer", Provenance: domain.ImageFromMediaContent,
		}}
	}
	return s
}

// imageFixture stores a two-publisher story (both reports carry an image)
// and an unrelated story without any image.
func imageFixture(t *testing.T) *storage.MemoryRepository {
	t.Helper()
	repo := storage.NewMemoryRepository()
	stories := []domain.Story{
		imageStory("a1", "pub-a", "Chiefs sign veteran guard Joe Smith", "The Chiefs signed veteran guard Joe Smith on Monday.",
			imageNow.Add(-3*time.Hour), "https://img.pub-a.example.com/smith.jpg"),
		imageStory("b1", "pub-b", "Chiefs sign veteran guard Joe Smith", "Kansas City signed veteran guard Joe Smith.",
			imageNow.Add(-2*time.Hour), "https://img.pub-b.example.com/smith.jpg"),
		imageStory("c1", "pub-c", "Bills extend kicker contract through 2030", "Buffalo extended its kicker.",
			imageNow.Add(-1*time.Hour), ""),
	}
	for _, s := range stories {
		if _, err := repo.Upsert(s); err != nil {
			t.Fatal(err)
		}
	}
	return repo
}

func imageApp(t *testing.T, repo domain.Repository, sources ...domain.FeedSource) *Application {
	t.Helper()
	reg, err := domain.NewFeedRegistry(sources...)
	if err != nil {
		t.Fatal(err)
	}
	return New(
		withRecordedRepo(repo),
		WithRegistry(reg),
		WithTeamRegistry(domain.NewTeamRegistry()),
		WithClusterer(domain.NewClusterer()),
		WithScorer(domain.NewScorer().WithTime(imageNow)),
	)
}

func buildImageSnapshot(t *testing.T, app *Application) domain.Snapshot {
	t.Helper()
	res := app.RunSnapshotPreview(context.Background(), imageNow)
	if len(res.Errors) > 0 {
		t.Fatalf("snapshot errors: %v", res.Errors)
	}
	if err := res.Snapshot.Validate(); err != nil {
		t.Fatalf("snapshot invalid: %v", err)
	}
	return res.Snapshot
}

func storyWithArticle(t *testing.T, s domain.Snapshot, publisherID string) domain.SnapshotStory {
	t.Helper()
	for _, st := range s.Stories {
		for _, p := range st.Publishers {
			if p.ID == publisherID {
				return st
			}
		}
	}
	t.Fatalf("no story with publisher %s in %+v", publisherID, s.Stories)
	return domain.SnapshotStory{}
}

func TestSnapshot_RepresentativeImageAndMixedStories(t *testing.T) {
	app := imageApp(t, imageFixture(t),
		imageSource("pub-a", 10, imagePolicyAllowed("pub-a.example.com")),
		imageSource("pub-b", 1, imagePolicyAllowed("pub-b.example.com")),
		imageSource("pub-c", 1, imagePolicyAllowed("pub-c.example.com")),
	)
	snap := buildImageSnapshot(t, app)

	guard := storyWithArticle(t, snap, "pub-a")
	if len(guard.Publishers) != 2 {
		t.Fatalf("expected the two reports grouped, got publishers %+v", guard.Publishers)
	}
	if guard.Image == nil {
		t.Fatal("story with eligible images has no image")
	}
	// Both reports carry the same headline, so the configured source
	// priority decides (pub-b: 1 before pub-a: 10). The image keeps its own
	// article and publisher provenance.
	img := guard.Image
	wantName := domain.PublisherDisplayName(app.sourceNameResolver(), "pub-b", "https://pub-b.example.com/b1")
	if img.URL != "https://img.pub-b.example.com/smith.jpg" || img.SourceID != "pub-b" || img.SourceName != wantName ||
		img.ArticleURL != "https://pub-b.example.com/b1" || img.Credit != "Staff photographer" ||
		img.Attribution != "Photo: pub-b.example.com" || img.Width != 1200 || img.Height != 675 {
		t.Errorf("unexpected image/provenance: %+v", img)
	}

	// A story without an eligible image is still published, without image.
	kicker := storyWithArticle(t, snap, "pub-c")
	if kicker.Image != nil {
		t.Errorf("image-less story got an image: %+v", kicker.Image)
	}
	b, _ := json.Marshal(kicker)
	if strings.Contains(string(b), `"image"`) {
		t.Errorf("image-less story must omit the image key: %s", b)
	}
}

func TestSnapshot_ImagePolicyRevokedAtExport(t *testing.T) {
	repo := imageFixture(t)
	app := imageApp(t, repo,
		imageSource("pub-a", 1, domain.ImagePolicy{Status: domain.ImagePolicyDenied}),
		imageSource("pub-b", 1, imagePolicyAllowed("pub-b.example.com")),
		imageSource("pub-c", 1, domain.ImagePolicy{}),
	)
	snap := buildImageSnapshot(t, app)
	guard := storyWithArticle(t, snap, "pub-a")
	// pub-a's permission is revoked: the other member's image is used, never
	// pub-a's, and never one from an unrelated story.
	if guard.Image == nil || guard.Image.SourceID != "pub-b" || guard.Image.ArticleURL != "https://pub-b.example.com/b1" {
		t.Fatalf("expected pub-b's own image, got %+v", guard.Image)
	}

	app = imageApp(t, repo,
		imageSource("pub-a", 1, domain.ImagePolicy{Status: domain.ImagePolicyDenied}),
		imageSource("pub-b", 1, domain.ImagePolicy{}),
		imageSource("pub-c", 1, domain.ImagePolicy{}),
	)
	snap = buildImageSnapshot(t, app)
	for _, st := range snap.Stories {
		if st.Image != nil {
			t.Errorf("no policy allows images, story %s has %+v", st.ID, st.Image)
		}
	}
}

func TestSnapshot_ImagesDoNotChangeGroupingOrRanking(t *testing.T) {
	sources := []domain.FeedSource{
		imageSource("pub-a", 1, imagePolicyAllowed("pub-a.example.com")),
		imageSource("pub-b", 1, imagePolicyAllowed("pub-b.example.com")),
		imageSource("pub-c", 1, imagePolicyAllowed("pub-c.example.com")),
	}
	with := buildImageSnapshot(t, imageApp(t, imageFixture(t), sources...))

	// Same stories without any image metadata.
	bare := storage.NewMemoryRepository()
	stories, _ := imageFixture(t).List()
	for _, s := range stories {
		s.Images = nil
		if _, err := bare.Upsert(s); err != nil {
			t.Fatal(err)
		}
	}
	without := buildImageSnapshot(t, imageApp(t, bare, sources...))

	if len(with.Stories) != len(without.Stories) {
		t.Fatalf("story count changed: %d vs %d", len(with.Stories), len(without.Stories))
	}
	images := 0
	for i := range with.Stories {
		a, b := with.Stories[i], without.Stories[i]
		if a.Image != nil {
			images++
		}
		if b.Image != nil {
			t.Errorf("image-less input produced an image: %+v", b.Image)
		}
		a.Image = nil
		ja, _ := json.Marshal(a)
		jb, _ := json.Marshal(b)
		if string(ja) != string(jb) {
			t.Errorf("story %d differs beyond its image:\n with %s\n without %s", i, ja, jb)
		}
	}
	if images == 0 {
		t.Fatal("fixture produced no image; the comparison proves nothing")
	}
}

func TestSnapshot_ImageSelectionStableUnderReordering(t *testing.T) {
	sources := []domain.FeedSource{
		imageSource("pub-a", 1, imagePolicyAllowed("pub-a.example.com")),
		imageSource("pub-b", 1, imagePolicyAllowed("pub-b.example.com")),
		imageSource("pub-c", 1, imagePolicyAllowed("pub-c.example.com")),
	}
	app := imageApp(t, imageFixture(t), sources...)
	stories, _ := imageFixture(t).List()
	reversed := make([]domain.Story, len(stories))
	for i, s := range stories {
		reversed[len(stories)-1-i] = s
	}
	pick := func(in []domain.Story) map[string]string {
		groups := app.clusteringEngine.Cluster(app.storiesToArticles(in))
		out := map[string]string{}
		for _, g := range groups {
			if img := domain.RepresentativeImage(g, app.sourceNameResolver(), app.sourcePriority()); img != nil {
				out[g.ID] = img.URL
			}
		}
		return out
	}
	a, b := pick(stories), pick(reversed)
	if len(a) == 0 || len(a) != len(b) {
		t.Fatalf("selections differ: %v vs %v", a, b)
	}
	for id, u := range a {
		if b[id] != u {
			t.Errorf("group %s: %s vs %s after reordering", id, u, b[id])
		}
	}
}

func TestStoryPages_CarryTheHomepageImage(t *testing.T) {
	app := imageApp(t, imageFixture(t),
		imageSource("pub-a", 1, imagePolicyAllowed("pub-a.example.com")),
		imageSource("pub-b", 1, imagePolicyAllowed("pub-b.example.com")),
		imageSource("pub-c", 1, imagePolicyAllowed("pub-c.example.com")),
	)
	snap := buildImageSnapshot(t, app)
	pub := &capturingPagePublisher{}
	res := app.RunStoryPages(context.Background(), imageNow, pub)
	if res.FailedStories != 0 || len(pub.pages) != len(snap.Stories) {
		t.Fatalf("pages: failed=%d published=%d stories=%d", res.FailedStories, len(pub.pages), len(snap.Stories))
	}
	byID := map[string]*domain.StoryImage{}
	for _, st := range snap.Stories {
		byID[st.ID] = st.Image
	}
	withImage := 0
	for _, p := range pub.pages {
		want := byID[p.StoryID]
		if (want == nil) != (p.Image == nil) || (want != nil && want.URL != p.Image.URL) {
			t.Errorf("page %s image %+v, homepage %+v", p.StoryID, p.Image, want)
		}
		if p.Image != nil {
			withImage++
		}
	}
	if withImage != 1 {
		t.Errorf("pages with image = %d, want 1 (mixed image/no-image)", withImage)
	}
}

func TestWithSourceImagePolicy(t *testing.T) {
	story := imageStory("a1", "pub-a", "Title", "Summary", imageNow, "https://img.pub-a.example.com/x.jpg")

	kept := withSourceImagePolicy(story, imageSource("pub-a", 1, imagePolicyAllowed("pub-a.example.com")))
	if len(kept.Images) != 1 || kept.ImagesAuthoritative {
		t.Errorf("allowed policy must keep images non-authoritatively: %+v", kept)
	}
	for _, p := range []domain.ImagePolicy{{}, {Status: domain.ImagePolicyDenied}} {
		cleared := withSourceImagePolicy(story, imageSource("pub-a", 1, p))
		if cleared.Images != nil || !cleared.ImagesAuthoritative {
			t.Errorf("policy %q must clear images authoritatively: %+v", p.EffectiveStatus(), cleared)
		}
	}
}
