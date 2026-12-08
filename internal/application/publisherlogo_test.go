package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestPipeline_PublisherLogoPersistence (issue #407): the fetcher's logo
// reaches the per-source state on a complete refresh, survives a 304 and a
// failure, and a missing logo never blocks ingestion.
func TestPipeline_PublisherLogoPersistence(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	logo := &domain.PublisherLogo{URL: "https://img.example.com/logo.png", Provenance: domain.LogoFromRSSImage, ObservedAt: now}
	withLogo := &qualityFetcher{
		status: 200,
		diag:   domain.FetchDiagnostics{LogoChecked: true, Logo: logo},
		entries: []domain.FeedEntry{{
			Title: "Bills sign a new kicker", Source: "branded", PublishedAt: now.Add(-time.Hour),
			URL: "https://branded.example/1", GUID: "1",
		}},
	}
	noLogo := &qualityFetcher{
		status: 200,
		diag:   domain.FetchDiagnostics{LogoChecked: true},
		entries: []domain.FeedEntry{{
			Title: "Jets extend their left tackle", Source: "plain", PublishedAt: now.Add(-time.Hour),
			URL: "https://plain.example/1", GUID: "1",
		}},
	}
	sources := []domain.FeedSource{
		{ID: "branded", URL: "https://branded.example/rss", Enabled: true, Admission: domain.AdmissionNFLDedicated},
		{ID: "plain", URL: "https://plain.example/rss", Enabled: true, Admission: domain.AdmissionNFLDedicated},
	}
	fetchers := map[string]*qualityFetcher{"branded": withLogo, "plain": noLogo}

	app := qualityApp(t, fetchers, sources, WithSourceHealth(nil, nil))
	rec := app.RunPipeline(context.Background(), now)
	created := map[string]int{}
	for _, s := range rec.Sources {
		created[s.SourceID] = s.StoriesCreated
	}
	if created["plain"] != 1 || created["branded"] != 1 {
		t.Fatalf("stories created = %v; logos must not affect ingestion", created)
	}
	states := app.SourceHealth()
	if l := states["branded"].Logo; l == nil || *l != *logo {
		t.Fatalf("branded logo = %+v", l)
	}
	if states["plain"].Logo != nil {
		t.Fatalf("plain logo = %+v", states["plain"].Logo)
	}

	// Next run: 304, then a failure. The stored logo is kept.
	withLogo.diag = domain.FetchDiagnostics{NotModified: true}
	withLogo.entries = nil
	app = qualityApp(t, fetchers, sources, WithSourceHealth(states, nil))
	app.RunPipeline(context.Background(), now.Add(time.Hour))
	withLogo.err = errors.New("request failed with status 503")
	app = qualityApp(t, fetchers, sources, WithSourceHealth(app.SourceHealth(), nil))
	app.RunPipeline(context.Background(), now.Add(2*time.Hour))
	if l := app.SourceHealth()["branded"].Logo; l == nil || *l != *logo {
		t.Fatalf("logo lost across 304/failure: %+v", l)
	}
}
