package rankeval

import (
	"fmt"
	"io"
	"math"
)

// StoryDelta is one story's movement between two scoring policies.
type StoryDelta struct {
	Case        string  `json:"case"`
	ID          string  `json:"id"`
	BeforeRank  int     `json:"beforeRank"`
	AfterRank   int     `json:"afterRank"`
	BeforeScore float64 `json:"beforeScore"`
	AfterScore  float64 `json:"afterScore"`
}

// RankDelta is how many places the story rose (positive) or fell.
func (d StoryDelta) RankDelta() int { return d.BeforeRank - d.AfterRank }

// ScoreDelta is the score change.
func (d StoryDelta) ScoreDelta() float64 { return d.AfterScore - d.BeforeScore }

// CheckChange is an expectation whose outcome differs between policies.
type CheckChange struct {
	Case   string `json:"case"`
	Detail string `json:"detail"`
	// Now is "pass" (fixed by the candidate) or "fail" (broken by it).
	Now string `json:"now"`
	Got string `json:"got"`
}

// Comparison sets a candidate policy's report against the configured one.
type Comparison struct {
	Before  Report        `json:"before"`
	After   Report        `json:"after"`
	Stories []StoryDelta  `json:"stories"`
	Changed []CheckChange `json:"changedChecks"`
}

// Compare pairs the stories and checks of two reports of the same fixtures.
func Compare(before, after Report) Comparison {
	c := Comparison{Before: before, After: after}
	for ci, bc := range before.Cases {
		if ci >= len(after.Cases) {
			break
		}
		ac := after.Cases[ci]
		afterByID := map[string]StoryResult{}
		for _, s := range ac.Stories {
			afterByID[s.ID] = s
		}
		for _, bs := range bc.Stories {
			as := afterByID[bs.ID]
			c.Stories = append(c.Stories, StoryDelta{
				Case: bc.Name, ID: bs.ID,
				BeforeRank: bs.Rank, AfterRank: as.Rank,
				BeforeScore: bs.Score, AfterScore: as.Score,
			})
		}
		for i, bch := range bc.Checks {
			if i >= len(ac.Checks) || ac.Checks[i].Passed == bch.Passed {
				continue
			}
			now := "fail"
			if ac.Checks[i].Passed {
				now = "pass"
			}
			c.Changed = append(c.Changed, CheckChange{Case: bc.Name, Detail: bch.Detail, Now: now, Got: ac.Checks[i].Got})
		}
	}
	return c
}

// WriteText writes the comparison: totals for both policies, the checks
// the candidate fixes or breaks, then every story's score and rank change
// (only the stories that moved unless verbose).
func (c Comparison) WriteText(w io.Writer, verbose bool) error {
	p := func(format string, args ...any) {
		_, _ = fmt.Fprintf(w, format, args...)
	}
	p("Ranking evaluation: %d cases, %d checks\n", len(c.Before.Cases), c.Before.Checks)
	p("  configured: %d failed\n", c.Before.Failed)
	p("  candidate:  %d failed\n", c.After.Failed)
	if len(c.Changed) > 0 {
		p("\nChecks changed by the candidate:\n")
		for _, ch := range c.Changed {
			verb := "BREAKS"
			if ch.Now == "pass" {
				verb = "FIXES "
			}
			p("  %s %s: %s (got %s)\n", verb, ch.Case, ch.Detail, ch.Got)
		}
	}
	p("\n%-34s %-24s %8s %8s %8s %6s\n", "case", "story", "before", "after", "delta", "rank")
	for _, d := range c.Stories {
		moved := d.RankDelta() != 0 || math.Abs(d.ScoreDelta()) >= 0.005
		if !moved && !verbose {
			continue
		}
		rank := fmt.Sprintf("#%d", d.AfterRank)
		if d.RankDelta() != 0 {
			rank = fmt.Sprintf("#%d->#%d", d.BeforeRank, d.AfterRank)
		}
		p("%-34s %-24s %8.2f %8.2f %+8.2f %6s\n", d.Case, d.ID, d.BeforeScore, d.AfterScore, d.ScoreDelta(), rank)
	}
	return nil
}
