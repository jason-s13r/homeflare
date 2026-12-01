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
}

type Proxy interface {
	// Apply replaces every platform-managed route with routes.
	Apply(ctx context.Context, routes []Route) error
}
