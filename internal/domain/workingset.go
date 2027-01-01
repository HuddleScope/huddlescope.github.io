package domain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Bounded working set (issue #451 / SNAP-02).
//
// One coherent, time-bounded, in-memory load of everything a deterministic
// ingest/snapshot generation needs: eligible active stories and the articles
// linked to them, correction rules, quarantine tombstones, source polling/
// health metadata and bounded ranking inputs. The loader reads it in one
// consistent read transaction with indexed, batched queries — never a
// full-table historical dump and never a per-item lookup.

// Working-set capacity guardrails. These bound the expanded (in-memory)
// working set, not the on-disk database size, and on-disk size is not a RAM
// estimate. Exceeding a bound fails the load; it never silently drops
// stories.
//
// Sizing history: at design time the ~35 MB production database held 14,124
// story rows, of which 10,394 were inside the 14-day window. By 2026-12-31
// multi-league coverage had grown the 14-day window to 21,332 stories, which
// exceeded the old 20,000 bound and failed the daily Snapshot publish (issue
// #650). The current bounds are sized against measured production volume:
// the 2027-01-01 export (run 53129036803) serialized 7,629 window stories
// into 6,916,128 bytes of stories.json (~0.9 KB/story), so the 14-day window
// at ~21.3k stories carries ~19 MB of story payload alone; the byte budget
// covers stories plus their linked articles and metadata with headroom.
//
// Both export paths (snapshot-publish.yml and the publish-site.yml backup
// ingestion supervisor) build the same CLI and therefore share these
// defaults; per-deployment tuning stays available through the
// HSC_WORKING_SET_MAX_STORIES / HSC_WORKING_SET_MAX_BYTES environment
// overrides (internal/config).
const (
	// DefaultWorkingSetMaxStories bounds the loaded story rows. 30,000
	// leaves ~40% headroom over the 21,332-story 14-day window observed on
	// 2026-12-31 for league growth; revisit with measured evidence if the
	// window exceeds ~25,000 (issue #650).
	DefaultWorkingSetMaxStories = 30000
	// DefaultWorkingSetMaxArticles bounds the loaded linked articles.
	DefaultWorkingSetMaxArticles = 50000
	// DefaultWorkingSetMaxRules bounds the loaded correction rules.
	DefaultWorkingSetMaxRules = 2000
	// DefaultWorkingSetMaxTombstones bounds the loaded quarantine keys.
	DefaultWorkingSetMaxTombstones = 5000
	// DefaultWorkingSetMaxBytes bounds the estimated expanded bytes of the
	// whole working set. Doubled from 32 MiB alongside the story bound to
	// track the measured ~2x story growth: ~19 MB of story payload at
	// 21.3k stories plus linked articles fits with headroom under 64 MiB
	// (issue #650). Tune via HSC_WORKING_SET_MAX_BYTES if this bound trips
	// before MaxStories does.
	DefaultWorkingSetMaxBytes = 64 << 20
)

// WorkingSetLimits configures the guardrails. Zero values fall back to the
// defaults. Negative values are invalid.
type WorkingSetLimits struct {
	MaxStories    int
	MaxArticles   int
	MaxRules      int
	MaxTombstones int
	MaxBytes      int
}

// WithDefaults returns the limits with every zero field replaced by its
// default and rejects negative values.
func (l WorkingSetLimits) WithDefaults() (WorkingSetLimits, error) {
	out := l
	set := func(name string, value *int, def int) error {
		switch {
		case *value == 0:
			*value = def
		case *value < 0:
			return fmt.Errorf("working set %s must be non-negative; got %d", name, *value)
		}
		return nil
	}
	for _, c := range []struct {
		name  string
		value *int
		def   int
	}{
		{"MaxStories", &out.MaxStories, DefaultWorkingSetMaxStories},
		{"MaxArticles", &out.MaxArticles, DefaultWorkingSetMaxArticles},
		{"MaxRules", &out.MaxRules, DefaultWorkingSetMaxRules},
		{"MaxTombstones", &out.MaxTombstones, DefaultWorkingSetMaxTombstones},
		{"MaxBytes", &out.MaxBytes, DefaultWorkingSetMaxBytes},
	} {
		if err := set(c.name, c.value, c.def); err != nil {
			return l, err
		}
	}
	return out, nil
}

// WorkingSetStats instruments one bounded load. Rows and bytes describe what
// the load put in memory; Queries counts the statements the loader ran. Wall
// is the loader's measured load time on its injected clock. These counters
// describe engine-side work only: they are NOT Turso billed reads, which are
// counted by the platform and can differ from the statement count.
type WorkingSetStats struct {
	Stories       int           `json:"stories"`
	Articles      int           `json:"articles"`
	Rules         int           `json:"rules"`
	Tombstones    int           `json:"tombstones"`
	SourceHealth  int           `json:"sourceHealth"`
	RankBuckets   int           `json:"rankBuckets"`
	RankEntries   int           `json:"rankEntries"`
	Queries       int           `json:"queries"`
	Bytes         int           `json:"bytes"`
	Wall          time.Duration `json:"wall"`
	BilledReads   bool          `json:"billedReads"` // always false: these are engine-side counters, never billed reads
	LimitExceeded string        `json:"limitExceeded,omitempty"`
}

// QuarantineTombstone is one retained quarantine key (admission_quarantine).
// Tombstones are needed by every ingest cycle to keep withheld content out,
// so they are loaded in bounded full (they are not part of the active window
// and not subject to it).
type QuarantineTombstone struct {
	StoryKey string
	URL      string
	SourceID string
}

// WorkingSet is one bounded load of the active editorial state, keyed by
// stable IDs. It is released with the cycle that loaded it: nothing caches it
// across processes or cycles.
//
// Key handling is deterministic: an empty dedupe key or URL never matches
// another row (empty keys are not indexed), and rows sharing a non-unique
// dedupe key or URL are kept as an ordered slice (newest publication first,
// then story ID) rather than arbitrarily collapsed. Cross-source URL
// identity is preserved for the consumer's fold; the working set never
// merges rows itself.
type WorkingSet struct {
	// AsOf is the injected clock's instant the load used: the window's
	// upper bound and the age of every timestamp in the set.
	AsOf time.Time
	// Scope is the scope the loader applied. A scoped (partial league)
	// load only ever contains that league's coverage; it must not be used
	// to replace a global snapshot.
	Scope StoryScope
	// Revision is a deterministic content fingerprint of the load (see
	// WorkingSet.Revision). Two loads of an unchanged database produce the
	// same revision.
	Revision string
	// StateRevision is the storage-level revision of the read transaction
	// the load ran in when the driver reports one (empty otherwise). It
	// pairs with the lease's fencing token: a modifying path that changed
	// the fence between the transaction's start and its use invalidates the
	// load.
	StateRevision string

	Stories      []Story
	Articles     []Article
	Rules        []CorrectionRule
	Tombstones   []QuarantineTombstone
	SourceHealth map[string]SourceHealthState
	RankHistory  []RankObservation
	Stats        WorkingSetStats

	byStory       map[string]*Story
	byArticle     map[string]*Article
	byDedupe      map[string][]int
	byURL         map[string][]int
	byCompetition map[string][]int
}

// WorkingSetLoader is the storage contract for the bounded working-set load
// (issue #451). Implementations: sqlite and turso adapters, both reading in
// one consistent read transaction.
//
// Contract (fail closed):
//   - A SQL error, an incomplete read or an exceeded guardrail returns a
//     non-nil error and no working set. Callers must never treat an error as
//     an empty database.
//   - Exactly one working set is loaded per cycle and released afterwards;
//     implementations keep no cross-cycle cache.
//   - A scoped load returns only the scope's coverage, but an error in any
//     part of the load fails the whole load.
type WorkingSetLoader interface {
	LoadWorkingSet(ctx context.Context, scope StoryScope, asOf time.Time) (*WorkingSet, error)
}

// NewWorkingSet validates the assembled load and builds the stable-ID
// indexes. It fails on a missing story or article ID or a duplicated stable
// ID: an internally inconsistent working set is never a valid working set.
func NewWorkingSet(asOf time.Time, scope StoryScope, stories []Story, articles []Article, rules []CorrectionRule, tombstones []QuarantineTombstone, health map[string]SourceHealthState, ranks []RankObservation, stats WorkingSetStats) (*WorkingSet, error) {
	ws := &WorkingSet{
		AsOf:         asOf,
		Scope:        scope,
		Stories:      stories,
		Articles:     articles,
		Rules:        rules,
		Tombstones:   tombstones,
		SourceHealth: health,
		RankHistory:  ranks,
		Stats:        stats,
	}
	if ws.SourceHealth == nil {
		ws.SourceHealth = map[string]SourceHealthState{}
	}
	ws.byStory = make(map[string]*Story, len(stories))
	seenStory := make(map[string]bool, len(stories))
	for i := range ws.Stories {
		s := &ws.Stories[i]
		if strings.TrimSpace(s.ID) == "" {
			return nil, fmt.Errorf("working set story %d has no ID", i)
		}
		if seenStory[s.ID] {
			return nil, fmt.Errorf("working set holds story %q twice", s.ID)
		}
		seenStory[s.ID] = true
		ws.byStory[s.ID] = s
	}
	ws.byArticle = make(map[string]*Article, len(articles))
	seenArticle := make(map[string]bool, len(articles))
	for i := range ws.Articles {
		a := &ws.Articles[i]
		if strings.TrimSpace(a.ID) == "" {
			return nil, fmt.Errorf("working set article %d has no ID", i)
		}
		if seenArticle[a.ID] {
			return nil, fmt.Errorf("working set holds article %q twice", a.ID)
		}
		seenArticle[a.ID] = true
		ws.byArticle[a.ID] = a
	}
	// Story references to articles are lookups (Article), not guarantees:
	// legacy rows may reference article IDs the articles table no longer
	// holds (archived), and a legacy reference must never fail the whole
	// load — the row stays valid, the lookup simply returns nil.
	ws.byDedupe = map[string][]int{}
	ws.byURL = map[string][]int{}
	ws.byCompetition = map[string][]int{}
	for i := range ws.Stories {
		s := &ws.Stories[i]
		if k := strings.TrimSpace(s.DedupeKey); k != "" {
			ws.byDedupe[k] = append(ws.byDedupe[k], i)
		}
		// Both identity forms are indexed: the story URL and its canonical
		// form. A story whose canonical form is empty is not indexed under
		// "" (empty keys never match).
		for _, u := range []string{strings.TrimSpace(s.URL), strings.TrimSpace(s.CanonicalURL)} {
			if u != "" {
				ws.byURL[u] = append(ws.byURL[u], i)
			}
		}
		if m := s.Competitions; m != nil && !m.IsZero() {
			for _, id := range m.Competitions() {
				ws.byCompetition[id] = append(ws.byCompetition[id], i)
			}
		}
	}
	// Deterministic order inside every non-unique key group: newest
	// publication first, then story ID.
	for _, idx := range ws.byDedupe {
		sortStoryIndices(ws.Stories, idx)
	}
	for _, idx := range ws.byURL {
		sortStoryIndices(ws.Stories, idx)
	}
	for _, idx := range ws.byCompetition {
		sortStoryIndices(ws.Stories, idx)
	}
	ws.Revision = ws.computeRevision()
	return ws, nil
}

// sortStoryIndices orders idx by (published_at DESC, story ID), the working
// set's canonical deterministic order for same-key groups.
func sortStoryIndices(stories []Story, idx []int) {
	sort.SliceStable(idx, func(i, j int) bool {
		a, b := stories[idx[i]], stories[idx[j]]
		if !a.PublishedAt.Equal(b.PublishedAt) {
			return a.PublishedAt.After(b.PublishedAt)
		}
		return a.ID < b.ID
	})
}

// Story returns the story with a stable ID, or nil.
func (w *WorkingSet) Story(id string) *Story { return w.byStory[id] }

// Article returns the article with a stable ID, or nil.
func (w *WorkingSet) Article(id string) *Article { return w.byArticle[id] }

// DedupeMatches returns the stories sharing a dedupe key, in deterministic
// order. An empty key never matches: rows without one are not accidentally
// collapsed together.
func (w *WorkingSet) DedupeMatches(key string) []Story {
	return w.storiesFor(w.byDedupe[strings.TrimSpace(key)])
}

// URLMatches returns the stories whose URL identity is url (direct or via
// the canonical form of url), in deterministic order. The working set does
// not merge them: the consumer's URL fold decides which identity survives,
// so a cross-source collision stays visible rather than being silently
// collapsed.
func (w *WorkingSet) URLMatches(url string) []Story {
	url = strings.TrimSpace(url)
	seen := map[string]bool{}
	var out []Story
	for _, u := range []string{url, CanonicalURL(url)} {
		for _, s := range w.storiesFor(w.byURL[u]) {
			if !seen[s.ID] {
				seen[s.ID] = true
				out = append(out, s)
			}
		}
	}
	sortStoryIndices(w.Stories, indexSliceOf(w.Stories, out))
	return out
}

// StoriesInCompetition returns the stories whose membership concerns the
// competition, in deterministic order.
func (w *WorkingSet) StoriesInCompetition(competition string) []Story {
	return w.storiesFor(w.byCompetition[competition])
}

func (w *WorkingSet) storiesFor(idx []int) []Story {
	out := make([]Story, 0, len(idx))
	for _, i := range idx {
		out = append(out, w.Stories[i])
	}
	return out
}

// indexSliceOf maps stories back to their working-set indices.
func indexSliceOf(stories []Story, out []Story) []int {
	pos := map[string]int{}
	for i, s := range stories {
		pos[s.ID] = i
	}
	idx := make([]int, 0, len(out))
	for _, s := range out {
		if i, ok := pos[s.ID]; ok {
			idx = append(idx, i)
		}
	}
	return idx
}

// computeRevision derives the deterministic content fingerprint: the SHA-256
// of the sorted stable IDs of every loaded row plus the as-of instant. Two
// loads of an unchanged database produce the same revision; any content
// change does. It is an engine-side identity, never a storage revision.
func (w *WorkingSet) computeRevision() string {
	lines := make([]string, 0, len(w.Stories)+len(w.Articles)+len(w.Rules)+len(w.Tombstones))
	for _, s := range w.Stories {
		lines = append(lines, "story "+s.ID)
	}
	for _, a := range w.Articles {
		lines = append(lines, "article "+a.ID)
	}
	for _, r := range w.Rules {
		lines = append(lines, "rule "+r.ID)
	}
	for _, t := range w.Tombstones {
		lines = append(lines, "tombstone "+t.StoryKey+" "+t.URL+" "+t.SourceID)
	}
	for id := range w.SourceHealth {
		lines = append(lines, "health "+id)
	}
	for _, obs := range w.RankHistory {
		for _, e := range obs.Entries {
			lines = append(lines, fmt.Sprintf("rank %s %s %d", obs.ObservedAt.UTC().Format(time.RFC3339), e.StoryID, e.Rank))
		}
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(w.AsOf.UTC().Format(time.RFC3339) + "\n" + strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

// EstimatedBytes sums the stored string payload of the loaded rows: the
// expanded size the loader's guardrails bound. It estimates the row payload,
// not Go's in-memory representation.
func (w *WorkingSet) EstimatedBytes() int {
	n := 0
	for _, s := range w.Stories {
		n += len(s.ID) + len(s.Title) + len(s.DisplayTitle) + len(s.Source) + len(s.Summary) + len(s.URL) + len(s.CanonicalURL) + len(s.DedupeKey) + len(s.Author) + len(s.Headline)
	}
	for _, a := range w.Articles {
		n += len(a.ID) + len(a.SourceID) + len(a.Title) + len(a.DisplayTitle) + len(a.Summary) + len(a.URL) + len(a.GUID) + len(a.Author) + len(a.PublishedAt) + len(a.FirstSeenAt)
	}
	for _, r := range w.Rules {
		n += len(r.ID) + len(r.StoryID) + len(r.IntoStoryID) + len(r.CreatedBy) + len(r.Competition)
	}
	for _, t := range w.Tombstones {
		n += len(t.StoryKey) + len(t.URL) + len(t.SourceID)
	}
	for id := range w.SourceHealth {
		n += len(id) + 512
	}
	return n
}
