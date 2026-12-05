// Package email relays Workers' send_email bindings to Cloudflare's Email
// Sending API. jason-s13r/celld's binding posts each message, already in the
// REST API's shape, to CELLD_EMAIL_URL/send (http://homeflare:8787/email/<app>)
// with that app's token; the relay sends it on with the account's API token
// and hands Cloudflare's answer back unchanged, so the binding sees
// Cloudflare's own result and errors.
package email

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

// maxMessage is Email Sending's 25 MiB limit, base64 growth included.
const maxMessage = 36 << 20

type Relay struct {
	AccountID string // the Cloudflare account that sends
	APIToken  string // needs Email Sending Write
	API       string // Cloudflare API base URL
	Key       []byte // derives each app's token
	URL       string // what runtimes reach the platform at, e.g. http://homeflare:8787
	HTTP      *http.Client
	Log       *slog.Logger
	Now       func() time.Time

	mu    sync.Mutex
	stats map[string]*Stats
}

// Stats count one app's sends since the platform started.
type Stats struct {
	Sent   int       `json:"sent"`
	Failed int       `json:"failed"`
	Last   time.Time `json:"last,omitzero"`
	Error  string    `json:"last_error,omitempty"`
}

// Token is the bearer an app's runtime sends with each message.
func (r *Relay) Token(app string) string {
	m := hmac.New(sha256.New, r.Key)
	m.Write([]byte("homeflare-email:" + app))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// Env is the runtime settings (CELLD_EMAIL_URL and CELLD_EMAIL_TOKEN) for app.
func (r *Relay) Env(app string) map[string]string {
	return map[string]string{
		"CELLD_EMAIL_URL":   strings.TrimRight(r.URL, "/") + "/email/" + app,
		"CELLD_EMAIL_TOKEN": r.Token(app),
	}
}

// Stats is a copy of each app's counts.
func (r *Relay) Stats() map[string]Stats {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]Stats{}
	for app, s := range r.stats {
		out[app] = *s
	}
	return out
}

func (r *Relay) record(app string, ok bool, errMsg string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stats == nil {
		r.stats = map[string]*Stats{}
	}
	s := r.stats[app]
	if s == nil {
		s = &Stats{}
		r.stats[app] = s
	}
	s.Last = r.now()
	if ok {
		s.Sent++
	} else {
		s.Failed++
		s.Error = errMsg
	}
}

func (r *Relay) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Register serves POST /email/{app}/send.
func (r *Relay) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /email/{app}/send", r.handleSend)
}

func fail(w http.ResponseWriter, status, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"success": false, "errors": []map[string]any{{"code": code, "message": msg}}, "messages": []any{}, "result": nil,
	})
}

func (r *Relay) handleSend(w http.ResponseWriter, req *http.Request) {
	app := req.PathValue("app")
	got, _ := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
	if !hmac.Equal([]byte(got), []byte(r.Token(app))) {
		fail(w, http.StatusUnauthorized, 10101, "This runtime's email token isn't valid for "+app)
		return
	}
	body, err := io.ReadAll(io.LimitReader(req.Body, maxMessage+1))
	if err != nil {
		fail(w, http.StatusBadRequest, 10001, "reading the message: "+err.Error())
		return
	}
	if len(body) > maxMessage {
		fail(w, http.StatusRequestEntityTooLarge, 10200, "The message is larger than Email Sending's 25 MiB limit")
		return
	}
	status, answer, err := r.send(req.Context(), body)
	if err != nil {
		r.record(app, false, err.Error())
		r.Log.Warn("email relay", "app", app, "err", err)
		fail(w, http.StatusBadGateway, 10002, "Homeflare couldn't reach Cloudflare Email Sending: "+err.Error())
		return
	}
	var env struct {
		Success bool `json:"success"`
		Errors  []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	_ = json.Unmarshal(answer, &env)
	if env.Success {
		r.record(app, true, "")
	} else {
		msg := fmt.Sprintf("Cloudflare answered %d", status)
		if len(env.Errors) > 0 {
			msg = env.Errors[0].Message
		}
		r.record(app, false, msg)
		r.Log.Info("email refused by Cloudflare", "app", app, "status", status, "err", msg)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(answer)
}

func (r *Relay) send(ctx context.Context, body []byte) (int, []byte, error) {
	url := strings.TrimRight(r.API, "/") + "/accounts/" + r.AccountID + "/email/sending/send"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+r.APIToken)
	req.Header.Set("Content-Type", "application/json")
	client := r.HTTP
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, answer, nil
}
