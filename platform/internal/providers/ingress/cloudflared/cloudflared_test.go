package cloudflared

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFromToken(t *testing.T) {
	tok := base64.StdEncoding.EncodeToString([]byte(`{"a":"acct123","t":"tun-456","s":"secret"}`))
	tn, err := FromToken(tok, "api")
	if err != nil || tn.AccountID != "acct123" || tn.TunnelID != "tun-456" {
		t.Fatalf("%+v %v", tn, err)
	}
	if typ, content, proxied := tn.Target(); typ != "CNAME" || content != "tun-456.cfargotunnel.com" || !proxied {
		t.Fatalf("target %s %s %v", typ, content, proxied)
	}
	if _, err := FromToken("not a token", "api"); err == nil {
		t.Fatal("expected error")
	}
}

func TestSetHostnames(t *testing.T) {
	var got struct {
		Config struct {
			Ingress []struct{ Hostname, Service string } `json:"ingress"`
		} `json:"config"`
	}
	var path, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.Method+" "+r.URL.Path, r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":{}}`))
	}))
	defer srv.Close()
	tn := &Tunnel{AccountID: "a", TunnelID: "t", APIToken: "api", BaseURL: srv.URL}
	if err := tn.SetHostnames(context.Background(), []string{"b.example.com", "a.example.com"}); err != nil {
		t.Fatal(err)
	}
	if path != "PUT /accounts/a/cfd_tunnel/t/configurations" || auth != "Bearer api" {
		t.Fatalf("%s %s", path, auth)
	}
	in := got.Config.Ingress
	if len(in) != 3 || in[0].Hostname != "a.example.com" || in[0].Service != "http://localhost:8000" || in[2].Service != "http_status:404" || in[2].Hostname != "" {
		t.Fatalf("ingress = %+v", in)
	}
}
