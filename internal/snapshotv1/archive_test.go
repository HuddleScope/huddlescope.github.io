package snapshotv1

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/snapshotcontract"
)

// The tests below enforce the SNAP-05 acceptance criteria (issue #454):
// deterministic builds with a stable logical content identity, a JSON-only
// whitelist enforced on both write and read, fail-closed guards against
// tampering, traversal, duplication, symlinks, archive bombs, corrupt JSON,
// broken references, bad dates and stale freshness — and fully offline
// restore/inspect of compatible artifacts.

const (
	testGeneratedAt = "2026-06-01T12:00:00Z"
	testDataAsOf    = "2026-06-01T11:55:00Z"
	testExpiresAt   = "2026-06-15T12:00:00Z"
)

func validState() State {
	return State{
		Generation: Generation{
			GeneratedAt:   testGeneratedAt,
			DataAsOf:      testDataAsOf,
			ExpiresAt:     testExpiresAt,
			StateRevision: "rev-1",
			Rules:         map[string]string{"snapshot-contract": "1"},
		},
		Sources: snapshotcontract.Sources{Sources: []snapshotcontract.Source{
			{ID: "espn-nfl", Name: "ESPN NFL", Publication: "ESPN", URL: "https://www.espn.com/nfl/rss"},
		}},
		Articles: snapshotcontract.Articles{Articles: []snapshotcontract.Article{
			{ID: "art-1", SourceID: "espn-nfl", URL: "https://www.espn.com/nfl/story/_/id/1", Title: "Giants sign a kicker", PublishedAt: "2026-06-01T10:00:00Z"},
		}},
		Stories: snapshotcontract.Stories{Stories: []snapshotcontract.Story{
			{
				ID: "story-1", Headline: "Giants sign a kicker",
				FirstPublishedAt: "2026-06-01T09:00:00Z", LastPublishedAt: "2026-06-01T11:00:00Z",
				ArticleIDs: []string{"art-1"}, CompetitionID: "nfl",
				TeamIDs: []string{"nyg"}, EntityIDs: []string{"Brian-Daboll"},
				Evidence: "confirmed",
			},
		}},
		Rankings: snapshotcontract.Rankings{
			DataAsOf: testDataAsOf,
			Rankings: []snapshotcontract.RankedStory{
				{StoryID: "story-1", Rank: 1, Score: 0.72, Trend: "up"},
			},
		},
		Competitions: snapshotcontract.Competitions{Competitions: []snapshotcontract.Competition{
			{ID: "nfl", Name: "NFL"},
		}},
		Teams: snapshotcontract.Teams{Teams: []snapshotcontract.Team{
			{Slug: "nyg", Name: "New York Giants", ShortName: "Giants", Abbreviation: "NYG", CompetitionID: "nfl"},
		}},
		Entities: snapshotcontract.Entities{
			People: []snapshotcontract.Person{{Slug: "Brian-Daboll", Name: "Brian Daboll", Kind: "coach"}},
			Tags:   []snapshotcontract.Tag{{Slug: "free-agency", Name: "Free agency"}},
		},
		FeedHealth: snapshotcontract.FeedHealthFile{
			GeneratedAt: testDataAsOf,
			Sources:     []snapshotcontract.FeedHealth{{SourceID: "espn-nfl", Status: "ok"}},
		},
		Heartbeat: snapshotcontract.Heartbeat{
			GeneratedAt: testDataAsOf, DataAsOf: testDataAsOf, Stories: 1, Articles: 1,
		},
	}
}

// --- archive helpers for tamper tests -------------------------------------

type rawMember struct {
	name     string
	data     []byte
	typeflag byte
	link     string
}

