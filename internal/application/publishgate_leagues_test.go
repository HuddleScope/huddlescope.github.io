package application

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #313 (ML-08): an unexpected empty league snapshot must not wipe a
// previously populated league section, while initial, disabled, off-season
// and quiet leagues publish normally.

// leagueCandidate is a candidate whose stories are split into league
// sections: counts maps league ID -> number of stories. states sets the
// competitions index state of each league (active when it has stories,
// else the given state, default quiet).
func leagueCandidate(t *testing.T, generatedAt string, counts map[string]int, states map[string]string) *domain.Snapshot {
	t.Helper()
	total := 0
	for _, n := range counts {
		total += n
	}
	s := makeSnapshot(t, total, generatedAt, "")
	i := 0
	ids := []string{"cfl", "ncaa-fbs", "nfl"}
	for _, id := range ids {
		n, listed := counts[id]
		var section []string
		for k := 0; k < n; k++ {
			s.Stories[i].Leagues = []string{id}
			section = append(section, s.Stories[i].ID)
			i++
		}
		if listed && n > 0 {
			s.Leagues = append(s.Leagues, domain.SnapshotLeague{ID: id, Stories: section, Latest: []domain.SnapshotArticle{}})
		}
		state := domain.CompetitionStateActive
		if n == 0 {
			state = domain.CompetitionStateQuiet
			if st, ok := states[id]; ok {
				state = st
			}
		}
		s.Competitions = append(s.Competitions, domain.SnapshotCompetition{
			ID: id, Name: strings.ToUpper(id), ShortName: strings.ToUpper(id), Kind: "league",
			Path: "/" + strings.ReplaceAll(id, "-", "/") + "/", Leagues: []string{id},
			Active: state != domain.CompetitionStateDisabled, InSeason: state != domain.CompetitionStateOffSeason,
			State: state, Stories: n, Section: state != domain.CompetitionStateDisabled || n > 0,
		})
	}
	if err := s.Validate(); err != nil {
		t.Fatalf("league candidate invalid: %v", err)
	}
	return s
}

func deployedWithLeagues(t *testing.T, leagues map[string]int) *DeployedManifest {
	t.Helper()
	total := 0
	for _, n := range leagues {
		total += n
	}
	m := StampManifest(makeSnapshot(t, total, "2026-09-12T10:00:00Z", ""), "abc123")
	m.Leagues = leagues
	return &m
}

func TestEvaluatePublishGate_LeagueCoverage(t *testing.T) {
	const later = "2026-09-12T11:00:00Z"
	cases := []struct {
		name     string
		deployed map[string]int
		counts   map[string]int
		states   map[string]string
		verdict  GateVerdict
		reason   string
	}{
		{name: "populated league emptied while in season", deployed: map[string]int{"nfl": 10, "cfl": 5},
			counts: map[string]int{"nfl": 12, "cfl": 0}, verdict: GateVerdictDeny, reason: `section "cfl" had 5 stories`},
		{name: "first protected size", deployed: map[string]int{"nfl": 10, "cfl": LeagueLossMinStories},
			counts: map[string]int{"nfl": 12}, verdict: GateVerdictDeny, reason: "league coverage loss"},
		{name: "quiet league whose last stories aged out", deployed: map[string]int{"nfl": 10, "cfl": LeagueLossMinStories - 1},
			counts: map[string]int{"nfl": 12, "cfl": 0}, verdict: GateVerdictAllow},
		{name: "league switched off", deployed: map[string]int{"nfl": 10, "cfl": 5},
			counts: map[string]int{"nfl": 12, "cfl": 0}, states: map[string]string{"cfl": domain.CompetitionStateDisabled}, verdict: GateVerdictAllow},
		{name: "league went off-season", deployed: map[string]int{"nfl": 10, "cfl": 5},
			counts: map[string]int{"nfl": 12, "cfl": 0}, states: map[string]string{"cfl": domain.CompetitionStateOffSeason}, verdict: GateVerdictAllow},
		{name: "initial: newly enabled league without stories", deployed: map[string]int{"nfl": 10},
			counts: map[string]int{"nfl": 12, "cfl": 0}, verdict: GateVerdictAllow},
		{name: "a populated league shrinking is not a loss", deployed: map[string]int{"nfl": 10, "cfl": 5},
			counts: map[string]int{"nfl": 12, "cfl": 1}, verdict: GateVerdictAllow},
		{name: "manifest without league counts", deployed: nil,
			counts: map[string]int{"nfl": 12, "cfl": 0}, verdict: GateVerdictAllow},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cand := leagueCandidate(t, later, tc.counts, tc.states)
			m := deployedWithLeagues(t, tc.deployed)
			if tc.deployed == nil {
				m = deployedWithLeagues(t, map[string]int{"nfl": 15})
				m.Leagues = nil
			}
			res, err := EvaluatePublishGate(cand, m)
			if err != nil {
				t.Fatalf("EvaluatePublishGate: %v", err)
			}
			if res.Verdict != tc.verdict || !strings.Contains(res.Reason, tc.reason) {
				t.Fatalf("verdict %s (%s), want %s containing %q", res.Verdict, res.Reason, tc.verdict, tc.reason)
			}
			if fmt.Sprint(res.CandidateLeagues) != fmt.Sprint(cand.LeagueStoryCounts()) || fmt.Sprint(res.DeployedLeagues) != fmt.Sprint(m.Leagues) {
				t.Errorf("result league counts = %v / %v, want the candidate and manifest counts", res.CandidateLeagues, res.DeployedLeagues)
			}
		})
	}
}

