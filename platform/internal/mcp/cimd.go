package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// Client ID Metadata Documents (draft-ietf-oauth-client-id-metadata-document,
// MCP 2025-11-25): a client_id that is an https URL names a JSON document,
// at that URL, of the client's metadata. Homeflare fetches it at sign-in
// instead of the client registering, so the client's name and redirect URIs
// come from its own domain, which the sign-in page shows.
//
// The fetch reaches only public addresses (checked on each connection, so
// a name that resolves to the LAN or tailnet is refused), follows no
// redirects, and reads at most 64 KB within 5 seconds. Documents are
// cached for an hour.

const (
	cimdMaxBytes = 64 << 10
	cimdTimeout  = 5 * time.Second
	cimdTTL      = time.Hour
)

// isCIMD reports whether a client_id is a metadata document URL.
func isCIMD(id string) bool { return strings.HasPrefix(id, "https://") }

// validCIMDURL applies the draft's rules to a client_id URL: https, a
// path, no fragment, user info or dot segments.
func validCIMDURL(id string) bool {
	u, err := url.Parse(id)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" || u.Path == "" || u.Path == "/" {
		return false
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// publicAddr reports whether an address is on the public internet: not
// loopback, private (LAN), link-local, CGNAT (tailnets), unique-local,
// multicast or unspecified.
func publicAddr(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsInterfaceLocalMulticast() || a.IsMulticast() || a.IsUnspecified() {
		return false
	}
	for _, p := range nonPublic {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

var nonPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // CGNAT, Tailscale
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), // NAT64 can reach private IPv4
	netip.MustParsePrefix("2001:db8::/32"),
}

// cimdClient fetches documents from public addresses only.
var cimdClient = &http.Client{
	Timeout: cimdTimeout,
	Transport: &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout: cimdTimeout,
			Control: func(_, address string, _ syscall.RawConn) error {
				ap, err := netip.ParseAddrPort(address)
				if err != nil || !publicAddr(ap.Addr()) {
					return fmt.Errorf("%s isn't a public address", address)
				}
				return nil
			},
		}).DialContext,
		TLSHandshakeTimeout:   cimdTimeout,
		ResponseHeaderTimeout: cimdTimeout,
		MaxIdleConns:          4,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func fetchCIMD(ctx context.Context, id string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, id, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := cimdClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, cimdMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > cimdMaxBytes {
		return nil, errors.New("the document is over 64 KB")
	}
	return b, nil
}

type cimdEntry struct {
	client  store.OAuthClient
	err     error
	expires time.Time
}

type cimdCache struct {
	mu sync.Mutex
	m  map[string]cimdEntry
}

// resolveCIMD returns the client a metadata document URL describes.
func (s *Server) resolveCIMD(ctx context.Context, id string) (store.OAuthClient, error) {
	if !validCIMDURL(id) {
		return store.OAuthClient{}, errors.New("the client ID isn't a valid metadata document URL")
	}
	now := s.now()
	s.cimd.mu.Lock()
	if e, ok := s.cimd.m[id]; ok && now.Before(e.expires) {
		s.cimd.mu.Unlock()
		return e.client, e.err
	}
	s.cimd.mu.Unlock()

	fetch := s.FetchClient
	if fetch == nil {
		fetch = fetchCIMD
	}
	c, err := func() (store.OAuthClient, error) {
		b, err := fetch(ctx, id)
		if err != nil {
			return store.OAuthClient{}, fmt.Errorf("couldn't fetch the client's metadata from %s: %w", id, err)
		}
		return parseCIMD(id, b, now)
	}()
	ttl := cimdTTL
	if err != nil {
		ttl = time.Minute
	}
	s.cimd.mu.Lock()
	if s.cimd.m == nil {
		s.cimd.m = map[string]cimdEntry{}
	}
	for k, e := range s.cimd.m {
		if now.After(e.expires) {
			delete(s.cimd.m, k)
		}
	}
	s.cimd.m[id] = cimdEntry{c, err, now.Add(ttl)}
	s.cimd.mu.Unlock()
	return c, err
}

// parseCIMD checks a metadata document: it names itself, has valid redirect
// URIs, and asks for no client authentication (Homeflare's clients are
// public).
func parseCIMD(id string, b []byte, now time.Time) (store.OAuthClient, error) {
	var doc struct {
		ClientID     string   `json:"client_id"`
		Name         string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
		AuthMethod   string   `json:"token_endpoint_auth_method"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return store.OAuthClient{}, errors.New("the client's metadata isn't JSON")
	}
	if doc.ClientID != id {
		return store.OAuthClient{}, errors.New("the client's metadata names another client_id")
	}
	if doc.AuthMethod != "" && doc.AuthMethod != "none" {
		return store.OAuthClient{}, fmt.Errorf("the client wants %s client authentication; Homeflare's clients are public (none)", doc.AuthMethod)
	}
	if len(doc.RedirectURIs) == 0 || len(doc.RedirectURIs) > 10 {
		return store.OAuthClient{}, errors.New("the client's metadata needs 1 to 10 redirect_uris")
	}
	for _, u := range doc.RedirectURIs {
		if !validRedirect(u) {
			return store.OAuthClient{}, errors.New("the client's metadata has a redirect URI that isn't https or localhost: " + u)
		}
	}
	name := strings.TrimSpace(doc.Name)
	if name == "" {
		name = "MCP client"
	}
	if len(name) > 80 {
		name = name[:80]
	}
	return store.OAuthClient{ID: id, Name: name, RedirectURIs: doc.RedirectURIs, CreatedOn: now}, nil
}

// cimdHost is the domain vouching for a metadata document client.
func cimdHost(id string) string {
	if u, err := url.Parse(id); err == nil && isCIMD(id) {
		return u.Hostname()
	}
	return ""
}
