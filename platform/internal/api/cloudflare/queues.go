package cloudflare

// Queues: Cloudflare's /queues API, which `wrangler deploy` uses to create a
// Worker's queues and register it as a consumer, and `wrangler queues` uses
// directly. On celld a queue is a cell in the fleet of one Worker (the one
// that produces to or consumes it), and a consumer is a queues.consumers
// entry in that Worker's config: registering or changing one redeploys the
// Worker's current build with it.

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

const (
	codeQueueNotFound    = 11000
	codeQueueExists      = 11009
	codeConsumerNotFound = 11001
	codeConsumerConflict = 11004
)

var queueNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

func registerQueues(mux *http.ServeMux, d *api.Deps, h *handlers) {
	q := prefix + "/accounts/{account_id}/queues"
	read := func(f api.Handler) http.HandlerFunc { return d.Require(auth.QueuesRead, f) }
	edit := func(f api.Handler) http.HandlerFunc { return d.Require(auth.QueuesEdit, f) }
	mux.HandleFunc("GET "+q, read(h.listQueues))
	mux.HandleFunc("POST "+q, edit(h.createQueue))
	mux.HandleFunc("GET "+q+"/{queue_id}", read(h.getQueue))
	mux.HandleFunc("DELETE "+q+"/{queue_id}", edit(h.deleteQueue))
	mux.HandleFunc("GET "+q+"/{queue_id}/consumers", read(h.listConsumers))
	mux.HandleFunc("POST "+q+"/{queue_id}/consumers", edit(h.putConsumer))
	mux.HandleFunc("PUT "+q+"/{queue_id}/consumers/{consumer_id}", edit(h.putConsumer))
	mux.HandleFunc("DELETE "+q+"/{queue_id}/consumers/{consumer_id}", edit(h.deleteConsumer))
}

func consumerView(c store.QueueConsumer) map[string]any {
	settings := map[string]any{}
	set := func(k string, v *int) {
		if v != nil {
			settings[k] = *v
		}
	}
	set("batch_size", c.BatchSize)
	set("max_retries", c.MaxRetries)
	set("max_wait_time_ms", c.MaxWaitTimeMs)
	set("max_concurrency", c.MaxConcurrency)
	set("retry_delay", c.RetryDelay)
	out := map[string]any{
		"consumer_id": c.ID, "type": "worker", "script": c.Script, "script_name": c.Script,
		"settings": settings, "created_on": c.CreatedOn.UTC().Format(time.RFC3339),
	}
	if c.DeadLetterQueue != "" {
		out["dead_letter_queue"] = c.DeadLetterQueue
	}
	return out
}

func queueView(q store.Queue) map[string]any {
	producers := []map[string]any{}
	if q.App != "" {
		producers = append(producers, map[string]any{"type": "worker", "script": q.App})
	}
	consumers := []map[string]any{}
	if q.Consumer != nil {
		consumers = append(consumers, consumerView(*q.Consumer))
	}
	return map[string]any{
		"queue_id": q.ID, "queue_name": q.Name,
		"created_on":  q.CreatedOn.UTC().Format(time.RFC3339),
		"modified_on": q.ModifiedOn.UTC().Format(time.RFC3339),
		"producers":   producers, "producers_total_count": len(producers),
		"consumers": consumers, "consumers_total_count": len(consumers),
		"settings":         map[string]any{"delivery_paused": false},
		"homeflare_worker": q.App,
	}
}

// listQueues: GET /queues[?name=a&name=b], as Wrangler looks queues up.
func (h *handlers) listQueues(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	scope, ok := h.requestPool(w, r)
	if !ok {
		return
	}
	names := r.URL.Query()["name"]
	var out []map[string]any
	h.d.Store.View(func(st store.State) {
		list := append([]store.Queue(nil), st.Queues...)
		sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
		for _, q := range list {
			// Only the account's own: names are Homeflare-wide, and a list
			// under one account must not offer another's queues to delete.
			if (len(names) == 0 || slices.Contains(names, q.Name)) && inScope(scope, q.Pool, st, q.App) {
				out = append(out, queueView(q))
			}
		}
	})
	api.List(w, out)
}

