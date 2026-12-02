package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #339 (GATE-06): `relevance explain`.

func explainDeps() *Deps {
	rules := &domain.RelevanceRules{Version: "t1", NFLTerms: []string{"nfl"},
		NFLPathSegments: []string{"nfl"}, NonNFLPathSegments: []string{"nba"}, NonNFLTerms: []string{"nba"}}
	return NewDeps(WithLoadConfig(func(string, config.Overrides) (config.Config, error) {
		return config.Config{
			RelevanceFile: "conf/nfl_relevance.yaml",
			Relevance:     rules,
			Teams:         traceTeams,
			Sources: []config.Source{
				{ID: "pfn", URL: "https://pfn.example/rss", Category: "national", Enabled: true, Admission: domain.AdmissionStrict},
				{ID: "mixed", URL: "https://mixed.example/rss", Category: domain.CategoryAllSports, Admission: domain.AdmissionNFLDedicated},
			},
		}, nil
	}))
}

func runExplain(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out strings.Builder
	cmd := NewRelevanceCommand(explainDeps())
	cmd.SetOut(&out)
	cmd.SetErr(&strings.Builder{})
	cmd.SetArgs(append([]string{"explain"}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func TestRelevanceExplain_JSONWithheldLeak(t *testing.T) {
	args := []string{"-o", "json", "--source", "pfn", "--title", "Fans react to LeBron James",
		"--summary", "secret summary text", "--url", "https://pfn.example/nba/lebron/"}
	out, err := runExplain(t, args...)
	require.NoError(t, err)
	var ex domain.AdmissionExplanation
	require.NoError(t, json.Unmarshal([]byte(out), &ex))
	assert.Equal(t, "explain", ex.Mode)
	assert.False(t, ex.ProductionWrite)
	assert.Equal(t, "t1", ex.RulesetVersion)
	assert.True(t, ex.Source.Known)
	assert.Equal(t, domain.AdmissionStrict, ex.Source.EffectivePolicy)
	assert.Equal(t, "national", ex.Source.Category)
	assert.False(t, ex.Admitted)
	assert.Equal(t, domain.RelevanceRejectNonNFL, ex.Admission)
	assert.NotEmpty(t, ex.Classifier.Reasons)
	assert.NotContains(t, out, "secret summary text", "summaries are never printed")

	again, err := runExplain(t, args...)
	require.NoError(t, err)
	assert.Equal(t, out, again, "deterministic")
}

func TestRelevanceExplain_TextPolicyOverrideAndUnknown(t *testing.T) {
	out, err := runExplain(t, "--source", "mixed", "--title", "NFL owners approve new rule")
	require.NoError(t, err)
	assert.Contains(t, out, "mode        explain")
	assert.Contains(t, out, "policy      strict (declared nfl_dedicated, overridden: category_all_sports)")
	assert.Contains(t, out, "admission   accept_nfl (admitted true, basis classifier_accept)")

	out, err = runExplain(t, "--source", "nope", "--title", "NFL owners approve new rule")
	require.NoError(t, err)
	assert.Contains(t, out, "overridden: unknown_source")
}

func TestRelevanceExplain_Errors(t *testing.T) {
	_, err := runExplain(t)
	require.Error(t, err)
	_, err = runExplain(t, "--title", "x", "-o", "yaml")
	require.Error(t, err)
}
