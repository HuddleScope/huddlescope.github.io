package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestPeopleReport (#264): the read-only diagnostic lists candidates with
// their evidence and publication state.
func TestPeopleReport(t *testing.T) {
	repo := storage.NewMemoryRepository()
	pub := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	for _, s := range []domain.Story{
		{ID: "s1", Title: "bengals notebook", Source: "a", Summary: "Bengals quarterback Joe Burrow hurt his ankle.", URL: "https://example.org/1", PublishedAt: pub},
		{ID: "s2", Title: "bears notebook", Source: "a", Summary: "Everyone asked about Ben Johnson today.", URL: "https://example.org/2", PublishedAt: pub},
	} {
		_, err := repo.Upsert(s)
		require.NoError(t, err)
	}
	d := NewDeps(
		WithLoadConfig(func(string, config.Overrides) (config.Config, error) {
			return config.Config{
				Teams:  []config.Team{{Slug: "cincinnati-bengals", Name: "Cincinnati Bengals", ShortName: "Bengals", Abbreviation: "CIN"}},
				People: domain.PeopleConfig{MinSources: 2, RolePrefixes: []string{"quarterback"}},
			}, nil
		}),
		WithNewRepository(func(config.StorageConfig) (domain.Repository, error) { return repo, nil }),
	)

	var out strings.Builder
	cmd := NewPeopleCommand(d)
	cmd.SetOut(&out)
	cmd.SetErr(&strings.Builder{})
	cmd.SetArgs([]string{"report", "--output", "json"})
	require.NoError(t, cmd.Execute())

	var rep struct {
		Stories   int                     `json:"stories"`
		Published int                     `json:"published"`
		Rows      []domain.PersonDecision `json:"rows"`
	}
	require.NoError(t, json.Unmarshal([]byte(out.String()), &rep))
	assert.Equal(t, 2, rep.Stories)
	assert.Equal(t, 1, rep.Published)
	byName := map[string]domain.PersonDecision{}
	for _, r := range rep.Rows {
		byName[r.Ref.Name] = r
	}
	assert.True(t, byName["Joe Burrow"].Published && byName["Joe Burrow"].Strong)
	assert.False(t, byName["Ben Johnson"].Published)

	out.Reset()
	cmd = NewPeopleCommand(d)
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"report", "--rejected"})
	require.NoError(t, cmd.Execute())
	assert.Contains(t, out.String(), "Ben Johnson")
	assert.NotContains(t, out.String(), "Joe Burrow")
}
