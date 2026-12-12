// Package aigw is Homeflare's AI gateway: Workers' ai bindings
// (env.AI.run(model, inputs)) run on the model providers set on the AI page,
// such as any OpenAI-compatible API, Ollama, Anthropic or Cloudflare Workers
// AI. Inputs and results keep Workers AI's shapes; each provider's own API is
// translated to and from them.
package aigw

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/secrets"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// Tasks a model does.
const (
	TaskText       = "text-generation"
	TaskEmbeddings = "text-embeddings"
	TaskImage      = "text-to-image"
	TaskSpeech     = "speech-recognition"
)

// Provider kinds.
const (
	KindOpenAI     = "openai" // any OpenAI-compatible API
	KindOllama     = "ollama" // Ollama's OpenAI-compatible API
	KindAnthropic  = "anthropic"
	KindCloudflare = "cloudflare"
)

// Kinds are the provider kinds, for validating settings.
var Kinds = []string{KindOpenAI, KindOllama, KindAnthropic, KindCloudflare}

// Tasks are the tasks a model can be set to.
var Tasks = []string{TaskText, TaskEmbeddings, TaskImage, TaskSpeech}

// baseURL is where a provider's API is: its own URL or its kind's default,
// without a trailing slash. Ollama's OpenAI-compatible API is under /v1,
// which an Ollama URL may leave out (http://host:11434).
func baseURL(p store.AIProvider) string {
	u := p.BaseURL
	if u == "" {
		u = DefaultBaseURL(p.Kind, p.AccountID)
	}
	u = strings.TrimRight(u, "/")
	if p.Kind == KindOllama && !strings.HasSuffix(u, "/v1") {
		u += "/v1"
	}
	return u
}

// DefaultBaseURL is where a provider kind's API is when none is set.
func DefaultBaseURL(kind, account string) string {
	switch kind {
	case KindOpenAI:
		return "https://api.openai.com/v1"
	case KindOllama:
		return "http://host.containers.internal:11434/v1"
	case KindAnthropic:
		return "https://api.anthropic.com/v1"
	case KindCloudflare:
		return "https://api.cloudflare.com/client/v4/accounts/" + account + "/ai"
	}
	return ""
}

// Gateway runs Workers' AI requests.
type Gateway struct {
	Store  *store.Store
	Cipher *secrets.Cipher
	HTTP   *http.Client // nil: no timeout of its own (requests have one)
	Log    *slog.Logger
	Now    func() time.Time

	mu    sync.Mutex
	stats map[string]*ModelStats // by app + "\x00" + model
	calls []Call                 // newest last, at most keepCalls
}

const keepCalls = 50

// Request is what a binding sends: env.AI.run(model, inputs, options).
type Request struct {
	Model   string         `json:"model"`
	Inputs  map[string]any `json:"inputs"`
	Options map[string]any `json:"options,omitempty"`
}

// Error is an answer to a Worker that failed: Workers AI's code and message.
type Error struct {
	Status  int    `json:"-"`
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Message }

func fail(status, code int, format string, args ...any) *Error {
	return &Error{Status: status, Code: code, Message: fmt.Sprintf(format, args...)}
}

// target is where a model name goes.
type target struct {
	Provider store.AIProvider
	Key      string
	Model    string // the provider's name for it
	Task     string // set by the model's settings; empty: from the inputs
}

func (g *Gateway) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

func (g *Gateway) client() *http.Client {
	if g.HTTP != nil {
		return g.HTTP
	}
	return &http.Client{}
}

// resolve finds the provider and model for a Worker's model name: a model
// set on the AI page, then "<provider>/<model>", then the default provider.
func (g *Gateway) resolve(name string) (target, error) {
	var t target
	var err error
	g.Store.View(func(st store.State) {
		set := st.AI
		if set == nil || len(set.Providers) == 0 {
			err = fail(http.StatusServiceUnavailable, 5016, "Homeflare's AI gateway has no model providers: add one on the AI page")
			return
		}
		pick := func(provider, model, task string) {
			p := set.FindAIProvider(provider)
			if p == nil {
				err = fail(http.StatusServiceUnavailable, 5016, "the model %q is set to the provider %q, which doesn't exist", name, provider)
				return
			}
			t = target{Provider: *p, Model: model, Task: task}
		}
		for _, m := range set.Models {
			if m.Name == name {
				pick(m.Provider, m.Model, m.Task)
				return
			}
		}
		if id, model, ok := strings.Cut(name, "/"); ok && model != "" && set.FindAIProvider(id) != nil {
			pick(id, model, "")
			return
		}
		if set.Default != "" {
			model := name
			if set.DefaultModel != "" {
				model = set.DefaultModel
			}
			pick(set.Default, model, "")
			return
		}
		err = fail(http.StatusBadRequest, 5007, "no provider for the model %q: set it on the AI page, name it \"<provider>/<model>\", or set a default provider", name)
	})
	if err != nil {
		return t, err
	}
	if t.Provider.Key != nil {
		k, oerr := g.Cipher.Open(store.AIKeySealApp, t.Provider.ID, t.Provider.Key.Ciphertext)
		if oerr != nil {
			return t, fail(http.StatusInternalServerError, 5016, "the key of the provider %s can't be read: %v", t.Provider.ID, oerr)
		}
		t.Key = k
	}
	t.Provider.BaseURL = baseURL(t.Provider)
	return t, nil
}

