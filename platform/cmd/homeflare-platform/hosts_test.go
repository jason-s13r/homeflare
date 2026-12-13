package main

import (
	"net/http/httptest"
	"testing"
)

func TestHostAllows(t *testing.T) {
	for _, c := range []struct {
		host, path string
		want       bool
	}{
		{"api.hf.test", "/client/v4/accounts", true},
		{"api.hf.test", "/homeflare/v1/apps", true},
		{"api.hf.test", "/", false},
		{"api.hf.test", "/assets/index.js", false},
		{"api.hf.test", "/mcp", false},
		{"mcp.hf.test", "/mcp", true},
		{"mcp.hf.test", "/oauth/authorize", true},
		{"mcp.hf.test", "/.well-known/oauth-authorization-server", true},
		{"mcp.hf.test", "/homeflare/v1/apps", false},
		{"mcp.hf.test", "/", false},
		{"dash.hf.test", "/", true},
		{"dash.hf.test", "/mcp", true},
		{"dash.hf.test", "/homeflare/v1/apps", true},
		{"dash.hf.test", "/oauth/authorize", false},
		{"dash.hf.test", "/v2/", false},
		{"registry.hf.test", "/v2/blog/manifests/latest", true},
		{"registry.hf.test", "/", false},
		{"homeflare-platform:8787", "/homeflare/v1/apps", true},
	} {
		r := httptest.NewRequest("GET", "http://"+c.host+c.path, nil)
		if got := hostAllows("hf.test", nil, r); got != c.want {
			t.Errorf("%s%s: %v", c.host, c.path, got)
		}
	}
}
