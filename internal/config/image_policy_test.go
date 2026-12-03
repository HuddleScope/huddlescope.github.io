package config

import (
	"reflect"
	"strings"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestSourcesImagePolicy (issue #320): a source's `images:` block reaches
// the domain source; a source without one has the unknown default.
func TestSourcesImagePolicy(t *testing.T) {
	c := Config{SourcesFile: writeSources(t, `sources:
  - id: permitted
    name: Permitted
    url: https://permitted.example/rss
    admission: strict
    images:
      status: allowed
      evidence: https://permitted.example/syndication-terms
      attribution: "Photo: credit / Permitted"
      allowed_hosts: [img.permitted.example, .cdn.permitted.example]
      transformations: [resize]
      description_images: true
      page_metadata: true
      article_hosts: [www.permitted.example]
      page_metadata_limit: 5
  - id: plain
    name: Plain
    url: https://plain.example/rss
    admission: strict
`)}
	sources, err := c.loadSourcesFromYAML()
	if err != nil {
		t.Fatal(err)
	}
	c.Sources = sources
	got := map[string]domain.ImagePolicy{}
	for _, s := range c.ToDomain() {
		got[s.ID] = s.Images
	}
	want := domain.ImagePolicy{
		Status:            domain.ImagePolicyAllowed,
		Evidence:          "https://permitted.example/syndication-terms",
		Attribution:       "Photo: credit / Permitted",
		AllowedHosts:      []string{"img.permitted.example", ".cdn.permitted.example"},
		Transformations:   []string{"resize"},
		DescriptionImages: true,
		PageMetadata:      true,
		ArticleHosts:      []string{"www.permitted.example"},
		PageMetadataLimit: 5,
	}
	if !reflect.DeepEqual(got["permitted"], want) {
		t.Errorf("permitted = %+v; want %+v", got["permitted"], want)
	}
	if p := got["plain"]; p.EffectiveStatus() != domain.ImagePolicyUnknown || p.Allowed() || p.PageLookups() {
		t.Errorf("plain = %+v; want the unknown default", p)
	}
	if err := c.Validate(); err != nil && strings.Contains(err.Error(), "images") {
		t.Errorf("Validate() = %v", err)
	}
}

func TestSourcesImagePolicy_Invalid(t *testing.T) {
	cases := map[string]string{
		"unknown key": `
    images:
      status: allowed
      licence_free: true`,
		"bad status": `
    images:
      status: maybe`,
		"allowed without evidence": `
    images:
      status: allowed
      attribution: x
      allowed_hosts: [img.example.com]`,
		"allowed without hosts": `
    images:
      status: allowed
      evidence: terms
      attribution: x`,
		"allowed without attribution": `
    images:
      status: allowed
      evidence: terms
      allowed_hosts: [img.example.com]`,
		"wildcard host": `
    images:
      status: allowed
      evidence: terms
      attribution: x
      allowed_hosts: ["*.example.com"]`,
		"url as host": `
    images:
      status: allowed
      evidence: terms
      attribution: x
      allowed_hosts: ["https://img.example.com/"]`,
		"page metadata without article hosts": `
    images:
      status: allowed
      evidence: terms
      attribution: x
      allowed_hosts: [img.example.com]
      page_metadata: true`,
		"unknown delivery": `
    images:
      status: allowed
      evidence: terms
      attribution: x
      allowed_hosts: [img.example.com]
      delivery: proxy`,
		"copy without resize": `
    images:
      status: allowed
      evidence: terms
      attribution: x
      allowed_hosts: [img.example.com]
      delivery: copy`,
		"cache without copy": `
    images:
      status: allowed
      evidence: terms
      attribution: x
      allowed_hosts: [img.example.com]
      delivery: remote
      cache: true`,
		"delivery on unknown policy": `
    images:
      delivery: remote`,
		"page metadata on unknown policy": `
    images:
      page_metadata: true
      article_hosts: [www.example.com]`,
		"description images on denied policy": `
    images:
      status: denied
      description_images: true`,
		"unsupported transformation": `
    images:
      status: allowed
      evidence: terms
      attribution: x
      allowed_hosts: [img.example.com]
      transformations: [watermark]`,
		"page limit too high": `
    images:
      status: allowed
      evidence: terms
      attribution: x
      allowed_hosts: [img.example.com]
      page_metadata: true
      article_hosts: [www.example.com]
      page_metadata_limit: 500`,
		"restricted acceptable use": `
    acceptable_use: restricted
    images:
      status: allowed
      evidence: terms
      attribution: x
      allowed_hosts: [img.example.com]`,
	}
	for name, block := range cases {
		t.Run(name, func(t *testing.T) {
			c := Config{SourcesFile: writeSources(t, `sources:
  - id: s
    name: S
    url: https://s.example/rss
    admission: strict`+block+"\n")}
			if _, err := c.loadSourcesFromYAML(); err == nil {
				t.Fatal("loadSourcesFromYAML() accepted an invalid images block")
			}
		})
	}
}

// TestConfigValidate_ImagePolicy: programmatic sources are checked too.
func TestConfigValidate_ImagePolicy(t *testing.T) {
	c := Config{Sources: []Source{{
		ID: "s", Name: "S", URL: "https://s.example/rss", AcceptableUse: "restricted",
		Images: domain.ImagePolicy{Status: domain.ImagePolicyAllowed, Evidence: "e", Attribution: "a", AllowedHosts: []string{"img.example.com"}},
	}}}
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "images") {
		t.Fatalf("Validate() = %v, want an images error", err)
	}
}

// TestProductionSourcesImagePolicies: the committed sources file loads, and
// no source allows images without documented evidence.
func TestProductionSourcesImagePolicies(t *testing.T) {
	c := Config{SourcesFile: "../../conf/sources.yaml"}
	sources, err := c.loadSourcesFromYAML()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sources {
		if s.Images.Allowed() && (s.Images.Evidence == "" || len(s.Images.AllowedHosts) == 0) {
			t.Errorf("%s allows images without evidence or hosts", s.ID)
		}
	}
}
