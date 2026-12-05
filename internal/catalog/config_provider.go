package catalog

import (
	"context"
	"fmt"
	"strings"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// ConfigProvider builds catalogs from the curated configuration in Git:
// the competition registry (conf/leagues.yaml) and the teams
// (conf/teams.yaml). It needs no network, so it always works offline and on
// every runner. Providers for external directories implement the same
// interface; each must record its license in Source.
type ConfigProvider struct {
	Registry *domain.CompetitionRegistry
	TeamList []domain.Team
	Src      Source
}

// Name implements Provider.
func (p ConfigProvider) Name() string { return "config" }

// Source implements Provider.
func (p ConfigProvider) Source() Source { return p.Src }

// Competition implements Provider.
func (p ConfigProvider) Competition(league string) (Competition, error) {
	c, ok := p.Registry.Get(league)
	if !ok {
		return Competition{}, fmt.Errorf("unknown competition %q", league)
	}
	if c.Kind != domain.CompetitionLeague {
		return Competition{}, fmt.Errorf("competition %q is a %s, not a league", league, c.Kind)
	}
	out := Competition{ID: c.ID, Name: c.Name, ShortName: c.ShortName, Parent: c.Parent}
	for _, conf := range c.Conferences {
		cc := Conference{ID: conf.ID, Name: conf.Name}
		for _, d := range conf.Divisions {
			cc.Divisions = append(cc.Divisions, Division{ID: d.ID, Name: d.Name})
		}
		out.Conferences = append(out.Conferences, cc)
	}
	return out, nil
}

// Seasons implements Provider: the league's seasons, or else those of the
// nearest ancestor grouping that declares any.
func (p ConfigProvider) Seasons(league string) []string {
	for id, depth := league, 0; id != "" && depth <= domain.MaxCompetitionDepth; depth++ {
		c, ok := p.Registry.Get(id)
		if !ok {
			return nil
		}
		if len(c.Seasons) > 0 {
			return append([]string(nil), c.Seasons...)
		}
		id = c.Parent
	}
	return nil
}

// Teams implements Provider. A team belongs to the league in season when
// its affiliation for that season says so or, without one, when it plays in
// the league now. Its conference and division come from that affiliation or
// from its configured division label.
func (p ConfigProvider) Teams(_ context.Context, league, season string) ([]Team, error) {
	comp, err := p.Competition(league)
	if err != nil {
		return nil, err
	}
	var out []Team
	for _, t := range p.TeamList {
		rec := Team{
			ID:           t.Identity(),
			Slug:         t.Slug,
			Name:         t.Name,
			ShortName:    t.ShortName,
			Abbreviation: t.Abbreviation,
			Aliases:      t.Aliases,
			League:       league,
		}
		if aff, ok := t.AffiliationFor(season); ok {
			if aff.League != league {
				continue
			}
			rec.Conference, rec.Division = aff.Conference, aff.Division
		} else {
			if t.League != league {
				continue
			}
			rec.Conference, rec.Division = resolveDivision(comp, t.Division)
		}
		for _, a := range t.Affiliations {
			rec.Affiliations = append(rec.Affiliations, Affiliation(a))
		}
		out = append(out, rec)
	}
	return out, nil
}

// resolveDivision maps a configured division label ("afc east") to the
// conference and division IDs of the competition, matching a division by ID
// or by name. An unknown label resolves to nothing.
func resolveDivision(comp Competition, label string) (conference, division string) {
	key := strings.Join(strings.Fields(strings.ToLower(label)), "-")
	if key == "" {
		return "", ""
	}
	for _, c := range comp.Conferences {
		for _, d := range c.Divisions {
			if d.ID == key || strings.EqualFold(d.Name, label) {
				return c.ID, d.ID
			}
		}
	}
	return "", ""
}
