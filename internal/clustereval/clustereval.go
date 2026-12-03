// Package clustereval measures story clustering against a labelled corpus
// (issue #268, NEWS-07). The corpus holds real articles grouped into cases;
// every article carries a ground-truth story label. Evaluation clusters each
// case with a domain.Clusterer and scores every within-case article pair:
//
//	true positive   same label, same cluster
//	false positive  different labels, same cluster   (a wrong merge)
//	false negative  same label, different clusters   (a missed merge)
//
// Pairs from different cases are never compared: a case is a closed
// neighbourhood of articles that a reviewer labelled exhaustively.
package clustereval

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Corpus is the labelled evaluation corpus.
type Corpus struct {
	Description string `json:"description"`
	Cases       []Case `json:"cases"`
}

// Case is one exhaustively labelled neighbourhood of articles.
type Case struct {
	Name     string    `json:"name"`
	Articles []Article `json:"articles"`
}

// Article is one labelled article. Story is the ground-truth story label;
// two articles of a case belong to the same story iff their labels match.
type Article struct {
	ID          string `json:"id"`
	Source      string `json:"source"`
	Title       string `json:"title"`
	Summary     string `json:"summary,omitempty"`
	URL         string `json:"url"`
	PublishedAt string `json:"publishedAt"`
	Story       string `json:"story"`
}

// LoadCorpus reads and validates a corpus file.
func LoadCorpus(path string) (Corpus, error) {
	data, err := os.ReadFile(path) // #nosec G304: operator-provided corpus path
	if err != nil {
		return Corpus{}, fmt.Errorf("read corpus %q: %w", path, err)
	}
	var c Corpus
	if err := json.Unmarshal(data, &c); err != nil {
		return Corpus{}, fmt.Errorf("parse corpus %q: %w", path, err)
	}
	if err := c.Validate(); err != nil {
		return Corpus{}, fmt.Errorf("corpus %q: %w", path, err)
	}
	return c, nil
}

// Validate checks that the corpus is usable: at least one case, unique
// article IDs, and every article with a title, a story label and an RFC3339
// publication time.
func (c Corpus) Validate() error {
	if len(c.Cases) == 0 {
		return fmt.Errorf("no cases")
	}
	seen := map[string]bool{}
	for _, cs := range c.Cases {
		if len(cs.Articles) == 0 {
			return fmt.Errorf("case %q has no articles", cs.Name)
		}
		for _, a := range cs.Articles {
			switch {
			case a.ID == "":
				return fmt.Errorf("case %q: article without id", cs.Name)
			case seen[a.ID]:
				return fmt.Errorf("duplicate article id %q", a.ID)
			case a.Title == "":
				return fmt.Errorf("article %q has no title", a.ID)
			case a.Story == "":
				return fmt.Errorf("article %q has no story label", a.ID)
			}
			if _, err := time.Parse(time.RFC3339, a.PublishedAt); err != nil {
				return fmt.Errorf("article %q: publishedAt %q is not RFC3339", a.ID, a.PublishedAt)
			}
			seen[a.ID] = true
		}
	}
	return nil
}

// Enricher attaches the structured entities production attaches before
// clustering: teams attributed by the configured registry (title + summary,
// as at ingest after admission, issue #336) and dynamically extracted people (NEWS-03), assigned over the whole
// corpus as the snapshot assigns them over the whole window. Either field may
// be nil to skip that entity type.
type Enricher struct {
	Teams  *domain.TeamRegistry
	People *domain.PersonExtractor
}

