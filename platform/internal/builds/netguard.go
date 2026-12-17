package builds

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// Git hosts can be anywhere a user points them: GitHub, or a Forgejo on the
// LAN or this machine (host.containers.internal is link-local). What they
// can't be is the platform's own pod (loopback: the API, RustFS, the
// registry) or a cloud metadata service, which a repository URL could
// otherwise make the platform fetch.
var metadataAddrs = []netip.Addr{
	netip.MustParseAddr("169.254.169.254"), // AWS, GCP, Azure, DigitalOcean, ...
	netip.MustParseAddr("100.100.100.200"), // Alibaba Cloud
	netip.MustParseAddr("fd00:ec2::254"),   // AWS over IPv6
}

func allowedGitAddr(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.IsLoopback() || a.IsUnspecified() || a.IsMulticast() {
		return false
	}
	for _, m := range metadataAddrs {
		if a == m {
			return false
		}
	}
	return true
}

// NewHTTPClient is the client for git hosts' APIs and ref listings: every
// connection, redirects included, is checked against allowedGitAddr.
func NewHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout: 15 * time.Second,
				Control: func(_, address string, _ syscall.RawConn) error {
					ap, err := netip.ParseAddrPort(address)
					if err != nil || !allowedGitAddr(ap.Addr()) {
						return fmt.Errorf("git hosts can't be at %s (this machine's own services or a metadata address)", address)
					}
					return nil
				},
			}).DialContext,
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
			MaxIdleConns:          16,
		},
	}
}

var defaultHTTP = NewHTTPClient(30 * time.Second)
