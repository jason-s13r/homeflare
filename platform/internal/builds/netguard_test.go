package builds

import (
	"net/http"
	"net/netip"
	"os"
	"strings"
	"testing"
)

// The tests' git hosts are httptest servers on loopback, which the real
// client refuses.
func TestMain(m *testing.M) {
	defaultHTTP = http.DefaultClient
	os.Exit(m.Run())
}

// The real client refuses loopback.
func TestGitClientRefusesLoopback(t *testing.T) {
	_, err := NewHTTPClient(5e9).Get("http://127.0.0.1:1/")
	if err == nil || !strings.Contains(err.Error(), "this machine's own services") {
		t.Fatalf("err = %v", err)
	}
}

func TestAllowedGitAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"140.82.112.3":     true,  // github.com
		"192.168.50.189":   true,  // a Forgejo on the LAN
		"169.254.1.2":      true,  // host.containers.internal
		"100.79.106.64":    true,  // a tailnet host
		"127.0.0.1":        false, // the platform's pod
		"::1":              false,
		"::ffff:127.0.0.1": false,
		"0.0.0.0":          false,
		"169.254.169.254":  false, // cloud metadata
		"fd00:ec2::254":    false,
	} {
		if got := allowedGitAddr(netip.MustParseAddr(addr)); got != want {
			t.Errorf("%s: got %v, want %v", addr, got, want)
		}
	}
}
