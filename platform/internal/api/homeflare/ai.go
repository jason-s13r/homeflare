package homeflare

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/jason-s13r/homeflare/platform/internal/aigw"
	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// The AI gateway's settings: model providers (keys sealed, never read back),
// the model names Workers use, and what Workers asked for.

func registerAI(mux *http.ServeMux, d *api.Deps, h *handlers) {
	a := func(f func(http.ResponseWriter, *http.Request, auth.Principal)) http.HandlerFunc {
		return d.RequireRW(auth.AIRead, auth.AIEdit, f)
	}
	mux.HandleFunc("GET "+prefix+"/ai", a(h.getAI))
	mux.HandleFunc("PUT "+prefix+"/ai/providers/{id}", a(h.putAIProvider))
	mux.HandleFunc("DELETE "+prefix+"/ai/providers/{id}", a(h.deleteAIProvider))
	mux.HandleFunc("GET "+prefix+"/ai/providers/{id}/models", a(h.aiProviderModels))
	mux.HandleFunc("PUT "+prefix+"/ai/routing", a(h.putAIRouting))
	mux.HandleFunc("POST "+prefix+"/ai/try", a(h.tryAI))
}

type aiProviderView struct {
	ID             string `json:"id"`
	Kind           string `json:"kind"`
	BaseURL        string `json:"base_url"`
	DefaultBaseURL string `json:"default_base_url"`
	AccountID      string `json:"account_id,omitempty"`
	HasKey         bool   `json:"has_key"`
	CreatedOn      string `json:"created_on"`
}

type aiView struct {
	Providers    []aiProviderView `json:"providers"`
	Models       []store.AIModel  `json:"models"`
	Default      string           `json:"default"`
	DefaultModel string           `json:"default_model"`
	Workers      []queueBinding   `json:"workers"`
	Stats        aigw.Stats       `json:"stats"`
	Kinds        []string         `json:"kinds"`
	Tasks        []string         `json:"tasks"`
}

func (h *handlers) getAI(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	v := aiView{Providers: []aiProviderView{}, Models: []store.AIModel{}, Workers: []queueBinding{}, Kinds: aigw.Kinds, Tasks: aigw.Tasks}
	h.d.Store.View(func(st store.State) {
		if st.AI != nil {
			for _, p := range st.AI.Providers {
				v.Providers = append(v.Providers, aiProviderView{
					ID: p.ID, Kind: p.Kind, BaseURL: p.BaseURL, DefaultBaseURL: aigw.DefaultBaseURL(p.Kind, p.AccountID),
					AccountID: p.AccountID, HasKey: p.Key != nil, CreatedOn: p.CreatedOn.UTC().Format("2006-01-02T15:04:05Z"),
				})
			}
			v.Models = append(v.Models, st.AI.Models...)
			v.Default, v.DefaultModel = st.AI.Default, st.AI.DefaultModel
		}
		for _, a := range st.Apps {
			for _, b := range a.Bindings {
				if t, _ := b["type"].(string); t == "ai" {
					name, _ := b["name"].(string)
					v.Workers = append(v.Workers, queueBinding{App: a.Name, Binding: name})
				}
			}
		}
	})
	sort.Slice(v.Workers, func(i, j int) bool { return v.Workers[i].App < v.Workers[j].App })
	if h.d.AI != nil {
		v.Stats = h.d.AI.Stats()
	}
	api.OK(w, http.StatusOK, v)
}

var aiProviderID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

func (h *handlers) putAIProvider(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id := r.PathValue("id")
	var in struct {
		Kind      string  `json:"kind"`
		BaseURL   string  `json:"base_url"`
		AccountID string  `json:"account_id"`
		Key       *string `json:"key"` // absent: keep the key
		ClearKey  bool    `json:"clear_key"`
	}
	if !api.DecodeJSON(w, r, &in) {
		return
	}
	in.BaseURL = strings.TrimSpace(in.BaseURL)
	switch {
	case !aiProviderID.MatchString(id):
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "a provider's name is lowercase letters, digits and dashes (it prefixes model names: <name>/<model>)")
		return
	case !slices.Contains(aigw.Kinds, in.Kind):
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "kind must be one of "+strings.Join(aigw.Kinds, ", "))
		return
	case in.Kind == aigw.KindCloudflare && strings.TrimSpace(in.AccountID) == "":
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "a Cloudflare provider needs its account ID")
		return
	}
	if in.BaseURL != "" {
		if u, err := url.Parse(in.BaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "the base URL must be an http:// or https:// URL")
			return
		}
	}
	now := h.d.Now()
	err := h.d.Store.Update(func(st *store.State) error {
		if st.AI == nil {
			st.AI = &store.AISettings{}
		}
		p := st.AI.FindAIProvider(id)
		if p == nil {
			st.AI.Providers = append(st.AI.Providers, store.AIProvider{ID: id, CreatedOn: now})
			p = &st.AI.Providers[len(st.AI.Providers)-1]
		}
		p.Kind, p.BaseURL, p.AccountID = in.Kind, in.BaseURL, strings.TrimSpace(in.AccountID)
		switch {
		case in.ClearKey:
			p.Key = nil
		case in.Key != nil && strings.TrimSpace(*in.Key) != "":
			p.Key = &store.Secret{Ciphertext: h.d.Deploy.Cipher.Seal(store.AIKeySealApp, id, strings.TrimSpace(*in.Key)), ModifiedOn: now}
		}
		if len(st.AI.Providers) == 1 && st.AI.Default == "" {
			st.AI.Default = id
		}
		return nil
	})
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	h.getAI(w, r, auth.Principal{})
}

