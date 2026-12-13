package homeflare

import (
	"net/http"
	"slices"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// The MCP server's settings: its public hostname, and the clients signed in.
func registerMCP(mux *http.ServeMux, d *api.Deps, h *handlers) {
	mux.HandleFunc("GET "+prefix+"/settings/mcp", d.Require(auth.HomeflareAdmin, h.getMCP))
	mux.HandleFunc("PUT "+prefix+"/settings/mcp", d.Require(auth.HomeflareAdmin, h.putMCP))
	mux.HandleFunc("DELETE "+prefix+"/settings/mcp/clients/{id}", d.Require(auth.HomeflareAdmin, h.deleteMCPClient))
	mux.HandleFunc("GET "+prefix+"/settings/api", d.RequireAny(auth.TokensRead, h.getPublicAPI))
	mux.HandleFunc("PUT "+prefix+"/settings/api", d.Require(auth.HomeflareAdmin, h.putPublicAPI))
}

// The API's public hostname: through the tunnel, for API tokens only.
type publicAPIView struct {
	webhooksView
	// LANURL is the API at api.<domain>, always on.
	LANURL    string `json:"lan_url"`
	PublicURL string `json:"public_url,omitempty"`
}

func (h *handlers) publicAPIView(r *http.Request) publicAPIView {
	v := publicAPIView{LANURL: h.apiBase(r) + "/client/v4"}
	if h.d.Edge != nil {
		e := h.d.Edge.API()
		v.Enabled, v.Hostname, v.Tunnel = e.Enabled, e.Host.Name, h.d.Edge.CanPublish()
		v.Status, v.Error, v.Note, v.Warning = e.Host.Status, e.Host.Error, e.Host.Note, e.Host.Warning
		if e.Enabled {
			v.PublicURL = "https://" + e.Host.Name + "/client/v4"
		}
	}
	return v
}

func (h *handlers) getPublicAPI(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	api.OK(w, http.StatusOK, h.publicAPIView(r))
}

// putPublicAPI: {"enabled": true, "hostname": "homeflare-api.example.com"}.
func (h *handlers) putPublicAPI(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req struct {
		Enabled  bool   `json:"enabled"`
		Hostname string `json:"hostname"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	if h.d.Edge == nil {
		api.Fail(w, http.StatusBadRequest, api.CodeUnsupported, "custom domains aren't set up on this Homeflare (HOMEFLARE_EDGE_DIR)")
		return
	}
	if _, err := h.d.Edge.SetAPI(r.Context(), req.Hostname, req.Enabled); err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	api.OK(w, http.StatusOK, h.publicAPIView(r))
}

type mcpClientView struct {
	ID     string `json:"id"` // the grant's
	Name   string `json:"name"`
	Access string `json:"access"` // admin | read | custom
	// Groups and Scope are the token's permission groups and the pools and
	// Workers it's limited to (none: everything).
	Groups     []string   `json:"groups"`
	Scope      []string   `json:"scope,omitempty"`
	TokenID    string     `json:"token_id"`
	CreatedOn  time.Time  `json:"created_on"`
	LastUsedOn *time.Time `json:"last_used_on,omitempty"`
	ExpiresOn  time.Time  `json:"expires_on"`
}

type mcpView struct {
	webhooksView
	// LANURL is the MCP endpoint at mcp.<domain>, always on.
	LANURL    string          `json:"lan_url"`
	PublicURL string          `json:"public_url,omitempty"`
	Clients   []mcpClientView `json:"clients"`
}

func (h *handlers) mcpView(r *http.Request) mcpView {
	v := mcpView{Clients: []mcpClientView{}}
	if h.d.Config.Domain != "" {
		v.LANURL = "https://mcp." + h.d.Config.Domain + "/mcp"
	}
	if h.d.Edge != nil {
		e := h.d.Edge.MCP()
		v.Enabled, v.Hostname, v.Tunnel = e.Enabled, e.Host.Name, h.d.Edge.CanPublish()
		v.Status, v.Error, v.Note, v.Warning = e.Host.Status, e.Host.Error, e.Host.Note, e.Host.Warning
		if e.Enabled {
			v.PublicURL = "https://" + e.Host.Name + "/mcp"
		}
	}
	now := h.d.Now()
	h.d.Store.View(func(st store.State) {
		for _, g := range st.OAuthGrants {
			if now.After(g.ExpiresOn) {
				continue
			}
			c := mcpClientView{ID: g.ID, Name: "MCP client", Access: "admin", TokenID: g.TokenID, CreatedOn: g.CreatedOn, ExpiresOn: g.ExpiresOn}
			if g.Scope == "homeflare:read" {
				c.Access = "read"
			} else if g.Scope == "custom" {
				c.Access = "custom"
			}
			for _, x := range st.OAuthClients {
				if x.ID == g.ClientID {
					c.Name = x.Name
				}
			}
			live := false
			for _, t := range st.Tokens {
				if t.ID == g.TokenID {
					c.LastUsedOn, live = t.LastUsedOn, t.Status == "active"
					c.Scope = api.ScopeNames(&st, t.Policies)
					for _, pol := range t.Policies {
						for _, pg := range pol.PermissionGroups {
							c.Groups = append(c.Groups, pg.Name)
						}
					}
				}
			}
			if live {
				v.Clients = append(v.Clients, c)
			}
		}
	})
	return v
}

func (h *handlers) getMCP(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	api.OK(w, http.StatusOK, h.mcpView(r))
}

// putMCP: {"enabled": true, "hostname": "homeflare-mcp.example.com"}.
func (h *handlers) putMCP(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req struct {
		Enabled  bool   `json:"enabled"`
		Hostname string `json:"hostname"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	if h.d.Edge == nil {
		api.Fail(w, http.StatusBadRequest, api.CodeUnsupported, "custom domains aren't set up on this Homeflare (HOMEFLARE_EDGE_DIR)")
		return
	}
	if _, err := h.d.Edge.SetMCP(r.Context(), req.Hostname, req.Enabled); err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	api.OK(w, http.StatusOK, h.mcpView(r))
}

// deleteMCPClient signs a client out: its grant and its API token go.
func (h *handlers) deleteMCPClient(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id := r.PathValue("id")
	found := false
	err := h.d.Store.Update(func(st *store.State) error {
		i := slices.IndexFunc(st.OAuthGrants, func(g store.OAuthGrant) bool { return g.ID == id })
		if i < 0 {
			return nil
		}
		found = true
		tok := st.OAuthGrants[i].TokenID
		st.OAuthGrants = slices.Delete(st.OAuthGrants, i, i+1)
		st.Tokens = slices.DeleteFunc(st.Tokens, func(t store.Token) bool { return t.ID == tok })
		return nil
	})
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	if !found {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "no such MCP client")
		return
	}
	api.OK(w, http.StatusOK, h.mcpView(r))
}
