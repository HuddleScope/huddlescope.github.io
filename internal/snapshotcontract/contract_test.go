package snapshotcontract

import (
	"bytes"
	"embed"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

// The contract fixtures are embedded so the test proves exactly the bytes
// that ship with the contract.
//
//go:embed testdata/v1
var fixtures embed.FS

var (
	hex32Re      = regexp.MustCompile(`^[0-9a-f]{32}$`)
	hex64Re      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	scenarios    = []string{"empty", "mixed-league", "updated"}
	timestampKey = map[string]bool{
		"generatedAt": true, "dataAsOf": true, "expiresAt": true,
		"lastSuccessfulIngestAt": true, "publishedAt": true, "updatedAt": true,
		"firstPublishedAt": true, "lastPublishedAt": true, "lastFetchAt": true,
		"correctedAt": true, "lastPublished": true,
	}
	_ = timestampKey
	// forbiddenExt lists the presentation formats that must never appear in
	// a snapshot archive (issue #450: JSON exclusively).
	forbiddenExt = []string{".md", ".markdown", ".html", ".htm", ".xml", ".rss", ".yaml", ".yml", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".db", ".sqlite", ".sh", ".exe"}
)

func readFixture(t *testing.T, scenario, name string) []byte {
	t.Helper()
	data, err := fs.ReadFile(fixtures, "testdata/v1/"+scenario+"/"+name)
	if err != nil {
		t.Fatalf("read %s/%s: %v", scenario, name, err)
	}
	return data
}

// decodeStrict unmarshals with unknown fields rejected: the fixtures, the
// schemas and the Go types must agree field for field.
func decodeStrict(t *testing.T, data []byte, target any) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		t.Fatalf("decode %T: %v", target, err)
	}
}

func requireUTC(t *testing.T, scenario, field, value string) time.Time {
	t.Helper()
	if value == "" {
		t.Errorf("%s: %s is empty", scenario, field)
		return time.Time{}
	}
	at, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatalf("%s: %s %q is not RFC3339: %v", scenario, field, value, err)
	}
	if at.UTC().Format(time.RFC3339) != value {
		t.Errorf("%s: %s %q is not UTC", scenario, field, value)
	}
	return at
}

func requireSorted(t *testing.T, scenario, what string, keys []string) {
	t.Helper()
	if !sort.StringsAreSorted(keys) {
		t.Errorf("%s: %s is not sorted by key: %v", scenario, what, keys)
	}
}

