package config

import (
	"strings"
	"testing"
)

func TestExampleLoads(t *testing.T) {
	c, err := Load("../../config.yaml.example")
	if err != nil {
		t.Fatal(err)
	}
	if c.Server.Port != 9150 || !c.Server.SecureCookies || !c.OIDC.Enabled {
		t.Errorf("server or oidc settings were not read: %+v", c.Server)
	}
	if len(c.Actions) != 16 {
		t.Errorf("got %d actions, want 16", len(c.Actions))
	}
	if r := c.Actions["remove"]; !r.PerClothing || r.MaxUsesPerTarget != nil || r.Weight != 2 {
		t.Errorf("remove = %+v", r)
	}
}

func TestDefaults(t *testing.T) {
	c, err := Parse([]byte("actions: {kiss: {description: x}, hug: {description: y, max_uses: 2, max_uses_per_target: 4}}"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Server.Port != 9150 || c.Server.Host != "0.0.0.0" || !c.Server.SecureCookies ||
		c.Progression.NewLevelMultiplier != 3 || c.Progression.ActionsPerLevelPerPlayer != 3 {
		t.Errorf("defaults = %+v", c)
	}
	if k := c.Actions["kiss"]; k.Weight != 1 || k.Level != 1 || k.MaxUses != nil || k.MaxUsesPerTarget != nil || k.PerClothing {
		t.Errorf("kiss = %+v", k)
	}
	if h := c.Actions["hug"]; *h.MaxUses != 2 || *h.MaxUsesPerTarget != 4 {
		t.Errorf("hug = %+v", h)
	}
}

func TestRefused(t *testing.T) {
	const ok = "actions: {kiss: {description: x}}\n"
	for in, want := range map[string]string{
		"":                               "at least one",
		"actions: {kiss: {weight: 1}}":   "no description",
		ok + "server: {public_url: nas}": "public_url",
		ok + "oidc: {enabled: true}":     "client_id",
		"actions: {kiss: {description: x, max_uses_per_target: lots}}": "max_uses_per_target",
		"actions: {kiss: {description: x, weight: -1}}":                "negative",
	} {
		if _, err := Parse([]byte(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want an error with %q", in, err, want)
		}
	}
}