func (h *handlers) deleteAIProvider(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	id := r.PathValue("id")
	err := h.d.Store.Update(func(st *store.State) error {
		if st.AI.FindAIProvider(id) == nil {
			return fmt.Errorf("not found: there's no provider %s", id)
		}
		var used []string
		for _, m := range st.AI.Models {
			if m.Provider == id {
				used = append(used, m.Name)
			}
		}
		if len(used) > 0 {
			return fmt.Errorf("models use it: %s; set them to another provider first", strings.Join(used, ", "))
		}
		st.AI.Providers = slices.DeleteFunc(st.AI.Providers, func(p store.AIProvider) bool { return p.ID == id })
		if st.AI.Default == id {
			st.AI.Default, st.AI.DefaultModel = "", ""
		}
		return nil
	})
	if err != nil {
		code := http.StatusBadRequest
		if strings.HasPrefix(err.Error(), "not found:") {
			code = http.StatusNotFound
		}
		api.Fail(w, code, api.CodeInvalidRequest, strings.TrimPrefix(err.Error(), "not found: "))
		return
	}
	h.getAI(w, r, auth.Principal{})
}

func (h *handlers) aiProviderModels(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var p *store.AIProvider
	h.d.Store.View(func(st store.State) {
		if q := st.AI.FindAIProvider(r.PathValue("id")); q != nil {
			c := *q
			p = &c
		}
	})
	if p == nil {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "there's no provider "+r.PathValue("id"))
		return
	}
	key, err := h.d.AI.Key(*p)
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, "its key can't be read: "+err.Error())
		return
	}
	names, err := h.d.AI.ProviderModels(r.Context(), *p, key)
	if err != nil {
		api.Fail(w, http.StatusBadGateway, api.CodeInternal, err.Error())
		return
	}
	api.OK(w, http.StatusOK, names)
}

func (h *handlers) putAIRouting(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var in struct {
		Models       []store.AIModel `json:"models"`
		Default      string          `json:"default"`
		DefaultModel string          `json:"default_model"`
	}
	if !api.DecodeJSON(w, r, &in) {
		return
	}
	err := h.d.Store.Update(func(st *store.State) error {
		if st.AI == nil {
			st.AI = &store.AISettings{}
		}
		seen := map[string]bool{}
		for i := range in.Models {
			m := &in.Models[i]
			m.Name, m.Model = strings.TrimSpace(m.Name), strings.TrimSpace(m.Model)
			switch {
			case m.Name == "" || m.Model == "":
				return fmt.Errorf("each model needs a name and the provider's model")
			case seen[m.Name]:
				return fmt.Errorf("the model %s is set twice", m.Name)
			case st.AI.FindAIProvider(m.Provider) == nil:
				return fmt.Errorf("the model %s: there's no provider %q", m.Name, m.Provider)
			case m.Task != "" && !slices.Contains(aigw.Tasks, m.Task):
				return fmt.Errorf("the model %s: task must be one of %s", m.Name, strings.Join(aigw.Tasks, ", "))
			}
			if m.Task == aigw.TaskText {
				m.Task = ""
			}
			seen[m.Name] = true
		}
		if in.Default != "" && st.AI.FindAIProvider(in.Default) == nil {
			return fmt.Errorf("there's no provider %q", in.Default)
		}
		if in.Default == "" {
			in.DefaultModel = ""
		}
		st.AI.Models, st.AI.Default, st.AI.DefaultModel = in.Models, in.Default, strings.TrimSpace(in.DefaultModel)
		return nil
	})
	if err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	h.getAI(w, r, auth.Principal{})
}

// tryAI runs a model as a Worker would, from the AI page.
func (h *handlers) tryAI(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var in aigw.Request
	if !api.DecodeJSON(w, r, &in) {
		return
	}
	rec := httptest.NewRecorder()
	h.d.AI.Run(rec, r, "(Dashboard)", in)
	res := rec.Result()
	ct := res.Header.Get("Content-Type")
	body := rec.Body.Bytes()
	if res.StatusCode/100 != 2 {
		var e aigw.Error
		_ = json.Unmarshal(body, &e)
		if e.Message == "" {
			e.Message = strings.TrimSpace(string(body))
		}
		api.Fail(w, http.StatusBadGateway, api.CodeInternal, e.Message)
		return
	}
	out := map[string]any{"content_type": ct}
	switch {
	case strings.HasPrefix(ct, "application/json"):
		out["result"] = json.RawMessage(body)
	case strings.HasPrefix(ct, "text/"):
		out["text"] = string(body)
	default:
		out["bytes"] = body // base64 in JSON
	}
	api.OK(w, http.StatusOK, out)
}