func TestFixturesMatchContract(t *testing.T) {
	for _, scenario := range scenarios {
		t.Run(scenario, func(t *testing.T) {
			// No presentation artifact: every member is JSON.
			members, err := fs.ReadDir(fixtures, "testdata/v1/"+scenario)
			if err != nil {
				t.Fatalf("readdir: %v", err)
			}
			for _, m := range members {
				name := m.Name()
				lower := strings.ToLower(name)
				if !strings.HasSuffix(lower, ".json") {
					t.Errorf("%s: %s is not JSON", scenario, name)
				}
				for _, ext := range forbiddenExt {
					if strings.HasSuffix(lower, ext) {
						t.Errorf("%s: %s is a presentation artifact", scenario, name)
					}
				}
			}

			var manifest Manifest
			decodeStrict(t, readFixture(t, scenario, "manifest.json"), &manifest)

			if manifest.SchemaVersion != SchemaVersion {
				t.Errorf("schemaVersion = %q; want %q", manifest.SchemaVersion, SchemaVersion)
			}
			if !hex32Re.MatchString(manifest.GenerationID) {
				t.Errorf("generationId %q is not 32 lowercase hex characters", manifest.GenerationID)
			}
			generatedAt := requireUTC(t, scenario, "generatedAt", manifest.GeneratedAt)
			requireUTC(t, scenario, "dataAsOf", manifest.DataAsOf)
			expiresAt := requireUTC(t, scenario, "expiresAt", manifest.ExpiresAt)
			requireUTC(t, scenario, "lastSuccessfulIngestAt", manifest.LastSuccessfulIngestAt)
			if !expiresAt.After(generatedAt) {
				t.Errorf("%s: expiresAt must be after generatedAt", scenario)
			}

			// files[]: sorted, unique, checksummed, and the generation ID
			// is derived from exactly this list (non-circular: the manifest
			// is not part of it).
			prev := ""
			for _, f := range manifest.Files {
				if f.Path <= prev {
					t.Errorf("%s: files are not sorted/unique at %q", scenario, f.Path)
				}
				prev = f.Path
				if f.Path == "manifest.json" {
					t.Errorf("%s: the manifest must not list itself", scenario)
				}
				data := readFixture(t, scenario, f.Path)
				size, sum := Checksum(data)
				if size != f.Size || sum != f.SHA256 {
					t.Errorf("%s: %s checksum mismatch: %d/%s vs %d/%s", scenario, f.Path, size, sum, f.Size, f.SHA256)
				}
				if !hex64Re.MatchString(f.SHA256) {
					t.Errorf("%s: %s sha256 is not 64 lowercase hex", scenario, f.Path)
				}
			}
			if got := GenerationID(manifest.Files); got != manifest.GenerationID {
				t.Errorf("%s: generationId = %q; derived %q", scenario, manifest.GenerationID, got)
			}

			// Datasets decode strictly into the contract types.
			var articles Articles
			decodeStrict(t, readFixture(t, scenario, "articles.json"), &articles)
			var stories Stories
			decodeStrict(t, readFixture(t, scenario, "stories.json"), &stories)
			var rankings Rankings
			decodeStrict(t, readFixture(t, scenario, "rankings.json"), &rankings)
			var competitions Competitions
			decodeStrict(t, readFixture(t, scenario, "competitions.json"), &competitions)
			var teams Teams
			decodeStrict(t, readFixture(t, scenario, "teams.json"), &teams)
			var entities Entities
			decodeStrict(t, readFixture(t, scenario, "entities.json"), &entities)
			var sources Sources
			decodeStrict(t, readFixture(t, scenario, "sources.json"), &sources)
			var feedHealth FeedHealthFile
			decodeStrict(t, readFixture(t, scenario, "feed-health.json"), &feedHealth)
			var heartbeat Heartbeat
			decodeStrict(t, readFixture(t, scenario, "heartbeat.json"), &heartbeat)

			// Counts agree with the datasets and the manifest.
			wantCounts := map[string]int{
				"articles": len(articles.Articles), "stories": len(stories.Stories),
				"rankings": len(rankings.Rankings), "competitions": len(competitions.Competitions),
				"teams": len(teams.Teams), "people": len(entities.People),
				"tags": len(entities.Tags), "sources": len(sources.Sources),
				"feedHealth": len(feedHealth.Sources),
			}
			for key, want := range wantCounts {
				if manifest.Counts[key] != want {
					t.Errorf("%s: counts[%q] = %d; datasets hold %d", scenario, key, manifest.Counts[key], want)
				}
			}
			if len(stories.Stories) == 0 && manifest.EmptyReason == "" {
				t.Errorf("%s: an empty snapshot must carry an emptyReason", scenario)
			}
			if len(stories.Stories) > 0 && manifest.EmptyReason != "" {
				t.Errorf("%s: emptyReason must be empty when stories exist", scenario)
			}

			// Referential integrity: stories -> articles, teams, entities,
			// competitions; rankings -> stories.
			articleIDs := map[string]bool{}
			for _, a := range articles.Articles {
				if articleIDs[a.ID] {
					t.Errorf("%s: duplicate article id %q", scenario, a.ID)
				}
				articleIDs[a.ID] = true
			}
			sourceSet := map[string]bool{}
			for _, s := range sources.Sources {
				sourceSet[s.ID] = true
			}
			for _, a := range articles.Articles {
				if !sourceSet[a.SourceID] {
					t.Errorf("%s: article %q references unknown source %q", scenario, a.ID, a.SourceID)
				}
			}
			teamSet := map[string]bool{}
			for _, team := range teams.Teams {
				teamSet[team.Slug] = true
			}
			competitionSet := map[string]bool{}
			for _, c := range competitions.Competitions {
				competitionSet[c.ID] = true
			}
			entitySet := map[string]bool{}
			for _, p := range entities.People {
				entitySet[p.Slug] = true
			}
			for _, tag := range entities.Tags {
				entitySet[tag.Slug] = true
			}
			storySet := map[string]bool{}
			for _, s := range stories.Stories {
				if storySet[s.ID] {
					t.Errorf("%s: duplicate story id %q", scenario, s.ID)
				}
				storySet[s.ID] = true
				if !competitionSet[s.CompetitionID] {
					t.Errorf("%s: story %q references unknown competition %q", scenario, s.ID, s.CompetitionID)
				}
				for _, id := range s.ArticleIDs {
					if !articleIDs[id] {
						t.Errorf("%s: story %q references unknown article %q", scenario, s.ID, id)
					}
				}
				for _, id := range s.TeamIDs {
					if !teamSet[id] {
						t.Errorf("%s: story %q references unknown team %q", scenario, s.ID, id)
					}
				}
				for _, id := range s.EntityIDs {
					if !entitySet[id] {
						t.Errorf("%s: story %q references unknown entity %q", scenario, s.ID, id)
					}
				}
			}
			for _, r := range rankings.Rankings {
				if !storySet[r.StoryID] {
					t.Errorf("%s: ranking references unknown story %q", scenario, r.StoryID)
				}
			}
			for _, row := range feedHealth.Sources {
				if !sourceSet[row.SourceID] {
					t.Errorf("%s: feed health references unknown source %q", scenario, row.SourceID)
				}
			}

			// Ordering and uniqueness of every list.
			requireSorted(t, scenario, "articles", articleKeys(articles))
			requireSorted(t, scenario, "stories", storyKeys(stories))
			requireSorted(t, scenario, "teams", teamKeys(teams))
			requireSorted(t, scenario, "sources", sourceKeys(sources))
			requireSorted(t, scenario, "people", personKeys(entities))
			requireSorted(t, scenario, "feed health", feedKeys(feedHealth))
			for _, s := range stories.Stories {
				if !sort.StringsAreSorted(s.ArticleIDs) {
					t.Errorf("%s: story %q articleIds not sorted", scenario, s.ID)
				}
				if !sort.StringsAreSorted(s.TeamIDs) {
					t.Errorf("%s: story %q teamIds not sorted", scenario, s.ID)
				}
			}
			ranks := map[int]bool{}
			for _, r := range rankings.Rankings {
				if r.Rank < 1 || ranks[r.Rank] {
					t.Errorf("%s: ranking rank %d missing or duplicated", scenario, r.Rank)
				}
				ranks[r.Rank] = true
			}
			if rankings.DataAsOf != manifest.DataAsOf {
				t.Errorf("%s: rankings dataAsOf %q != manifest %q", scenario, rankings.DataAsOf, manifest.DataAsOf)
			}

			// Timestamp validity: UTC, chronological, never future.
			for _, a := range articles.Articles {
				pub := requireUTC(t, scenario, "article "+a.ID+" publishedAt", a.PublishedAt)
				if a.UpdatedAt != "" {
					updated := requireUTC(t, scenario, "article "+a.ID+" updatedAt", a.UpdatedAt)
					if updated.Before(pub) {
						t.Errorf("%s: article %q updated before published", scenario, a.ID)
					}
				}
				requireNotFuture(t, scenario, "article "+a.ID, pub, generatedAt)
			}
			for _, s := range stories.Stories {
				first := requireUTC(t, scenario, "story "+s.ID+" firstPublishedAt", s.FirstPublishedAt)
				last := requireUTC(t, scenario, "story "+s.ID+" lastPublishedAt", s.LastPublishedAt)
				if last.Before(first) {
					t.Errorf("%s: story %q lastPublishedAt before firstPublishedAt", scenario, s.ID)
				}
				requireNotFuture(t, scenario, "story "+s.ID, last, generatedAt)
				if s.CorrectedAt != "" {
					corrected := requireUTC(t, scenario, "story "+s.ID+" correctedAt", s.CorrectedAt)
					requireNotFuture(t, scenario, "story "+s.ID, corrected, generatedAt)
				}
			}
			for _, c := range competitions.Competitions {
				if c.LastPublishedAt != "" {
					last := requireUTC(t, scenario, "competition "+c.ID+" lastPublishedAt", c.LastPublishedAt)
					requireNotFuture(t, scenario, "competition "+c.ID, last, generatedAt)
				}
			}
			if heartbeat.Stories != len(stories.Stories) || heartbeat.Articles != len(articles.Articles) {
				t.Errorf("%s: heartbeat counts disagree with the datasets", scenario)
			}
			if heartbeat.DataAsOf != manifest.DataAsOf {
				t.Errorf("%s: heartbeat dataAsOf disagrees with the manifest", scenario)
			}
		})
	}
}