func (h *handlers) createQueue(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	scope, ok := h.requestPool(w, r)
	if !ok {
		return
	}
	var req struct {
		Name string `json:"queue_name"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	if !queueNameRe.MatchString(req.Name) {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "Queue names use lowercase letters, digits and dashes, up to 63 characters.")
		return
	}
	now := h.d.Now()
	q := store.Queue{ID: auth.NewID(), Name: req.Name, CreatedOn: now, ModifiedOn: now}
	// Owned by the account that made it, so only that account lists it.
	if fleet := scopeApp(scope); fleet != "" {
		q.App = fleet
	} else if scope != "" {
		q.Pool = scope
	}
	exists := false
	if err := h.d.Store.Update(func(st *store.State) error {
		if st.FindQueue(req.Name) != nil {
			exists = true
			return nil
		}
		st.Queues = append(st.Queues, q)
		return nil
	}); err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	if exists {
		api.Fail(w, http.StatusConflict, codeQueueExists, fmt.Sprintf("A queue with the name %s already exists.", req.Name))
		return
	}
	api.OK(w, http.StatusOK, queueView(q))
}

func (h *handlers) findQueue(w http.ResponseWriter, r *http.Request) (store.Queue, bool) {
	scope, ok := h.requestPool(w, r)
	if !ok {
		return store.Queue{}, false
	}
	var q store.Queue
	found := false
	h.d.Store.View(func(st store.State) {
		if p := st.FindQueueID(r.PathValue("queue_id")); p != nil && inScope(scope, p.Pool, st, p.App) {
			q, found = *p, true
		}
	})
	if !found {
		api.Fail(w, http.StatusNotFound, codeQueueNotFound, "Queue not found.")
	}
	return q, found
}

func (h *handlers) getQueue(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if q, ok := h.findQueue(w, r); ok {
		api.OK(w, http.StatusOK, queueView(q))
	}
}

// deleteQueue forgets the queue. Its messages stay in the Worker's fleet
// until the cell is cleaned up with the Worker.
func (h *handlers) deleteQueue(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	q, ok := h.findQueue(w, r)
	if !ok {
		return
	}
	_ = h.d.Store.Update(func(st *store.State) error {
		st.Queues = slices.DeleteFunc(st.Queues, func(x store.Queue) bool { return x.ID == q.ID })
		return nil
	})
	if q.Consumer != nil {
		h.redeployFor(r.Context(), q.Consumer.Script)
	}
	api.OK(w, http.StatusOK, map[string]any{})
}

func (h *handlers) listConsumers(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	q, ok := h.findQueue(w, r)
	if !ok {
		return
	}
	out := []map[string]any{}
	if q.Consumer != nil {
		out = append(out, consumerView(*q.Consumer))
	}
	api.List(w, out)
}

type consumerRequest struct {
	Type            string `json:"type"`
	ScriptName      string `json:"script_name"`
	Script          string `json:"script"`
	DeadLetterQueue string `json:"dead_letter_queue"`
	Settings        struct {
		BatchSize      *int `json:"batch_size"`
		MaxRetries     *int `json:"max_retries"`
		MaxWaitTimeMs  *int `json:"max_wait_time_ms"`
		MaxConcurrency *int `json:"max_concurrency"`
		RetryDelay     *int `json:"retry_delay"`
	} `json:"settings"`
}

// putConsumer registers (POST) or changes (PUT) a queue's Worker consumer
// and redeploys that Worker when its consumer config changed.
func (h *handlers) putConsumer(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	q, ok := h.findQueue(w, r)
	if !ok {
		return
	}
	var req consumerRequest
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	if req.Type != "" && req.Type != "worker" {
		api.Fail(w, http.StatusBadRequest, api.CodeUnsupported, "Homeflare's queues have Worker consumers only (celld has no pull consumers).")
		return
	}
	script := req.ScriptName
	if script == "" {
		script = req.Script
	}
	if script == "" {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "script_name is required.")
		return
	}
	id := r.PathValue("consumer_id")
	var (
		consumer store.QueueConsumer
		changed  bool
		failure  struct {
			status, code int
			msg          string
		}
	)
	err := h.d.Store.Update(func(st *store.State) error {
		p := st.FindQueueID(q.ID)
		if p == nil {
			failure.status, failure.code, failure.msg = http.StatusNotFound, codeQueueNotFound, "Queue not found."
			return nil
		}
		if p.App != "" && p.App != script {
			failure.status, failure.code = http.StatusBadRequest, codeConsumerConflict
			failure.msg = fmt.Sprintf("The queue %s belongs to the Worker %s; on Homeflare a queue lives with one Worker, so only it can consume the queue.", p.Name, p.App)
			return nil
		}
		if id != "" && (p.Consumer == nil || p.Consumer.ID != id) {
			failure.status, failure.code, failure.msg = http.StatusNotFound, codeConsumerNotFound, "Consumer not found."
			return nil
		}
		if id == "" && p.Consumer != nil && p.Consumer.Script != script {
			failure.status, failure.code = http.StatusConflict, codeConsumerConflict
			failure.msg = fmt.Sprintf("The queue %s already has a consumer (%s); celld allows one per queue.", p.Name, p.Consumer.Script)
			return nil
		}
		next := store.QueueConsumer{
			Script: script, BatchSize: req.Settings.BatchSize, MaxRetries: req.Settings.MaxRetries,
			MaxWaitTimeMs: req.Settings.MaxWaitTimeMs, MaxConcurrency: req.Settings.MaxConcurrency,
			RetryDelay: req.Settings.RetryDelay, DeadLetterQueue: req.DeadLetterQueue,
			ID: auth.NewID(), CreatedOn: h.d.Now(),
		}
		if p.Consumer != nil {
			next.ID, next.CreatedOn = p.Consumer.ID, p.Consumer.CreatedOn
		}
		changed = p.Consumer == nil || !reflect.DeepEqual(*p.Consumer, next)
		p.Consumer = &next
		p.App = script
		// A dead-letter queue nobody owns (made through Homeflare's own
		// account) goes with the Worker whose consumer names it, so that
		// Worker's account lists it.
		if d := st.FindQueue(next.DeadLetterQueue); next.DeadLetterQueue != "" && d != nil && d.App == "" && d.Pool == "" {
			d.App = script
		}
		if changed {
			p.ModifiedOn = h.d.Now()
		}
		consumer = next
		return nil
	})
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	if failure.status != 0 {
		api.Fail(w, failure.status, failure.code, failure.msg)
		return
	}
	if changed {
		if err := h.redeployFor(r.Context(), script); err != nil {
			api.Fail(w, http.StatusBadRequest, api.CodeInternal, "The consumer is saved, but redeploying "+script+" with it failed: "+err.Error())
			return
		}
	}
	api.OK(w, http.StatusOK, consumerView(consumer))
}

func (h *handlers) deleteConsumer(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	q, ok := h.findQueue(w, r)
	if !ok {
		return
	}
	if q.Consumer == nil || q.Consumer.ID != r.PathValue("consumer_id") {
		api.Fail(w, http.StatusNotFound, codeConsumerNotFound, "Consumer not found.")
		return
	}
	_ = h.d.Store.Update(func(st *store.State) error {
		if p := st.FindQueueID(q.ID); p != nil {
			p.Consumer, p.ModifiedOn = nil, h.d.Now()
		}
		return nil
	})
	if err := h.redeployFor(r.Context(), q.Consumer.Script); err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInternal, "The consumer is removed, but redeploying "+q.Consumer.Script+" failed: "+err.Error())
		return
	}
	api.OK(w, http.StatusOK, map[string]any{})
}

// redeployFor redeploys app's current build so its queue consumers take
// effect. An app that isn't deployed yet picks them up on its first deploy.
func (h *handlers) redeployFor(ctx context.Context, app string) error {
	deployed := false
	h.d.Store.View(func(st store.State) {
		if a := st.FindApp(app); a != nil {
			_, deployed = a.Current()
		}
	})
	if !deployed || h.d.Deploy == nil {
		return nil
	}
	_, err := h.d.Deploy.Redeploy(ctx, app, "", "queues")
	return err
}
