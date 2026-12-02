package cli

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/rss"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// shadowFetcher serves canned entries per source and counts fetches.
type shadowFetcher struct {
	entries []domain.FeedEntry
	err     error
	status  int
	calls   *int
}

func (f shadowFetcher) Fetch(context.Context, string) ([]domain.FeedEntry, error) {
	*f.calls++
	return f.entries, f.err
}

func (f shadowFetcher) LastHTTPStatus() int { return f.status }

func shadowDeps(t *testing.T, relevance *domain.RelevanceRules, fetchers map[string]shadowFetcher, fetched *[]string) *Deps {
	t.Helper()
	return NewDeps(
		WithLoadConfig(func(string, config.Overrides) (config.Config, error) {
			return config.Config{
				RelevanceFile: "conf/nfl_relevance.yaml",
				Relevance:     relevance,
				Teams:         []config.Team{{Slug: "new-york-giants", Name: "New York Giants", ShortName: "Giants", Abbreviation: "NYG"}},
				Sources: []config.Source{
					{ID: "mixed", URL: "https://mixed.example/rss", Category: domain.CategoryAllSports},
					{ID: "flagged", URL: "https://flagged.example/rss", Category: "national", Verification: domain.VerificationRequiresNFLFilter, Enabled: true},
					{ID: "team", URL: "https://team.example/rss", Category: "team-official", Enabled: true,
						Admission: domain.AdmissionTeamDedicated, AdmissionReason: "team site"},
				},
			}, nil
		}),
		WithNewFetcher(func(src domain.FeedSource, _ ...rss.Option) domain.FeedFetcher {
			*fetched = append(*fetched, src.ID)
			if f, ok := fetchers[src.ID]; ok {
				return f
			}
			calls := 0
			return shadowFetcher{err: errors.New("unexpected fetch of " + src.URL), calls: &calls}
		}),
	)
}

func shadowByID(doc shadowReportJSON) map[string]domain.ShadowSourceReport {
	out := map[string]domain.ShadowSourceReport{}
	for _, r := range doc.Sources {
		out[r.SourceID] = r
	}
	return out
}

func shadowRules() *domain.RelevanceRules {
	return &domain.RelevanceRules{Version: "t1", NFLTerms: []string{"nfl"}, NonNFLTerms: []string{"nba"}, FootballTerms: []string{"football"}}
}

func TestRelevanceShadow_GatedSourcesOnlyNothingStored(t *testing.T) {
	calls := 0
	entries := []domain.FeedEntry{
		{Title: "NFL deadline recap", URL: "https://mixed.example/1"},
		{Title: "NBA opening night", URL: "https://mixed.example/2"},
		{Title: "Giants rally late", URL: "https://mixed.example/3"},
	}
	var fetched []string
	d := shadowDeps(t, shadowRules(), map[string]shadowFetcher{
		"mixed":   {entries: entries, status: 200, calls: &calls},
		"flagged": {entries: entries[:1], status: 200, calls: &calls},
	}, &fetched)

	var out strings.Builder
	cmd := NewRelevanceCommand(d)
	cmd.SetOut(&out)
	cmd.SetErr(&strings.Builder{})
	cmd.SetArgs([]string{"shadow", "--output", "json", "--items"})
	require.NoError(t, cmd.Execute())

	// Disabled strict sources are evaluated too; dedicated sources only on
	// request (issue #334: "flagged" declares no policy, so it is strict).
	assert.ElementsMatch(t, []string{"mixed", "flagged"}, fetched)
	var doc shadowReportJSON
	require.NoError(t, json.Unmarshal([]byte(out.String()), &doc))
	assert.Equal(t, "t1", doc.RulesetVersion)
	require.Len(t, doc.Sources, 2)
	m := shadowByID(doc)["mixed"]
	assert.False(t, m.Enabled)
	assert.Equal(t, domain.RelevanceCounts{RulesetVersion: "t1", Policy: "strict", Classified: 3, Accepted: 1, Rejected: 1, Ambiguous: 1}, m.RelevanceCounts)
	assert.Equal(t, 200, m.HTTPStatus)
	require.Len(t, m.Items, 3)
	assert.Equal(t, domain.RelevanceAmbiguous, m.Items[2].Decision)
	assert.Equal(t, 2, calls, "each feed is fetched exactly once")
}

func TestRelevanceShadow_TextReportAndAdHocURL(t *testing.T) {
	calls := 0
	var fetched []string
	d := shadowDeps(t, shadowRules(), map[string]shadowFetcher{
		"url:extra.example/feed": {entries: []domain.FeedEntry{{Title: "Football notes"}}, status: 200, calls: &calls},
		"team":                   {entries: []domain.FeedEntry{{Title: "Giants rally late"}}, status: 200, calls: &calls},
	}, &fetched)

	var out strings.Builder
	cmd := NewRelevanceCommand(d)
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"shadow", "--source", "team", "--url", "https://extra.example/feed/", "--items"})
	require.NoError(t, cmd.Execute())
	assert.Equal(t, []string{"team", "url:extra.example/feed"}, fetched)
	text := out.String()
	for _, want := range []string{"Nothing is stored or published", "url:extra.example/feed", "weak_evidence_only", "ambiguous", "Football notes",
		"POLICY", "team_dedicated", "ambiguous -> accept_nfl"} {
		assert.Contains(t, text, want)
	}
}