// task is what a request asks for: the model's task if set, else guessed
// from its inputs as Workers AI's model schemas name them.
func task(t target, in map[string]any) string {
	if t.Task != "" {
		return t.Task
	}
	switch {
	case in["audio"] != nil:
		return TaskSpeech
	case in["text"] != nil && in["messages"] == nil && in["prompt"] == nil:
		return TaskEmbeddings
	}
	low := strings.ToLower(t.Model)
	for _, s := range []string{"stable-diffusion", "flux", "dall-e", "gpt-image", "dreamshaper", "imagen", "lucid-origin", "phoenix"} {
		if strings.Contains(low, s) {
			return TaskImage
		}
	}
	return TaskText
}

// result is a finished run, for the counters.
type result struct {
	In, Out int // tokens
}

// Run answers one request from a Worker: JSON (a result), an event stream
// (stream: true) or bytes (an image).
func (g *Gateway) Run(w http.ResponseWriter, r *http.Request, app string, req Request) {
	start := g.now()
	call := Call{At: start, App: app, Model: req.Model}
	res, err := g.run(w, r.Context(), req, &call)
	call.MS = g.now().Sub(start).Milliseconds()
	call.In, call.Out = res.In, res.Out
	var e *Error
	if err != nil {
		if !errors.As(err, &e) {
			e = fail(http.StatusBadGateway, 3001, "%v", err)
		}
		call.Error = e.Message
		if !call.wrote {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(e.Status)
			_ = json.NewEncoder(w).Encode(e)
		}
	}
	g.record(call)
}

func (g *Gateway) run(w http.ResponseWriter, ctx context.Context, req Request, call *Call) (result, error) {
	if req.Model == "" {
		return result{}, fail(http.StatusBadRequest, 5006, "the model must be a name")
	}
	if req.Inputs == nil {
		req.Inputs = map[string]any{}
	}
	t, err := g.resolve(req.Model)
	if err != nil {
		return result{}, err
	}
	call.Provider, call.Upstream = t.Provider.ID, t.Model
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	out := &writer{w: w, call: call}
	if t.Provider.Kind == KindCloudflare {
		call.Task = t.Task
		return g.cloudflare(ctx, t, req.Inputs, out)
	}
	call.Task = task(t, req.Inputs)
	switch call.Task {
	case TaskText:
		if t.Provider.Kind == KindAnthropic {
			return g.anthropicChat(ctx, t, req.Inputs, out)
		}
		return g.openaiChat(ctx, t, req.Inputs, out)
	case TaskEmbeddings:
		if t.Provider.Kind == KindAnthropic {
			return result{}, fail(http.StatusBadRequest, 5006, "Anthropic has no embedding models; set %q to another provider", req.Model)
		}
		return g.openaiEmbeddings(ctx, t, req.Inputs, out)
	case TaskImage:
		if t.Provider.Kind == KindAnthropic {
			return result{}, fail(http.StatusBadRequest, 5006, "Anthropic has no image models; set %q to another provider", req.Model)
		}
		return g.openaiImage(ctx, t, req.Inputs, out)
	case TaskSpeech:
		if t.Provider.Kind == KindAnthropic {
			return result{}, fail(http.StatusBadRequest, 5006, "Anthropic has no speech models; set %q to another provider", req.Model)
		}
		return g.openaiSpeech(ctx, t, req.Inputs, out)
	}
	return result{}, fail(http.StatusBadRequest, 5006, "the model %q has the task %q, which the gateway doesn't run", req.Model, call.Task)
}

// writer is the answer to the Worker; once anything is written, errors can
// no longer change its status.
type writer struct {
	w    http.ResponseWriter
	call *Call
}

func (o *writer) json(v any) error {
	o.call.wrote = true
	o.w.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(o.w).Encode(v)
}

func (o *writer) bytes(contentType string, b []byte) error {
	o.call.wrote = true
	o.w.Header().Set("Content-Type", contentType)
	_, err := o.w.Write(b)
	return err
}

