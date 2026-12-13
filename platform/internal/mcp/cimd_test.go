package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"

	"github.com/jason-s13r/homeflare/platform/internal/store"
)

const claudeDoc = "https://claude.ai/oauth/mcp-oauth-client-metadata"

func TestCIMDSignIn(t *testing.T) {
	s, ts := setup(t)
	fetches := 0
	docs := map[string]map[string]any{
		claudeDoc:                  {"client_id": claudeDoc, "client_name": "Claude", "redirect_uris": []string{"https://claude.ai/api/mcp/auth_callback"}, "token_endpoint_auth_method": "none"},
		"https://evil.example/doc": {"client_id": claudeDoc, "client_name": "Claude", "redirect_uris": []string{"https://evil.example/cb"}},
	}
	s.FetchClient = func(_ context.Context, u string) ([]byte, error) {
		fetches++
		d, ok := docs[u]
		if !ok {
			return nil, errors.New("HTTP 404")
		}
		return json.Marshal(d)
	}
	r, _ := ts.Client().Get(ts.URL + "/.well-known/oauth-authorization-server")
	var meta map[string]any
	_ = json.NewDecoder(r.Body).Decode(&meta)
	if meta["client_id_metadata_document_supported"] != true {
		t.Fatalf("metadata: %v", meta)
	}
	c := noRedirect(ts)
	verifier := "a-verifier-that-is-long-enough-for-pkce-0123456789"
	form := url.Values{
		"response_type": {"code"}, "client_id": {claudeDoc}, "redirect_uri": {"https://claude.ai/api/mcp/auth_callback"},
		"code_challenge": {s256(verifier)}, "code_challenge_method": {"S256"}, "state": {"s"},
		"username": {"jo"}, "password": {"pw"}, "decision": {"allow"}, "access": {"homeflare:read"},
	}
	page, _ := c.Get(ts.URL + "/oauth/authorize?" + form.Encode())
	b, _ := io.ReadAll(page.Body)
	if page.StatusCode != 200 || !strings.Contains(string(b), "Published by <code>claude.ai</code>") {
		t.Fatalf("authorize page: %d %s", page.StatusCode, b)
	}
	res, err := c.PostForm(ts.URL+"/oauth/authorize", form)
	if err != nil {
		t.Fatal(err)
	}
	loc, _ := url.Parse(res.Header.Get("Location"))
	if res.StatusCode != 302 || loc.Query().Get("code") == "" {
		t.Fatalf("authorize: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if fetches != 1 {
		t.Fatalf("the document was fetched %d times, not once (cached)", fetches)
	}
	tr, _ := c.PostForm(ts.URL+"/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {loc.Query().Get("code")}, "client_id": {claudeDoc},
		"redirect_uri": {"https://claude.ai/api/mcp/auth_callback"}, "code_verifier": {verifier},
	})
	var tok map[string]any
	_ = json.NewDecoder(tr.Body).Decode(&tok)
	if tr.StatusCode != 200 || tok["refresh_token"] == nil {
		t.Fatalf("token: %d %v", tr.StatusCode, tok)
	}
	var st store.State
	s.Store.View(func(x store.State) { st = x })
	if len(st.OAuthClients) != 1 || st.OAuthClients[0].ID != claudeDoc || !strings.HasPrefix(st.Tokens[len(st.Tokens)-1].Name, "MCP: Claude") {
		t.Fatalf("client not kept: %+v", st.OAuthClients)
	}
	tr, _ = c.PostForm(ts.URL+"/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok["refresh_token"].(string)}, "client_id": {claudeDoc}})
	if tr.StatusCode != 200 {
		t.Fatalf("refresh: %d", tr.StatusCode)
	}
	// A redirect the document doesn't list, a document naming another
	// client, and one that can't be fetched.
	for _, bad := range []url.Values{
		{"client_id": {claudeDoc}, "redirect_uri": {"https://evil.example/cb"}},
		{"client_id": {"https://evil.example/doc"}, "redirect_uri": {"https://evil.example/cb"}},
		{"client_id": {"https://nowhere.example/doc"}, "redirect_uri": {"https://nowhere.example/cb"}},
		{"client_id": {"https://claude.ai/"}, "redirect_uri": {"https://claude.ai/api/mcp/auth_callback"}},
	} {
		bad.Set("response_type", "code")
		bad.Set("code_challenge", "x")
		bad.Set("code_challenge_method", "S256")
		if res, _ := c.Get(ts.URL + "/oauth/authorize?" + bad.Encode()); res.StatusCode != 400 {
			t.Fatalf("%v: %d", bad, res.StatusCode)
		}
	}
}

func TestCIMDFetchRefusesPrivateAddresses(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("{}")) }))
	defer ts.Close()
	if _, err := fetchCIMD(context.Background(), ts.URL+"/doc"); err == nil || !strings.Contains(err.Error(), "isn't a public address") {
		t.Fatalf("fetched from loopback: %v", err)
	}
	for addr, want := range map[string]bool{
		"1.1.1.1": true, "104.18.0.1": true, "2606:4700::1": true,
		"127.0.0.1": false, "10.0.0.1": false, "192.168.1.10": false, "172.16.0.1": false, "100.101.102.103": false,
		"169.254.169.254": false, "0.0.0.0": false, "::1": false, "fd7a:115c:a1e0::1": false, "fe80::1": false,
		"::ffff:192.168.1.1": false, "64:ff9b::c0a8:101": false,
	} {
		if got := publicAddr(netip.MustParseAddr(addr)); got != want {
			t.Errorf("publicAddr(%s) = %v", addr, got)
		}
	}
	for u, want := range map[string]bool{
		claudeDoc: true, "https://claude.ai": false, "http://claude.ai/doc": false, "https://a@claude.ai/doc": false,
		"https://claude.ai/doc#x": false, "https://claude.ai/a/../doc": false,
	} {
		if validCIMDURL(u) != want {
			t.Errorf("validCIMDURL(%s) != %v", u, want)
		}
	}
}
