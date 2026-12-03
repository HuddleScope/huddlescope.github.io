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

func traceDeps(rules *domain.RelevanceRules, teams []config.Team) *Deps {
	return NewDeps(WithLoadConfig(func(string, config.Overrides) (config.Config, error) {
		return config.Config{
			RelevanceFile:   "conf/nfl_relevance.yaml",
			Relevance:       rules,
			Teams:           teams,
			TeamAttribution: domain.TeamAttributionRules{BackgroundPrefixes: []string{"former"}},
			Sources: []config.Source{{ID: "team", URL: "https://team.example/rss", Category: "team-official",
				Admission: domain.AdmissionTeamDedicated, AdmissionReason: "team site"}},
		}, nil
	}))
}

var traceTeams = []config.Team{
	{Slug: "atlanta-falcons", Name: "Atlanta Falcons", ShortName: "Falcons", Abbreviation: "ATL", Aliases: []string{"falcons"}},
	{Slug: "seattle-seahawks", Name: "Seattle Seahawks", ShortName: "Seahawks", Abbreviation: "SEA"},
}

func runTrace(t *testing.T, d *Deps, args ...string) (string, error) {
	t.Helper()
	var out strings.Builder
	cmd := NewRelevanceCommand(d)
	cmd.SetOut(&out)
	cmd.SetErr(&strings.Builder{})
	cmd.SetArgs(append([]string{"trace"}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func TestRelevanceTrace_BackgroundMentionJSON(t *testing.T) {
	rules := &domain.RelevanceRules{Version: "t1", NFLTerms: []string{"nfl"}, CollegeTerms: []string{"colorado state"}}
	out, err := runTrace(t, traceDeps(rules, traceTeams), "-o", "json",
		"--title", "Colorado State fires Jim Mora for cause",
		"--summary", "Mora, a former Atlanta Falcons and Seattle Seahawks head coach.")
	require.NoError(t, err)
	var tr domain.AttributionTrace
	require.NoError(t, json.Unmarshal([]byte(out), &tr))
	assert.NotEqual(t, domain.RelevanceAcceptNFL, tr.Admission)
	assert.Empty(t, tr.Teams)
	require.Len(t, tr.Mentions, 2)
	for _, m := range tr.Mentions {
		assert.Equal(t, domain.TeamRoleBackground, m.Role)
		assert.Equal(t, "former", m.Cue)
		assert.False(t, m.Attributed)
	}
}

func TestRelevanceTrace_TextOnTeamFeed(t *testing.T) {
	rules := &domain.RelevanceRules{Version: "t1", NFLTerms: []string{"nfl"}}
	out, err := runTrace(t, traceDeps(rules, traceTeams), "--source", "team", "--title", "ATL signs K", "--summary", "The Falcons added depth.")
	require.NoError(t, err)
	assert.Contains(t, out, "admission  accept_nfl (policy team_dedicated)")
	assert.Contains(t, out, "teams      atlanta-falcons")
	assert.Contains(t, out, "abbreviation")

	out, err = runTrace(t, traceDeps(rules, traceTeams), "--title", "Weather report")
	require.NoError(t, err)
	assert.Contains(t, out, "teams      (none)")
	assert.Contains(t, out, "event      other")
	assert.Contains(t, out, "no team mentions")
}

// TestRelevanceTrace_ContextualOpponent (issue #342): the trace shows the
// event, its cue and the opponent the rules keep as context.
func TestRelevanceTrace_ContextualOpponent(t *testing.T) {
	rules := &domain.RelevanceRules{Version: "t1", NFLTerms: []string{"nfl"}}
	d := NewDeps(WithLoadConfig(func(string, config.Overrides) (config.Config, error) {
		return config.Config{
			RelevanceFile: "conf/nfl_relevance.yaml",
			Relevance:     rules,
			Teams:         traceTeams,
			TeamAttribution: domain.TeamAttributionRules{OpponentCues: []string{"loss to"},
				InjuryEventCues: []string{"injury"}},
			Sources: []config.Source{{ID: "team", URL: "https://team.example/rss", Category: "team-official",
				Admission: domain.AdmissionTeamDedicated, AdmissionReason: "team site"}},
		}, nil
	}))
	out, err := runTrace(t, d, "--source", "team", "--title", "Falcons QB out with injury",
		"--summary", "He was hurt in the loss to the Seahawks.")
	require.NoError(t, err)
	assert.Contains(t, out, "teams      atlanta-falcons\n")
	assert.Contains(t, out, "event      injury (cue injury)")
	assert.Contains(t, out, "contextual_opponent")
}

func TestRelevanceTrace_Errors(t *testing.T) {
	rules := &domain.RelevanceRules{Version: "t1", NFLTerms: []string{"nfl"}}
	for name, tc := range map[string]struct {
		rules *domain.RelevanceRules
		teams []config.Team
		args  []string
		code  int
	}{
		"no input":        {rules, traceTeams, nil, 2},
		"bad output":      {rules, traceTeams, []string{"--title", "x", "-o", "xml"}, 2},
		"unknown source":  {rules, traceTeams, []string{"--title", "x", "--source", "nope"}, 2},
		"no ruleset":      {nil, traceTeams, []string{"--title", "x"}, 1},
		"invalid ruleset": {&domain.RelevanceRules{Version: "x"}, traceTeams, []string{"--title", "x"}, 1},
		"no teams":        {rules, nil, []string{"--title", "x"}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := runTrace(t, traceDeps(tc.rules, tc.teams), tc.args...)
			var exitErr *ExitError
			require.ErrorAs(t, err, &exitErr)
			assert.Equal(t, tc.code, exitErr.Code)
		})
	}
}
