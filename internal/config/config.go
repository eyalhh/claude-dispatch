// Package config loads and validates the dispatcher's YAML config.
package config

import (
	"fmt"
	"net/url"
	"os"
	"path"

	"gopkg.in/yaml.v3"
)

type AuthMode string

const (
	// AuthPassthrough forwards the client's own credentials untouched
	// (Claude Code's OAuth bearer or API key).
	AuthPassthrough AuthMode = "passthrough"
	// AuthBearer replaces client credentials with "Authorization: Bearer <key>".
	AuthBearer AuthMode = "bearer"
	// AuthXAPIKey replaces client credentials with "x-api-key: <key>".
	AuthXAPIKey AuthMode = "x-api-key"
)

type Provider struct {
	BaseURL    string   `yaml:"base_url"`
	Auth       AuthMode `yaml:"auth"`
	APIKeyEnv  string   `yaml:"api_key_env"` // env var holding the key, for keyed auth
	StripBetas []string `yaml:"strip_betas"`

	Target *url.URL `yaml:"-"`
}

// Keyed reports whether the provider uses its own key instead of the client's.
func (p *Provider) Keyed() bool { return p.Auth != AuthPassthrough }

type Route struct {
	Match    string `yaml:"match"`
	Provider string `yaml:"provider"`
}

type Config struct {
	Listen          string               `yaml:"listen"`
	DefaultProvider string               `yaml:"default_provider"`
	Providers       map[string]*Provider `yaml:"providers"`
	Routes          []Route              `yaml:"routes"`
}

func Load(file string) (*Config, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	return Parse(raw)
}

func Parse(raw []byte) (*Config, error) {
	var c Config
	if err := yaml.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if err := c.validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	return &c, nil
}

func (c *Config) validate() error {
	if c.Listen == "" {
		c.Listen = "127.0.0.1:8642"
	}
	if len(c.Providers) == 0 {
		return fmt.Errorf("no providers defined")
	}
	if _, ok := c.Providers[c.DefaultProvider]; !ok {
		return fmt.Errorf("default_provider %q is not a defined provider", c.DefaultProvider)
	}
	for name, p := range c.Providers {
		u, err := url.Parse(p.BaseURL)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return fmt.Errorf("provider %q: base_url %q is not an absolute URL", name, p.BaseURL)
		}
		p.Target = u
		switch p.Auth {
		case "":
			p.Auth = AuthPassthrough
		case AuthPassthrough, AuthBearer, AuthXAPIKey:
		default:
			return fmt.Errorf("provider %q: unknown auth %q", name, p.Auth)
		}
		if p.Keyed() && p.APIKeyEnv == "" {
			return fmt.Errorf("provider %q: auth %q needs api_key_env", name, p.Auth)
		}
		for _, b := range p.StripBetas {
			if _, err := path.Match(b, ""); err != nil {
				return fmt.Errorf("provider %q: bad strip_betas pattern %q", name, b)
			}
		}
	}
	for i, r := range c.Routes {
		if _, ok := c.Providers[r.Provider]; !ok {
			return fmt.Errorf("route %d (%q): unknown provider %q", i, r.Match, r.Provider)
		}
		if _, err := path.Match(r.Match, ""); err != nil || r.Match == "" {
			return fmt.Errorf("route %d: bad match pattern %q", i, r.Match)
		}
	}
	return nil
}
