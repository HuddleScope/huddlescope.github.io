package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// rankTestFixtures: the fresher story wins, so "older above newer" fails.
const rankTestFixtures = `
cases:
  - name: freshness
    categories: [major_confirmed]
    now: 2026-11-28T18:00:00Z
    stories:
      - id: newer
        articles:
          - {source: s1, title: Pittsburgh Steelers sign kicker, url: "https://s1.example/1", published_at: "2026-11-28T17:00:00Z"}
      - id: older
        articles:
          - {source: s2, title: Pittsburgh Steelers practice notes, url: "https://s2.example/1", published_at: "2026-11-27T17:00:00Z"}
    expect:
      above:
        - [%s, %s]
`

func runRankEval(t *testing.T, cfg config.Config, above [2]string, args ...string) (string, error) {
	t.Helper()
	fixtures := filepath.Join(t.TempDir(), "fixtures.yaml")
	body := strings.Replace(strings.Replace(rankTestFixtures, "%s", above[0], 1), "%s", above[1], 1)
	require.NoError(t, os.WriteFile(fixtures, []byte(body), 0o600))
	d := NewDeps(WithLoadConfig(func(string, config.Overrides) (config.Config, error) { return cfg, nil }))
	var out strings.Builder
	cmd := NewRankCommand(d)
	cmd.SetOut(&out)
	cmd.SetErr(&strings.Builder{})
	cmd.SetArgs(append([]string{"eval", "--fixtures", fixtures}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func rankTestConfig() config.Config {
	cfg := clusterTestConfig(0.5)
	cfg.Scoring = domain.DefaultScorePolicy()
	return cfg
}

var (
	rankPass = [2]string{"newer", "older"}
	rankFail = [2]string{"older", "newer"}
)

// TestRankEval (#30): the offline evaluation reports the checks as text or
// JSON, and --gate passes when every check holds.
func TestRankEval(t *testing.T) {
	out, err := runRankEval(t, rankTestConfig(), rankPass, "--gate", "-v")
	require.NoError(t, err)
	assert.Contains(t, out, "1 cases, 1 checks, 0 failed")
	assert.Contains(t, out, "PASS newer ranks above older")

	out, err = runRankEval(t, rankTestConfig(), rankPass, "-o", "json")
	require.NoError(t, err)
	var rep struct {
		Report struct {
			Checks, Failed int
			Cases          []struct {
				Stories []struct{ ID string }
			}
		} `json:"report"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &rep))
	assert.Equal(t, 1, rep.Report.Checks)
	assert.Equal(t, "newer", rep.Report.Cases[0].Stories[0].ID)
}

// TestRankEval_Gate (#30): --gate fails when a check fails; without it the
// failure is only reported.
func TestRankEval_Gate(t *testing.T) {
	_, err := runRankEval(t, rankTestConfig(), rankFail, "--gate")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "1 of 1 ranking checks failed")

	out, err := runRankEval(t, rankTestConfig(), rankFail)
	require.NoError(t, err)
	assert.Contains(t, out, "FAIL older ranks above newer")
}

// TestRankEval_Candidate (#30): a candidate scoring file is compared with
// the configured one, and --gate judges the candidate.
func TestRankEval_Candidate(t *testing.T) {
	dir := t.TempDir()
	// Freshness only barely matters and importance dominates: both stories
	// have one team, so the newer one still wins, with lower scores.
	cand := filepath.Join(dir, "candidate.yaml")
	require.NoError(t, os.WriteFile(cand, []byte("weights: {freshness: 0.1, source_diversity: 0.1, importance: 0.7, momentum: 0.1}\n"), 0o600))

	out, err := runRankEval(t, rankTestConfig(), rankPass, "--candidate", cand, "--gate")
	require.NoError(t, err)
	assert.Contains(t, out, "configured: 0 failed")
	assert.Contains(t, out, "candidate:  0 failed")
	assert.Contains(t, out, "freshness")

	out, err = runRankEval(t, rankTestConfig(), rankPass, "--candidate", cand, "-o", "json")
	require.NoError(t, err)
	var rep struct {
		Candidate  string `json:"candidate"`
		Comparison struct {
			Stories []struct {
				ID          string  `json:"id"`
				BeforeScore float64 `json:"beforeScore"`
				AfterScore  float64 `json:"afterScore"`
			} `json:"stories"`
		} `json:"comparison"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &rep))
	assert.Equal(t, cand, rep.Candidate)
	require.Len(t, rep.Comparison.Stories, 2)
	assert.NotEqual(t, rep.Comparison.Stories[0].BeforeScore, rep.Comparison.Stories[0].AfterScore)

	_, err = runRankEval(t, rankTestConfig(), rankPass, "--candidate", filepath.Join(dir, "missing.yaml"))
	require.Error(t, err)
}

func TestRankEval_Errors(t *testing.T) {
	_, err := runRankEval(t, rankTestConfig(), rankPass, "-o", "yaml")
	require.Error(t, err)

	_, err = runRankEval(t, clusterTestConfig(0.5), rankPass)
	require.Error(t, err, "an invalid (zero) scoring policy is an error")

	d := NewDeps(WithLoadConfig(func(string, config.Overrides) (config.Config, error) { return rankTestConfig(), nil }))
	cmd := NewRankCommand(d)
	cmd.SetOut(&strings.Builder{})
	cmd.SetErr(&strings.Builder{})
	cmd.SetArgs([]string{"eval", "--fixtures", filepath.Join(t.TempDir(), "missing.yaml")})
	require.Error(t, cmd.Execute())
}