func writeRaw(t *testing.T, path string, members []rawMember) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, m := range members {
		hdr := &tar.Header{Name: m.name, Mode: 0o444, Size: int64(len(m.data)), ModTime: time.Unix(0, 0).UTC(), Typeflag: m.typeflag, Linkname: m.link}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(m.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readRaw(t *testing.T, path string) []rawMember {
	t.Helper()
	f, err := os.Open(path) // #nosec G304: test-supplied path
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	var out []rawMember
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data := make([]byte, hdr.Size)
		if _, err := io.ReadFull(tr, data); err != nil {
			t.Fatal(err)
		}
		out = append(out, rawMember{name: hdr.Name, data: data, typeflag: hdr.Typeflag})
	}
	return out
}

// remanifest recomputes the manifest checksums and generation ID over the
// given member bytes, so semantic guards (not checksum guards) are what the
// test exercises.
func remanifest(t *testing.T, members map[string][]byte) {
	t.Helper()
	var man snapshotcontract.Manifest
	if err := json.Unmarshal(members[ManifestMember], &man); err != nil {
		t.Fatal(err)
	}
	files := make([]snapshotcontract.ManifestFile, 0, len(man.Files))
	for _, f := range man.Files {
		size, sum := snapshotcontract.Checksum(members[f.Path])
		f.Size, f.SHA256 = size, sum
		files = append(files, f)
	}
	man.Files = files
	man.GenerationID = snapshotcontract.GenerationID(files)
	man.SchemaVersion = snapshotcontract.SchemaVersion
	out, err := json.Marshal(man)
	if err != nil {
		t.Fatal(err)
	}
	members[ManifestMember] = out
}

func toRaw(members map[string][]byte) []rawMember {
	names := make([]string, 0, len(members))
	for name := range members {
		names = append(names, name)
	}
	// deterministic order
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	out := make([]rawMember, 0, len(names))
	for _, name := range names {
		out = append(out, rawMember{name: name, data: members[name], typeflag: tar.TypeReg})
	}
	return out
}

func memberMap(t *testing.T, path string) map[string][]byte {
	t.Helper()
	m := map[string][]byte{}
	for _, rm := range readRaw(t, path) {
		m[rm.name] = rm.data
	}
	return m
}

func mustBuild(t *testing.T, st State) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "snapshot.tar.gz")
	if _, err := Build(st, path); err != nil {
		t.Fatalf("Build: %v", err)
	}
	return path
}

// --- determinism and content identity --------------------------------------

func TestBuildDeterministic(t *testing.T) {
	st := validState()
	a := mustBuild(t, st)
	b := mustBuild(t, st)

	ab, err := os.ReadFile(a) // #nosec G304: test-supplied path
	if err != nil {
		t.Fatal(err)
	}
	bb, err := os.ReadFile(b) // #nosec G304: test-supplied path
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(ab, bb) {
		t.Fatalf("two builds of the same state are not byte-identical (%d vs %d bytes)", len(ab), len(bb))
	}

	manA, err := Validate(a)
	if err != nil {
		t.Fatal(err)
	}
	manB, err := Validate(b)
	if err != nil {
		t.Fatal(err)
	}
	if manA.GenerationID != manB.GenerationID {
		t.Fatalf("generation IDs differ: %s vs %s", manA.GenerationID, manB.GenerationID)
	}
}

func TestRepackagingDoesNotAdvanceIdentity(t *testing.T) {
	st := validState()
	first := mustBuild(t, st)

	// A later repackage of the same committed state (new build/expiry
	// timestamps in the manifest only, same documents) must not advance
	// the logical content identity: the manifest is outside the identity
	// hash, and the state documents are stamped with the as-of.
	st.Generation.GeneratedAt = "2026-06-01T18:00:00Z"
	st.Generation.ExpiresAt = "2026-06-15T18:00:00Z"
	second := mustBuild(t, st)

	manFirst, err := Validate(first)
	if err != nil {
		t.Fatal(err)
	}
	manSecond, err := Validate(second)
	if err != nil {
		t.Fatal(err)
	}
	if manFirst.GenerationID != manSecond.GenerationID {
		t.Fatalf("repackaging advanced the content identity: %s vs %s", manFirst.GenerationID, manSecond.GenerationID)
	}

	// A real content change does advance it.
	changed := validState()
	changed.Articles.Articles[0].Title = "Giants sign a kicker and a punter"
	third := mustBuild(t, changed)
	manThird, err := Validate(third)
	if err != nil {
		t.Fatal(err)
	}
	if manThird.GenerationID == manFirst.GenerationID {
		t.Fatal("a content change did not advance the content identity")
	}
}

// --- whitelist, traversal, duplicates, symlinks -----------------------------

func TestValidateRejectsUnexpectedMember(t *testing.T) {
	path := mustBuild(t, validState())
	members := memberMap(t, path)
	members["data/homepage.json"] = []byte(`{"stories":[]}`)
	writeRaw(t, path, toRaw(members))

	_, err := Validate(path)
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for a non-whitelisted member, got %v", err)
	}
}

func TestValidateRejectsTraversalMember(t *testing.T) {
	path := mustBuild(t, validState())
	members := readRaw(t, path)
	members = append(members, rawMember{name: "../evil.json", data: []byte("{}"), typeflag: tar.TypeReg})
	writeRaw(t, path, members)

	_, err := Validate(path)
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for a traversal member, got %v", err)
	}
}

