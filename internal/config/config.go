// Package config reads config.yaml.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Config is the whole of config.yaml. Keys it does not know are ignored.
type Config struct {
	Server       Server            `yaml:"server"`
	Progression  Progression       `yaml:"progression"`
	AppSecretKey string            `yaml:"app_secret_key"`
	OIDC         OIDC              `yaml:"oidc"`
	Actions      map[string]Action `yaml:"actions"`
}

// Server says where to listen and how the site is reached.
type Server struct {
	Host          string `yaml:"host"`
	Port          int    `yaml:"port"`
	SecureCookies bool   `yaml:"secure_cookies"`
	// PublicURL is optional: without it the address comes from each request.
	PublicURL string `yaml:"public_url"`
}

// Progression sets how fast a game moves through the levels.
type Progression struct {
	NewLevelMultiplier       int `yaml:"new_level_multiplier"`
	ActionsPerLevelPerPlayer int `yaml:"actions_per_level_per_player"`
}

// OIDC is the login needed to host a game.
type OIDC struct {
	Enabled      bool   `yaml:"enabled"`
	ClientID     string `yaml:"client_id"`
	ClientSecret string `yaml:"client_secret"`
	IssuerURL    string `yaml:"issuer_url"`
}

// Action is one entry of the action catalog.
type Action struct {
	Description string
	Weight      int
	Level       int
	// MaxUses caps the action over the whole game; nil is no cap.
	MaxUses *int
	// MaxUsesPerTarget caps it for each target; nil is no cap.
	MaxUsesPerTarget *int
	// PerClothing caps it at the number of clothing items the target declared.
	PerClothing bool
}

// clothing is the value of max_uses_per_target that sets PerClothing.
const clothing = "clothing"

// UnmarshalYAML fills in the defaults and accepts a number or "clothing" as max_uses_per_target.
func (a *Action) UnmarshalYAML(node *yaml.Node) error {
	raw := struct {
		Description      string    `yaml:"description"`
		Weight           int       `yaml:"weight"`
		Level            int       `yaml:"level"`
		MaxUses          *int      `yaml:"max_uses"`
		MaxUsesPerTarget yaml.Node `yaml:"max_uses_per_target"`
	}{Weight: 1, Level: 1}
	if err := node.Decode(&raw); err != nil {
		return err
	}
	*a = Action{Description: raw.Description, Weight: raw.Weight, Level: raw.Level, MaxUses: raw.MaxUses}
	switch {
	case raw.MaxUsesPerTarget.IsZero():
	case raw.MaxUsesPerTarget.Value == clothing:
		a.PerClothing = true
	default:
		if err := raw.MaxUsesPerTarget.Decode(&a.MaxUsesPerTarget); err != nil {
			return fmt.Errorf("max_uses_per_target must be a number or %q: %w", clothing, err)
		}
	}
	return nil
}

// Load reads and checks the file at path.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path) //nolint:gosec // G304: the path is chosen by whoever runs the program
	if err != nil {
		return Config{}, err
	}
	return Parse(data)
}

// Parse reads and checks the contents of a config.yaml.
func Parse(data []byte) (Config, error) {
	c := Config{
		Server:      Server{Host: "0.0.0.0", Port: 9150, SecureCookies: true},
		Progression: Progression{NewLevelMultiplier: 3, ActionsPerLevelPerPlayer: 3},
	}
	if err := yaml.Unmarshal(data, &c); err != nil {
		return Config{}, err
	}
	return c, c.check()
}

func (c *Config) check() error {
	if len(c.Actions) == 0 {
		return errors.New("actions: at least one is needed")
	}
	for name, a := range c.Actions {
		if a.Description == "" {
			return fmt.Errorf("actions: %s has no description", name)
		}
		if a.Weight < 0 {
			return fmt.Errorf("actions: %s has a negative weight", name)
		}
	}
	if c.Progression.NewLevelMultiplier < 0 {
		return errors.New("progression: new_level_multiplier is negative")
	}
	if c.Server.PublicURL != "" {
		u, err := url.Parse(c.Server.PublicURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return errors.New("server: public_url must look like https://datenight.example.com")
		}
		c.Server.PublicURL = strings.TrimRight(c.Server.PublicURL, "/")
	}
	if c.OIDC.Enabled && (c.OIDC.ClientID == "" || c.OIDC.IssuerURL == "") {
		return errors.New("oidc: client_id and issuer_url are needed when it is enabled")
	}
	return nil
}