func TestRelevanceShadow_FetchFailureIsReportedApartFromCounts(t *testing.T) {
	calls := 0
	var fetched []string
	d := shadowDeps(t, shadowRules(), map[string]shadowFetcher{
		"mixed":   {err: errors.New("request failed with status 404"), status: 404, calls: &calls},
		"flagged": {entries: []domain.FeedEntry{{Title: "NBA notes"}}, status: 200, calls: &calls},
	}, &fetched)

	var out strings.Builder
	cmd := NewRelevanceCommand(d)
	cmd.SetOut(&out)
	cmd.SetErr(&strings.Builder{})
	cmd.SetArgs([]string{"shadow", "-o", "json"})
	err := cmd.Execute()
	var exitErr *ExitError
	require.ErrorAs(t, err, &exitErr)
	assert.Equal(t, 1, exitErr.Code)

	var doc shadowReportJSON
	require.NoError(t, json.Unmarshal([]byte(out.String()), &doc), "the report is printed before the failure exit")
	require.Len(t, doc.Sources, 2)
	byID := shadowByID(doc)
	assert.Contains(t, byID["mixed"].Error, "404")
	assert.Equal(t, 404, byID["mixed"].HTTPStatus)
	assert.Zero(t, byID["mixed"].Classified, "a fetch failure is not counted as filtered content")
	assert.Empty(t, byID["flagged"].Error)
	assert.Equal(t, 1, byID["flagged"].Rejected)
}

func TestRelevanceShadow_Errors(t *testing.T) {
	calls := 0
	for name, tc := range map[string]struct {
		rules *domain.RelevanceRules
		args  []string
		code  int
	}{
		"no ruleset":      {nil, []string{"shadow"}, 1},
		"invalid ruleset": {&domain.RelevanceRules{Version: "x"}, []string{"shadow"}, 1},
		"unknown source":  {shadowRules(), []string{"shadow", "--source", "nope"}, 2},
		"bad url":         {shadowRules(), []string{"shadow", "--url", "ftp://x"}, 2},
		"bad output":      {shadowRules(), []string{"shadow", "-o", "xml"}, 2},
		"bad max":         {shadowRules(), []string{"shadow", "--max-entries", "0"}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			var fetched []string
			d := shadowDeps(t, tc.rules, map[string]shadowFetcher{"mixed": {calls: &calls}, "flagged": {calls: &calls}}, &fetched)
			cmd := NewRelevanceCommand(d)
			cmd.SetOut(&strings.Builder{})
			cmd.SetErr(&strings.Builder{})
			cmd.SetArgs(tc.args)
			err := cmd.Execute()
			var exitErr *ExitError
			require.ErrorAs(t, err, &exitErr)
			assert.Equal(t, tc.code, exitErr.Code)
			assert.Empty(t, fetched, "nothing is fetched on a configuration error")
		})
	}
}

func TestRelevanceShadow_NoGatedSource(t *testing.T) {
	d := NewDeps(WithLoadConfig(func(string, config.Overrides) (config.Config, error) {
		return config.Config{Relevance: shadowRules(), Sources: []config.Source{{ID: "team", URL: "https://team.example/rss",
			Admission: domain.AdmissionTeamDedicated, AdmissionReason: "team site"}}}, nil
	}))
	cmd := NewRelevanceCommand(d)
	cmd.SetOut(&strings.Builder{})
	cmd.SetErr(&strings.Builder{})
	cmd.SetArgs([]string{"shadow"})
	var exitErr *ExitError
	require.ErrorAs(t, cmd.Execute(), &exitErr)
	assert.Equal(t, 2, exitErr.Code)
}

// Issue #334: a named source is evaluated under its own effective policy, so
// the shadow report matches production admission.
func TestRelevanceShadow_UsesEffectivePolicy(t *testing.T) {
	calls := 0
	var fetched []string
	entries := []domain.FeedEntry{
		{Title: "Giants rally late", URL: "https://team.example/1"},
		{Title: "Owner courtside for NBA opener", URL: "https://team.example/2"},
	}
	d := shadowDeps(t, shadowRules(), map[string]shadowFetcher{
		"team": {entries: entries, status: 200, calls: &calls},
	}, &fetched)
	var out strings.Builder
	cmd := NewRelevanceCommand(d)
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"shadow", "--source", "team", "-o", "json", "--items"})
	require.NoError(t, cmd.Execute())
	var doc shadowReportJSON
	require.NoError(t, json.Unmarshal([]byte(out.String()), &doc))
	r := shadowByID(doc)["team"]
	assert.Equal(t, domain.RelevanceCounts{RulesetVersion: "t1", Policy: "team_dedicated", Classified: 2, Accepted: 1, Rejected: 1}, r.RelevanceCounts)
	require.Len(t, r.Items, 2)
	assert.Equal(t, domain.RelevanceAmbiguous, r.Items[0].Decision)
	assert.Equal(t, domain.RelevanceAcceptNFL, r.Items[0].Admission)
	assert.Equal(t, domain.RelevanceRejectNonNFL, r.Items[1].Admission)
}
