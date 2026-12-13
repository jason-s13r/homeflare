// Package api holds what the HTTP route packages share: Cloudflare's response
// envelope, bearer-token authentication and permission checks.
package api

import (
	"context"
	"encoding/json"
	"github.com/jason-s13r/homeflare/platform/internal/aigw"
	"github.com/jason-s13r/homeflare/platform/internal/appmetrics"
	"github.com/jason-s13r/homeflare/platform/internal/builds"
	"github.com/jason-s13r/homeflare/platform/internal/diskusage"
	"github.com/jason-s13r/homeflare/platform/internal/email"
	"github.com/jason-s13r/homeflare/platform/internal/localdns"
	"github.com/jason-s13r/homeflare/platform/internal/providers/podman"
	"github.com/jason-s13r/homeflare/platform/internal/registry"
	"github.com/jason-s13r/homeflare/platform/internal/resources"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/config"
	"github.com/jason-s13r/homeflare/platform/internal/deploy"
	"github.com/jason-s13r/homeflare/platform/internal/edge"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
	"github.com/jason-s13r/homeflare/platform/internal/store"
	"github.com/jason-s13r/homeflare/platform/internal/telemetry"
	"github.com/jason-s13r/homeflare/platform/internal/usage"
	"github.com/jason-s13r/homeflare/platform/internal/workers"
)

// Pools reaches the resources of workerd pools.
type Pools interface {
	EnsurePool(ctx context.Context, pool string) error
	Query(ctx context.Context, pool, database, sql string) ([]map[string]any, error)
	// KV and Storage take the pool where a runtime takes the app.
	KV() runtime.KV
	Storage() runtime.Storage
	FlushMeters(ctx context.Context, pool string)
	// Door imports or exports one Durable Object of a pool app (op
	// "import" or "export"; the object by name, or else by id), answering
	// the status and JSON body of the app's door.
	Door(ctx context.Context, pool, app, class, op, name, id string, body io.Reader, extra map[string]string) (int, []byte, error)
}

// Converter turns a celld Worker into a workerd pool of its own, with its
// data (convert.Service); the job's view is JSON.
type Converter interface {
	StartJSON(app string) (any, error)
	GetJSON(app string) (any, bool)
}

// Deps are the platform services route handlers use.
type Deps struct {
	Config  config.Config
	Store   *store.Store
	Runtime runtime.Runtime
	Deploy  *deploy.Service
	Convert Converter
	Edge    *edge.Service
	Workers *workers.Builder // script uploads (wrangler deploy)
	Pools   Pools            // workerd pools; nil when they can't run
	// CelldDoor reaches celld apps' Durable Objects (package door); nil
	// when it can't.
	CelldDoor interface {
		Door(ctx context.Context, app, class, op, name, id string, body io.Reader, extra map[string]string) (int, []byte, error)
	}
	Usage     *usage.Store       // usage per day, for reports against Cloudflare's tiers
	Telemetry *telemetry.Service // logs and tail; nil when off
	Builds    *builds.Service    // git builds; nil when off
	Podman    *podman.Client     // the user's Podman socket; nil when not mounted
	Email     *email.Relay       // send_email relay; nil unless HOMEFLARE_EMAIL=cloudflare
	Registry  *registry.Service  // container image registry; nil unless HOMEFLARE_CONTAINERS=on
	Resources *resources.Sampler // CPU, memory and IO of containers, units and the machine; nil when off
	// AppMetrics scrapes the Prometheus endpoints processes are given.
	AppMetrics *appmetrics.Scraper
	// DiskUsage measures disks, images, volumes and buckets every 10 minutes.
	DiskUsage *diskusage.Collector
	LocalDNS  *localdns.Service // Homeflare's resolver (CoreDNS) for the LAN and tailnet; nil when off
	AI        *aigw.Gateway     // the AI gateway for Workers' ai bindings
	Log       *slog.Logger
	Now       func() time.Time
}

// Cloudflare error codes used by Homeflare.
const (
	CodeAuthError       = 10000 // Authentication error
	CodeInvalidToken    = 1000  // Invalid API Token (tokens/verify)
	CodeInvalidRequest  = 1001
	CodeNotFound        = 7003
	CodeScriptNotFound  = 10007
	CodeConflict        = 1002
	CodeInternal        = 10013
	CodeUnsupported     = 10021
	CodeMethodForbidden = 10405
)

