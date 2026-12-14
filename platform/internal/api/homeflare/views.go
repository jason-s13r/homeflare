package homeflare

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// Saved views are personal: any signed-in user or token with a user keeps
// their own, whatever else it may do. A view only stores a query string, so
// opening one still needs permission for what it shows.
func registerViews(mux *http.ServeMux, d *api.Deps) {
	signedIn := func(h func(http.ResponseWriter, *http.Request, auth.Principal)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			p, ok := d.Authenticate(w, r)
			if !ok {
				return
			}
			if p.User.ID == "" {
				api.Fail(w, http.StatusForbidden, api.CodeAuthError, "saved views belong to a user, and this token has none")
				return
			}
			h(w, r, p)
		}
	}
	mux.HandleFunc("GET "+prefix+"/views", signedIn(func(w http.ResponseWriter, r *http.Request, p auth.Principal) {
		page := r.URL.Query().Get("page")
		out := []store.SavedView{}
		d.Store.View(func(st store.State) {
			for _, v := range st.Views {
				if v.UserID == p.User.ID && (page == "" || v.Page == page) {
					out = append(out, v)
				}
			}
		})
		api.OK(w, http.StatusOK, out)
	}))
	mux.HandleFunc("POST "+prefix+"/views", signedIn(func(w http.ResponseWriter, r *http.Request, p auth.Principal) {
		var v store.SavedView
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&v); err != nil {
			api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "body must be JSON {kind, page, name, query}")
			return
		}
		v.Name = strings.TrimSpace(v.Name)
		if _, err := url.ParseQuery(v.Query); err != nil || v.Name == "" || len(v.Name) > 80 || v.Page == "" || len(v.Page) > 300 || !slices.Contains([]string{"filter", "chart"}, v.Kind) {
			api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "a view needs a name (up to 80 characters), a page, a kind (filter or chart) and a query string")
			return
		}
		v.ID, v.UserID, v.CreatedOn = auth.NewID(), p.User.ID, time.Now().UTC()
		err := d.Store.Update(func(st *store.State) error {
			n := 0
			for _, x := range st.Views {
				if x.UserID == p.User.ID {
					n++
				}
			}
			if n >= 200 {
				return errors.New("you have 200 saved views: delete some first")
			}
			st.Views = append(st.Views, v)
			return nil
		})
		if err != nil {
			api.Fail(w, http.StatusConflict, api.CodeInvalidRequest, err.Error())
			return
		}
		api.OK(w, http.StatusOK, v)
	}))
	mux.HandleFunc("DELETE "+prefix+"/views/{id}", signedIn(func(w http.ResponseWriter, r *http.Request, p auth.Principal) {
		found := false
		_ = d.Store.Update(func(st *store.State) error {
			st.Views = slices.DeleteFunc(st.Views, func(v store.SavedView) bool {
				hit := v.ID == r.PathValue("id") && v.UserID == p.User.ID
				found = found || hit
				return hit
			})
			return nil
		})
		if !found {
			api.Fail(w, http.StatusNotFound, api.CodeNotFound, "no such view")
			return
		}
		api.OK(w, http.StatusOK, map[string]string{"id": r.PathValue("id")})
	}))
}
