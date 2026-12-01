// Package wrangler reads Wrangler configuration files (wrangler.jsonc,
// wrangler.json, wrangler.toml) into a runtime-neutral form. It knows Wrangler's
// format, not any runtime's rules; runtime providers decide what they accept.
package wrangler

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/tailscale/hujson"
)

// ConfigFiles are tried in Wrangler's order of preference.
var ConfigFiles = []string{"wrangler.jsonc", "wrangler.json", "wrangler.toml"}

// Config is a parsed Wrangler config. Raw keeps every top-level key so
// providers can pass through what they support.
type Config struct {
	Path string
	Raw  map[string]any
}

// Route is a hostname the Worker should answer on.
type Route struct {
	Pattern      string `json:"pattern"`
	CustomDomain bool   `json:"custom_domain,omitempty"`
	ZoneName     string `json:"zone_name,omitempty"`
}

var ErrNoConfig = errors.New("no wrangler.jsonc, wrangler.json or wrangler.toml found")

// Load finds and parses the Wrangler config in dir.
func Load(dir string) (Config, error) {
	for _, name := range ConfigFiles {
		p := filepath.Join(dir, name)
		b, err := os.ReadFile(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return Config{}, err
		}
		raw, err := Parse(name, b)
		if err != nil {
			return Config{}, fmt.Errorf("%s: %w", name, err)
		}
		return Config{Path: p, Raw: raw}, nil
	}
	return Config{}, ErrNoConfig
}

// Parse decodes config bytes; the format comes from the file name.
func Parse(name string, b []byte) (map[string]any, error) {
	raw := map[string]any{}
	if strings.HasSuffix(name, ".toml") {
		if err := toml.Unmarshal(b, &raw); err != nil {
			return nil, err
		}
		return normalize(raw).(map[string]any), nil
	}
	std, err := hujson.Standardize(b) // strips comments and trailing commas
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(std, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// normalize converts TOML-decoded values to the shapes encoding/json produces
// (e.g. int64 → float64, []map → []any) so later code sees one form.
func normalize(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		return v
	}
	return out
}

// Name is the Worker's name.
func (c Config) Name() string {
	s, _ := c.Raw["name"].(string)
	return s
}

// ForEnv returns the config with an environment's overrides applied, the way
// Wrangler's --env does: top-level keys from env.<name> replace the defaults,
// and the Worker is named "<name>-<env>" unless the env sets its own name.
// The "env" key is dropped from the result.
func (c Config) ForEnv(env string) (Config, error) {
	out := Config{Path: c.Path, Raw: map[string]any{}}
	for k, v := range c.Raw {
		if k != "env" {
			out.Raw[k] = v
		}
	}
	if env == "" {
		return out, nil
	}
	envs, _ := c.Raw["env"].(map[string]any)
	section, ok := envs[env].(map[string]any)
	if !ok {
		return Config{}, fmt.Errorf("environment %q not found in %s", env, filepath.Base(c.Path))
	}
	out.Raw["name"] = c.Name() + "-" + env
	for k, v := range section {
		out.Raw[k] = v
	}
	return out, nil
}

// Routes collects "route", "routes" entries (strings or objects).
func (c Config) Routes() []Route {
	var out []Route
	add := func(v any) {
		switch r := v.(type) {
		case string:
			out = append(out, Route{Pattern: r})
		case map[string]any:
			rt := Route{}
			rt.Pattern, _ = r["pattern"].(string)
			rt.CustomDomain, _ = r["custom_domain"].(bool)
			rt.ZoneName, _ = r["zone_name"].(string)
			if rt.Pattern != "" {
				out = append(out, rt)
			}
		}
	}
	if v, ok := c.Raw["route"]; ok {
		add(v)
	}
	if list, ok := c.Raw["routes"].([]any); ok {
		for _, v := range list {
			add(v)
		}
	}
	return out
}

// App names become part of the runtime's DNS name, homeflare-runtime-<app>,
// which must fit in one 63-character label: 45 characters for the app.
var appName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,43}[a-z0-9])?$`)

// ValidName reports whether name is a valid Worker name: 1-63 lowercase
// letters, digits or inner hyphens.
func ValidName(name string) bool {
	return appName.MatchString(name)
}