// event writes one server-sent event (Workers AI's stream: data: {json}).
func (o *writer) event(v any) error {
	if !o.call.wrote {
		o.call.wrote = true
		o.w.Header().Set("Content-Type", "text/event-stream")
		o.w.Header().Set("Cache-Control", "no-store")
	}
	var data []byte
	if s, ok := v.(string); ok {
		data = []byte(s)
	} else {
		var err error
		if data, err = json.Marshal(v); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(o.w, "data: %s\n\n", data); err != nil {
		return err
	}
	if f, ok := o.w.(http.Flusher); ok {
		f.Flush()
	}
	return nil
}

// post sends JSON to the provider and returns its answer, or its error as
// one for the Worker.
func (g *Gateway) post(ctx context.Context, t target, path string, body any, headers map[string]string) (*http.Response, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return g.send(ctx, t, "POST", path, strings.NewReader(string(b)), "application/json", headers)
}

func (g *Gateway) send(ctx context.Context, t target, method, path string, body io.Reader, contentType string, headers map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, t.Provider.BaseURL+path, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	authorize(req, t)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := g.client().Do(req)
	if err != nil {
		return nil, fail(http.StatusBadGateway, 3001, "the provider %s can't be reached: %v", t.Provider.ID, err)
	}
	if res.StatusCode/100 != 2 {
		defer res.Body.Close()
		return nil, upstreamError(t, res)
	}
	return res, nil
}

func authorize(req *http.Request, t target) {
	if t.Key == "" {
		return
	}
	if t.Provider.Kind == KindAnthropic {
		req.Header.Set("x-api-key", t.Key)
		req.Header.Set("anthropic-version", "2023-06-01")
		return
	}
	req.Header.Set("Authorization", "Bearer "+t.Key)
}

// upstreamError is a provider's error answer as one for the Worker, with
// the provider's own message.
func upstreamError(t target, res *http.Response) *Error {
	b, _ := io.ReadAll(io.LimitReader(res.Body, 8<<10))
	msg := strings.TrimSpace(string(b))
	var e struct {
		Error  any `json:"error"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
		Message string `json:"message"`
	}
	if json.Unmarshal(b, &e) == nil {
		switch v := e.Error.(type) {
		case string:
			msg = v
		case map[string]any:
			if m, ok := v["message"].(string); ok {
				msg = m
			}
		}
		if len(e.Errors) > 0 && e.Errors[0].Message != "" {
			msg = e.Errors[0].Message
		} else if e.Message != "" && e.Error == nil {
			msg = e.Message
		}
	}
	if msg == "" {
		msg = res.Status
	}
	status, code := http.StatusBadGateway, 3001
	switch res.StatusCode {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		status, code = http.StatusBadRequest, 5006
	case http.StatusNotFound:
		status, code = http.StatusBadRequest, 5007
	case http.StatusTooManyRequests:
		status, code = http.StatusTooManyRequests, 3040
	case http.StatusUnauthorized, http.StatusForbidden:
		msg = "the provider refused its key (" + msg + ")"
	}
	return fail(status, code, "%s (%s): %s", t.Provider.ID, t.Model, msg)
}

// Runtime serves pool Workers' bindings: POST /runtime/ai/{app}/run and GET
// /runtime/ai/{app}/models, with the app's token, for a Worker that binds ai.
func (g *Gateway) Runtime(token func(app string) string) http.Handler {
	mux := http.NewServeMux()
	check := func(w http.ResponseWriter, r *http.Request) (string, bool) {
		app := r.PathValue("app")
		got := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if subtle.ConstantTimeCompare([]byte(got), []byte(token(app))) != 1 {
			http.Error(w, "bad token for "+app, http.StatusUnauthorized)
			return "", false
		}
		bound := false
		g.Store.View(func(st store.State) {
			if a := st.FindApp(app); a != nil {
				for _, b := range a.Bindings {
					bound = bound || b["type"] == "ai"
				}
			}
		})
		if !bound {
			http.Error(w, app+" doesn't bind ai", http.StatusForbidden)
			return "", false
		}
		return app, true
	}
	mux.HandleFunc("POST /runtime/ai/{app}/run", func(w http.ResponseWriter, r *http.Request) {
		app, ok := check(w, r)
		if !ok {
			return
		}
		var req Request
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<20)).Decode(&req); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(fail(http.StatusBadRequest, 5006, "the request isn't JSON: %v", err))
			return
		}
		g.Run(w, r, app, req)
	})
	mux.HandleFunc("GET /runtime/ai/{app}/models", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := check(w, r); !ok {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(g.Models())
	})
	return mux
}

// ModelInfo is a model Workers can name, for env.AI.models().
type ModelInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Task        struct {
		Name string `json:"name"`
	} `json:"task"`
	Provider string `json:"provider"`
}

// Models are the model names set on the AI page.
func (g *Gateway) Models() []ModelInfo {
	out := []ModelInfo{}
	g.Store.View(func(st store.State) {
		if st.AI == nil {
			return
		}
		for _, m := range st.AI.Models {
			i := ModelInfo{Name: m.Name, Provider: m.Provider, Description: m.Provider + "/" + m.Model}
			i.Task.Name = m.Task
			if i.Task.Name == "" {
				i.Task.Name = TaskText
			}
			out = append(out, i)
		}
	})
	return out
}
