// Package ingress defines how public hostnames reach Homeflare from the
// internet. Cloudflare Tunnel is the first implementation (ingress/cloudflared).
package ingress

import "context"

type Ingress interface {
	// Target is the DNS record public hostnames should point at.
	Target() (recordType, content string, proxied bool)
	// SetHostnames replaces the set of public hostnames routed to Homeflare.
	SetHostnames(ctx context.Context, hosts []string) error
}
