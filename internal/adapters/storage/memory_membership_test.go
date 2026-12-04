package storage

import (
	"context"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestMemoryRepository_ListScoped mirrors the SQL backends (issue #307).
func TestMemoryRepository_ListScoped(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryRepository()
	at := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	entry := func(id, src, url string, leagues ...string) domain.Story {
		return domain.Story{ID: id, Source: src, DedupeKey: src + "|" + url, Title: "t",
			URL: url, CanonicalURL: url, PublishedAt: at, Competitions: domain.SourceHintMembership(leagues)}
	}
	for _, s := range []domain.Story{
		entry("a|nfl", "nfl-feed", "https://www.example.com/a/", "nfl"),
		entry("a|cfl", "cfl-feed", "https://example.com/a", "cfl"),
		entry("b|nfl", "nfl-feed", "https://example.com/b", "nfl"),
		{ID: "group", Title: "g", URL: "https://example.com/a", PublishedAt: at,
			Competitions: &domain.CompetitionMembership{Primary: "nfl", Related: []string{"cfl"}}},
	} {
		if _, err := repo.Upsert(s); err != nil {
			t.Fatal(err)
		}
	}
	cases := map[string]struct {
		scope []string
		want  int
	}{
		"cfl": {[]string{"cfl"}, 2}, "nfl": {[]string{"nfl"}, 3}, "both": {[]string{"nfl", "cfl"}, 3},
		"global": {nil, 3}, "none": {[]string{"ncaa-fbs"}, 0},
	}
	for name, c := range cases {
		got, err := repo.ListScoped(ctx, domain.StoryScope{Competitions: c.scope})
		if err != nil || len(got) != c.want {
			t.Errorf("%s: %d stories, %v; want %d", name, len(got), err, c.want)
		}
	}

	// A copy without a membership keeps the stored one.
	bare := entry("b|nfl", "nfl-feed", "https://example.com/b")
	if st, err := repo.Upsert(bare); err != nil || st != domain.UpsertUnchanged {
		t.Fatalf("bare re-upsert = %v, %v", st, err)
	}
	if got, _ := repo.ListScoped(ctx, domain.StoryScope{Competitions: []string{"nfl"}}); len(got) != 3 {
		t.Fatalf("nfl scope after bare re-upsert = %d", len(got))
	}
}

func TestMemoryRuleRepository_ListRulesFor(t *testing.T) {
	r := NewMemoryRuleRepository()
	for _, rule := range []domain.CorrectionRule{
		{ID: "g", Kind: domain.CorrectionArchive, StoryID: "s"},
		{ID: "n", Kind: domain.CorrectionArchive, StoryID: "s", Competition: "nfl"},
	} {
		if err := r.SaveRule(rule); err != nil {
			t.Fatal(err)
		}
	}
	got, err := r.ListRulesFor("cfl")
	if err != nil || len(got) != 1 || got[0].ID != "g" {
		t.Fatalf("ListRulesFor(cfl) = %+v, %v", got, err)
	}
	got, _ = r.ListRulesFor("nfl")
	if len(got) != 2 {
		t.Fatalf("ListRulesFor(nfl) = %+v", got)
	}
}

func TestNewMembershipStore_Backends(t *testing.T) {
	if _, err := NewMembershipStore(configFor("memory", "")); err != ErrMembershipStoreUnavailable {
		t.Fatalf("memory: %v; want ErrMembershipStoreUnavailable", err)
	}
	s, err := NewMembershipStore(configFor("sqlite-file", t.TempDir()+"/m.db"))
	if err != nil {
		t.Fatalf("sqlite-file: %v", err)
	}
	if err := s.RebuildIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if _, err := NewMembershipStore(configFor("bogus", "")); err == nil {
		t.Fatal("unknown backend accepted")
	}
}

func configFor(backend, path string) config.StorageConfig {
	return config.StorageConfig{Backend: backend, Path: path}
}
