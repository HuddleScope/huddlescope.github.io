package config

import (
	"reflect"
	"strings"
	"testing"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// TestSourcesLogoPolicy (issue #407): a source's `logo:` block reaches the
// domain source, separately from `images:`; a source without one has the
// unknown default (no logo metadata).
func TestSourcesLogoPolicy(t *testing.T) {
	c := Config{SourcesFile: writeSources(t, `sources:
  - id: permitted
    name: Permitted
    url: https://permitted.example/rss
    admission: strict
    logo:
      status: allowed
      evidence: https://permitted.example/brand-guidelines
      allowed_hosts: [img.permitted.example]
      delivery: remote
  - id: denied
    name: Denied
    url: https://denied.example/rss
    admission: strict
    images:
      status: allowed
      evidence: https://denied.example/terms
      attribution: "Photo: Denied"
      allowed_hosts: [img.denied.example]
    logo:
      status: denied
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
	got := map[string]domain.FeedSource{}
	for _, s := range c.ToDomain() {
		got[s.ID] = s
	}
	want := domain.LogoPolicy{
		Status:       domain.ImagePolicyAllowed,
		Evidence:     "https://permitted.example/brand-guidelines",
		AllowedHosts: []string{"img.permitted.example"},
		Delivery:     domain.LogoDeliveryRemote,
	}
	if !reflect.DeepEqual(got["permitted"].Logo, want) {
		t.Errorf("permitted = %+v; want %+v", got["permitted"].Logo, want)
	}
	if got["permitted"].Images.Allowed() {
		t.Error("a logo policy must not allow article images")
	}
	if d := got["denied"]; d.Logo.EffectiveStatus() != domain.ImagePolicyDenied || !d.Images.Allowed() {
		t.Errorf("denied = %+v; article images and logo are separate policies", d)
	}
	if p := got["plain"].Logo; p.EffectiveStatus() != domain.ImagePolicyUnknown || p.Allowed() || p.EffectiveDelivery() != domain.LogoDeliveryNone {
		t.Errorf("plain = %+v; want the unknown default", p)
	}
	if err := c.Validate(); err != nil && strings.Contains(err.Error(), "logo") {
		t.Errorf("Validate() = %v", err)
	}
}

func TestSourcesLogoPolicy_Invalid(t *testing.T) {
	cases := map[string]string{
		"not a mapping": `
    logo: allowed`,
		"unknown key": `
    logo:
      status: allowed
      fallback: favicon`,
		"bad status": `
    logo:
      status: maybe`,
		"allowed without evidence": `
    logo:
      status: allowed
      allowed_hosts: [img.example.com]`,
		"allowed without hosts": `
    logo:
      status: allowed
      evidence: terms`,
		"url as host": `
    logo:
      status: allowed
      evidence: terms
      allowed_hosts: ["https://img.example.com/"]`,
		"unsupported delivery": `
    logo:
      status: allowed
      evidence: terms
      allowed_hosts: [img.example.com]
      delivery: copy`,
		"delivery on unknown policy": `
    logo:
      delivery: remote`,
		"restricted acceptable use": `
    acceptable_use: restricted
    logo:
      status: allowed
      evidence: terms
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
				t.Fatal("loadSourcesFromYAML() accepted an invalid logo block")
			}
		})
	}
}

// TestConfigValidate_LogoPolicy: programmatic sources are checked too.
func TestConfigValidate_LogoPolicy(t *testing.T) {
	c := Config{Sources: []Source{{
		ID: "s", Name: "S", URL: "https://s.example/rss", AcceptableUse: "restricted",
		Logo: domain.LogoPolicy{Status: domain.ImagePolicyAllowed, Evidence: "e", AllowedHosts: []string{"img.example.com"}},
	}}}
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "logo") {
		t.Fatalf("Validate() = %v, want a logo error", err)
	}
}

// TestProductionSourcesLogoPolicies: the committed sources load, and no
// source allows its logo without documented evidence and hosts.
func TestProductionSourcesLogoPolicies(t *testing.T) {
	c := Config{SourcesFile: "../../conf/sources"}
	sources, err := c.loadSourcesFromYAML()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sources {
		if s.Logo.Allowed() && (s.Logo.Evidence == "" || len(s.Logo.AllowedHosts) == 0) {
			t.Errorf("%s allows its logo without evidence or hosts", s.ID)
		}
	}
}
