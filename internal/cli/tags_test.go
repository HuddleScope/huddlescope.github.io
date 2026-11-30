package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/adapters/storage"
	"github.com/HuddleScope/huddlescope.github.io/internal/config"
	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestTagsReport (#265): the read-only diagnostic lists topic candidates.
func TestTagsReport(t *testing.T) {
	repo := storage.NewMemoryRepository()
	for i, title := range []string{"Practice squad shuffle", "New practice squad signing"} {
		_, err := repo.Upsert(domain.Story{ID: fmt.Sprintf("s%d", i), Title: title, Source: fmt.Sprintf("src-%d", i), Summary: "x", URL: fmt.Sprintf("https://example.org/%d", i), PublishedAt: time.Now().UTC()})
		require.NoError(t, err)
	}
	d := NewDeps(
		WithLoadConfig(func(string, config.Overrides) (config.Config, error) {
			return config.Config{
				Teams:  []config.Team{{Slug: "chiefs", Name: "Kansas City Chiefs", ShortName: "Chiefs", Abbreviation: "KC"}},
				Topics: domain.TopicConfig{MinStories: 2, MinSources: 2, MinStoriesSingle: 10},
			}, nil
		}),
		WithNewRepository(func(config.StorageConfig) (domain.Repository, error) { return repo, nil }),
	)
	var out strings.Builder
	cmd := NewTagsCommand(d)
	cmd.SetOut(&out)
	cmd.SetErr(&strings.Builder{})
	cmd.SetArgs([]string{"report", "--published", "-o", "json"})
	require.NoError(t, cmd.Execute())
	var rep struct {
		Published int                    `json:"published"`
		Rows      []domain.TopicDecision `json:"rows"`
	}
	require.NoError(t, json.Unmarshal([]byte(out.String()), &rep))
	assert.Equal(t, 1, rep.Published)
	require.Len(t, rep.Rows, 1)
	assert.Equal(t, "Practice squad", rep.Rows[0].Ref.Name)
}
