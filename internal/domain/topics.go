package domain

import (
	"html"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
)

// TopicConfig tunes dynamic topic tags and the tag cloud (issue #265 /
// NEWS-04). It is loaded from conf/entities.yaml: topics are extracted from
// the news, never listed in code.
type TopicConfig struct {
	// MinStories and MinSources: a term becomes a topic tag only when this
	// many distinct stories, from this many distinct sources, use it.
	MinStories int
	MinSources int
	// MinStoriesSingle is the (higher) story threshold for one-word topics:
	// frequent single words are mostly verbs and adjectives, while two-word
	// terms ("practice squad") are reliable topics.
	MinStoriesSingle int
	// Stopwords never form a topic (function words, generic headline words)
	// and break two-word terms.
	Stopwords []string
	// SingleStopwords can be part of a two-word topic ("power ranking") but
	// are never a topic on their own (verbs, adjectives, generic nouns).
	SingleStopwords []string
	// Banned are full terms that are never topics (e.g. "promo code").
	Banned []string
	// Synonyms map a term to its canonical form (e.g. "injuries" -> "injury").
	Synonyms map[string]string
	// CloudSize is the number of tags in the cloud.
	CloudSize int
	// CloudMax caps each kind ("team", "person", "topic") in the cloud, so
	// teams (mentioned in most stories) do not crowd out people and topics.
	// A missing or zero entry means no per-kind cap.
	CloudMax map[string]int
	// CloudWindow is the recency window of the cloud (e.g. 48h).
	CloudWindow time.Duration
	// MinTrend is the minimum ratio between a topic's share of recent
	// stories and its share of all stories, so evergreen terms do not
	// dominate the cloud. Teams and people are ranked by recent stories only.
	MinTrend float64
}

// TopicExtractor extracts topic tags from story titles (issue #265).
type TopicExtractor struct {
	cfg       TopicConfig
	stop      map[string]bool
	single    map[string]bool
	banned    map[string]bool
	synonyms  map[string]string
	teamWords map[string]bool
}

var (
	topicTokenRe  = regexp.MustCompile(`[\p{L}\p{N}][\p{L}\p{N}'’\-]*[\p{L}\p{N}]|[\p{L}\p{N}]`)
	topicClauseRe = regexp.MustCompile(`[.!?:;|,"“”()\[\]–—]|\s-\s`)
)

// NewTopicExtractor builds a topic extractor. Team name words (from
// conf/teams.yaml) are never topics: teams are tags of their own.
func NewTopicExtractor(cfg TopicConfig, teams *TeamRegistry) *TopicExtractor {
	if cfg.MinStories <= 0 {
		cfg.MinStories = 8
	}
	if cfg.MinSources <= 0 {
		cfg.MinSources = 3
	}
	if cfg.MinStoriesSingle < cfg.MinStories {
		cfg.MinStoriesSingle = cfg.MinStories * 4
	}
	if cfg.CloudSize <= 0 {
		cfg.CloudSize = 30
	}
	if cfg.CloudWindow <= 0 {
		cfg.CloudWindow = 48 * time.Hour
	}
	e := &TopicExtractor{
		cfg:       cfg,
		stop:      lowerSet(cfg.Stopwords),
		single:    lowerSet(cfg.SingleStopwords),
		banned:    lowerSet(cfg.Banned),
		synonyms:  make(map[string]string, len(cfg.Synonyms)),
		teamWords: make(map[string]bool),
	}
	for k, v := range cfg.Synonyms {
		e.synonyms[strings.ToLower(strings.TrimSpace(k))] = strings.ToLower(strings.TrimSpace(v))
	}
	if teams != nil {
		for _, t := range teams.All() {
			for _, phrase := range append([]string{t.Name, t.ShortName}, t.Aliases...) {
				for _, w := range strings.Fields(strings.ToLower(phrase)) {
					e.teamWords[w] = true
					e.teamWords[singular(w)] = true
				}
			}
		}
	}
	return e
}

// normalizeTopicWord lowercases, strips possessives, applies synonyms and a
// light singularisation ("injuries" -> "injury", "playoffs" -> "playoff").
func (e *TopicExtractor) normalizeTopicWord(w string) string {
	w = strings.ToLower(strings.ReplaceAll(w, "’", "'"))
	w = strings.TrimSuffix(strings.TrimSuffix(w, "'s"), "'")
	if s, ok := e.synonyms[w]; ok {
		return s
	}
	w = singular(w)
	if s, ok := e.synonyms[w]; ok {
		return s
	}
	return w
}