func TestValidateRejectsDuplicateMember(t *testing.T) {
	path := mustBuild(t, validState())
	members := readRaw(t, path)
	members = append(members, members[0]) // duplicate the first member
	writeRaw(t, path, members)

	_, err := Validate(path)
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for a duplicate member, got %v", err)
	}
}

func TestValidateRejectsSymlinkMember(t *testing.T) {
	path := mustBuild(t, validState())
	members := readRaw(t, path)
	members = append(members, rawMember{name: "link.json", typeflag: tar.TypeSymlink, link: "manifest.json"})
	writeRaw(t, path, members)

	_, err := Validate(path)
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for a symlink member, got %v", err)
	}
}

// --- archive bomb limits ----------------------------------------------------

func TestValidateRejectsOversizeMember(t *testing.T) {
	path := mustBuild(t, validState())
	orig := MaxMemberBytes
	MaxMemberBytes = 16
	defer func() { MaxMemberBytes = orig }()

	_, err := Validate(path)
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for an oversize member, got %v", err)
	}
}

func TestValidateRejectsTooManyMembers(t *testing.T) {
	path := mustBuild(t, validState())
	orig := MaxMembers
	MaxMembers = 3
	defer func() { MaxMembers = orig }()

	_, err := Validate(path)
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for too many members, got %v", err)
	}
}

// --- tampering ---------------------------------------------------------------

func TestValidateRejectsTamperedChecksum(t *testing.T) {
	path := mustBuild(t, validState())
	members := memberMap(t, path)
	// Mutate a document WITHOUT remanifesting: the checksum guard fires.
	members["articles.json"] = append([]byte(" "), members["articles.json"]...)
	writeRaw(t, path, toRaw(members))

	_, err := Validate(path)
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for a tampered checksum, got %v", err)
	}
}

func TestValidateRejectsDemoMarkers(t *testing.T) {
	path := mustBuild(t, validState())
	members := memberMap(t, path)
	// Inject a demo marker into a document without remanifesting the content
	// semantics: the marker gate fires before the content guards, exactly
	// like the legacy workspace archive gate it replaced (issue #459).
	members["articles.json"] = append([]byte(`{"note":"see example.com"}`), members["articles.json"]...)
	remanifest(t, members)
	writeRaw(t, path, toRaw(members))

	_, err := Validate(path)
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "demo marker") {
		t.Fatalf("expected the demo-marker gate, got %v", err)
	}
}

func TestValidateRejectsCorruptJSON(t *testing.T) {
	path := mustBuild(t, validState())
	members := memberMap(t, path)
	members["heartbeat.json"] = []byte(`{not json`)
	remanifest(t, members)
	writeRaw(t, path, toRaw(members))

	_, err := Validate(path)
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for corrupt JSON, got %v", err)
	}
}

func TestValidateRejectsMissingMember(t *testing.T) {
	path := mustBuild(t, validState())
	members := memberMap(t, path)
	delete(members, "teams.json")
	writeRaw(t, path, toRaw(members))

	_, err := Validate(path)
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for a missing member, got %v", err)
	}
}

// --- semantic guards ---------------------------------------------------------

func TestValidateRejectsDuplicateIDs(t *testing.T) {
	path := mustBuild(t, validState())
	members := memberMap(t, path)

	var stories snapshotcontract.Stories
	if err := json.Unmarshal(members["stories.json"], &stories); err != nil {
		t.Fatal(err)
	}
	stories.Stories = append(stories.Stories, stories.Stories[0]) // duplicate story-1
	out, _ := json.Marshal(stories)
	members["stories.json"] = out

	var man snapshotcontract.Manifest
	if err := json.Unmarshal(members[ManifestMember], &man); err != nil {
		t.Fatal(err)
	}
	man.Counts["stories"] = 2
	members[ManifestMember] = mustMarshal(t, man)
	remanifest(t, members)
	writeRaw(t, path, toRaw(members))

	_, err := Validate(path)
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for duplicate story IDs, got %v", err)
	}
}

func TestValidateRejectsBrokenReference(t *testing.T) {
	path := mustBuild(t, validState())
	members := memberMap(t, path)

	var stories snapshotcontract.Stories
	if err := json.Unmarshal(members["stories.json"], &stories); err != nil {
		t.Fatal(err)
	}
	stories.Stories[0].ArticleIDs = []string{"art-999"}
	out, _ := json.Marshal(stories)
	members["stories.json"] = out
	remanifest(t, members)
	writeRaw(t, path, toRaw(members))

	_, err := Validate(path)
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for a broken reference, got %v", err)
	}
}

