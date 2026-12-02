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
}

type Proxy interface {
	// Apply replaces every platform-managed route with routes.
	Apply(ctx context.Context, routes []Route) error
}