func TestEvaluatePublishGate_LegacyCandidateNotCheckedPerLeague(t *testing.T) {
	// A candidate without competitions index (single-league data) keeps the
	// global rules only, even against a manifest with league counts.
	cand := makeSnapshot(t, 4, "2026-09-12T11:00:00Z", "")
	m := deployedWithLeagues(t, map[string]int{"nfl": 4, "cfl": 6})
	res, err := EvaluatePublishGate(cand, m)
	if err != nil || res.Verdict != GateVerdictAllow {
		t.Fatalf("verdict %s (%v), want allow", res.Verdict, err)
	}
}

func TestStampManifest_RecordsLeagueCounts(t *testing.T) {
	cand := leagueCandidate(t, "2026-09-12T11:00:00Z", map[string]int{"nfl": 3, "cfl": 2}, nil)
	m := StampManifestV2(cand, "abc", "", "", "abc", "run-1")
	if m.Leagues["nfl"] != 3 || m.Leagues["cfl"] != 2 || len(m.Leagues) != 2 {
		t.Fatalf("manifest leagues = %v, want nfl=3 cfl=2", m.Leagues)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("stamped manifest invalid: %v", err)
	}
	m.Leagues["Bad ID"] = 1
	if err := m.Validate(); err == nil {
		t.Error("a manifest with an invalid league ID must be invalid")
	}
}

func TestContentSHA256_CompetitionStateIsContent(t *testing.T) {
	a := leagueCandidate(t, "2026-09-12T11:00:00Z", map[string]int{"nfl": 2, "cfl": 0}, nil)
	b := leagueCandidate(t, "2026-09-12T11:00:00Z", map[string]int{"nfl": 2, "cfl": 0}, map[string]string{"cfl": domain.CompetitionStateOffSeason})
	if ContentSHA256(a) == ContentSHA256(b) {
		t.Error("a league going off-season must change the content hash, so the new state is published")
	}
	// A snapshot without league data hashes exactly as before issue #313,
	// so deployed manifests of such snapshots still compare identical.
	legacy := makeSnapshot(t, 2, "2026-09-12T11:00:00Z", "")
	before, err := json.Marshal(struct {
		Version string                   `json:"version"`
		Stories []domain.SnapshotStory   `json:"stories"`
		Latest  []domain.SnapshotArticle `json:"latest"`
		Teams   []domain.SnapshotTeam    `json:"teams"`
	}{legacy.Version, legacy.Stories, legacy.Latest, legacy.Teams})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(before)
	if got := ContentSHA256(legacy); got != hex.EncodeToString(sum[:]) {
		t.Errorf("legacy content hash changed: %s", got)
	}
}
