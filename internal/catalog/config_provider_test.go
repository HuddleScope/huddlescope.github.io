package catalog

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

func testRegistry(t *testing.T) *domain.CompetitionRegistry {
	t.Helper()
	r, err := domain.NewCompetitionRegistry([]string{"nfl"},
		domain.Competition{ID: "nfl", Name: "National Football League", ShortName: "NFL", Kind: domain.CompetitionLeague, Enabled: true, Seasons: []string{"2026"},
			Conferences: []domain.Conference{{ID: "afc", Name: "AFC", Divisions: []domain.Division{{ID: "afc-east", Name: "AFC East"}}}}},
		domain.Competition{ID: "ncaa", Name: "NCAA", Kind: domain.CompetitionGrouping, Enabled: true, Seasons: []string{"2025", "2026"}},
		domain.Competition{ID: "ncaa-fbs", Name: "FBS", Kind: domain.CompetitionLeague, Parent: "ncaa", Enabled: true,
			Conferences: []domain.Conference{{ID: "sun-belt", Name: "Sun Belt"}}},
		domain.Competition{ID: "ncaa-fcs", Name: "FCS", Kind: domain.CompetitionLeague, Parent: "ncaa", Enabled: true,
			Conferences: []domain.Conference{{ID: "big-sky", Name: "Big Sky"}}},
	)
	require.NoError(t, err)
	return r
}

func testProvider(t *testing.T) ConfigProvider {
	return ConfigProvider{
		Registry: testRegistry(t),
		Src:      Source{Name: "curated", License: "MIT"},
		TeamList: []domain.Team{
			{Slug: "buffalo-bills", Name: "Buffalo Bills", ShortName: "Bills", Abbreviation: "BUF", Aliases: []string{"bills"}, Division: "afc east", League: "nfl"},
			{Slug: "unknown-div", Name: "Unknown Division", Division: "somewhere", League: "nfl"},
			// Reclassified from FCS (2025) to FBS (2026): one identity.
			{Slug: "riser", Name: "Riser", ID: "ncaa:riser", League: "ncaa-fbs", Affiliations: []domain.TeamAffiliation{
				{Season: "2026", League: "ncaa-fbs", Conference: "sun-belt"},
				{Season: "2025", League: "ncaa-fcs", Conference: "big-sky"},
			}},
		},
	}
}

func TestConfigProvider_Competition(t *testing.T) {
	p := testProvider(t)
	c, err := p.Competition("nfl")
	require.NoError(t, err)
	assert.Equal(t, "NFL", c.ShortName)
	require.Len(t, c.Conferences, 1)
	assert.Equal(t, "afc-east", c.Conferences[0].Divisions[0].ID)

	_, err = p.Competition("ncaa")
	assert.ErrorContains(t, err, "not a league")
	_, err = p.Competition("xfl")
	assert.ErrorContains(t, err, "unknown")
	assert.Equal(t, "config", p.Name())
	assert.Equal(t, "MIT", p.Source().License)
}

func TestConfigProvider_Seasons(t *testing.T) {
	p := testProvider(t)
	assert.Equal(t, []string{"2026"}, p.Seasons("nfl"))
	assert.Equal(t, []string{"2025", "2026"}, p.Seasons("ncaa-fbs"), "inherited from the grouping")
	assert.Nil(t, p.Seasons("xfl"))
}

func TestConfigProvider_TeamsBySeason(t *testing.T) {
	p := testProvider(t)
	ctx := context.Background()

	nfl, err := p.Teams(ctx, "nfl", "2026")
	require.NoError(t, err)
	require.Len(t, nfl, 2)
	assert.Equal(t, "nfl:buffalo-bills", nfl[0].ID)
	assert.Equal(t, "afc", nfl[0].Conference)
	assert.Equal(t, "afc-east", nfl[0].Division)
	assert.Empty(t, nfl[1].Division, "unknown label resolves to nothing")

	fbs26, err := p.Teams(ctx, "ncaa-fbs", "2026")
	require.NoError(t, err)
	require.Len(t, fbs26, 1)
	assert.Equal(t, "ncaa:riser", fbs26[0].ID)
	assert.Equal(t, "sun-belt", fbs26[0].Conference)
	assert.Len(t, fbs26[0].Affiliations, 2)

	fbs25, err := p.Teams(ctx, "ncaa-fbs", "2025")
	require.NoError(t, err)
	assert.Empty(t, fbs25, "in FCS that season")
	fcs25, err := p.Teams(ctx, "ncaa-fcs", "2025")
	require.NoError(t, err)
	require.Len(t, fcs25, 1)
	assert.Equal(t, "ncaa:riser", fcs25[0].ID, "identity survives reclassification")
	assert.Equal(t, "big-sky", fcs25[0].Conference)

	_, err = p.Teams(ctx, "ncaa", "2026")
	assert.Error(t, err)
}

func TestConfigProvider_BuildEndToEnd(t *testing.T) {
	out := t.TempDir()
	res := Build(context.Background(), BuildOptions{OutDir: out, Leagues: []string{"nfl", "ncaa-fbs", "ncaa-fcs"}, Provider: testProvider(t)})
	require.Len(t, res, 3)
	assert.Equal(t, StatusBuilt, res[0].Status, res[0].Error)
	assert.Equal(t, StatusBuilt, res[1].Status, res[1].Error)
	assert.Equal(t, StatusFailed, res[2].Status, "FCS has no team in 2026")
	_, err := os.Stat(filepath.Join(out, "ncaa-fcs"))
	assert.True(t, os.IsNotExist(err), "a failed league writes nothing")
}

func TestResolveDivision(t *testing.T) {
	comp := Competition{Conferences: []Conference{{ID: "nfc", Divisions: []Division{{ID: "nfc-north", Name: "NFC North"}}}}}
	c, d := resolveDivision(comp, "NFC  North")
	assert.Equal(t, "nfc", c)
	assert.Equal(t, "nfc-north", d)
	c, d = resolveDivision(comp, "")
	assert.Empty(t, c+d)
}
