package domain

import (
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"
)

// Issue #317 (ML-12): classifier quality on the labelled corpus. Every case
// of testdata/competition/golden.yaml is classified with every competition
// enabled and compared with its truth (the reviewed `truth`, else the
// expected leagues of an accepted case, else none). Precision per league is
// the share of entries assigned to the league that are about it; recall is
// the share of entries about the league that are assigned to it. A withheld
// real story costs recall, never precision: publishing in the wrong league is
// the failure the budgets forbid.

// competitionBudgets are the quality floors, set from measurement (see
// docs/multi-league-release.md). Raising a floor is a reviewed change;
// lowering one needs a written reason in the corpus.
type competitionBudgets struct {
	MinPrecision map[string]float64 `yaml:"min_precision"`
	MinRecall    map[string]float64 `yaml:"min_recall"`
	// MaxWrongLeague is the number of (case, league) assignments allowed
	// outside the truth, over every league.
	MaxWrongLeague int `yaml:"max_wrong_league"`
}

type leagueQuality struct {
	League         string
	TP, FP, FN     int
	Precision, Rec float64
}

// truthOf returns the reviewed competitions of a case.
func (gc competitionGoldenCase) truthOf() []string {
	if gc.Truth != nil {
		return gc.Truth
	}
	if gc.Outcome == string(CompetitionAccepted) {
		return gc.Leagues
	}
	return nil
}

// measureCompetitionQuality classifies every case and counts, per league,
// true positives, false positives and false negatives.
func measureCompetitionQuality(t *testing.T, g competitionGolden, leagues []string) ([]leagueQuality, []string) {
	t.Helper()
	c := multiLeagueClassifier(t, g)
	q := map[string]*leagueQuality{}
	for _, l := range leagues {
		q[l] = &leagueQuality{League: l}
	}
	var wrong []string
	for _, gc := range g.Cases {
		truth := gc.truthOf()
		var got []string
		if res := c.Classify(gc.input()); res.Outcome == CompetitionAccepted {
			got = res.Leagues
		}
		for _, l := range got {
			if slices.Contains(truth, l) {
				q[l].TP++
			} else {
				q[l].FP++
				wrong = append(wrong, gc.ID+"->"+l)
			}
		}
		for _, l := range truth {
			if !slices.Contains(got, l) {
				q[l].FN++
			}
		}
	}
	out := make([]leagueQuality, 0, len(leagues))
	for _, l := range leagues {
		m := q[l]
		m.Precision, m.Rec = 1, 1
		if m.TP+m.FP > 0 {
			m.Precision = float64(m.TP) / float64(m.TP+m.FP)
		}
		if m.TP+m.FN > 0 {
			m.Rec = float64(m.TP) / float64(m.TP+m.FN)
		}
		out = append(out, *m)
	}
	sort.Strings(wrong)
	return out, wrong
}

func TestCompetitionGolden_Quality(t *testing.T) {
	g := loadCompetitionGolden(t)
	reg := loadTestCompetitionRegistry(t, true)
	leagues := reg.Leagues()
	known := map[string]bool{}
	for _, l := range leagues {
		known[l] = true
	}
	for _, gc := range g.Cases {
		if gc.Truth == nil {
			continue
		}
		if len(gc.Truth) == 0 {
			t.Errorf("%s: an empty truth is the default; remove it", gc.ID)
		}
		for _, l := range gc.Truth {
			if !known[l] {
				t.Errorf("%s: truth %q is not a league of conf/leagues.yaml", gc.ID, l)
			}
		}
		if gc.Outcome == string(CompetitionAccepted) && slices.Equal(gc.Truth, gc.Leagues) {
			t.Errorf("%s: truth equals the expected leagues; remove it", gc.ID)
		}
	}

	quality, wrong := measureCompetitionQuality(t, g, leagues)
	var report strings.Builder
	fmt.Fprintf(&report, "| League | TP | FP | FN | Precision | Recall |\n|---|---:|---:|---:|---:|---:|\n")
	for _, m := range quality {
		fmt.Fprintf(&report, "| %s | %d | %d | %d | %.3f | %.3f |\n", m.League, m.TP, m.FP, m.FN, m.Precision, m.Rec)
	}
	t.Logf("competition classifier quality (corpus v%d, ruleset %s):\n%s", g.CorpusVersion, g.RulesetVersion, report.String())
	if os.Getenv("HSC_DUMP_COMPETITION_QUALITY") != "" {
		fmt.Print(report.String())
	}

	b := g.QualityBudgets
	if len(wrong) > b.MaxWrongLeague {
		t.Errorf("%d wrong-league assignments (budget %d): %v", len(wrong), b.MaxWrongLeague, wrong)
	}
	for _, m := range quality {
		minP, okP := b.MinPrecision[m.League]
		minR, okR := b.MinRecall[m.League]
		if !okP || !okR {
			t.Errorf("%s: no quality budget; add min_precision and min_recall to quality_budgets", m.League)
			continue
		}
		if m.Precision < minP {
			t.Errorf("%s: precision %.3f below budget %.3f", m.League, m.Precision, minP)
		}
		if m.Rec < minR {
			t.Errorf("%s: recall %.3f below budget %.3f", m.League, m.Rec, minR)
		}
	}
	for l := range b.MinPrecision {
		if !known[l] {
			t.Errorf("quality_budgets names unknown league %q", l)
		}
	}
}