func TestValidateRejectsBadDates(t *testing.T) {
	cases := map[string]func(*snapshotcontract.Manifest){
		"dataAsOf after generatedAt": func(m *snapshotcontract.Manifest) {
			m.DataAsOf = "2026-06-01T13:00:00Z"
		},
		"expiresAt not after generatedAt": func(m *snapshotcontract.Manifest) {
			m.ExpiresAt = "2026-06-01T11:00:00Z"
		},
		"generatedAt not RFC3339": func(m *snapshotcontract.Manifest) {
			m.GeneratedAt = "yesterday"
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			path := mustBuild(t, validState())
			members := memberMap(t, path)
			var man snapshotcontract.Manifest
			if err := json.Unmarshal(members[ManifestMember], &man); err != nil {
				t.Fatal(err)
			}
			mutate(&man)
			members[ManifestMember] = mustMarshal(t, man)
			writeRaw(t, path, toRaw(members))

			if _, err := Validate(path); !errors.Is(err, ErrInvalid) {
				t.Fatalf("expected ErrInvalid, got %v", err)
			}
		})
	}
}

func TestValidateRejectsFuturePublication(t *testing.T) {
	path := mustBuild(t, validState())
	members := memberMap(t, path)

	var articles snapshotcontract.Articles
	if err := json.Unmarshal(members["articles.json"], &articles); err != nil {
		t.Fatal(err)
	}
	articles.Articles[0].PublishedAt = "2026-06-01T13:00:00Z" // after generatedAt
	out, _ := json.Marshal(articles)
	members["articles.json"] = out
	remanifest(t, members)
	writeRaw(t, path, toRaw(members))

	if _, err := Validate(path); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for a future-dated article, got %v", err)
	}
}

func TestValidateRejectsRankingsMismatch(t *testing.T) {
	path := mustBuild(t, validState())
	members := memberMap(t, path)

	var rankings snapshotcontract.Rankings
	if err := json.Unmarshal(members["rankings.json"], &rankings); err != nil {
		t.Fatal(err)
	}
	rankings.DataAsOf = "2026-06-01T10:00:00Z" // disagrees with the manifest
	out, _ := json.Marshal(rankings)
	members["rankings.json"] = out
	remanifest(t, members)
	writeRaw(t, path, toRaw(members))

	if _, err := Validate(path); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for a rankings mismatch, got %v", err)
	}
}

func TestValidateRejectsBadRank(t *testing.T) {
	path := mustBuild(t, validState())
	members := memberMap(t, path)

	var rankings snapshotcontract.Rankings
	if err := json.Unmarshal(members["rankings.json"], &rankings); err != nil {
		t.Fatal(err)
	}
	rankings.Rankings[0].Rank = 5
	out, _ := json.Marshal(rankings)
	members["rankings.json"] = out
	remanifest(t, members)
	writeRaw(t, path, toRaw(members))

	if _, err := Validate(path); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for an out-of-range rank, got %v", err)
	}
}

func TestValidateRejectsCountMismatch(t *testing.T) {
	path := mustBuild(t, validState())
	members := memberMap(t, path)
	var man snapshotcontract.Manifest
	if err := json.Unmarshal(members[ManifestMember], &man); err != nil {
		t.Fatal(err)
	}
	man.Counts["articles"] = 99
	members[ManifestMember] = mustMarshal(t, man)
	writeRaw(t, path, toRaw(members))

	if _, err := Validate(path); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for a count mismatch, got %v", err)
	}
}

// --- build fails closed on an invalid state ----------------------------------

func TestBuildFailsClosedOnBrokenState(t *testing.T) {
	st := validState()
	st.Stories.Stories[0].ArticleIDs = []string{"art-missing"}
	path := filepath.Join(t.TempDir(), "snapshot.tar.gz")
	if _, err := Build(st, path); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected Build to fail closed, got %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a failed build must not leave an artifact behind")
	}
}

// --- offline restore and inspect ---------------------------------------------

