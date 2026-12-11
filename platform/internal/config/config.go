// Package config loads the platform's settings from the environment
// (the same homeflare.env the rest of the stack uses).
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	// Listen is the platform API's listen address.
	Listen string
	// DataDir holds the platform's state file.
	DataDir string
	// Domain is the default Worker domain: apps are served at <app>.<Domain>.
	Domain string
	// Bucket is where app fleets live. A shared bucket (s3://homeflare-fleet)
	// holds each app under apps/<app>; a bucket with {app} in it
	// (s3://homeflare-{app}) gives each app its own bucket.
	Bucket string
	// CelldBin is the celld executable used for deploys and operator commands.
	CelldBin string
	// AccountName is shown by /accounts.
	AccountName string
	// SecretKey encrypts Worker secrets at rest (32 bytes, base64).
	SecretKey string
	// DashboardDir holds the built Dashboard, served for non-API paths.
	DashboardDir string

	// Edge (custom domains).
	EdgeDir       string // where generated Caddy snippets go (shared with Caddy)
	EdgeIP        string // LAN address internal hostnames resolve to (Caddy's host)
	CFAPIToken    string // Cloudflare API token: DNS edit (+ Tunnel edit for public hostnames)
	TunnelToken   string // Cloudflare Tunnel token; enables public hostnames
	CloudflareAPI string // Cloudflare API base URL (tests override it)

	// Logs and tail.
	LogRetention    time.Duration // how long Worker logs are kept
	AccessLogListen string        // where Caddy streams its access log (in the pod)
	TelemetryURL    string        // OTLP base URL runtimes send to; "off" disables it
	// NewAppRuntime is where Workers uploaded under Homeflare's own account
	// start: "pool" (the pool "default"), "pool:<name>", "celld" or "workerd".
	NewAppRuntime string

	// Email: send_email bindings relayed to Cloudflare Email Sending.
	Email          string // "cloudflare" turns the relay on; "" or "off" leaves send_email unsupported
	EmailAPIToken  string // Cloudflare API token with Email Sending Write (default CF_API_TOKEN)
	EmailAccountID string // the sending Cloudflare account (default: TUNNEL_TOKEN's account)
	PlatformURL    string // where runtimes reach the platform (the relay's base URL)

	// Containers for Workers (celld's container engine).
	Containers       bool   // HOMEFLARE_CONTAINERS=on
	ContainersSocket string // host Podman socket the runtimes start containers on (Quadlet specifiers allowed)
	// ContainersFenceNetns is the network namespace celld's fence loads its
	// nftables rules in (CELLD_FENCE_NETNS): rootless Podman's rootless-netns,
	// where the container bridges live. "host" keeps celld's own default (the
	// host's namespace, for a rootful engine).
	ContainersFenceNetns string
	// PrivilegedContainersSocket is another user's Podman socket, where celld
	// runs the container classes CELLD_PRIVILEGED_CONTAINER_CLASSES names
	// privileged (a CI runner's own Docker daemon); empty: none run
	// privileged. PrivilegedContainersFenceNetns is that user's rootless-netns.
	PrivilegedContainersSocket     string
	PrivilegedContainersFenceNetns string
	// ContainersEdge sends Workers' containers that call this machine's
	// HOMEFLARE_EDGE_IP:443 to Caddy's Workers-only listener (:8444) through
	// celld's fence, which otherwise refuses the LAN (HOMEFLARE_CONTAINERS_EDGE).
	ContainersEdge   bool
	ContainerBuilder string // the docker-compatible CLI `celld deploy` builds images with
	BuildSocket      string // the Podman socket that CLI talks to, in the platform container
}

