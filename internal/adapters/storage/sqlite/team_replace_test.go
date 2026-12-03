package sqlite

import (
	"reflect"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Issue #343 (EVID-04): teams are derived data. A re-ingest carrying the
// complete current attribution replaces the stored teams, so a team an older
// ruleset attached (the Bengals as Shough's injury opponent) does not survive
// every later upsert; an unattributed story still unions (legacy callers).
func TestUpsert_AttributedTeamsReplaceStaleOnes(t *testing.T) {
	cases := []struct {
		name       string
		attributed bool
		dedupe     bool
		want       []string
	}{
		{"attributed by story key", true, false, []string{"new-orleans-saints"}},
		{"attributed by dedupe key", true, true, []string{"new-orleans-saints"}},
		{"unattributed unions", false, false, []string{"cincinnati-bengals", "new-orleans-saints"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo, err := NewRepository("")
			if err != nil {
				t.Fatalf("NewRepository: %v", err)
			}
			defer func() { _ = repo.Close() }()

			stored := domain.Story{
				ID: "shough-1", Title: "saints qb tyler shough out indefinitely",
				Source: "cbs", PublishedAt: now(), Summary: "Hurt in the loss to the Bengals.",
				URL: "https://example.com/shough", GUID: "g-shough", DedupeKey: "cbs|g-shough",
				Teams: []string{"new-orleans-saints", "cincinnati-bengals"},
			}
			if _, err := repo.Upsert(stored); err != nil {
				t.Fatalf("first Upsert: %v", err)
			}

			again := stored
			again.Teams = []string{"new-orleans-saints"}
			again.TeamsAttributed = tc.attributed
			if tc.dedupe {
				again.ID = "shough-1-rekeyed"
			}
			status, err := repo.Upsert(again)
			if err != nil {
				t.Fatalf("second Upsert: %v", err)
			}
			stories, err := repo.List()
			if err != nil || len(stories) != 1 {
				t.Fatalf("List: %v (%d stories)", err, len(stories))
			}
			if got := stories[0].Teams; !reflect.DeepEqual(got, tc.want) {
				t.Errorf("teams = %v, want %v", got, tc.want)
			}
			if tc.attributed && status != domain.UpsertUpdated {
				t.Errorf("status = %v, want updated (a dropped team is a change)", status)
			}

			// Idempotent: the same attribution again changes nothing.
			if tc.attributed {
				if status, err = repo.Upsert(again); err != nil || status != domain.UpsertUnchanged {
					t.Errorf("repeat Upsert = %v, %v; want unchanged", status, err)
				}
			}
		})
	}
}
