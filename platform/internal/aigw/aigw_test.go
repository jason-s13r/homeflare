package aigw

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jason-s13r/homeflare/platform/internal/secrets"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

func gateway(t *testing.T, set store.AISettings, keys map[string]string) *Gateway {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := secrets.New(secrets.GenerateKey())
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range set.Providers {
		if k := keys[p.ID]; k != "" {
			set.Providers[i].Key = &store.Secret{Ciphertext: c.Seal(store.AIKeySealApp, p.ID, k)}
		}
	}
	if err := st.Update(func(s *store.State) error { s.AI = &set; return nil }); err != nil {
		t.Fatal(err)
	}
	return &Gateway{Store: st, Cipher: c}
}

func run(t *testing.T, g *Gateway, model string, inputs map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	g.Run(rec, httptest.NewRequest("POST", "/run", nil), "app", Request{Model: model, Inputs: inputs})
	return rec
}

func TestResolveOrder(t *testing.T) {
	g := gateway(t, store.AISettings{
		Providers: []store.AIProvider{{ID: "ollama", Kind: KindOllama}, {ID: "openai", Kind: KindOpenAI}},
		Models:    []store.AIModel{{Name: "@cf/meta/llama-3.1-8b-instruct", Provider: "ollama", Model: "llama3.1:8b"}},
		Default:   "openai", DefaultModel: "gpt-5-mini",
	}, nil)
	for name, want := range map[string]string{
		"@cf/meta/llama-3.1-8b-instruct": "ollama llama3.1:8b",
		"ollama/qwen3:4b":                "ollama qwen3:4b",
		"@cf/other/model":                "openai gpt-5-mini",
		"unknown/model":                  "openai gpt-5-mini",
	} {
		tg, err := g.resolve(name)
		if err != nil {
			t.Fatal(name, err)
		}
		if got := tg.Provider.ID + " " + tg.Model; got != want {
			t.Errorf("%s: got %s, want %s", name, got, want)
		}
	}
}

func TestNoProvider(t *testing.T) {
	g := gateway(t, store.AISettings{Providers: []store.AIProvider{{ID: "a", Kind: KindOpenAI}}}, nil)
	rec := run(t, g, "@cf/x", map[string]any{"prompt": "hi"})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "no provider") {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
}

func TestOpenAIChat(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer sk-1" {
			t.Errorf("request %s %s", r.URL.Path, r.Header.Get("Authorization"))
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":null,"tool_calls":[{"id":"c1","function":{"name":"weather","arguments":"{\"city\":\"Wellington\"}"}}]}}],"usage":{"prompt_tokens":7,"completion_tokens":3}}`)
	}))
	defer srv.Close()
	g := gateway(t, store.AISettings{Providers: []store.AIProvider{{ID: "oa", Kind: KindOpenAI, BaseURL: srv.URL + "/v1"}}}, map[string]string{"oa": "sk-1"})
	rec := run(t, g, "oa/gpt-x", map[string]any{
		"prompt": "weather?", "max_tokens": 50.0,
		"tools": []any{map[string]any{"name": "weather", "parameters": map[string]any{"type": "object"}}},
	})
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body)
	}
	if got["model"] != "gpt-x" || got["max_tokens"] != 50.0 {
		t.Errorf("sent %v", got)
	}
	if tool := got["tools"].([]any)[0].(map[string]any); tool["type"] != "function" {
		t.Errorf("tools sent as %v", tool)
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	call := out["tool_calls"].([]any)[0].(map[string]any)
	if call["name"] != "weather" || call["arguments"].(map[string]any)["city"] != "Wellington" {
		t.Errorf("tool call %v", call)
	}
	if out["usage"].(map[string]any)["total_tokens"] != 10.0 {
		t.Errorf("usage %v", out["usage"])
	}
	if s := g.Stats(); s.Models[0].In != 7 || s.Models[0].Requests != 1 {
		t.Errorf("stats %+v", s.Models)
	}
}

func TestOpenAIStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, c := range []string{
			`{"choices":[{"delta":{"content":"Kia "}}]}`,
			`{"choices":[{"delta":{"content":"ora"}}]}`,
			`{"choices":[],"usage":{"prompt_tokens":2,"completion_tokens":2}}`,
		} {
			_, _ = io.WriteString(w, "data: "+c+"\n\n")
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	g := gateway(t, store.AISettings{Providers: []store.AIProvider{{ID: "o", Kind: KindOllama, BaseURL: srv.URL}}, Default: "o"}, nil)
	rec := run(t, g, "@cf/meta/llama", map[string]any{"messages": []any{map[string]any{"role": "user", "content": "hi"}}, "stream": true})
	want := "data: {\"response\":\"Kia \"}\n\ndata: {\"response\":\"ora\"}\n\n" +
		"data: {\"response\":\"\",\"usage\":{\"completion_tokens\":2,\"prompt_tokens\":2,\"total_tokens\":4}}\n\ndata: [DONE]\n\n"
	if rec.Body.String() != want || rec.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("got %q", rec.Body.String())
	}
}

func TestOpenAIEmbeddings(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"embedding":[0.1,0.2]},{"embedding":[0.3,0.4]}]}`)
	}))
	defer srv.Close()
	g := gateway(t, store.AISettings{Providers: []store.AIProvider{{ID: "o", Kind: KindOpenAI, BaseURL: srv.URL}}, Default: "o"}, nil)
	rec := run(t, g, "@cf/baai/bge-small-en-v1.5", map[string]any{"text": []any{"a", "b"}})
	if !strings.Contains(rec.Body.String(), `"shape":[2,2]`) {
		t.Fatal(rec.Body.String())
	}
}