func Load() (Config, error) {
	c := Config{
		Listen:       getenv("HOMEFLARE_LISTEN", "0.0.0.0:8787"),
		DataDir:      getenv("HOMEFLARE_DATA_DIR", "/var/lib/homeflare"),
		Domain:       os.Getenv("HOMEFLARE_DOMAIN"),
		Bucket:       strings.TrimRight(os.Getenv("HOMEFLARE_BUCKET"), "/"),
		CelldBin:     getenv("HOMEFLARE_CELLD", "celld"),
		AccountName:  getenv("HOMEFLARE_ACCOUNT_NAME", "Homeflare"),
		SecretKey:    os.Getenv("HOMEFLARE_SECRET_KEY"),
		DashboardDir: os.Getenv("HOMEFLARE_DASHBOARD_DIR"),

		EdgeDir:       os.Getenv("HOMEFLARE_EDGE_DIR"),
		EdgeIP:        os.Getenv("HOMEFLARE_EDGE_IP"),
		CFAPIToken:    os.Getenv("CF_API_TOKEN"),
		TunnelToken:   os.Getenv("TUNNEL_TOKEN"),
		CloudflareAPI: getenv("HOMEFLARE_CLOUDFLARE_API", "https://api.cloudflare.com/client/v4"),

		AccessLogListen: getenv("HOMEFLARE_ACCESS_LOG_LISTEN", "127.0.0.1:8789"),
		// Runtimes reach the platform by the pod's name on the homeflare network.
		TelemetryURL:  getenv("HOMEFLARE_TELEMETRY_URL", "http://homeflare:8787/otlp"),
		NewAppRuntime: getenv("HOMEFLARE_NEW_APP_RUNTIME", "pool"),
	}
	c.Email = getenv("HOMEFLARE_EMAIL", "off")
	c.EmailAPIToken = getenv("CF_EMAIL_API_TOKEN", c.CFAPIToken)
	c.EmailAccountID = os.Getenv("CF_ACCOUNT_ID")
	c.PlatformURL = getenv("HOMEFLARE_PLATFORM_URL", "http://homeflare:8787")
	switch c.Email {
	case "off", "cloudflare":
	default:
		return c, fmt.Errorf("HOMEFLARE_EMAIL=%q: use cloudflare or off", c.Email)
	}
	switch v := getenv("HOMEFLARE_CONTAINERS", "off"); v {
	case "on":
		c.Containers = true
	case "off":
	default:
		return c, fmt.Errorf("HOMEFLARE_CONTAINERS=%q: use on or off", v)
	}
	c.ContainersSocket = getenv("HOMEFLARE_CONTAINERS_SOCKET", "%t/podman/podman.sock")
	c.ContainersFenceNetns = getenv("HOMEFLARE_CONTAINERS_FENCE_NETNS", "%t/containers/networks/rootless-netns/rootless-netns")
	c.PrivilegedContainersSocket = getenv("HOMEFLARE_PRIVILEGED_CONTAINERS_SOCKET", "")
	c.PrivilegedContainersFenceNetns = getenv("HOMEFLARE_PRIVILEGED_CONTAINERS_FENCE_NETNS", "")
	if c.PrivilegedContainersSocket != "" && c.PrivilegedContainersFenceNetns == "" {
		return c, fmt.Errorf("HOMEFLARE_PRIVILEGED_CONTAINERS_SOCKET needs HOMEFLARE_PRIVILEGED_CONTAINERS_FENCE_NETNS: the other user's rootless-netns, /run/user/<uid>/containers/networks/rootless-netns/rootless-netns")
	}
	switch v := getenv("HOMEFLARE_CONTAINERS_EDGE", "on"); v {
	case "on":
		c.ContainersEdge = true
	case "off":
	default:
		return c, fmt.Errorf("HOMEFLARE_CONTAINERS_EDGE=%q: use on or off", v)
	}
	c.ContainerBuilder = getenv("HOMEFLARE_CONTAINER_BUILDER", "/usr/local/bin/podman-remote")
	c.BuildSocket = getenv("HOMEFLARE_BUILD_PODMAN_SOCKET", "/run/podman/podman.sock")
	retention, err := parseDays(getenv("HOMEFLARE_LOG_RETENTION", "7d"))
	if err != nil {
		return c, fmt.Errorf("HOMEFLARE_LOG_RETENTION: %w", err)
	}
	c.LogRetention = retention
	if c.Domain == "" {
		return c, fmt.Errorf("HOMEFLARE_DOMAIN is required")
	}
	if c.Bucket == "" {
		return c, fmt.Errorf("HOMEFLARE_BUCKET is required")
	}
	if c.SecretKey == "" {
		return c, fmt.Errorf("HOMEFLARE_SECRET_KEY is required (32 random bytes, base64; install.sh generates one)")
	}
	return c, nil
}

// AppBucket is the fleet location for one app.
func (c Config) AppBucket(app string) string {
	if c.BucketPerApp() {
		return strings.ReplaceAll(c.Bucket, "{app}", app)
	}
	return c.Bucket + "/apps/" + app
}

// BucketPerApp reports whether each app has its own bucket.
func (c Config) BucketPerApp() bool {
	return strings.Contains(c.Bucket, "{app}")
}

// parseDays reads a duration that may use a d (days) suffix, like 7d.
func parseDays(v string) (time.Duration, error) {
	if n, ok := strings.CutSuffix(v, "d"); ok {
		days, err := strconv.Atoi(n)
		if err != nil || days < 0 {
			return 0, fmt.Errorf("%q isn't a number of days", v)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	return time.ParseDuration(v)
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