type Message struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type ResultInfo struct {
	Page       int `json:"page"`
	PerPage    int `json:"per_page"`
	Count      int `json:"count"`
	TotalCount int `json:"total_count"`
	TotalPages int `json:"total_pages"`
}

type envelope struct {
	Success    bool        `json:"success"`
	Errors     []Message   `json:"errors"`
	Messages   []Message   `json:"messages"`
	Result     any         `json:"result"`
	ResultInfo *ResultInfo `json:"result_info,omitempty"`
}

// OK writes a successful Cloudflare envelope.
func OK(w http.ResponseWriter, status int, result any, messages ...Message) {
	write(w, status, envelope{Success: true, Errors: []Message{}, Messages: orEmpty(messages), Result: result})
}

// List writes a successful envelope with single-page result_info.
func List[T any](w http.ResponseWriter, items []T) {
	if items == nil {
		items = []T{}
	}
	n := len(items)
	write(w, http.StatusOK, envelope{
		Success: true, Errors: []Message{}, Messages: []Message{}, Result: items,
		ResultInfo: &ResultInfo{Page: 1, PerPage: max(n, 20), Count: n, TotalCount: n, TotalPages: 1},
	})
}

// OKWithInfo writes a successful envelope with a custom result_info (R2's
// object listing has a cursor and delimited prefixes).
func OKWithInfo(w http.ResponseWriter, result any, info map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"success": true, "errors": []Message{}, "messages": []Message{}, "result": result, "result_info": info,
	})
}

// Fail writes a Cloudflare error envelope.
func Fail(w http.ResponseWriter, status, code int, message string) {
	write(w, status, envelope{Success: false, Errors: []Message{{Code: code, Message: message}}, Messages: []Message{}, Result: nil})
}

func write(w http.ResponseWriter, status int, body envelope) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func orEmpty(m []Message) []Message {
	if m == nil {
		return []Message{}
	}
	return m
}

// Handler is an authenticated route handler.
type Handler func(w http.ResponseWriter, r *http.Request, p auth.Principal)

// BearerToken extracts the token from "Authorization: Bearer <token>".
func BearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// SessionCookie holds a Dashboard login.
const SessionCookie = "hf_session"

// Authenticate accepts an API token (Authorization: Bearer) or a Dashboard
// session cookie. It writes the error response and returns false on failure.
func (d *Deps) Authenticate(w http.ResponseWriter, r *http.Request) (auth.Principal, bool) {
	if r.Header.Get("X-Auth-Key") != "" {
		Fail(w, http.StatusBadRequest, CodeAuthError, "Global API Key authentication isn't supported; use an API token")
		return auth.Principal{}, false
	}
	var p auth.Principal
	var err error
	if tok := BearerToken(r); tok != "" {
		d.Store.View(func(st store.State) { p, err = auth.Verify(st, tok, d.Now()) })
		if err == nil {
			d.touch(p.Token)
			return p, true
		}
	} else if c, cerr := r.Cookie(SessionCookie); cerr == nil {
		if !sameOrigin(r) {
			Fail(w, http.StatusForbidden, CodeAuthError, "Cross-origin request rejected")
			return auth.Principal{}, false
		}
		d.Store.View(func(st store.State) { p, err = auth.VerifySession(st, c.Value, d.Now()) })
		if err == nil {
			return p, true
		}
	}
	Fail(w, http.StatusForbidden, CodeAuthError, "Authentication error")
	return auth.Principal{}, false
}

// sameOrigin guards cookie-authenticated requests against CSRF: anything other
// than GET/HEAD must come from the same origin (Origin header or Sec-Fetch-Site).
func sameOrigin(r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
		return site == "same-origin"
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	host := origin
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	return host == r.Host
}

// Require wraps h with authentication and a permission check, on the
// account the request acts on (RequestAccount): a token limited to some
// pools and Workers reaches only those.
func (d *Deps) Require(perm auth.Permission, h Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := d.Authenticate(w, r)
		if !ok {
			return
		}
		t, main := d.RequestTarget(r)
		if !p.CanOn(perm, t, main) {
			msg := "Authentication error: token lacks permission " + string(perm)
			if p.Can(perm) {
				if t.Account == "" {
					msg += " for every pool and Worker (it's limited to some, and this request isn't about one)"
				} else {
					msg += " on this pool or Worker"
				}
			}
			Fail(w, http.StatusForbidden, CodeAuthError, msg)
			return
		}
		h(w, r, p)
	}
}

