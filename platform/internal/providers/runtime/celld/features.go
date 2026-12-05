package celld

import (
	"context"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

// Features are what a patched celld (jason-s13r/celld) adds to upstream, from
// the `homeflare:` line of `celld --version`. Upstream celld prints no such
// line, so it has none. Homeflare sends a config key only to a celld that
// accepts it.
type Features map[string]bool

// ParseFeatures reads the `homeflare:` line of `celld --version` output.
func ParseFeatures(version string) Features {
	f := Features{}
	for _, line := range strings.Split(version, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "homeflare:")
		if !ok {
			continue
		}
		for _, name := range strings.Fields(rest) {
			f[name] = true
		}
	}
	return f
}

var (
	featuresOnce sync.Map // celld binary → *featureProbe
)

type featureProbe struct {
	once     sync.Once
	features Features
	version  string
}

// ParseVersion reads celld's version from the first line of `celld --version`
// ("celld 0.6.3"), or "" if it isn't there.
func ParseVersion(out string) string {
	first, _, _ := strings.Cut(out, "\n")
	v, ok := strings.CutPrefix(strings.TrimSpace(first), "celld ")
	if !ok {
		return ""
	}
	return strings.TrimSpace(v)
}

// probe runs `celld --version` once per binary.
func (r *Runtime) probe() *featureProbe {
	p, _ := featuresOnce.LoadOrStore(r.Bin, &featureProbe{})
	probe := p.(*featureProbe)
	probe.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		out, _ := exec.CommandContext(ctx, r.Bin, "--version").Output()
		probe.features = ParseFeatures(string(out))
		probe.version = ParseVersion(string(out))
	})
	return probe
}

// Features asks the celld binary what it supports, once per binary.
func (r *Runtime) Features() Features {
	if r.FeatureSet != nil {
		return r.FeatureSet
	}
	return r.probe().features
}

// RuntimeVersion is celld's version ("0.6.3"), or "" if it didn't say.
func (r *Runtime) RuntimeVersion() string {
	return r.probe().version
}

// RuntimeFeatures lists what this celld adds to upstream, sorted.
func (r *Runtime) RuntimeFeatures() []string {
	out := []string{}
	for name := range r.Features() {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}