func requireNotFuture(t *testing.T, scenario, what string, at, generatedAt time.Time) {
	t.Helper()
	if at.After(generatedAt) {
		t.Errorf("%s: %s publishedAt %s exceeds generatedAt %s", scenario, what, at.Format(time.RFC3339), generatedAt.Format(time.RFC3339))
	}
}

// The fixtures are deterministic: the same bytes always yield the same
// generation ID, whatever the wall clock.
func TestGenerationIDDeterministic(t *testing.T) {
	files := []ManifestFile{
		{Path: "teams.json", Size: 10, SHA256: strings.Repeat("a", 64)},
		{Path: "articles.json", Size: 20, SHA256: strings.Repeat("b", 64)},
	}
	first := GenerationID(files)
	// Order of the argument must not matter: the list is sorted first.
	second := GenerationID([]ManifestFile{files[1], files[0]})
	if first != second {
		t.Errorf("GenerationID is order-dependent: %q != %q", first, second)
	}
	if !hex32Re.MatchString(first) {
		t.Errorf("GenerationID %q is malformed", first)
	}
	if _, err := hex.DecodeString(first); err != nil {
		t.Errorf("GenerationID %q is not hex: %v", first, err)
	}
}

func TestFixturesChecksumsAreReal(t *testing.T) {
	// A tampered byte must change the checksum — the fixture checksums are
	// real SHA-256, not placeholders.
	data := readFixture(t, "mixed-league", "articles.json")
	_, sum := Checksum(data)
	data[len(data)-2] ^= 0x01
	_, other := Checksum(data)
	if sum == other {
		t.Error("checksum did not change after tampering")
	}
}

func articleKeys(a Articles) []string {
	out := make([]string, 0, len(a.Articles))
	for _, v := range a.Articles {
		out = append(out, v.ID)
	}
	return out
}

func storyKeys(s Stories) []string {
	out := make([]string, 0, len(s.Stories))
	for _, v := range s.Stories {
		out = append(out, v.ID)
	}
	return out
}

func teamKeys(t2 Teams) []string {
	out := make([]string, 0, len(t2.Teams))
	for _, v := range t2.Teams {
		out = append(out, v.Slug)
	}
	return out
}

func sourceKeys(s Sources) []string {
	out := make([]string, 0, len(s.Sources))
	for _, v := range s.Sources {
		out = append(out, v.ID)
	}
	return out
}

func personKeys(e Entities) []string {
	out := make([]string, 0, len(e.People))
	for _, v := range e.People {
		out = append(out, v.Slug)
	}
	return out
}

func feedKeys(f FeedHealthFile) []string {
	out := make([]string, 0, len(f.Sources))
	for _, v := range f.Sources {
		out = append(out, v.SourceID)
	}
	return out
}
