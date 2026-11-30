package domain

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestNewEntityRef(t *testing.T) {
	tests := []struct {
		name     string
		wantSlug string
		wantName string
	}{
		{"Patrick Mahomes", "patrick-mahomes", "Patrick Mahomes"},
		{"  Ja'Marr Chase ", "jamarr-chase", "Ja'Marr Chase"},
		{"Trade deadline", "trade-deadline", "Trade deadline"},
	}
	for _, tt := range tests {
		got, ok := NewEntityRef(tt.name)
		if !ok {
			t.Fatalf("NewEntityRef(%q) not ok", tt.name)
		}
		if got.Slug != tt.wantSlug || got.Name != tt.wantName {
			t.Errorf("NewEntityRef(%q) = %+v; want {%s %s}", tt.name, got, tt.wantSlug, tt.wantName)
		}
	}
	if _, ok := NewEntityRef("  !!! "); ok {
		t.Error("NewEntityRef must reject names without a usable slug")
	}
}

func TestMergeEntityRefs(t *testing.T) {
	a := []EntityRef{{Slug: "patrick-mahomes", Name: "Patrick Mahomes"}, {Slug: "travis-kelce", Name: "Travis Kelce"}}
	b := []EntityRef{{Slug: "patrick-mahomes", Name: "Mahomes"}, {Slug: "andy-reid", Name: "Andy Reid"}}

	got := MergeEntityRefs(a, b)
	want := []EntityRef{
		{Slug: "andy-reid", Name: "Andy Reid"},
		{Slug: "patrick-mahomes", Name: "Patrick Mahomes"}, // first occurrence wins
		{Slug: "travis-kelce", Name: "Travis Kelce"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("MergeEntityRefs = %+v; want %+v", got, want)
	}
	if got := MergeEntityRefs(nil, nil); got != nil {
		t.Errorf("MergeEntityRefs(nil, nil) = %+v; want nil", got)
	}
}

func TestMergeTeamSlugs(t *testing.T) {
	got := MergeTeamSlugs([]string{"kansas-city-chiefs", " "}, []string{"buffalo-bills", "kansas-city-chiefs"})
	want := []string{"buffalo-bills", "kansas-city-chiefs"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("MergeTeamSlugs = %v; want %v", got, want)
	}
}

// TestStoryJSON_LegacyEntitiesBecomeTeams (#263): stored rows only carry the
// legacy "entities" key, which in production holds team slugs only. Reading
// them must populate Teams so existing team associations are preserved.
func TestStoryJSON_LegacyEntitiesBecomeTeams(t *testing.T) {
	legacy := `{"id":"s1","title":"t","source":"src","publishedAt":"2026-11-30T10:00:00Z",
		"summary":"s","url":"https://example.org/a","entities":["dallas-cowboys","new-york-giants"],
		"firstSeenAt":"2026-11-30T10:00:00Z","updatedAt":"2026-11-30T10:00:00Z"}`
	var s Story
	if err := json.Unmarshal([]byte(legacy), &s); err != nil {
		t.Fatalf("unmarshal legacy: %v", err)
	}
	if want := []string{"dallas-cowboys", "new-york-giants"}; !reflect.DeepEqual(s.Teams, want) {
		t.Errorf("Teams = %v; want %v", s.Teams, want)
	}
	if len(s.People) != 0 || len(s.Tags) != 0 {
		t.Errorf("legacy payload must not invent people/tags: %+v %+v", s.People, s.Tags)
	}
}

// TestStoryJSON_RoundTripStructuredEntities (#263): new payloads persist
// teams/people/tags and no longer write the legacy "entities" key.
func TestStoryJSON_RoundTripStructuredEntities(t *testing.T) {
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	in := Story{
		ID: "s1", Title: "t", Source: "src", PublishedAt: now, Summary: "s", URL: "https://example.org/a",
		Teams:       []string{"kansas-city-chiefs"},
		People:      []EntityRef{{Slug: "patrick-mahomes", Name: "Patrick Mahomes"}},
		Tags:        []EntityRef{{Slug: "injury-report", Name: "Injury report"}},
		FirstSeenAt: now, UpdatedAt: now,
	}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(data), `"entities"`) {
		t.Errorf("new payloads must not write the legacy entities key: %s", data)
	}
	var out Story
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !reflect.DeepEqual(out.Teams, in.Teams) || !reflect.DeepEqual(out.People, in.People) || !reflect.DeepEqual(out.Tags, in.Tags) {
		t.Errorf("round trip mismatch: %+v", out)
	}
}

func TestStoryMeaningfulFieldsChanged_StructuredEntities(t *testing.T) {
	base := Story{Title: "t", Teams: []string{"kansas-city-chiefs"}}
	withPerson := base
	withPerson.People = []EntityRef{{Slug: "patrick-mahomes", Name: "Patrick Mahomes"}}
	if !base.MeaningfulFieldsChanged(withPerson) {
		t.Error("adding a person must count as a meaningful change")
	}
	withTag := base
	withTag.Tags = []EntityRef{{Slug: "injury-report", Name: "Injury report"}}
	if !base.MeaningfulFieldsChanged(withTag) {
		t.Error("adding a tag must count as a meaningful change")
	}
}

// TestArticleEntityKeys_TeamsOnly (#263): clustering affinity and importance
// scoring keep using team slugs only; adding people/tags to them is a
// clustering decision for NEWS-07 (#268), not a side effect of the model.
func TestArticleEntityKeys_TeamsOnly(t *testing.T) {
	a := Article{
		Teams:  []string{"kansas-city-chiefs"},
		People: []EntityRef{{Slug: "patrick-mahomes", Name: "Patrick Mahomes"}},
		Tags:   []EntityRef{{Slug: "injury-report", Name: "Injury report"}},
	}
	if got := a.EntityKeys(); !reflect.DeepEqual(got, []string{"kansas-city-chiefs"}) {
		t.Errorf("EntityKeys = %v; want team slugs only", got)
	}
}
