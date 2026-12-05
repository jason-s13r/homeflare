package email

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRelay(t *testing.T) {
	var gotPath, gotAuth, gotBody string
	cf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		if strings.Contains(gotBody, "bad@") {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10001,"message":"email.sending.error.invalid_request_schema"}],"messages":[],"result":null}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"errors":[],"messages":[],"result":{"message_id":"<m1@x>","delivered":["a@example.com"],"queued":[],"permanent_bounces":[],"suppressed_recipients":[]}}`))
	}))
	defer cf.Close()
	r := &Relay{AccountID: "acct", APIToken: "cf-token", API: cf.URL, Key: []byte("k"), URL: "http://homeflare:8787", Log: slog.New(slog.DiscardHandler)}
	mux := http.NewServeMux()
	r.Register(mux)
	send := func(app, token, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/email/"+app+"/send", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	if env := r.Env("diffinery"); env["CELLD_EMAIL_URL"] != "http://homeflare:8787/email/diffinery" || env["CELLD_EMAIL_TOKEN"] != r.Token("diffinery") {
		t.Fatalf("env: %v", env)
	}
	if rec := send("diffinery", r.Token("other"), `{}`); rec.Code != 401 {
		t.Fatalf("another app's token: %d", rec.Code)
	}
	msg := `{"from":"n@example.com","to":"a@example.com","subject":"Hi","text":"x"}`
	rec := send("diffinery", r.Token("diffinery"), msg)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"message_id":"<m1@x>"`) {
		t.Fatalf("send: %d %s", rec.Code, rec.Body)
	}
	if gotPath != "/accounts/acct/email/sending/send" || gotAuth != "Bearer cf-token" || gotBody != msg {
		t.Fatalf("relayed: %s %s %s", gotPath, gotAuth, gotBody)
	}
	if rec := send("diffinery", r.Token("diffinery"), `{"to":"bad@example.com"}`); rec.Code != 400 || !strings.Contains(rec.Body.String(), "10001") {
		t.Fatalf("Cloudflare's error passes through: %d %s", rec.Code, rec.Body)
	}
	if s := r.Stats()["diffinery"]; s.Sent != 1 || s.Failed != 1 || s.Error == "" {
		t.Fatalf("stats: %+v", s)
	}
}
