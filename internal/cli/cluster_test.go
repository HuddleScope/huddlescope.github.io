package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
)

const clusterTestCorpus = `{"cases":[{"name":"rodgers","articles":[
 {"id":"a1","source":"s1","title":"Steelers release Aaron Rodgers","url":"https://s1.example/1","publishedAt":"2026-11-25T10:00:00Z","story":"release"},
 {"id":"a2","source":"s2","title":"Steelers release Aaron Rodgers","url":"https://s2.example/1","publishedAt":"2026-11-25T10:05:00Z","story":"release"},
 {"id":"a3","source":"s3","title":"Steelers release QB Aaron Rodgers","url":"https://s3.example/1","publishedAt":"2026-11-25T11:00:00Z","story":"release"},
 {"id":"a4","source":"s1","title":"Steelers injury report","url":"https://s1.example/2","publishedAt":"2026-11-25T12:00:00Z","story":"injuries"}
]}]}`

func runClusterEval(t *testing.T, cfg config.Config, args ...string) (string, error) {
	t.Helper()
	corpus := filepath.Join(t.TempDir(), "corpus.json")
	require.NoError(t, os.WriteFile(corpus, []byte(clusterTestCorpus), 0o600))
	d := NewDeps(WithLoadConfig(func(string, config.Overrides) (config.Config, error) { return cfg, nil }))
	var out strings.Builder
	cmd := NewClusterCommand(d)
	cmd.SetOut(&out)
	cmd.SetErr(&strings.Builder{})
	cmd.SetArgs(append([]string{"eval", "--corpus", corpus}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func clusterTestConfig(threshold float64) config.Config {
	return config.Config{
		Teams:               []config.Team{{Slug: "pittsburgh-steelers", Name: "Pittsburgh Steelers", ShortName: "Steelers", Abbreviation: "PIT"}},
		SimilarityThreshold: threshold,
		TemporalWindow:      48 * time.Hour,
		HeartbeatFile:       "h.json",
		FeedsFile:           "f.json",
		DataDir:             "data",
		HugoContentDir:      "content",
		DataFile:            "homepage.json",
		RequestTimeout:      time.Second,
		UserAgent:           "test",
	}
}

// TestClusterEval (#268): the offline evaluation reports the configured
// clusterer next to the baseline, as text or JSON.
func TestClusterEval(t *testing.T) {
	out, err := runClusterEval(t, clusterTestConfig(0.5), "--gate")
	require.NoError(t, err)
	assert.Contains(t, out, "Baseline (pre-#268): precision=1.0000")
	assert.Contains(t, out, "1 cases, 4 articles, 6 labelled pairs")

	out, err = runClusterEval(t, clusterTestConfig(0.5), "-o", "json")
	require.NoError(t, err)
	var rep struct {
		Baseline  struct{ F1 float64 }    `json:"baseline"`
		Current   struct{ Pairs, TP int } `json:"current"`
		Regressed bool                    `json:"regressed"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &rep))
	assert.Equal(t, 6, rep.Current.Pairs)
	assert.False(t, rep.Regressed)
}

// TestClusterEval_Gate (#268): --gate fails when the configured clusterer is
// worse than the baseline.
func TestClusterEval_Gate(t *testing.T) {
	_, err := runClusterEval(t, clusterTestConfig(1.0), "--gate")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "regressed")

	_, err = runClusterEval(t, clusterTestConfig(1.0))
	require.NoError(t, err, "without --gate a regression is only reported")
}

func TestClusterEval_Errors(t *testing.T) {
	_, err := runClusterEval(t, clusterTestConfig(0.5), "-o", "yaml")
	require.Error(t, err)

	d := NewDeps(WithLoadConfig(func(string, config.Overrides) (config.Config, error) { return clusterTestConfig(0.5), nil }))
	cmd := NewClusterCommand(d)
	cmd.SetOut(&strings.Builder{})
	cmd.SetErr(&strings.Builder{})
	cmd.SetArgs([]string{"eval", "--corpus", filepath.Join(t.TempDir(), "missing.json")})
	require.Error(t, cmd.Execute())
}
