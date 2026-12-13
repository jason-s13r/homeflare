// Package mcp is Homeflare's MCP server: tools over the platform's own API
// (/homeflare/v1 and the Cloudflare-compatible /client/v4), for MCP clients
// such as Claude. Clients sign in with OAuth (see oauth.go) or send an API
// token; either way the API's permissions apply to every call.
//
// It answers at mcp.<domain> on the LAN and, optionally, on a public
// hostname through the Cloudflare Tunnel (only /mcp, /oauth/* and
// /.well-known/oauth-* are passed on there).
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// Server is the MCP endpoint and its OAuth authorization server.
type Server struct {
	Store *store.Store
	// API is the platform's handler; tool calls go through it with the
	// caller's token.
	API     http.Handler
	Log     *slog.Logger
	Now     func() time.Time
	Version string

	// FetchClient fetches a client's metadata document (tests); nil fetches
	// it from the internet.
	FetchClient func(ctx context.Context, url string) ([]byte, error)

	codes codes
	limit limiter
	cimd  cimdCache
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Register adds the MCP and OAuth routes to mux.
func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("/mcp", s.serveMCP)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", s.protectedResource)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/{rest...}", s.protectedResource)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", s.authorizationServer)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server/{rest...}", s.authorizationServer)
	mux.HandleFunc("POST /oauth/register", s.register)
	mux.HandleFunc("GET /oauth/authorize", s.authorize)
	mux.HandleFunc("POST /oauth/authorize", s.authorize)
	mux.HandleFunc("POST /oauth/token", s.token)
}

// Protocol versions this server speaks, newest first.
var protocolVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func (s *Server) serveMCP(w http.ResponseWriter, r *http.Request) {
	// A browser page on another site mustn't reach it (DNS rebinding).
	if o := r.Header.Get("Origin"); o != "" {
		if u, err := url.Parse(o); err != nil || u.Host != r.Host {
			http.Error(w, "cross-origin request rejected", http.StatusForbidden)
			return
		}
	}
	tok := api.BearerToken(r)
	var p auth.Principal
	var err error = auth.ErrInvalidToken
	if tok != "" {
		s.Store.View(func(st store.State) { p, err = auth.Verify(st, tok, s.now()) })
	}
	if err != nil {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource"`, origin(r)))
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_token", "error_description": "sign in with OAuth, or send an API token"})
		return
	}
	switch r.Method {
	case http.MethodPost:
	case http.MethodDelete:
		w.WriteHeader(http.StatusNoContent) // no sessions to end
		return
	default:
		w.Header().Set("Allow", "POST, DELETE")
		http.Error(w, "this server only answers POSTs (no server-sent stream)", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
	if err != nil {
		http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
		return
	}
	body = bytes.TrimSpace(body)
	var reqs []rpcRequest
	batch := len(body) > 0 && body[0] == '['
	if batch {
		err = json.Unmarshal(body, &reqs)
	} else {
		var one rpcRequest
		err = json.Unmarshal(body, &one)
		reqs = []rpcRequest{one}
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{-32700, "parse error"}})
		return
	}
	var out []rpcResponse
	for _, q := range reqs {
		res, rerr := s.handle(r, tok, p, q)
		if len(q.ID) == 0 {
			continue // a notification
		}
		resp := rpcResponse{JSONRPC: "2.0", ID: q.ID, Result: res, Error: rerr}
		out = append(out, resp)
	}
	switch {
	case len(out) == 0:
		w.WriteHeader(http.StatusAccepted)
	case batch:
		writeJSON(w, 200, out)
	default:
		writeJSON(w, 200, out[0])
	}
}

func (s *Server) handle(r *http.Request, tok string, p auth.Principal, q rpcRequest) (any, *rpcError) {
	switch q.Method {
	case "initialize":
		var in struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(q.Params, &in)
		v := protocolVersions[0]
		for _, x := range protocolVersions {
			if x == in.ProtocolVersion {
				v = x
			}
		}
		return map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "homeflare", "title": "Homeflare", "version": s.Version},
			"instructions":    s.instructions(),
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		var in struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(q.Params, &in); err != nil {
			return nil, &rpcError{-32602, "invalid params"}
		}
		return s.call(r.Context(), r.Host, tok, in.Name, in.Arguments), nil
	}
	if strings.HasPrefix(q.Method, "notifications/") {
		return nil, nil
	}
	return nil, &rpcError{-32601, "method not found: " + q.Method}
}

func (s *Server) instructions() string {
	var acct string
	s.Store.View(func(st store.State) { acct = st.Account.ID })
	return "Homeflare runs Cloudflare Workers on a home server. These tools call its API with your sign-in's permissions. " +
		"Read with homeflare_get; change things with homeflare_request. Call homeflare_api_reference for the endpoints. " +
		"The account ID for /client/v4/accounts/{account_id} paths is " + acct + "."
}

