package aigw

import (
	"sort"
	"time"
)

// Call is one request a Worker made, for the AI page.
type Call struct {
	At       time.Time `json:"at"`
	App      string    `json:"app"`
	Model    string    `json:"model"`
	Provider string    `json:"provider,omitempty"`
	Upstream string    `json:"upstream,omitempty"` // the provider's model
	Task     string    `json:"task,omitempty"`
	MS       int64     `json:"ms"`
	In       int       `json:"input_tokens,omitempty"`
	Out      int       `json:"output_tokens,omitempty"`
	Error    string    `json:"error,omitempty"`

	wrote bool
}

// ModelStats count one Worker's requests for one model since the platform
// started.
type ModelStats struct {
	App      string `json:"app"`
	Model    string `json:"model"`
	Provider string `json:"provider,omitempty"`
	Requests int    `json:"requests"`
	Errors   int    `json:"errors"`
	In       int    `json:"input_tokens"`
	Out      int    `json:"output_tokens"`
	TotalMS  int64  `json:"total_ms"`
}

// Stats are the counters and the latest calls.
type Stats struct {
	Since  time.Time    `json:"since"`
	Models []ModelStats `json:"models"`
	Recent []Call       `json:"recent"` // newest first
}

var started = time.Now()

func (g *Gateway) record(c Call) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stats == nil {
		g.stats = map[string]*ModelStats{}
	}
	k := c.App + "\x00" + c.Model
	s := g.stats[k]
	if s == nil {
		s = &ModelStats{App: c.App, Model: c.Model}
		g.stats[k] = s
	}
	s.Provider = c.Provider
	s.Requests++
	if c.Error != "" {
		s.Errors++
	}
	s.In += c.In
	s.Out += c.Out
	s.TotalMS += c.MS
	g.calls = append(g.calls, c)
	if len(g.calls) > keepCalls {
		g.calls = g.calls[len(g.calls)-keepCalls:]
	}
	if g.Log != nil && c.Error != "" {
		g.Log.Warn("ai request failed", "app", c.App, "model", c.Model, "err", c.Error)
	}
}

// Stats returns the counters since the platform started.
func (g *Gateway) Stats() Stats {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := Stats{Since: started, Models: []ModelStats{}, Recent: []Call{}}
	for _, s := range g.stats {
		out.Models = append(out.Models, *s)
	}
	sort.Slice(out.Models, func(i, j int) bool { return out.Models[i].Requests > out.Models[j].Requests })
	for i := len(g.calls) - 1; i >= 0; i-- {
		out.Recent = append(out.Recent, g.calls[i])
	}
	return out
}
