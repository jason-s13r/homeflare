// Package proxy defines the edge reverse proxy the platform configures.
// Caddy is the first implementation (proxy/caddy).
package proxy

import "context"

// Route sends a hostname to an upstream.
type Route struct {
	Host     string
	Upstream string // host:port inside the homeflare network
	// Public routes arrive through the tunnel (plain HTTP); internal routes are
	// served directly with TLS.
	Public bool
	// Paths and Methods, when set, limit a public route to those requests;
	// anything else on the hostname gets a 404.
	Paths   []string
	Methods []string
	// Service routes go to something that isn't a Worker: no Worker logs,
	// and the upstream may be https (TLSInsecure: self-signed).
	Service     bool
	UpstreamTLS bool
	TLSInsecure bool
	// Upstreams are more upstreams beside Upstream, balanced, with retries
	// while one restarts (a workerd pool's instances); App, when set, is
	// sent as X-Homeflare-App, the app a pool's router serves.
	Upstreams []string
	App       string
}

// Rule runs before a hostname's own route, in order: requests to Host whose
// path matches Path are redirected (Redirect, Status, KeepURI) or proxied
// to Upstream.
type Rule struct {
	Host        string
	Path        string
	Redirect    string
	Status      int
	KeepURI     bool
	Upstream    string
	UpstreamTLS bool
	TLSInsecure bool
	Worker      bool // the upstream is a Worker runtime
	NotFound    bool // answer 404 (a Worker's default domain switched off)
	Upstreams   []string
	App         string
}

type Proxy interface {
	// Apply replaces every platform-managed route and rule.
	Apply(ctx context.Context, routes []Route, rules []Rule) error
}