// Articles converts the corpus into domain articles per case, with entities.
func (e Enricher) Articles(c Corpus) [][]domain.Article {
	var stories []domain.Story
	out := make([][]domain.Article, len(c.Cases))
	for ci, cs := range c.Cases {
		for _, a := range cs.Articles {
			published, _ := time.Parse(time.RFC3339, a.PublishedAt) // validated
			entry := domain.FeedEntry{
				Title:       a.Title,
				Source:      a.Source,
				PublishedAt: published,
				Summary:     a.Summary,
				URL:         a.URL,
			}
			var background, context []string
			if e.Teams != nil {
				attr := e.Teams.Attribute(domain.TeamAttributionInput{
					Title: a.Title, Summary: a.Summary, NFLContext: true,
				})
				entry.Teams, background, context = attr.Teams, attr.Background, attr.Context
			}
			art := domain.NewArticle(entry, a.ID, a.PublishedAt)
			art.BackgroundTeams = background
			art.ContextTeams = context
			out[ci] = append(out[ci], art)
			stories = append(stories, domain.Story{
				ID:           a.ID,
				Title:        art.Title,
				DisplayTitle: art.DisplayTitle,
				Summary:      art.Summary,
				Source:       art.SourceID,
			})
		}
	}
	if e.People != nil {
		people, _ := e.People.AssignPeople(stories)
		for ci := range out {
			for i := range out[ci] {
				out[ci][i].People = people[out[ci][i].ID]
			}
		}
	}
	return out
}

// PairError is one mislabelled pair with the clusterer's view of it.
type PairError struct {
	Case string `json:"case"`
	// Kind is "false-merge" (different stories, same cluster) or
	// "missed-merge" (same story, different clusters).
	Kind  string     `json:"kind"`
	Older PairMember `json:"older"`
	Newer PairMember `json:"newer"`
	// Explain scores the newer article against a group headed by the older
	// one, with the same rules the clusterer uses.
	Explain domain.JoinExplanation `json:"explain"`
	// Join is the decision that placed the newer article in its cluster, when
	// it joined one (nil when it opened its own cluster).
	Join *domain.JoinDecision `json:"join,omitempty"`
}

// PairMember identifies one article of a pair.
type PairMember struct {
	ID     string   `json:"id"`
	Source string   `json:"source"`
	Title  string   `json:"title"`
	Story  string   `json:"story"`
	Teams  []string `json:"teams,omitempty"`
	People []string `json:"people,omitempty"`
}

// Report is the outcome of an evaluation.
type Report struct {
	Cases     int         `json:"cases"`
	Articles  int         `json:"articles"`
	Pairs     int         `json:"pairs"`
	TP        int         `json:"tp"`
	FP        int         `json:"fp"`
	FN        int         `json:"fn"`
	TN        int         `json:"tn"`
	Precision float64     `json:"precision"`
	Recall    float64     `json:"recall"`
	F1        float64     `json:"f1"`
	Errors    []PairError `json:"errors"`
}

// Evaluate clusters every case of the corpus and scores all within-case
// pairs. articles must come from Enricher.Articles for the same corpus.
func Evaluate(c *domain.Clusterer, corpus Corpus, articles [][]domain.Article) Report {
	var r Report
	r.Cases = len(corpus.Cases)
	for ci, cs := range corpus.Cases {
		arts := articles[ci]
		r.Articles += len(arts)
		groups, decisions := c.ClusterWithDecisions(arts)
		groupOf := map[string]int{}
		for gi, g := range groups {
			for _, a := range g.Articles {
				groupOf[a.ID] = gi
			}
		}
		joinOf := map[string]domain.JoinDecision{}
		for _, d := range decisions {
			joinOf[d.ArticleID] = d
		}
		label := map[string]string{}
		for _, a := range cs.Articles {
			label[a.ID] = a.Story
		}
		for i := 0; i < len(arts); i++ {
			for j := i + 1; j < len(arts); j++ {
				a, b := arts[i], arts[j]
				same := label[a.ID] == label[b.ID]
				merged := groupOf[a.ID] == groupOf[b.ID]
				r.Pairs++
				switch {
				case same && merged:
					r.TP++
				case !same && !merged:
					r.TN++
				default:
					if merged {
						r.FP++
					} else {
						r.FN++
					}
					r.Errors = append(r.Errors, pairError(c, cs.Name, a, b, label, merged, joinOf))
				}
			}
		}
	}
	r.Precision = ratio(r.TP, r.TP+r.FP)
	r.Recall = ratio(r.TP, r.TP+r.FN)
	if r.Precision+r.Recall > 0 {
		r.F1 = 2 * r.Precision * r.Recall / (r.Precision + r.Recall)
	}
	sort.SliceStable(r.Errors, func(i, j int) bool {
		if r.Errors[i].Kind != r.Errors[j].Kind {
			return r.Errors[i].Kind < r.Errors[j].Kind
		}
		if r.Errors[i].Case != r.Errors[j].Case {
			return r.Errors[i].Case < r.Errors[j].Case
		}
		return r.Errors[i].Newer.ID < r.Errors[j].Newer.ID
	})
	return r
}

