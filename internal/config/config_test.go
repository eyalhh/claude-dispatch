package config

import (
	"strings"
	"testing"
)

func TestExampleConfigIsValid(t *testing.T) {
	c, err := Load("../../config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if c.Providers["anthropic"].Auth != AuthPassthrough || !c.Providers["zai"].Keyed() {
		t.Error("unexpected auth modes in example config")
	}
}

func TestInvalidConfigs(t *testing.T) {
	base := `
default_provider: a
providers:
  a: {base_url: "https://example.com"}
`
	cases := map[string]string{
		"unknown default":   "default_provider: nope\nproviders:\n  a: {base_url: \"https://x\"}\n",
		"relative url":      "default_provider: a\nproviders:\n  a: {base_url: \"/v1\"}\n",
		"bad auth":          "default_provider: a\nproviders:\n  a: {base_url: \"https://x\", auth: magic}\n",
		"keyed without key": "default_provider: a\nproviders:\n  a: {base_url: \"https://x\", auth: bearer}\n",
		"route to unknown":  base + "routes:\n  - {match: \"glm-*\", provider: b}\n",
		"bad glob":          base + "routes:\n  - {match: \"glm-[\", provider: a}\n",
	}
	for name, yml := range cases {
		if _, err := Parse([]byte(yml)); err == nil {
			t.Errorf("%s: expected error", name)
		} else if !strings.HasPrefix(err.Error(), "invalid config") && !strings.HasPrefix(err.Error(), "parse config") {
			t.Errorf("%s: unexpected error %v", name, err)
		}
	}
}