func TestAnthropicChat(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "ak" {
			t.Errorf("request %s", r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, `{"content":[{"type":"text","text":"Hello"}],"usage":{"input_tokens":5,"output_tokens":1}}`)
	}))
	defer srv.Close()
	g := gateway(t, store.AISettings{Providers: []store.AIProvider{{ID: "claude", Kind: KindAnthropic, BaseURL: srv.URL + "/v1"}}}, map[string]string{"claude": "ak"})
	rec := run(t, g, "claude/claude-x", map[string]any{"messages": []any{
		map[string]any{"role": "system", "content": "Be brief."},
		map[string]any{"role": "user", "content": "hi"},
		map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": "t1", "type": "function", "function": map[string]any{"name": "f", "arguments": `{"a":1}`}}}},
		map[string]any{"role": "tool", "tool_call_id": "t1", "content": "42"},
	}})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"response":"Hello"`) {
		t.Fatal(rec.Code, rec.Body)
	}
	if got["system"] != "Be brief." {
		t.Errorf("system %v", got["system"])
	}
	msgs := got["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("messages %v", msgs)
	}
	use := msgs[1].(map[string]any)["content"].([]any)[0].(map[string]any)
	res := msgs[2].(map[string]any)["content"].([]any)[0].(map[string]any)
	if use["type"] != "tool_use" || use["input"].(map[string]any)["a"] != 1.0 || res["type"] != "tool_result" || res["tool_use_id"] != "t1" {
		t.Errorf("tool blocks %v %v", use, res)
	}
}

func TestUpstreamError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		_, _ = io.WriteString(w, `{"error":{"message":"model 'nope' not found"}}`)
	}))
	defer srv.Close()
	g := gateway(t, store.AISettings{Providers: []store.AIProvider{{ID: "o", Kind: KindOllama, BaseURL: srv.URL}}}, nil)
	rec := run(t, g, "o/nope", map[string]any{"prompt": "x"})
	var e Error
	_ = json.Unmarshal(rec.Body.Bytes(), &e)
	if rec.Code != 400 || e.Code != 5007 || !strings.Contains(e.Message, "model 'nope' not found") {
		t.Fatalf("got %d %+v", rec.Code, e)
	}
}

func TestOllamaBaseURL(t *testing.T) {
	for in, want := range map[string]string{
		"":                     "http://host.containers.internal:11434/v1",
		"http://lan:11434":     "http://lan:11434/v1",
		"http://lan:11434/":    "http://lan:11434/v1",
		"http://lan:11434/v1/": "http://lan:11434/v1",
	} {
		if got := baseURL(store.AIProvider{Kind: KindOllama, BaseURL: in}); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