func pairError(c *domain.Clusterer, caseName string, a, b domain.Article, label map[string]string, merged bool, joinOf map[string]domain.JoinDecision) PairError {
	older, newer := a, b
	if newer.ParsePublishedAtOrZero().Before(older.ParsePublishedAtOrZero()) {
		older, newer = newer, older
	}
	pe := PairError{
		Case:    caseName,
		Kind:    "missed-merge",
		Older:   member(older, label),
		Newer:   member(newer, label),
		Explain: c.ExplainJoin(newer, older),
	}
	if merged {
		pe.Kind = "false-merge"
	}
	if d, ok := joinOf[newer.ID]; ok {
		d.At = "" // run timestamp: noise in a report
		pe.Join = &d
	}
	return pe
}

func member(a domain.Article, label map[string]string) PairMember {
	m := PairMember{ID: a.ID, Source: a.SourceID, Title: a.Display(), Story: label[a.ID], Teams: a.Teams}
	for _, p := range a.People {
		m.People = append(m.People, p.Slug)
	}
	return m
}

func ratio(n, d int) float64 {
	if d == 0 {
		return 0
	}
	return float64(n) / float64(d)
}

// WriteText writes a human-readable report with up to maxErrors error pairs
// (all of them when maxErrors < 0).
func (r Report) WriteText(w io.Writer, maxErrors int) error {
	p := func(format string, args ...any) {
		_, _ = fmt.Fprintf(w, format, args...)
	}
	p("Clustering evaluation: %d cases, %d articles, %d labelled pairs\n", r.Cases, r.Articles, r.Pairs)
	p("  TP=%d FP=%d FN=%d TN=%d\n", r.TP, r.FP, r.FN, r.TN)
	p("  precision=%.4f recall=%.4f F1=%.4f\n", r.Precision, r.Recall, r.F1)
	n := len(r.Errors)
	if maxErrors >= 0 && maxErrors < n {
		n = maxErrors
	}
	if n == 0 {
		return nil
	}
	p("\nErrors (%d of %d):\n", n, len(r.Errors))
	for _, e := range r.Errors[:n] {
		p("- [%s] %s\n", e.Kind, e.Case)
		p("    older %s (%s) %q\n", e.Older.ID, e.Older.Source, e.Older.Title)
		p("    newer %s (%s) %q\n", e.Newer.ID, e.Newer.Source, e.Newer.Title)
		x := e.Explain
		outcome := "joins"
		if !x.Joined {
			outcome = "blocked: " + x.Blocked
		}
		p("    pair: %s score=%.2f title=%.2f summary=%.2f affinity=%.2f person=%t decay=%.2f gap=%.1fh threshold=%.2f\n",
			outcome, x.Score, x.TitleScore, x.SummaryScore, x.EntityAffinity, x.SharedPerson, x.TimeDecay, x.GapHours, x.Threshold)
		if e.Join != nil {
			p("    newer joined %s via %q (title=%.2f summary=%.2f affinity=%.2f)\n",
				e.Join.GroupID, e.Join.Reason, e.Join.TitleScore, e.Join.SummaryScore, e.Join.EntityAffinity)
		}
	}
	return nil
}