var tools = []map[string]any{
	{
		"name":  "homeflare_get",
		"title": "Read from Homeflare's API",
		"description": "GET a path of Homeflare's API and return the JSON. Paths start with /homeflare/v1/ (Homeflare's own API: Workers, logs, metrics, pools, " +
			"domains, DNS, services, storage, builds) or /client/v4/ (Cloudflare-compatible: workers scripts, D1, R2, KV, Queues). " +
			"Common: /homeflare/v1/overview, /homeflare/v1/apps, /homeflare/v1/apps/{app}, /homeflare/v1/apps/{app}/logs?limit=50&outcome=exception, " +
			"/homeflare/v1/apps/{app}/metrics?range=24h, /homeflare/v1/apps/{app}/issues, /homeflare/v1/status. See homeflare_api_reference for the rest.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":  map[string]any{"type": "string", "description": "The path, with a query string if needed: /homeflare/v1/apps"},
				"query": map[string]any{"type": "object", "description": "Query parameters, added to the path's", "additionalProperties": map[string]any{"type": "string"}},
			},
			"required": []string{"path"},
		},
		"annotations": map[string]any{"readOnlyHint": true, "openWorldHint": false},
	},
	{
		"name":  "homeflare_request",
		"title": "Change something through Homeflare's API",
		"description": "Send a POST, PUT, PATCH or DELETE to Homeflare's API, with an optional JSON body, and return the response. " +
			"For example POST /homeflare/v1/apps/{app}/builds to build a Worker from git, POST /homeflare/v1/apps/{app}/deployments/{id}/rollback, " +
			"PUT /homeflare/v1/apps/{app}/vars/{name}, POST /client/v4/accounts/{account_id}/d1/database/{id}/query with {\"sql\": \"...\"}. " +
			"See homeflare_api_reference for the endpoints. Deleting can't be undone.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"method": map[string]any{"type": "string", "enum": []string{"POST", "PUT", "PATCH", "DELETE"}},
				"path":   map[string]any{"type": "string", "description": "The path, with a query string if needed"},
				"body":   map[string]any{"description": "A JSON body (object, array or value)"},
			},
			"required": []string{"method", "path"},
		},
		"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": true, "openWorldHint": false},
	},
	{
		"name":        "homeflare_api_reference",
		"title":       "List Homeflare's API endpoints",
		"description": "List the endpoints of Homeflare's API, by area, with their methods.",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		"annotations": map[string]any{"readOnlyHint": true, "openWorldHint": false},
	},
}

// maxResult caps a tool's text, so one call can't flood the context.
const maxResult = 200 << 10

func textResult(text string, isErr bool) map[string]any {
	return map[string]any{"content": []map[string]any{{"type": "text", "text": text}}, "isError": isErr}
}

func (s *Server) call(ctx context.Context, host, tok, name string, args map[string]any) map[string]any {
	str := func(k string) string { v, _ := args[k].(string); return v }
	switch name {
	case "homeflare_api_reference":
		return textResult(reference, false)
	case "homeflare_get":
		path := str("path")
		if q, ok := args["query"].(map[string]any); ok && len(q) > 0 {
			v := url.Values{}
			for k, x := range q {
				v.Set(k, fmt.Sprint(x))
			}
			sep := "?"
			if strings.Contains(path, "?") {
				sep = "&"
			}
			path += sep + v.Encode()
		}
		return s.do(ctx, host, tok, http.MethodGet, path, nil)
	case "homeflare_request":
		m := strings.ToUpper(str("method"))
		if m != "POST" && m != "PUT" && m != "PATCH" && m != "DELETE" {
			return textResult("method must be POST, PUT, PATCH or DELETE (use homeflare_get to read)", true)
		}
		var body []byte
		if b, ok := args["body"]; ok && b != nil {
			if s, ok := b.(string); ok && json.Valid([]byte(s)) {
				body = []byte(s) // a body sent as JSON text
			} else {
				body, _ = json.Marshal(b)
			}
		}
		return s.do(ctx, host, tok, m, str("path"), body)
	}
	return textResult("unknown tool "+name, true)
}

// do runs one API request with the caller's token.
func (s *Server) do(ctx context.Context, host, tok, method, path string, body []byte) map[string]any {
	u, err := url.Parse(path)
	if err != nil || u.Host != "" || u.Scheme != "" {
		return textResult("path must be a path, such as /homeflare/v1/apps", true)
	}
	clean := u.EscapedPath()
	if !strings.HasPrefix(clean, "/homeflare/v1/") && !strings.HasPrefix(clean, "/client/v4/") && clean != "/client/v4" {
		return textResult("path must start with /homeflare/v1/ or /client/v4/", true)
	}
	if strings.HasSuffix(clean, "/live") || strings.Contains(clean, "/tails") {
		return textResult("live streams aren't available here: read recent logs with .../logs instead", true)
	}
	if strings.HasSuffix(clean, "/login") || strings.HasSuffix(clean, "/logout") || strings.HasSuffix(clean, "/setup") {
		return textResult("sign-in endpoints aren't available here", true)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req := httptest.NewRequest(method, u.String(), bytes.NewReader(body)).WithContext(ctx)
	req.Host = host
	req.Header.Set("Authorization", "Bearer "+tok)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	s.API.ServeHTTP(rec, req)
	res := rec.Result()
	b := rec.Body.Bytes()
	ct := res.Header.Get("Content-Type")
	isErr := res.StatusCode >= 400
	var text string
	switch {
	case strings.HasPrefix(ct, "application/json") || strings.HasPrefix(ct, "text/") || json.Valid(b):
		text = string(b)
	default:
		text = fmt.Sprintf("(%d bytes of %s)", len(b), ct)
	}
	if len(text) > maxResult {
		text = text[:maxResult] + fmt.Sprintf("\n… cut at %d KB of %d KB: ask for less (limit, per_page or a narrower query).", maxResult>>10, len(b)>>10)
	}
	if isErr || res.StatusCode >= 300 {
		text = fmt.Sprintf("HTTP %d\n%s", res.StatusCode, text)
	}
	if s.Log != nil {
		s.Log.Info("mcp call", "method", method, "path", clean, "status", res.StatusCode)
	}
	return textResult(text, isErr)
}