func TestRestoreAndInspectRoundTrip(t *testing.T) {
	st := validState()
	path := mustBuild(t, st)

	dir := filepath.Join(t.TempDir(), "restored")
	man, err := Restore(path, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range append([]string{ManifestMember}, dataMembers...) {
		data, err := os.ReadFile(filepath.Join(dir, name)) // #nosec G304: test-supplied path
		if err != nil {
			t.Fatalf("restored archive is missing %s: %v", name, err)
		}
		if !json.Valid(data) {
			t.Fatalf("restored %s is not valid JSON", name)
		}
	}

	inspected, err := Inspect(path)
	if err != nil {
		t.Fatal(err)
	}
	if inspected.GenerationID != man.GenerationID {
		t.Fatalf("inspect disagrees with restore: %s vs %s", inspected.GenerationID, man.GenerationID)
	}
	if inspected.StateRevision != "rev-1" {
		t.Fatalf("state revision not carried: %q", inspected.StateRevision)
	}
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// --- prepared image variants (issue #457 / SNAP-08) -------------------------

// mediaVariant derives the content-addressed archive path of a prepared
// variant, the same rule the media pipeline and the site use.
func mediaVariant(data []byte) string {
	sum := sha256.Sum256(data)
	return "media/" + hex.EncodeToString(sum[:])[:32] + ".jpg"
}

func stateWithLocalImage() State {
	st := validState()
	vpath := mediaVariant([]byte("prepared variant bytes"))
	st.Stories.Stories[0].Image = &snapshotcontract.StoryImage{
		URL: "https://www.espn.com/img/1.jpg", Attribution: "Photo: ESPN",
		SourceID: "espn-nfl", SourceName: "ESPN NFL",
		ArticleURL: "https://www.espn.com/nfl/story/_/id/1",
		Provenance: "rss_enclosure", Delivery: "local",
		Variants: []snapshotcontract.ImageVariant{{
			Path: vpath, Width: 640, Height: 360, Bytes: int64(len("prepared variant bytes")),
			MIMEType: "image/jpeg",
		}},
	}
	st.Media = map[string][]byte{vpath: []byte("prepared variant bytes")}
	return st
}

func TestBuildCarriesPreparedImageVariants(t *testing.T) {
	st := stateWithLocalImage()
	path := mustBuild(t, st)

	got, err := ReadState(path)
	if err != nil {
		t.Fatalf("ReadState: %v", err)
	}
	vpath := st.Stories.Stories[0].Image.Variants[0].Path
	if string(got.Media[vpath]) != "prepared variant bytes" {
		t.Fatalf("media round-trip = %q", got.Media[vpath])
	}
	img := got.Stories.Stories[0].Image
	if img == nil || img.Delivery != "local" || img.Provenance != "rss_enclosure" || len(img.Variants) != 1 {
		t.Fatalf("image round-trip = %+v", img)
	}
	if got.Generation.StateRevision != "rev-1" || got.Generation.DataAsOf != testDataAsOf {
		t.Fatalf("generation round-trip = %+v", got.Generation)
	}

	dir := filepath.Join(t.TempDir(), "site")
	if _, err := Restore(path, dir); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, vpath)); err != nil || string(b) != "prepared variant bytes" {
		t.Fatalf("restored media = %q (%v)", b, err)
	}
}

func TestBuildRefusesBrokenImageMedia(t *testing.T) {
	cases := map[string]func(*State){
		"orphan media": func(st *State) {
			st.Stories.Stories[0].Image = nil
		},
		"missing variant bytes": func(st *State) {
			st.Media = nil
		},
		"size mismatch": func(st *State) {
			st.Media[st.Stories.Stories[0].Image.Variants[0].Path] = []byte("shorter")
		},
		"outside the whitelist": func(st *State) {
			st.Media["media/not-a-hash.jpg"] = st.Media[st.Stories.Stories[0].Image.Variants[0].Path]
			delete(st.Media, st.Stories.Stories[0].Image.Variants[0].Path)
		},
		"remote image with variants": func(st *State) {
			st.Stories.Stories[0].Image.Delivery = "remote"
		},
		"unknown delivery": func(st *State) {
			st.Stories.Stories[0].Image.Delivery = "embedded"
		},
	}
	for name, mutate := range cases {
		st := stateWithLocalImage()
		mutate(&st)
		if _, err := Build(st, filepath.Join(t.TempDir(), "snapshot.tar.gz")); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: Build = %v, want ErrInvalid", name, err)
		}
	}
}

func TestValidateRejectsOrphanMediaMember(t *testing.T) {
	path := mustBuild(t, stateWithLocalImage())
	members := memberMap(t, path)
	// Drop the image from the story but keep the media member: the manifest
	// still lists it, yet no story references it any more.
	var stories snapshotcontract.Stories
	if err := json.Unmarshal(members["stories.json"], &stories); err != nil {
		t.Fatal(err)
	}
	stories.Stories[0].Image = nil
	rem, err := json.Marshal(stories)
	if err != nil {
		t.Fatal(err)
	}
	members["stories.json"] = rem
	remanifest(t, members)
	writeRaw(t, path, toRaw(members))

	if _, err := Validate(path); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for orphaned media, got %v", err)
	}
}
