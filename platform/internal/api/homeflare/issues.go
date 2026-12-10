package homeflare

import (
	"net/http"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/store"
	"github.com/jason-s13r/homeflare/platform/internal/telemetry"
)

func registerIssues(mux *http.ServeMux, d *api.Deps, h *handlers) {
	mux.HandleFunc("GET "+prefix+"/apps/{app}/issues", d.Require(auth.WorkersScriptsRead, h.issues))
	mux.HandleFunc("PUT "+prefix+"/apps/{app}/issues/{id}", d.Require(auth.WorkersScriptsEdit, h.setIssue))
}

// issueView is an issue with what was decided about it.
type issueView struct {
	telemetry.Issue
	Status    string `json:"status"`              // active | resolved | ignored
	Regressed bool   `json:"regressed,omitempty"` // resolved, then seen again
	StatusAt  int64  `json:"status_at,omitempty"` // unix milliseconds
}

type issuesView struct {
	Since    int64       `json:"since"`
	Until    int64       `json:"until"`
	BucketMs int64       `json:"bucket_ms"`
	Issues   []issueView `json:"issues"`
}

var issueRanges = map[string]time.Duration{"24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour}

// issues: GET /apps/{app}/issues?range=24h|7d|30d (stored logs only).
func (h *handlers) issues(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app, ok := h.logsApp(w, r)
	if !ok {
		return
	}
	span, ok := issueRanges[r.URL.Query().Get("range")]
	if !ok {
		span = issueRanges["7d"]
	}
	is, err := h.d.Telemetry.Issues(app, span)
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	var states map[string]store.IssueState
	h.d.Store.View(func(st store.State) {
		if a := st.FindApp(app); a != nil {
			states = a.Issues
		}
	})
	out := issuesView{Since: is.Since, Until: is.Until, BucketMs: is.BucketMs, Issues: make([]issueView, 0, len(is.Issues))}
	for _, i := range is.Issues {
		v := issueView{Issue: i, Status: "active"}
		if s, ok := states[i.ID]; ok {
			v.StatusAt = s.At.UnixMilli()
			if s.Status == "resolved" && i.LastSeen > v.StatusAt {
				v.Regressed = true
			} else {
				v.Status = s.Status
			}
		}
		out.Issues = append(out.Issues, v)
	}
	api.OK(w, http.StatusOK, out)
}

// setIssue: PUT /apps/{app}/issues/{id} {"status": "active|resolved|ignored"}
func (h *handlers) setIssue(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req struct {
		Status string `json:"status"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	if req.Status != "active" && req.Status != "resolved" && req.Status != "ignored" {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "status must be active, resolved or ignored")
		return
	}
	app, id := r.PathValue("app"), r.PathValue("id")
	found := false
	err := h.d.Store.Update(func(st *store.State) error {
		a := st.FindApp(app)
		if a == nil {
			return nil
		}
		found = true
		if req.Status == "active" {
			delete(a.Issues, id)
			return nil
		}
		if a.Issues == nil {
			a.Issues = map[string]store.IssueState{}
		}
		a.Issues[id] = store.IssueState{Status: req.Status, At: time.Now()}
		return nil
	})
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	if !found {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "no such app")
		return
	}
	api.OK(w, http.StatusOK, map[string]string{"id": id, "status": req.Status})
}