// RequireRW is Require with read for GET and HEAD, write for the rest.
func (d *Deps) RequireRW(read, write auth.Permission, h Handler) http.HandlerFunc {
	rh, wh := d.Require(read, h), d.Require(write, h)
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			rh(w, r)
			return
		}
		wh(w, r)
	}
}

// RequireAny is Require for a listing the handler filters to the accounts
// the token reaches (Principal.Accounts): perm on any account is enough.
func (d *Deps) RequireAny(perm auth.Permission, h Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := d.Authenticate(w, r)
		if !ok {
			return
		}
		if !p.Can(perm) {
			Fail(w, http.StatusForbidden, CodeAuthError, "Authentication error: token lacks permission "+string(perm))
			return
		}
		h(w, r, p)
	}
}

// RequestTarget is what a request acts on: the account its path names
// (account_id, or the pool or Worker), as a pool's ID or a Worker's own
// account ID, and the Worker (app or script_name). An account "" (none
// named, or Homeflare's own account) is Homeflare-wide. main is
// Homeflare's own account ID.
func (d *Deps) RequestTarget(r *http.Request) (t auth.Target, main string) {
	d.Store.View(func(st store.State) {
		main = st.Account.ID
		t.Worker = r.PathValue("script_name")
		switch {
		case r.PathValue("account_id") != "":
			t.Account = AccountOf(&st, r.PathValue("account_id"))
		case r.PathValue("app") != "":
			t.Worker = r.PathValue("app")
			t.Account = AppAccount(&st, t.Worker)
		case r.PathValue("pool") != "":
			if pl := st.FindPool(r.PathValue("pool")); pl != nil {
				t.Account = pl.ID
			} else {
				t.Account = "pool:" + r.PathValue("pool")
			}
		}
	})
	return t, main
}

// AccountOf resolves an account_id (a pool's ID or name, a Worker's own
// account ID or name, celld_<Worker>) to the account ID a token's
// resources name; "" for Homeflare's own account.
func AccountOf(st *store.State, id string) string {
	if id == st.Account.ID {
		return ""
	}
	if pl := st.FindPool(id); pl != nil {
		return pl.ID
	}
	if app, ok := strings.CutPrefix(id, "celld_"); ok {
		return store.FleetAccountID(app)
	}
	for _, a := range st.Apps {
		if a.Runtime != store.PoolRuntime && (store.FleetAccountID(a.Name) == id || a.Name == id) {
			return store.FleetAccountID(a.Name)
		}
	}
	return id
}

// ScopeNames names where a token's allow policies apply, as "Pool <name>"
// and "Worker <name>"; nil when they cover everything.
func ScopeNames(st *store.State, pols []store.Policy) []string {
	var out []string
	for _, pol := range pols {
		if pol.Effect == "deny" {
			continue
		}
		sc := auth.PolicyScope(pol, st.Account.ID)
		if sc.All {
			return nil
		}
		for _, id := range sc.Accounts {
			name := "Account " + id
			if pl := st.FindPool(id); pl != nil {
				name = "Pool " + pl.Name
			}
			for _, a := range st.Apps {
				if a.Runtime != store.PoolRuntime && store.FleetAccountID(a.Name) == id {
					name = "Worker " + a.Name
				}
			}
			out = append(out, name)
		}
		for _, w := range sc.Workers {
			out = append(out, "Worker "+w)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// AppAccount is the account of a Worker: its pool's, or its own outside
// pools (also for a name no Worker has yet).
func AppAccount(st *store.State, app string) string {
	if a := st.FindApp(app); a != nil && a.Runtime == store.PoolRuntime {
		if pl := st.FindPool(a.Pool); pl != nil {
			return pl.ID
		}
	}
	return store.FleetAccountID(app)
}

// touch records last use, at most every five minutes per token.
func (d *Deps) touch(t store.Token) {
	now := d.Now()
	if t.LastUsedOn != nil && now.Sub(*t.LastUsedOn) < 5*time.Minute {
		return
	}
	err := d.Store.Update(func(st *store.State) error {
		for i := range st.Tokens {
			if st.Tokens[i].ID == t.ID {
				st.Tokens[i].LastUsedOn = &now
			}
		}
		return nil
	})
	if err != nil && d.Log != nil {
		d.Log.Warn("record token use", "err", err)
	}
}

// DecodeJSON reads a JSON body, writing a 400 on failure.
func DecodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(v); err != nil {
		Fail(w, http.StatusBadRequest, CodeInvalidRequest, "Invalid request body: "+err.Error())
		return false
	}
	return true
}