func singular(w string) string {
	switch {
	case len(w) > 4 && strings.HasSuffix(w, "ies"):
		return strings.TrimSuffix(w, "ies") + "y"
	case len(w) > 3 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") && !strings.HasSuffix(w, "us") && !strings.HasSuffix(w, "is"):
		return strings.TrimSuffix(w, "s")
	}
	return w
}

// Terms returns the candidate topic terms (unigrams and bigrams) of a title,
// excluding stopwords, team words, words with digits and the given person
// name words (lowercased).
func (e *TopicExtractor) Terms(title string, personWords map[string]bool) []string {
	// Split into clauses so bigrams never span punctuation.
	text := html.UnescapeString(title)
	clauses := topicClauseRe.Split(text, -1)
	seen := map[string]bool{}
	var out []string
	add := func(t string) {
		if !strings.Contains(t, " ") && e.single[t] {
			return
		}
		if !seen[t] && !e.banned[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	for _, clause := range clauses {
		var words []string // usable words of a run; a stopword breaks the run
		flush := func() {
			for i, w := range words {
				add(w)
				if i+1 < len(words) {
					add(w + " " + words[i+1])
				}
			}
			words = nil
		}
		for _, raw := range topicTokenRe.FindAllString(clause, -1) {
			low := strings.ToLower(raw)
			w := e.normalizeTopicWord(raw)
			if len([]rune(w)) < 3 || strings.ContainsAny(w, "0123456789") || e.stop[low] || e.stop[w] || e.teamWords[w] || e.teamWords[low] || personWords[low] || personWords[w] {
				flush()
				continue
			}
			words = append(words, w)
		}
		flush()
	}
	return out
}

// TopicDecision explains why a term was or was not published as a topic.
type TopicDecision struct {
	Ref       EntityRef `json:"topic"`
	Stories   int       `json:"stories"`
	Sources   int       `json:"sources"`
	Published bool      `json:"published"`
}

// AssignTopics returns the topic tags of each story ID and one decision per
// term. A term is published when at least MinStories (MinStoriesSingle for
// one-word terms) distinct stories from MinSources distinct sources use it. A story does not get a word that is
// part of a published two-word topic it already has ("free agency" wins over
// "agency").
func (e *TopicExtractor) AssignTopics(stories []Story) (map[string][]EntityRef, []TopicDecision) {
	type stat struct {
		stories int
		sources map[string]bool
	}
	// Words of every person name in the corpus are never topics ("mike",
	// "jones"), not only those of the story's own people.
	personWords := map[string]bool{}
	for _, s := range stories {
		for _, p := range s.People {
			for _, w := range strings.Fields(strings.ToLower(p.Name)) {
				w = strings.TrimSuffix(w, ".")
				personWords[w] = true
				personWords[e.normalizeTopicWord(w)] = true
			}
		}
	}
	stats := map[string]*stat{}
	perStory := make(map[string][]string, len(stories))
	for _, s := range stories {
		terms := e.Terms(s.Display(), personWords)
		perStory[s.ID] = terms
		for _, t := range terms {
			st := stats[t]
			if st == nil {
				st = &stat{sources: map[string]bool{}}
				stats[t] = st
			}
			st.stories++
			st.sources[s.Source] = true
		}
	}
	published := map[string]bool{}
	decisions := make([]TopicDecision, 0, len(stats))
	for term, st := range stats {
		minStories := e.cfg.MinStories
		if !strings.Contains(term, " ") {
			minStories = e.cfg.MinStoriesSingle
		}
		ok := st.stories >= minStories && len(st.sources) >= e.cfg.MinSources
		if ok {
			published[term] = true
		}
		decisions = append(decisions, TopicDecision{Ref: topicRef(term), Stories: st.stories, Sources: len(st.sources), Published: ok})
	}
	sort.Slice(decisions, func(i, j int) bool {
		if decisions[i].Stories != decisions[j].Stories {
			return decisions[i].Stories > decisions[j].Stories
		}
		return decisions[i].Ref.Slug < decisions[j].Ref.Slug
	})

	out := make(map[string][]EntityRef, len(stories))
	for id, terms := range perStory {
		covered := map[string]bool{}
		for _, t := range terms {
			if published[t] && strings.Contains(t, " ") {
				for _, w := range strings.Fields(t) {
					covered[w] = true
				}
			}
		}
		var refs []EntityRef
		for _, t := range terms {
			if published[t] && !covered[t] {
				refs = MergeEntityRefs(refs, []EntityRef{topicRef(t)})
			}
		}
		if len(refs) > 0 {
			out[id] = refs
		}
	}
	return out, decisions
}

// topicRef builds the display reference of a normalised topic term
// ("free agency" -> {free-agency, Free agency}).
func topicRef(term string) EntityRef {
	name := term
	if r := []rune(term); len(r) > 0 {
		name = strings.ToUpper(string(r[0])) + string(r[1:])
	}
	return EntityRef{Slug: ComputeStorySlugFromHeadline(term), Name: name}
}

// CloudTag is one entry of the tag cloud (issue #265).
type CloudTag struct {
	Kind    string `json:"kind"` // team | person | topic
	Slug    string `json:"slug"`
	Name    string `json:"name"`
	Stories int    `json:"stories"` // recent stories mentioning it
	Weight  int    `json:"weight"`  // 1 (smallest) .. 5 (largest)
}

// BuildTagCloud ranks teams, people and topics by the number of snapshot
// stories updated within the cloud window, so syndicated copies of one story
// count once. Topics must also be trending (MinTrend). Weights are assigned by
// rank in five equal bands.
func (e *TopicExtractor) BuildTagCloud(s Snapshot, now time.Time) []CloudTag {
	type key struct{ kind, slug string }
	recent := map[key]int{}
	total := map[key]int{}
	names := map[key]string{}
	teamNames := map[string]string{}
	for _, t := range s.Teams {
		teamNames[t.Slug] = t.ShortName
	}
	cutoff := now.Add(-e.cfg.CloudWindow)
	recentStories := 0
	for _, st := range s.Stories {
		last, err := time.Parse(time.RFC3339, st.LastPublishedAt)
		isRecent := err == nil && !last.Before(cutoff)
		if isRecent {
			recentStories++
		}
		count := func(k key, name string) {
			total[k]++
			if isRecent {
				recent[k]++
			}
			if _, ok := names[k]; !ok {
				names[k] = name
			}
		}
		for _, slug := range st.Teams {
			name := teamNames[slug]
			if name == "" {
				name = slug
			}
			count(key{"team", slug}, name)
		}
		for _, p := range st.People {
			count(key{"person", p.Slug}, p.Name)
		}
		for _, t := range st.Tags {
			count(key{"topic", t.Slug}, t.Name)
		}
	}
	if recentStories == 0 {
		return nil
	}
	allStories := len(s.Stories)
	var tags []CloudTag
	for k, n := range recent {
		if k.kind == "topic" && e.cfg.MinTrend > 0 {
			trend := (float64(n) / float64(recentStories)) / (float64(total[k]) / float64(allStories))
			if trend < e.cfg.MinTrend {
				continue
			}
		}
		tags = append(tags, CloudTag{Kind: k.kind, Slug: k.slug, Name: names[k], Stories: n})
	}
	sort.Slice(tags, func(i, j int) bool {
		if tags[i].Stories != tags[j].Stories {
			return tags[i].Stories > tags[j].Stories
		}
		if tags[i].Kind != tags[j].Kind {
			return tags[i].Kind < tags[j].Kind
		}
		return tags[i].Slug < tags[j].Slug
	})
	perKind := map[string]int{}
	kept := tags[:0]
	for _, t := range tags {
		if max := e.cfg.CloudMax[t.Kind]; max > 0 && perKind[t.Kind] >= max {
			continue
		}
		if len(kept) >= e.cfg.CloudSize {
			break
		}
		perKind[t.Kind]++
		kept = append(kept, t)
	}
	tags = kept
	for i := range tags {
		band := int(math.Floor(float64(i) * 5 / float64(len(tags))))
		tags[i].Weight = 5 - band
	}
	// Alphabetical display order; the weight carries the ranking.
	sort.Slice(tags, func(i, j int) bool { return strings.ToLower(tags[i].Name) < strings.ToLower(tags[j].Name) })
	return tags
}
